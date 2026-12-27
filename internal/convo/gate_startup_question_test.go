package convo

import (
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/typist"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// The question dialog of Claude Code 2.1.341 in a pane of 12 rows (tab-5c046yaqt, 11.12.2026).
const tabbedQuestionScreen = `
──────────────────────────────────────────────────────────────
  Ask  Pick   Where   Submit

  │ Which one?
  ❯ 1. Red
       warm
  ↓ 2. Blue
       cold

  ↑/↓ to navigate · ←/→ to switch · enter to select · esc to cancel`

// launchedWithoutHooks is a chat whose first message went with the launch and none of whose hooks came.
func launchedWithoutHooks(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	r.id = r.made(r.do(wire.ConversationCreateCmd{OpID: "start", Cwd: "/w", Provider: wire.ProviderClaude,
		First: &wire.FirstMessage{ClientID: "first", Text: "hello", AttachmentIDs: []string{}}}))
	r.busy()
	if err := r.rt.Attach(r.id, "s1", r.path, "sess"); err != nil {
		t.Fatal(err)
	}
	r.tick(time.Second)
	if k := r.state().K; k != wire.StateStarting {
		t.Fatalf("launched: %s", k)
	}
	return r
}

func (r *rig) waitsOnQuestion(t *testing.T) {
	t.Helper()
	s := r.snap()
	if st := r.state(); st.K != wire.StateWaitingQuestion || st.QuestionID != wire.QuestionID("toolu_q") ||
		len(s.Questions) != 1 || s.Questions[0].State.K != wire.GateStateOpen {
		t.Fatalf("state %+v, questions %+v", st, s.Questions)
	}
	for _, p := range s.Permissions {
		if p.State.K == wire.GateStateOpen {
			t.Fatalf("a card hides the question: %+v", p)
		}
	}
}

func TestTurnWithoutHooksEndsTheLaunch(t *testing.T) {
	r := launchedWithoutHooks(t)
	r.user("hello")
	r.tick(time.Second)
	if k := r.state().K; k != wire.StateWorking {
		t.Fatalf("the turn runs: %s", k)
	}
	r.ask("toolu_q")
	r.pane.screen = tabbedQuestionScreen
	for range 12 {
		r.tick(time.Second)
	}
	r.waitsOnQuestion(t)
}

func TestTranscriptAttachedAfterLaunchTimeoutRestoresTheTurn(t *testing.T) {
	r := newRig(t)
	r.id = r.made(r.do(wire.ConversationCreateCmd{OpID: "start", Cwd: "/w", Provider: wire.ProviderClaude,
		First: &wire.FirstMessage{ClientID: "first", Text: "hello", AttachmentIDs: []string{}}}))
	// The CLI took its prompt before the deadline, but the runtime has no path to read yet.
	r.clock.Sleep(time.Second)
	r.user("hello")
	r.tick(time.Duration(wire.LaunchDeadline) * time.Millisecond)
	if r.state().K != wire.StateLaunchFailed || r.snap().Queue.Paused == nil {
		t.Fatal("expected a timed-out launch and a paused queue")
	}
	r.busy()
	if err := r.rt.Attach(r.id, "s1", r.path, "sess"); err != nil {
		t.Fatal(err)
	}
	st, q := r.state(), r.snap().Queue
	if st.K != wire.StateWorking || st.TurnID == nil || q.Paused != nil || len(q.Items) != 0 {
		t.Fatalf("late transcript: state %+v, queue %+v", st, q)
	}
	if m := r.message("first"); m.State.K != wire.MsgInTurn || m.State.TurnID != *st.TurnID {
		t.Fatalf("first: %+v", m.State)
	}
	r.ask("toolu_q")
	r.pane.screen = tabbedQuestionScreen
	r.tick(time.Second)
	r.waitsOnQuestion(t)
	if len(r.launcher.launched) != 1 || len(r.launcher.resumed) != 0 || len(r.pane.calls) != 0 {
		t.Fatal("the late launch was repeated or its first prompt retyped")
	}
}

// A question dialog is never a startup menu, whatever state the chat is in.
func TestQuestionIsNoStartupMenu(t *testing.T) {
	r := launchedWithoutHooks(t)
	r.pane.screen = tabbedQuestionScreen
	for range 12 {
		r.tick(time.Second)
	}
	if ps := r.snap().Permissions; len(ps) != 0 {
		t.Fatalf("card: %+v", ps)
	}
}

// startupCardOverQuestion is a chat an older runtime left: its question stands under a startup card.
func startupCardOverQuestion(t *testing.T) *rig {
	t.Helper()
	r := launchedWithoutHooks(t)
	r.user("hello")
	r.ask("toolu_q")
	r.tick(time.Second)
	r.poke(func(c *conv) {
		st := wire.AgentState{K: wire.StateWorking, Since: c.rec.State.Since}
		c.setState(st)
		c.openDialog(typist.Screen{Request: startupTerminalRequest}, r.clock.Now())
	})
	r.waitsOnOneCard(t)
	r.pane.screen = tabbedQuestionScreen
	return r
}

func TestQuestionComesBackFromUnderAStartupCard(t *testing.T) {
	r := startupCardOverQuestion(t)
	for range 3 {
		r.tick(time.Second)
	}
	r.waitsOnQuestion(t)
}

func TestQuestionComesBackAfterARestart(t *testing.T) {
	r := startupCardOverQuestion(t)
	r.rt.Stop()
	r.restart()
	for range 8 {
		r.tick(time.Second)
	}
	r.waitsOnQuestion(t)
}
