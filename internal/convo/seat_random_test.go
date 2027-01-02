package convo

import (
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// Whatever order things happen in — messages, moves, choices taken back, limits, agents that do not start, terminals that
// go, restarts of the runtime — one agent at a time has the chat, each message reaches one agent once, and the page shows
// everything that was written, in its order. HARNESSLY_SEAT_SEEDS runs more of them, from the seed HARNESSLY_SEAT_FIRST.
func TestAnyOrderOfMovesKeepsTheChat(t *testing.T) {
	seeds, first := 12, 0
	if n, err := strconv.Atoi(os.Getenv("HARNESSLY_SEAT_SEEDS")); err == nil {
		seeds = n
	}
	if n, err := strconv.Atoi(os.Getenv("HARNESSLY_SEAT_FIRST")); err == nil {
		first = n
	}
	for seed := first; seed < first+seeds; seed++ {
		t.Run(strconv.Itoa(seed), func(t *testing.T) { randomChat(t, uint64(seed)) })
	}
}

func randomChat(t *testing.T, seed uint64) {
	rnd := rand.New(rand.NewPCG(seed, 7))
	w := newWorld(t)
	seats := []struct {
		p              wire.Provider
		profile, model string
	}{
		{wire.ProviderClaude, "", "opus"}, {wire.ProviderCodex, "", "gpt-6.1-sol"}, {wire.ProviderAntigravity, "", "gemini-3-pro"},
		{wire.ProviderClaude, "glm", "glm-5"}, {wire.ProviderCodex, "xai", "grok-build"},
	}
	var trail []string
	note := func(format string, args ...any) { trail = append(trail, fmt.Sprintf(format, args...)) }
	defer func() {
		if t.Failed() {
			t.Logf("seed %d:\n  %s", seed, strings.Join(trail, "\n  "))
		}
	}()
	start := seats[rnd.IntN(len(seats))]
	note("chat on %s", seatOf(start.p, start.profile))
	w.chat(start.p, start.profile, start.model, "message 0")
	sent := []string{"message 0"}
	wait := func(n int) {
		for range n {
			w.tick(time.Second)
		}
	}
	answer := func() {
		if c := w.now(); c != nil && c.busy {
			text := fmt.Sprintf("reply %d", len(w.wrote))
			note("%s: %s", c.tmux, text)
			c.reply(text)
		}
	}
	for range 45 {
		switch op := rnd.IntN(20); op {
		case 0, 1, 2, 3:
			text := fmt.Sprintf("message %d", len(sent))
			res := w.send("random-"+strconv.Itoa(len(sent)), text, wire.ModeQueue)
			note("send %q: %s %s", text, res.R, res.Code)
			if res.R != wire.ResultRefused {
				sent = append(sent, text)
			}
		case 4, 5, 6, 7:
			answer()
		case 8, 9, 10, 11:
			to := seats[rnd.IntN(len(seats))]
			now, carry := rnd.IntN(4) == 0, []wire.ModelCarry{"", wire.CarryHistory, wire.CarryLink}[rnd.IntN(3)]
			res := w.pick(to.p, to.profile, to.model, func(m *wire.ModelCmd) { m.Now, m.Carry = now, carry })
			note("pick %s now %v carry %q: %s %s", seatOf(to.p, to.profile), now, carry, res.R, res.Code)
		case 12:
			rec := w.record()
			res := w.pick(rec.Provider, profileOf(rec.Model), modelID(rec.Model))
			note("pick the current one: %s %s", res.R, res.Code)
		case 13:
			to := seats[rnd.IntN(len(seats))]
			how := []string{"", "", startRefused, startExits, startNoCli, startSilent}[rnd.IntN(6)]
			note("%s now starts %q", seatOf(to.p, to.profile), how)
			w.goes[seatOf(to.p, to.profile)] = how
		case 14:
			note("reboot")
			w.reboot()
		case 15:
			if c := w.now(); c != nil && rnd.IntN(2) == 0 {
				note("%s is lost with its terminal", c.tmux)
				w.kill(c.tmux)
			} else {
				res := w.do(wire.TerminalStopCmd{OpID: fmt.Sprintf("stop-%d", len(trail)), ID: w.id})
				note("stop the terminal: %s %s", res.R, res.Code)
			}
		case 16:
			if c := w.now(); c != nil && c.busy && c.provider == wire.ProviderClaude && c.model.Profile == "" {
				note("%s runs out of its limit", c.tmux)
				c.outOfLimit()
			}
		case 17:
			if c := w.now(); c != nil && rnd.IntN(3) == 0 {
				note("the session of %s will not open again", c.tmux)
				w.lost[c.session] = true
			}
		case 18:
			note("resume the queue")
			w.do(wire.QueueResumeCmd{OpID: fmt.Sprintf("resume-%d", len(trail)), ConversationID: w.id})
		case 19:
			n := []int{1, 5, 40, 400}[rnd.IntN(4)]
			note("%d seconds", n)
			wait(n)
		}
		wait(rnd.IntN(4))
	}

	note("all is well again")
	w.goesOn(note)
	w.sound(sent)
}

// goesOn: everything works again, and the person lets the chat go on: what they sent is with an agent in the end.
func (w *world) goesOn(note func(string, ...any)) {
	w.t.Helper()
	clear(w.goes)
	clear(w.lost)
	for i := range 900 {
		rec := w.record()
		if !w.down && rec.PendingModel == nil && rec.Queue.Count == 0 && w.now() != nil && !w.now().busy && len(w.due) == 0 && !busy(rec.State.K) {
			return
		}
		if c := w.now(); c != nil && c.busy && !w.down {
			text := fmt.Sprintf("reply %d", len(w.wrote))
			note("%s: %s", c.tmux, text)
			c.reply(text)
		}
		if i%20 == 19 && rec.PendingModel == nil {
			res := w.pick(rec.Provider, profileOf(rec.Model), modelID(rec.Model))
			w.do(wire.QueueResumeCmd{OpID: fmt.Sprintf("last-resume-%d", i), ConversationID: w.id})
			for _, m := range w.snap().Messages {
				if m.State.K == wire.MsgFailed && m.State.Retryable || m.State.K == wire.MsgQueued && m.State.Reason == wire.QueuedStalled {
					w.do(wire.RetryCmd{OpID: fmt.Sprintf("retry-%d-%s", i, m.ClientID), ConversationID: w.id, ClientID: m.ClientID})
				}
			}
			note("the person goes on: %s %s", res.R, res.Code)
		}
		if p := rec.PendingModel; i == 300 && p != nil && p.Provider != "" && p.Phase == wire.TransferWaiting {
			note("the person does not wait for %s", p.Wait)
			w.pick(p.Provider, p.Profile, p.ID, rightNow)
		}
		w.tick(time.Second)
	}
}

// sound: each of the messages is with one agent, and the chat shows what the agents wrote, once, in its order.
func (w *world) sound(sent []string) {
	w.t.Helper()
	for _, text := range sent {
		n := 0
		for _, c := range w.clis {
			for _, got := range c.got {
				if got == text && !c.void {
					n++
				}
			}
		}
		if n != 1 {
			w.t.Fatalf("%q reached an agent %d times\n%s", text, n, w.where())
		}
	}
	for range 3 {
		w.tick(time.Second)
	}
	var wrote []string
	for _, x := range w.wrote {
		if !x.by.void {
			wrote = append(wrote, x.text)
		}
	}
	got := slices.DeleteFunc(w.shown(), func(s string) bool { return !slices.Contains(wrote, s) })
	if !slices.Equal(got, wrote) {
		w.t.Fatalf("the chat shows\n  %s\nand the agents wrote\n  %s\n%s", strings.Join(short(got), "\n  "), strings.Join(short(wrote), "\n  "), w.where())
	}
}
