package convo

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// The runtime dies right after any write of a move, whichever way the move goes: started again, it goes on with it. The
// chat has all that was said in it, every message is with one agent, and nobody has to do anything the move did not
// ask for.
func TestARuntimeThatDiesAnywhereInAMoveGoesOn(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(w *world)
		act   func(w *world)
		end   wire.Provider // the agent that has the chat once it is at rest
	}{
		"to a new agent": {
			act: func(w *world) { w.pick(wire.ProviderCodex, "", "gpt-6.1-sol") },
			end: wire.ProviderCodex,
		},
		"from an agent out of its limit, with a message in the line": {
			setup: func(w *world) { w.ask("a job"); w.now().runsOut(); w.queue("another job"); w.calm(3 * time.Second) },
			act:   func(w *world) { w.pick(wire.ProviderCodex, "", "gpt-6.1-sol") },
			end:   wire.ProviderCodex,
		},
		"back to a session it kept": {
			setup: func(w *world) { w.takesOver(w.move(wire.ProviderCodex, "", "gpt-6.1-sol"), "codex has read it") },
			act:   func(w *world) { w.pick(wire.ProviderClaude, "", "opus") },
			end:   wire.ProviderClaude,
		},
		"back to a session that does not open": {
			setup: func(w *world) {
				claude := w.now()
				w.takesOver(w.move(wire.ProviderCodex, "", "gpt-6.1-sol"), "codex has read it")
				w.lost[claude.session] = true
			},
			act: func(w *world) { w.pick(wire.ProviderClaude, "", "opus") },
			end: wire.ProviderClaude,
		},
		"to one that does not start": {
			setup: func(w *world) { w.goes["codex"] = startExits },
			act:   func(w *world) { w.pick(wire.ProviderCodex, "", "gpt-6.1-sol") },
			end:   wire.ProviderClaude,
		},
		"to one, and to another while it starts": {
			setup: func(w *world) { w.goes["codex"] = startSilent },
			act: func(w *world) {
				w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
				w.calm(3 * time.Second)
				w.pick(wire.ProviderAntigravity, "", "gemini-3-pro")
			},
			end: wire.ProviderAntigravity,
		},
	} {
		t.Run(name, func(t *testing.T) {
			n := 1
			for ; ; n++ {
				w := newWorld(t)
				w.mortal()
				w.chat(wire.ProviderClaude, "", "opus", "question one")
				w.answer("answer one")
				if tc.setup != nil {
					tc.setup(w)
				}
				w.dieAt = w.writes + n
				tc.act(w)
				for range 200 { // the move ends by itself
					if rec := w.record(); !w.down && rec.PendingModel == nil {
						break
					}
					w.tick(time.Second)
				}
				rec := w.record()
				if rec.PendingModel != nil || rec.Provider != tc.end {
					t.Fatalf("dead after write %d, the chat is not with %s\n%s", n, tc.end, w.where())
				}
				w.goesOn(func(string, ...any) {})
				if !w.died {
					break // every write of it is behind
				}
				sent := []string{"question one"}
				if strings.Contains(name, "in the line") {
					sent = append(sent, "a job", "another job")
				}
				func() {
					defer func() {
						if t.Failed() {
							t.Logf("dead after write %d", n)
						}
					}()
					w.sound(sent)
				}()
				if got := w.shown(); !slices.Contains(got, "answer one") {
					t.Fatalf("dead after write %d, the chat lost its history: %q", n, got)
				}
			}
			if n < 4 {
				t.Fatalf("the move was written down %d times: nothing was tried", n-1)
			}
			t.Logf("%d writes", n-1)
		})
	}
}

// The person takes the agent that ran out back while the next one starts: it is held on its limit as it was, and what
// waits goes to nobody.
func TestAChatThatComesBackToAnAgentThatRanOutIsStillHeld(t *testing.T) {
	for name, runOut := range map[string]func(w *world){
		"its limit": func(w *world) {
			w.chat(wire.ProviderClaude, "", "opus", "a big job")
			w.now().runsOut()
		},
		"its quota": func(w *world) {
			w.chat(wire.ProviderClaude, "glm", "glm-5", "a big job")
			c := w.now()
			c.write(`{"uuid":%q,"timestamp":%q,"type":"assistant","message":{"model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"Quota exhausted for this account"}]},"error":"rate_limit","isApiErrorMessage":true,"apiErrorStatus":429,"apiErrorIsTransient":false}`, w.uuid(), c.stamp())
			w.until("the chat needs a target", func() bool { return w.record().TerminalFailure != nil })
		},
	} {
		for how, back := range map[string]func(w *world, was wire.Conversation){
			"picked": func(w *world, was wire.Conversation) { w.pick(was.Provider, profileOf(was.Model), modelID(was.Model)) },
			"deleted and restored": func(w *world, _ wire.Conversation) {
				w.do(wire.ConversationDeleteCmd{OpID: "delete", ID: w.id})
				w.due = nil
				w.do(wire.ConversationRestoreCmd{OpID: "restore", ID: w.id})
			},
		} {
			t.Run(name+", "+how, func(t *testing.T) {
				w := newWorld(t)
				runOut(w)
				w.queue("another job")
				was := w.record()
				w.stop = true
				w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
				w.pendingIs(wire.TransferStarting, "")
				back(w, was)
				w.stop = false
				w.calm(20 * time.Second)
				rec := w.record()
				if rec.PendingModel != nil || rec.Provider != wire.ProviderClaude || rec.Limited == nil && rec.TerminalFailure == nil {
					t.Fatalf("%+v\n%s", rec, w.where())
				}
				if rec.Queue.Paused == nil || rec.Queue.Paused.Reason != was.Queue.Paused.Reason || rec.Queue.Count != 1 {
					t.Fatalf("the line was %+v, it is %+v", was.Queue, rec.Queue)
				}
				for _, c := range w.clis {
					if slices.Contains(c.got, "another job") {
						t.Fatalf("%s was given the message that waits", c.tmux)
					}
				}
			})
		}
	}
}
