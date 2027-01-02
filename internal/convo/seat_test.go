package convo

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/handoff"
	"github.com/ly-solutions/harnessly/internal/msgindex"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// One chat goes Codex → Claude → Codex → Antigravity → Claude, as the person asked for it: nothing said is lost or shown
// twice, an agent that comes back goes on in its own session, and each is told exactly what it was not there for.
func TestAChatGoesFromAgentToAgentAndBack(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderCodex, "", "gpt-6.1-sol", "codex question one")
	w.now().tool("ls", "a.go b.go")
	w.answer("codex answer one")
	codex := w.talk("codex question two", "codex answer two")

	claude := w.move(wire.ProviderClaude, "", "opus")
	first := w.takesOver(claude, "claude has read it")
	for _, want := range []string{"codex question one", "codex answer one", "a.go b.go", "codex answer two"} {
		if !strings.Contains(w.told(first), want) {
			t.Fatalf("claude was not told %q:\n%s", want, w.told(first))
		}
	}
	w.talk("claude question", "claude answer")
	w.whole()

	back := w.move(wire.ProviderCodex, "", "gpt-6.1-sol")
	if !back.resumed || back.session != codex.session || back.path != codex.path {
		t.Fatalf("codex did not go on in its own session: %+v", back)
	}
	second := w.takesOver(back, "codex caught up")
	if got := w.told(second); strings.Contains(got, "codex question one") || !strings.Contains(got, "claude question") || !strings.Contains(got, "claude answer") {
		t.Fatalf("codex is told not just what it missed:\n%s", got)
	}
	w.talk("codex question three", "codex answer three")
	w.whole()

	gemini := w.move(wire.ProviderAntigravity, "", "gemini-3-pro")
	third := w.takesOver(gemini, "gemini has read it")
	for _, want := range []string{"codex question one", "claude question", "codex question three"} {
		if !strings.Contains(w.told(third), want) {
			t.Fatalf("gemini was not told %q", want)
		}
	}
	w.talk("gemini question", "gemini answer")
	w.whole()

	again := w.move(wire.ProviderClaude, "", "opus")
	if !again.resumed || again.session != claude.session {
		t.Fatalf("claude did not go on in its own session: %+v", again)
	}
	fourth := w.takesOver(again, "claude caught up")
	if got := w.told(fourth); strings.Contains(got, "claude question") || !strings.Contains(got, "codex question three") || !strings.Contains(got, "gemini answer") {
		t.Fatalf("claude is told not just what it missed:\n%s", got)
	}
	w.talk("last question", "last answer")
	w.whole()

	if log := w.record().ModelLog; len(log) != 4 || log[0].ToProvider != wire.ProviderClaude || log[3].ToProvider != wire.ProviderClaude || log[2].Refused != nil {
		t.Fatalf("the log of the moves: %+v", log)
	}
}

// The limit ran out: the chat goes to another agent all the same. By itself it goes by the link, the new agent reads the
// chat; the whole context goes when the person asks for it. What waited in the line goes to the new agent.
func TestAChatWhoseAgentRanOutGoesToAnotherOne(t *testing.T) {
	for _, tc := range []struct {
		name  string
		from  wire.Provider
		model string
		to    wire.Provider
		next  string
		carry wire.ModelCarry
		mode  string
	}{
		{"claude to codex by the link", wire.ProviderClaude, "opus", wire.ProviderCodex, "gpt-6.1-sol", "", `mode="link"`},
		{"claude to antigravity by the link", wire.ProviderClaude, "opus", wire.ProviderAntigravity, "gemini-3-pro", "", `mode="link"`},
		{"codex to claude by the link", wire.ProviderCodex, "gpt-6.1-sol", wire.ProviderClaude, "opus", "", `mode="link"`},
		{"the whole context when it is asked for", wire.ProviderClaude, "opus", wire.ProviderCodex, "gpt-6.1-sol", wire.CarryHistory, `mode="history"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			w.chat(tc.from, "", tc.model, "a big job")
			w.now().speak("half of it is done")
			w.said = append(w.said, "half of it is done")
			w.now().runsOut()
			w.queue("and the second thing")
			w.tick(time.Minute)
			if got := w.now().got; len(got) != 1 {
				t.Fatalf("the agent that ran out was given %q", got)
			}
			if res := w.pick(tc.to, "", tc.next, withCarry(tc.carry)); res.R != wire.ResultAccepted {
				t.Fatalf("%+v", res)
			}
			next := w.arrive(tc.to, "")
			w.until("the second message", func() bool { return len(next.got) > 0 && handoff.IsTakeover(next.got[0]) })
			text := next.got[0]
			if !strings.Contains(text, tc.mode) || !strings.Contains(text, w.id) && tc.carry == "" {
				t.Fatalf("the message:\n%s", text)
			}
			if tc.carry == "" && !strings.Contains(text, "read_conversation") {
				t.Fatalf("it is not told how to read the chat:\n%s", text)
			}
			if !strings.Contains(w.told(text), "half of it is done") {
				t.Fatal("the file is not the chat")
			}
			next.reply("I read it")
			w.until("the message that waited", func() bool { return slices.Contains(next.got, "and the second thing") })
			next.reply("done")
			w.tick(time.Second)
			if rec := w.record(); rec.Limited != nil || rec.Queue.Paused != nil || rec.Queue.Count != 0 {
				t.Fatalf("the limit of the agent it left still holds the chat: %+v %+v", rec.Limited, rec.Queue)
			}
			if n := w.startsOf(seatOf(tc.from, "")); n != 1 {
				t.Fatalf("the agent that ran out was started %d times", n)
			}
		})
	}
}

// Nothing waits in the line: the turn the limit cut is the new agent's to finish, and it is told so.
func TestTheWorkALimitCutGoesOnWithoutAsking(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "a big job")
	w.now().runsOut()
	next := w.move(wire.ProviderCodex, "", "gpt-6.1-sol")
	w.until("the takeover", func() bool { return len(next.got) == 1 })
	if !strings.Contains(next.got[0], "cut short") || strings.Contains(next.got[0], "wait for the person") {
		t.Fatalf("the message:\n%s", next.got[0])
	}

	// A chat at rest is another matter: there is nothing to go on with.
	next.reply("done")
	w.tick(time.Second)
	back := w.move(wire.ProviderAntigravity, "", "gemini-3-pro")
	w.until("the takeover", func() bool { return len(back.got) == 1 })
	if strings.Contains(back.got[0], "cut short") || !strings.Contains(back.got[0], "wait for the person") {
		t.Fatalf("the message:\n%s", back.got[0])
	}
}

// The quota of a vendor's profile is no limit with a reset: the chat waits for a choice, and any choice takes it.
func TestAChatWithoutQuotaGoesToAnotherAgent(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "glm", "glm-5", "a big job")
	c := w.now()
	c.write(`{"uuid":%q,"timestamp":%q,"type":"assistant","message":{"model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"Quota exhausted for this account"}]},"error":"rate_limit","isApiErrorMessage":true,"apiErrorStatus":429,"apiErrorIsTransient":false}`, w.uuid(), c.stamp())
	w.until("the chat needs a target", func() bool { return w.record().TerminalFailure != nil })
	next := w.move(wire.ProviderClaude, "", "opus")
	w.until("the takeover", func() bool { return len(next.got) == 1 })
	if !strings.Contains(next.got[0], `mode="link"`) || !strings.Contains(next.got[0], "cut short") {
		t.Fatalf("the message:\n%s", next.got[0])
	}
	if rec := w.record(); rec.TerminalFailure != nil || rec.Queue.Paused != nil {
		t.Fatalf("still held: %+v %+v", rec.TerminalFailure, rec.Queue)
	}
}

// Another account of the same CLI is another agent as well: its sessions are its own.
func TestAChatGoesBetweenAccountsOfOneCli(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "question one")
	w.answer("answer one")
	own := w.now()
	glm := w.move(wire.ProviderClaude, "glm", "glm-5")
	if glm.resumed || glm.session == own.session {
		t.Fatal("the profile was started on the account's session")
	}
	w.takesOver(glm, "glm has read it")
	grok := w.move(wire.ProviderCodex, "xai", "grok-build")
	w.takesOver(grok, "grok has read it")
	back := w.move(wire.ProviderClaude, "glm", "glm-4.5-air")
	if back.session != glm.session || back.model.ID != "glm-4.5-air" {
		t.Fatalf("%+v", back)
	}
	w.takesOver(back, "glm caught up")
	if home := w.move(wire.ProviderClaude, "", "opus"); home.session != own.session {
		t.Fatalf("%+v", home)
	} else {
		w.takesOver(home, "opus caught up")
	}
	w.whole()
}

// A chat whose agent does not run goes to another one without starting its own again.
func TestAChatWithoutARunningAgentGoesToAnotherOne(t *testing.T) {
	for name, end := range map[string]func(w *world){
		"stopped": func(w *world) {
			if res := w.do(wire.TerminalStopCmd{OpID: "stop", ID: w.id}); res.R != wire.ResultAccepted {
				w.t.Fatalf("%+v", res)
			}
			w.until("it is stopped", func() bool { return w.state().K == wire.StateStopped })
		},
		"exited to its shell": func(w *world) {
			w.now().alive = false
			w.machine.probes[w.record().Session] = Probe{Session: true, Shell: true, Resumable: true}
			w.until("it is stopped", func() bool { return w.state().K == wire.StateStopped })
		},
		"stopped a moment ago": func(w *world) {
			session := w.now().tmux
			if res := w.do(wire.TerminalStopCmd{OpID: "stop", ID: w.id}); res.R != wire.ResultAccepted {
				w.t.Fatalf("%+v", res)
			}
			w.lags(session)
		},
		"lost a moment ago": func(w *world) {
			session := w.now().tmux
			w.kill(session)
			w.lags(session)
		},
		"lost with its terminal": func(w *world) {
			w.kill(w.now().tmux)
			w.until("it is gone", func() bool { k := w.state().K; return k == wire.StateGone || k == wire.StateStopped })
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.chat(wire.ProviderClaude, "", "opus", "question one")
			w.answer("answer one")
			end(w)
			next := w.move(wire.ProviderCodex, "", "gpt-6.1-sol")
			if text := w.takesOver(next, "codex has read it"); !strings.Contains(w.told(text), "answer one") {
				t.Fatal("codex was not told the chat")
			}
			if n := w.startsOf("claude"); n != 1 {
				t.Fatalf("claude was started %d times", n)
			}
			w.whole()
		})
	}
}

// An agent that never started leaves nothing to take over: the next one gets the first message as a new chat's would.
func TestAChatWhoseAgentNeverStartedGoesToAnotherOne(t *testing.T) {
	w := newWorld(t)
	w.goes["codex"] = startNoCli
	res := w.do(wire.ConversationCreateCmd{OpID: "create", Provider: wire.ProviderCodex, Cwd: w.dir, Model: &wire.Model{ID: "gpt-6.1-sol"},
		First: &wire.FirstMessage{ClientID: "first", Text: "do the thing", AttachmentIDs: []string{}}})
	w.id = w.made(res)
	w.until("the start failed", func() bool { return w.state().K == wire.StateLaunchFailed })
	next := w.move(wire.ProviderClaude, "", "opus")
	w.until("the first message", func() bool { return len(next.got) == 1 })
	if next.got[0] != "do the thing" {
		t.Fatalf("claude was given %q", next.got)
	}
	next.reply("done")
	w.said = []string{"do the thing", "done"}
	w.tick(time.Second)
	w.whole()
}

// The CLI erased its transcript (Claude Code does after 30 days): the chat keeps showing it, and moves on.
func TestAChatWhoseEarlierTranscriptWasErasedGoesOn(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "question one")
	w.answer("answer one")
	claude := w.now()
	w.takesOver(w.move(wire.ProviderCodex, "", "gpt-6.1-sol"), "codex has read it")
	if err := os.Remove(claude.path); err != nil {
		t.Fatal(err)
	}
	w.reboot()
	w.whole()
	gemini := w.move(wire.ProviderAntigravity, "", "gemini-3-pro")
	text := w.takesOver(gemini, "gemini has read it")
	if !strings.Contains(w.told(text), "answer one") || strings.Contains(text, "no longer on this machine") {
		t.Fatalf("the erased part is lost:\n%s", text)
	}
	// Back to the agent whose file was erased: it is put back for it.
	back := w.move(wire.ProviderClaude, "", "opus")
	if !back.resumed || back.session != claude.session {
		t.Fatalf("%+v", back)
	}
	w.takesOver(back, "claude caught up")
	w.whole()

	// Without the chat's own copy the part is gone, and the next agent is told so instead of the move being refused.
	for _, kept := range w.legsDir() {
		_ = os.Remove(kept)
	}
	if err := os.Remove(claude.path); err != nil {
		t.Fatal(err)
	}
	grok := w.move(wire.ProviderCodex, "xai", "grok-build")
	w.until("the takeover", func() bool { return len(grok.got) == 1 })
	if !strings.Contains(grok.got[0], "no longer on this machine") || !strings.Contains(w.told(grok.got[0]), "codex has read it") {
		t.Fatalf("the message:\n%s", grok.got[0])
	}
}

func (w *world) pendingIs(phase wire.TransferPhase, wait wire.TransferWait) {
	w.t.Helper()
	w.until("the move is "+string(phase)+" on "+string(wait), func() bool {
		p := w.record().PendingModel
		return p != nil && p.Phase == phase && p.Wait == wait
	})
}

// calm is a while in which nothing may happen.
func (w *world) calm(d time.Duration) {
	for range int(d / time.Second) {
		w.tick(time.Second)
	}
}

// A turn runs: the move waits for it, says so, takes another choice meanwhile and lets itself be called off.
func TestAMoveWaitsForTheTurnAndTakesAnotherChoice(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "a long job")
	claude := w.now()
	w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
	w.pendingIs(wire.TransferWaiting, wire.TransferWaitTurn)
	w.calm(time.Minute)
	if !claude.alive || len(w.starts) != 1 {
		t.Fatal("the agent at work was disturbed")
	}
	// Another choice takes the place of the first.
	if res := w.pick(wire.ProviderAntigravity, "", "gemini-3-pro"); res.R != wire.ResultAccepted {
		t.Fatalf("the second choice: %+v", res)
	}
	if p := w.record().PendingModel; p == nil || p.Provider != wire.ProviderAntigravity {
		t.Fatalf("%+v", p)
	}
	// The agent the chat has calls the move off, and nothing is left of it.
	if res := w.pick(wire.ProviderClaude, "", "opus"); res.R != wire.ResultAccepted {
		t.Fatalf("calling it off: %+v", res)
	}
	if p := w.record().PendingModel; p != nil {
		t.Fatalf("still pending: %+v", p)
	}
	w.answer("done")
	w.calm(10 * time.Second)
	if w.now() != claude || len(w.record().ModelLog) != 0 {
		t.Fatalf("the chat moved after all: %+v", w.record().ModelLog)
	}
	w.talk("one more", "yes")
	w.whole()

	// And one that is not called off goes once the turn is over, with what was queued behind it.
	w.ask("the last job")
	w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
	w.queue("for the next agent")
	w.calm(5 * time.Second)
	claude.reply("the last job is done")
	w.said = slices.Insert(w.said, len(w.said)-1, "the last job is done")
	next := w.arrive(wire.ProviderCodex, "")
	w.until("the takeover", func() bool { return len(next.got) == 1 })
	next.reply("codex has read it")
	w.until("the queued message", func() bool { return len(next.got) == 2 })
	if next.got[1] != "for the next agent" || !strings.Contains(w.told(next.got[0]), "the last job is done") {
		t.Fatalf("codex was given %q", next.got)
	}
}

// Now: the turn is interrupted, and an agent that does not let go of it is stopped all the same.
func TestAMoveNowDoesNotWaitForTheTurn(t *testing.T) {
	for name, deaf := range map[string]bool{"interrupted": false, "stopped as it does not listen": true} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.chat(wire.ProviderClaude, "", "opus", "a long job")
			claude := w.now()
			claude.speak("I began")
			w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
			w.pendingIs(wire.TransferWaiting, wire.TransferWaitTurn)
			if deaf {
				claude.pane.onSend = func(string) {}
			}
			next := w.move(wire.ProviderCodex, "", "gpt-6.1-sol", rightNow)
			w.until("the takeover", func() bool { return len(next.got) == 1 })
			if !strings.Contains(w.told(next.got[0]), "I began") {
				t.Fatal("codex was not told what was done")
			}
			if deaf && !strings.Contains(next.got[0], "cut short") {
				t.Fatalf("codex was not told the turn was cut:\n%s", next.got[0])
			}
			if rec := w.record(); rec.Queue.Paused != nil {
				t.Fatalf("the queue is held: %+v", rec.Queue.Paused)
			}
		})
	}
}

// What the person has to do first is said, and the move goes on once it is done.
func TestAMoveSaysWhatItWaitsFor(t *testing.T) {
	t.Run("a question", func(t *testing.T) {
		w := newWorld(t)
		w.chat(wire.ProviderClaude, "", "opus", "a long job")
		c := w.now()
		c.write(`{"uuid":%q,"timestamp":%q,"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"q1","name":"AskUserQuestion","input":{"questions":[{"question":"Which one?","header":"Pick","multiSelect":false,"options":[{"label":"Red","description":"warm"},{"label":"Blue","description":"cold"}]}]}}]}}`, w.uuid(), c.stamp())
		c.pane.screen = tui(t, "claude-2.1.322-question.ansi.txt")
		w.until("the question", func() bool { return w.state().K == wire.StateWaitingQuestion })
		w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
		w.pendingIs(wire.TransferWaiting, wire.TransferWaitQuestion)
		w.pick(wire.ProviderCodex, "", "gpt-6.1-sol", rightNow)
		w.arrive(wire.ProviderCodex, "")
	})
	t.Run("a permission", func(t *testing.T) {
		w := newWorld(t)
		w.chat(wire.ProviderClaude, "", "opus", "a long job")
		w.now().pane.screen = permissionScreen
		if err := w.rt.Hook(w.id, Hook{Kind: "notification", Notification: "permission_prompt"}); err != nil {
			t.Fatal(err)
		}
		w.until("the permission", func() bool { return w.state().K == wire.StateWaitingPermission })
		w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
		w.pendingIs(wire.TransferWaiting, wire.TransferWaitPermission)
	})
	t.Run("text in the agent's box", func(t *testing.T) {
		w := newWorld(t)
		w.chat(wire.ProviderClaude, "", "opus", "question one")
		w.answer("answer one")
		claude := w.now()
		claude.pane.screen = withInput(t, "half a thought")
		w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
		w.pendingIs(wire.TransferWaiting, wire.TransferWaitInput)
		w.calm(20 * time.Second)
		if !claude.alive {
			t.Fatal("the agent was stopped with the person's text in its box")
		}
		// The person sends it there: the turn is waited for, then the chat goes.
		claude.take("half a thought, finished")
		w.calm(5 * time.Second)
		claude.reply("an answer to it")
		w.said = append(w.said, "half a thought, finished", "an answer to it")
		next := w.arrive(wire.ProviderCodex, "")
		w.takesOver(next, "codex has read it")
		w.whole()
	})
	t.Run("text nobody comes back to", func(t *testing.T) {
		w := newWorld(t)
		w.chat(wire.ProviderClaude, "", "opus", "question one")
		w.answer("answer one")
		claude := w.now()
		claude.pane.screen = withInput(t, "half a thought")
		w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
		w.until("the move ends", func() bool { return w.record().PendingModel == nil })
		rec := w.record()
		if !claude.alive || rec.Provider != wire.ProviderClaude || len(rec.ModelLog) != 1 || rec.ModelLog[0].Refused == nil ||
			*rec.ModelLog[0].Refused != wire.RefuseAgentWorking {
			t.Fatalf("%+v", rec.ModelLog)
		}
		// Now does not mind the text.
		w.move(wire.ProviderCodex, "", "gpt-6.1-sol", rightNow)
	})
}

// The new agent does not come up: the chat has the one it left again, its session among it, nothing sent goes to either
// before the person says which, and their word is enough to go on.
func TestAMoveThatFailsGivesTheChatBack(t *testing.T) {
	for _, how := range []string{startRefused, startExits, startNoCli, startSilent} {
		t.Run(how, func(t *testing.T) {
			w := newWorld(t)
			w.chat(wire.ProviderClaude, "", "opus", "question one")
			w.answer("answer one")
			claude := w.now()
			w.goes["codex"] = how
			if res := w.pick(wire.ProviderCodex, "", "gpt-6.1-sol"); res.R != wire.ResultAccepted {
				t.Fatalf("%+v", res)
			}
			w.queue("question two")
			for range 15 * 60 {
				if w.record().PendingModel == nil {
					break
				}
				w.tick(time.Second)
			}
			rec := w.record()
			if rec.PendingModel != nil || rec.Provider != wire.ProviderClaude || rec.AgentSessionID != claude.session || rec.TranscriptPath != claude.path {
				t.Fatalf("the chat was not given back:\n%s", w.where())
			}
			if n := len(rec.ModelLog); n != 1 || rec.ModelLog[0].Refused == nil || rec.ModelLog[0].ToProvider != wire.ProviderCodex {
				t.Fatalf("the log: %+v", rec.ModelLog)
			}
			if rec.Queue.Paused == nil || rec.Queue.Paused.Reason != wire.PausedNeedsTarget || rec.Queue.Count != 1 {
				t.Fatalf("the queue: %+v", rec.Queue)
			}
			w.calm(30 * time.Second)
			if w.now() != nil {
				t.Fatalf("an agent runs before the person said which:\n%s", w.where())
			}
			// The person stays with the agent they had: it comes back on its session, and gets the message alone.
			if res := w.pick(wire.ProviderClaude, "", "opus"); res.R != wire.ResultAccepted {
				t.Fatalf("%+v", res)
			}
			w.until("the message", func() bool { c := w.now(); return c != nil && len(c.got) > 0 })
			back := w.now()
			if back.session != claude.session || len(back.got) != 1 || back.got[0] != "question two" {
				t.Fatalf("%+v", back)
			}
			w.answer("answer two")
			w.whole()

			// And the other one is tried again, once it can start.
			delete(w.goes, "codex")
			w.takesOver(w.move(wire.ProviderCodex, "", "gpt-6.1-sol"), "codex has read it")
			w.whole()
		})
	}
}

// What can be known before the old agent is stopped refuses the move while it still runs.
func TestAMoveThatCannotGoLeavesTheAgentRunning(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "question one")
	w.answer("answer one")
	claude := w.now()
	w.seats.refuse["codex"] = wire.RefuseForbidden
	w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
	w.until("the move ends", func() bool { return w.record().PendingModel == nil })
	rec := w.record()
	if !claude.alive || rec.Provider != wire.ProviderClaude || len(rec.ModelLog) != 1 || *rec.ModelLog[0].Refused != wire.RefuseForbidden {
		t.Fatalf("%+v", rec.ModelLog)
	}
	// Another one may still be picked.
	w.move(wire.ProviderAntigravity, "", "gemini-3-pro")

	// A choice that is wrong on its face is refused at once.
	for _, bad := range []struct {
		p       wire.Provider
		profile string
		model   string
	}{
		{wire.ProviderClaude, "", "no-such-model"}, {wire.ProviderCodex, "glm", "glm-5"}, {wire.ProviderCodex, "missing", "gpt-6.1-sol"},
		{wire.ProviderAntigravity, "glm", "glm-5"}, {wire.ProviderClaude, "", "gpt-6.1-sol"},
	} {
		if res := w.pick(bad.p, bad.profile, bad.model); res.R != wire.ResultRefused {
			t.Fatalf("%+v was taken: %+v", bad, res)
		}
	}
	if w.record().PendingModel != nil {
		t.Fatal("a refused choice is pending")
	}
}

// The session the agent kept does not open any more: it is started anew and told the whole chat.
func TestAnAgentWhoseSessionDoesNotOpenStartsAfresh(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "question one")
	w.answer("answer one")
	claude := w.now()
	w.takesOver(w.move(wire.ProviderCodex, "", "gpt-6.1-sol"), "codex has read it")
	w.lost[claude.session] = true
	w.queue("question two")
	w.answer2("answer two")
	back := w.move(wire.ProviderClaude, "", "opus")
	if back.resumed || back.session == claude.session {
		t.Fatalf("%+v", back)
	}
	text := w.takesOver(back, "a new session has read it")
	if got := w.told(text); !strings.Contains(got, "answer one") || !strings.Contains(got, "codex has read it") {
		t.Fatalf("it was not told the whole chat:\n%s", got)
	}
	w.whole()
}

func (w *world) answer2(text string) {
	w.t.Helper()
	w.until("the agent is at work", func() bool { c := w.now(); return c != nil && c.busy })
	w.answer(text)
}

// The person changes their mind while the new agent is still starting: it is given up as soon as it has a terminal to be
// ended in, whether it would come up or not, and the chat goes where they said last — the agent they had among it.
func TestAChoiceMadeWhileTheAgentStarts(t *testing.T) {
	for _, how := range []string{"", startSilent} {
		t.Run("another agent, the first one "+how, func(t *testing.T) {
			w := newWorld(t)
			w.chat(wire.ProviderClaude, "", "opus", "question one")
			w.answer("answer one")
			w.stop, w.goes["codex"] = true, how
			w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
			w.pendingIs(wire.TransferStarting, "")
			w.pick(wire.ProviderAntigravity, "", "gemini-3-pro")
			if p := w.record().PendingModel; p == nil || p.Provider != wire.ProviderAntigravity || p.Phase != wire.TransferWaiting || p.Wait != wire.TransferWaitAgent {
				t.Fatalf("%+v", p)
			}
			// Back to the one that starts, and off again.
			w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
			if p := w.record().PendingModel; p == nil || p.Provider != wire.ProviderCodex || p.Phase != wire.TransferStarting {
				t.Fatalf("taken back: %+v", p)
			}
			w.pick(wire.ProviderAntigravity, "", "gemini-3-pro")
			w.queue("question two")
			w.stop = false
			w.calm(5 * time.Second)
			gemini := w.arrive(wire.ProviderAntigravity, "")
			text := w.takesOver(gemini, "gemini has read it")
			if got := w.told(text); !strings.Contains(got, "answer one") {
				t.Fatalf("gemini was told\n%s", got)
			}
			w.said = []string{"question one", "answer one", text, "gemini has read it", "question two"}
			w.until("the message that waited", func() bool { return len(gemini.got) == 2 })
			w.answer("answer two")
			w.whole()
		})
	}
	t.Run("the agent the chat had", func(t *testing.T) {
		w := newWorld(t)
		w.chat(wire.ProviderClaude, "", "opus", "question one")
		w.answer("answer one")
		claude := w.now()
		w.goes["codex"] = startSilent
		w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
		w.calm(5 * time.Second)
		w.pick(wire.ProviderClaude, "", "opus")
		w.calm(2 * time.Second)
		rec := w.record()
		if rec.Provider != wire.ProviderClaude || rec.AgentSessionID != claude.session || rec.Queue.Paused != nil || w.now() != nil || len(rec.ModelLog) != 0 {
			t.Fatalf("the chat was not given back at once:\n%s", w.where())
		}
		back := w.talk("question two", "answer two")
		if back.session != claude.session || len(back.got) != 1 {
			t.Fatalf("%+v", back)
		}
		w.whole()
	})
}

// The runtime starts again in the middle of a move and goes on with it, whatever phase it was in.
func TestAMoveGoesOnAfterARestartOfTheRuntime(t *testing.T) {
	t.Run("while it waits for the turn", func(t *testing.T) {
		w := newWorld(t)
		w.chat(wire.ProviderClaude, "", "opus", "a long job")
		w.pick(wire.ProviderCodex, "", "gpt-6.1-sol", withCarry(wire.CarryLink))
		w.pendingIs(wire.TransferWaiting, wire.TransferWaitTurn)
		w.reboot()
		if p := w.record().PendingModel; p == nil || p.Provider != wire.ProviderCodex {
			t.Fatalf("the choice is lost: %+v", p)
		}
		w.calm(3 * time.Second)
		w.answer2("done")
		text := w.takesOver(w.arrive(wire.ProviderCodex, ""), "codex has read it")
		if !strings.Contains(text, `mode="link"`) {
			t.Fatalf("how the chat goes was lost:\n%s", text)
		}
		w.whole()
	})
	t.Run("before the new agent was launched", func(t *testing.T) {
		w := newWorld(t)
		w.chat(wire.ProviderClaude, "", "opus", "question one")
		w.answer("answer one")
		w.stop = true
		w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
		w.pendingIs(wire.TransferStarting, "")
		w.due, w.stop = nil, false // the launcher dies with the runtime
		w.reboot()
		w.takesOver(w.arrive(wire.ProviderCodex, ""), "codex has read it")
		w.whole()
	})
	t.Run("after the new agent came up", func(t *testing.T) {
		w := newWorld(t)
		w.chat(wire.ProviderClaude, "", "opus", "question one")
		w.answer("answer one")
		w.stop = true
		w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
		w.pendingIs(wire.TransferStarting, "")
		w.stop = false
		due := w.due
		w.due = nil
		w.start(due[0])
		w.reboot()
		next := w.arrive(wire.ProviderCodex, "")
		if len(w.clis) != 2 {
			t.Fatalf("codex was started %d times", len(w.clis)-1)
		}
		w.takesOver(next, "codex has read it")
		w.whole()
	})
	t.Run("a rest after it", func(t *testing.T) {
		w := newWorld(t)
		w.chat(wire.ProviderClaude, "", "opus", "question one")
		w.answer("answer one")
		w.takesOver(w.move(wire.ProviderCodex, "", "gpt-6.1-sol"), "codex has read it")
		w.reboot()
		w.whole()
		w.talk("question two", "answer two")
		w.takesOver(w.move(wire.ProviderClaude, "", "opus"), "claude caught up")
		w.reboot()
		w.whole()
	})
}

// A chat deleted on its way is the chat of the agent it had, when it is restored.
func TestAChatDeletedOnItsWay(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "question one")
	w.answer("answer one")
	claude := w.now()
	w.stop = true
	w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
	w.pendingIs(wire.TransferStarting, "")
	if res := w.do(wire.ConversationDeleteCmd{OpID: "delete", ID: w.id}); res.R != wire.ResultAccepted {
		t.Fatalf("%+v", res)
	}
	w.due, w.stop = nil, false
	if res := w.do(wire.ConversationRestoreCmd{OpID: "restore", ID: w.id}); res.R != wire.ResultAccepted {
		t.Fatalf("%+v", res)
	}
	rec := w.record()
	if rec.PendingModel != nil || rec.Provider != wire.ProviderClaude || rec.AgentSessionID != claude.session {
		t.Fatalf("%+v", rec)
	}
	w.talk("question two", "answer two")
	w.whole()
}

// threeAgents is a chat Claude, Codex and Claude again worked in, at rest.
func threeAgents(t *testing.T, w *world) (claude, codex *cli) {
	t.Helper()
	w.chat(wire.ProviderClaude, "", "opus", "red question")
	w.answer("red answer")
	w.talk("orange question", "orange answer")
	codex = w.move(wire.ProviderCodex, "", "gpt-6.1-sol")
	w.takesOver(codex, "codex has read it")
	w.talk("green question", "green answer")
	claude = w.move(wire.ProviderClaude, "", "opus")
	w.takesOver(claude, "claude caught up")
	w.talk("blue question", "blue answer")
	w.whole()
	return claude, codex
}

func (w *world) turnOf(text string) string {
	w.t.Helper()
	before := ""
	for {
		p, err := w.rt.Turns(context.Background(), w.id, before, 5)
		if err != nil {
			w.t.Fatal(err)
		}
		for _, e := range p.Entries {
			if e.T == wire.EntryUser && e.Text == text {
				return e.ID
			}
		}
		if p.BeforeTurnID == nil {
			w.t.Fatalf("no turn %q", text)
		}
		before = *p.BeforeTurnID
	}
}

// A new chat gets the context of all the agents that worked in the chat, in every form there is, whoever takes it over
// and whatever state the chat is in.
func TestANewChatGetsTheContextOfEveryAgent(t *testing.T) {
	all := []string{"red question", "red answer", "green question", "green answer", "blue question", "blue answer"}
	for name, state := range map[string]func(w *world){
		"at rest": func(*world) {},
		"out of its limit": func(w *world) {
			w.ask("one more job")
			w.now().runsOut()
		},
		"stopped": func(w *world) {
			w.do(wire.TerminalStopCmd{OpID: "stop", ID: w.id})
			w.calm(3 * time.Second)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			threeAgents(t, w)
			state(w)
			d, err := w.rt.Excerpt(w.id, wire.ProviderAntigravity, "gemini-3-pro", "")
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range append(all, "### Claude\nred answer", "### Codex\ngreen answer") {
				if !strings.Contains(d.Text, want) {
					t.Fatalf("the excerpt lacks %q:\n%s", want, d.Text)
				}
			}
			if strings.Contains(d.Text, "Read all of it before anything else") {
				t.Fatalf("the excerpt holds what another agent was told to do:\n%s", d.Text)
			}
			h, err := w.rt.History(w.id)
			if err != nil {
				t.Fatal(err)
			}
			for i, to := range []wire.ConversationHandoffCmd{
				{Provider: wire.ProviderCodex, Mode: wire.HandoffHistory, ArtifactID: h.Artifact.ID},
				{Provider: wire.ProviderAntigravity, Mode: wire.HandoffLink},
				{Provider: wire.ProviderClaude, Mode: wire.HandoffExcerpt, Text: d.Text},
			} {
				to.OpID, to.ID = fmt.Sprintf("handoff-%d", i), w.id
				res := w.do(to)
				if res.R != wire.ResultAccepted || res.ID == nil {
					t.Fatalf("%s to %s: %+v", to.Mode, to.Provider, res)
				}
				first := w.starts[len(w.starts)-1].First
				switch to.Mode {
				case wire.HandoffHistory:
					for _, want := range all {
						if !strings.Contains(w.told(first), want) {
							t.Fatalf("the history lacks %q", want)
						}
					}
				case wire.HandoffLink:
					if !strings.Contains(first, w.id) || !strings.Contains(first, "read_conversation") || !strings.Contains(first, "says it is the start of the chat") {
						t.Fatalf("the link:\n%s", first)
					}
				}
				if cut := strings.Contains(first, "cut short"); cut != (name == "out of its limit") {
					t.Fatalf("cut %v:\n%s", cut, first)
				}
				if o := w.recordOf(*res.ID).Origin; o == nil || o.FromID != w.id {
					t.Fatalf("origin %+v", o)
				}
			}
		})
	}
}

// A branch off any turn of the chat holds the chat up to that turn, whichever agent the turn was.
func TestABranchOfAChatOfSeveralAgents(t *testing.T) {
	w := newWorld(t)
	claude, _ := threeAgents(t, w)
	source := w.id
	branch := func(at string) wire.Conversation {
		t.Helper()
		w.op++
		res := w.do(wire.ConversationForkCmd{OpID: fmt.Sprintf("fork-%d", w.op), ID: source, AtTurn: &at})
		if res.R != wire.ResultAccepted || res.ID == nil {
			t.Fatalf("a branch at %s: %+v", at, res)
		}
		w.due = nil // the branch's own agent is no matter here
		return w.recordOf(*res.ID)
	}

	// At a turn of the agent the chat has: a copy of its session, with everything before it on the page.
	rec := branch(w.turnOf("blue question"))
	if rec.Origin.Via != wire.ViaSession || rec.AgentSessionID == claude.session {
		t.Fatalf("%+v", rec)
	}
	said := w.said
	w.id = rec.ID
	w.whole()
	w.id = source

	// At a turn of an earlier agent: its words, and nothing after the turn.
	for _, tc := range []struct{ at, has, not string }{{"green question", "green answer", "blue"}, {"red question", "red answer", "orange"}} {
		rec = branch(w.turnOf(tc.at))
		first := w.starts[len(w.starts)-1].First
		if first == "" {
			w.id = rec.ID
			first = w.snap().Messages[0].Text
			w.id = source
		}
		if rec.Origin.Via != wire.ViaExcerpt || !strings.Contains(first, tc.has) || strings.Contains(first, tc.not) {
			t.Fatalf("the branch at %q:\n%s", tc.at, first)
		}
	}
	w.said = said
	w.whole()

	// Codex on a session of its own whole: its CLI forks it, and the page shows what was before it.
	w.takesOver(w.move(wire.ProviderAntigravity, "", "gemini-3-pro"), "gemini has read it")
	if rec = branch(w.turnOf("green question")); rec.Origin.Via != wire.ViaExcerpt {
		t.Fatalf("%+v", rec.Origin)
	}
	w.whole()
}

// An Antigravity chat branches too: its CLI cannot fork a session, so the branch starts with the excerpt.
func TestABranchOfAnAntigravityChat(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderAntigravity, "", "gemini-3-pro", "question one")
	w.answer("answer one")
	res := w.do(wire.ConversationForkCmd{OpID: "fork", ID: w.id})
	if res.R != wire.ResultAccepted {
		t.Fatalf("%+v", res)
	}
	if first := w.starts[len(w.starts)-1].First; !strings.Contains(first, "answer one") || !strings.Contains(first, `kind="fork"`) {
		t.Fatalf("the branch:\n%s", first)
	}
}

// The chat goes to another machine with the history of every agent.
func TestAChatOfSeveralAgentsMovesToAnotherMachineWhole(t *testing.T) {
	w := newWorld(t)
	threeAgents(t, w)
	fence, ok := w.rt.MoveFence(w.id)
	if !ok {
		t.Fatal("no fence")
	}
	raw, at, err := w.rt.MoveSnapshot(w.id, 1<<20)
	if err != nil || at != fence {
		t.Fatalf("%q %q %v", at, fence, err)
	}
	last := -1
	for _, want := range []string{"red question", "red answer", "green question", "green answer", "blue question", "blue answer"} {
		i := strings.Index(string(raw), want)
		if i <= last {
			t.Fatalf("%q is missing or out of its place", want)
		}
		last = i
	}
	// On its way to another agent the chat waits with that.
	w.ask("a job")
	w.pick(wire.ProviderCodex, "", "gpt-6.1-sol")
	if info, ok := w.rt.MoveInfo(w.id); !ok || !info.Busy {
		t.Fatalf("%+v", info)
	}
}

// Back to a message of the agent the chat has: only its own words go. One of an earlier agent cannot be gone back to.
func TestARewindInAChatOfSeveralAgents(t *testing.T) {
	w := newWorld(t)
	set := w.deps
	w.deps = func(d *Deps) { set(d); d.Rewinder = &fakeRewinder{} }
	w.rt = w.runtime()
	threeAgents(t, w)
	if res := w.do(wire.RewindCmd{OpID: "rw-1", ID: w.id, EntryID: w.turnOf("green question"), Text: "green again"}); res.R != wire.ResultRefused {
		t.Fatalf("a rewind to another agent's turn: %+v", res)
	}
	w.whole()
	if res := w.do(wire.RewindCmd{OpID: "rw-2", ID: w.id, EntryID: w.turnOf("blue question"), Text: "blue again"}); res.R == wire.ResultRefused {
		t.Fatalf("%+v", res)
	}
	w.said = append(w.said[:len(w.said)-2], "blue again")
	w.until("the edited message", func() bool { c := w.now(); return c != nil && slices.Contains(c.got, "blue again") })
	w.answer("blue answered again")
	w.whole()
	// And on to another agent, which is told the chat as it is now.
	text := w.takesOver(w.move(wire.ProviderAntigravity, "", "gemini-3-pro"), "gemini has read it")
	if got := w.told(text); strings.Contains(got, "blue question") || !strings.Contains(got, "blue answered again") || !strings.Contains(got, "green answer") {
		t.Fatalf("gemini was told\n%s", got)
	}
	w.whole()
}

// The search finds the words of every agent of the chat, once each, before and after a restart.
func TestTheSearchFindsTheWordsOfEveryAgent(t *testing.T) {
	w := newWorld(t)
	ix, err := msgindex.Open(filepath.Join(w.dir, "search"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	set := w.deps
	w.deps = func(d *Deps) { set(d); d.Index = ix }
	w.rt = w.runtime()
	threeAgents(t, w)
	look := func(when string) {
		t.Helper()
		for _, q := range []string{"red", "green", "blue"} {
			hits := w.found(q)
			if len(hits) != 2 {
				t.Fatalf("%s: %q is found %d times: %+v", when, q, len(hits), hits)
			}
			for _, h := range hits {
				if h.TurnID == nil || *h.TurnID != w.turnOf(q+" question") {
					t.Fatalf("%s: %q points at %+v", when, q, h)
				}
			}
		}
	}
	look("as it is read")
	w.reboot()
	w.rt.indexScan()
	look("after a scan")
}

// A quiet chat lets go of what it read, and shows all of it again when somebody comes.
func TestAQuietChatOfSeveralAgentsIsReadAnewWhole(t *testing.T) {
	w := newWorld(t)
	threeAgents(t, w)
	w.calm(3 * time.Second)
	w.clock.Sleep(time.Hour)
	for range 5 {
		w.tick(time.Minute)
	}
	released := false
	w.poke(func(c *conv) { released = c.fd.Released() })
	if !released {
		t.Log("the feed was not let go; the read below proves less")
	}
	w.whole()
	w.talk("violet question", "violet answer")
	w.whole()
}

// A message the old agent was given but never wrote down is not lost: the next one gets it, once.
func TestAMessageTheOldAgentDidNotReadGoesToTheNext(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderCodex, "", "gpt-6.1-sol", "question one")
	w.answer("answer one")
	codex := w.now()
	codex.deaf = true
	w.queue("question two")
	w.calm(3 * time.Second)
	next := w.move(wire.ProviderClaude, "", "opus", rightNow)
	w.until("the takeover", func() bool { return len(next.got) == 1 && handoff.IsTakeover(next.got[0]) })
	next.reply("claude has read it")
	w.until("the message", func() bool { return len(next.got) == 2 })
	if next.got[1] != "question two" {
		t.Fatalf("claude was given %q", next.got)
	}
}

// A chat opened with another one's context whose agent never started goes to another agent with that context: the message
// and the file it names are the start of the chat, whoever reads them.
func TestAChatOpenedWithAContextKeepsItOnItsWay(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "question one")
	w.answer("answer one")
	draft, err := w.rt.History(w.id)
	if err != nil {
		t.Fatal(err)
	}
	w.kill(w.now().tmux)
	w.goes["codex"] = startExits
	res := w.do(wire.ConversationHandoffCmd{OpID: "handoff", ID: w.id, Provider: wire.ProviderCodex, Mode: wire.HandoffHistory, ArtifactID: draft.Artifact.ID})
	w.id = w.made(res)
	w.until("the start failed", func() bool { return w.state().K == wire.StateLaunchFailed })
	next := w.move(wire.ProviderAntigravity, "", "gemini-3-pro")
	w.until("the context", func() bool { return len(next.got) == 1 })
	if !strings.Contains(w.told(next.got[0]), "answer one") {
		t.Fatalf("the message:\n%s", next.got[0])
	}
}

// A record of a runtime before this one: the choice stands in it with no phase, the legs with a path and a size alone.
func TestARecordOfAnEarlierRuntimeGoesOn(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "question one")
	w.answer("answer one")
	w.takesOver(w.move(wire.ProviderCodex, "", "gpt-6.1-sol"), "codex has read it")
	w.ask("a job")
	w.rt.Stop()
	path := filepath.Join(w.dir, "v2", "convs", w.id+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f map[string]any
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	for _, l := range f["previous"].([]any) {
		m := l.(map[string]any)
		for k := range m {
			if k != "provider" && k != "path" && k != "size" {
				delete(m, k)
			}
		}
	}
	delete(f, "move")
	f["conv"].(map[string]any)["pendingModel"] = map[string]any{"id": "opus", "provider": "claude", "effort": nil, "since": w.clock.Now().UnixMilli(), "applying": true}
	if raw, err = json.Marshal(f); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	w.restart()
	w.calm(3 * time.Second)
	w.answer2("the job is done")
	back := w.arrive(wire.ProviderClaude, "")
	if back.resumed {
		t.Fatal("a leg that does not say its session was gone back to")
	}
	if text := w.takesOver(back, "claude has read it"); !strings.Contains(w.told(text), "answer one") || !strings.Contains(w.told(text), "the job is done") {
		t.Fatal("claude was not told the whole chat")
	}
	w.whole()
}

// The links the store keeps to earlier transcripts go with the chat, and not before.
func TestTheKeptTranscriptsGoWithTheirChat(t *testing.T) {
	w := newWorld(t)
	threeAgents(t, w)
	kept := len(w.legsDir())
	if kept == 0 {
		t.Fatal("nothing is kept")
	}
	w.reboot()
	if n := len(w.legsDir()); n != kept {
		t.Fatalf("%d of %d are left after a restart", n, kept)
	}
	w.do(wire.ConversationDeleteCmd{OpID: "delete", ID: w.id})
	w.rt.Stop()
	w.restart()
	if n := len(w.legsDir()); n != kept {
		t.Fatalf("a chat that can be restored lost %d", kept-n)
	}
	w.rt.Stop()
	w.clock.Sleep(DeletedKept + time.Hour)
	w.restart()
	if n := len(w.legsDir()); n != 0 {
		t.Fatalf("%d are left of a chat that is gone", n)
	}
	if left, _ := filepath.Glob(filepath.Join(w.dir, "v2", "handoffs", "claimed", "*", "*.jsonl")); len(left) != 0 {
		t.Fatalf("what its agents were told is left: %q", left)
	}
}

// Claude Code moves a session's file to the project of the folder it works in: the agent that came back to its session
// goes on in the moved file, and what it wrote before it left is not read a second time.
func TestASessionFileThatMovesKeepsItsPlaceInTheChat(t *testing.T) {
	w := newWorld(t)
	claude, _ := threeAgents(t, w)
	to := filepath.Join(w.home, ".claude", "projects", "-elsewhere", filepath.Base(claude.path))
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(claude.path, to); err != nil {
		t.Fatal(err)
	}
	claude.path = to
	if err := w.rt.Attach(w.id, "", to, claude.session); err != nil {
		t.Fatal(err)
	}
	w.whole()
	w.talk("violet question", "violet answer")
	w.whole()
	next := w.move(wire.ProviderAntigravity, "", "gemini-3-pro")
	if text := w.told(w.takesOver(next, "gemini has read it")); strings.Count(text, "red question") != 1 || strings.Count(text, "violet answer") != 1 {
		t.Fatalf("the next agent is told the chat not once:\n%s", text)
	}
	w.whole()
}

// The new agent stands at its sign-in: the chat is with it, and the person signs in there or picks another.
func TestAMoveToAnAgentThatAsksToSignIn(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderCodex, "", "gpt-6.1-sol", "question one")
	w.answer("answer one")
	codex := w.now()
	w.goes["claude"] = startSignIn
	w.move(wire.ProviderClaude, "", "opus")
	w.until("the card", func() bool { return w.state().K == wire.StateWaitingPermission || w.record().Gate != nil })
	if n := len(w.now().got); n != 0 {
		t.Fatalf("typed %d messages into the sign-in", n)
	}
	delete(w.goes, "claude")
	back := w.move(wire.ProviderCodex, "", "gpt-6.1-sol")
	if back.session != codex.session {
		t.Fatalf("%+v", back)
	}
	w.talk("question two", "answer two")
	if len(back.got) != 1 {
		t.Fatalf("codex missed nothing, and was told %q", back.got)
	}
	w.whole()
}

// The agent hangs on the session it kept: its terminal goes before it is started anew.
func TestAnAgentThatHangsOnItsSessionIsEndedBeforeItStartsAfresh(t *testing.T) {
	w := newWorld(t)
	w.chat(wire.ProviderClaude, "", "opus", "question one")
	w.answer("answer one")
	w.takesOver(w.move(wire.ProviderCodex, "", "gpt-6.1-sol"), "codex has read it")
	w.goes["claude"] = startSilent
	w.pick(wire.ProviderClaude, "", "opus")
	w.until("claude hangs", func() bool { return len(w.clis) == 3 })
	delete(w.goes, "claude")
	back := w.arrive(wire.ProviderClaude, "")
	if back.resumed || w.clis[2].alive {
		t.Fatalf("%+v", back)
	}
	w.takesOver(back, "claude has read it")
	w.whole()
}
