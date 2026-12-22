package convo

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/outbox"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// §6: an idle agent gets the message at once; the transcript's user entry accepts it, the turn takes it, the stop
// ends it. Every event went out on its channel and passed Validate (the publisher checks).
func TestIdleAgentGetsTheMessage(t *testing.T) {
	r := newRig(t)
	r.open()
	if k := r.state().K; k != wire.StateUnknown {
		t.Fatalf("an imported tab starts %s; unknown is not idle", k)
	}
	r.settle(wire.StateReady)
	r.agentTakes()

	res := r.send("m1", "hello there", wire.ModeQueue)
	if res.R != wire.ResultQueued || res.Ch != wire.ConvChannel(r.id) || res.Seq == 0 {
		t.Fatalf("send: %+v", res)
	}
	r.tick(time.Second)
	if k := r.state().K; k != wire.StateWorking {
		t.Fatalf("after the user line the agent is %s", k)
	}
	m := r.message("m1")
	if m.State.K != wire.MsgInTurn || m.State.TurnID == "" {
		t.Fatalf("message: %+v", m.State)
	}
	r.hook("prompt-submit")
	r.say("Hi!")
	r.turnEnd()
	r.idle()
	r.hook("stop")
	if k := r.state().K; k != wire.StateReady {
		t.Fatalf("after stop: %s", k)
	}
	if got := r.trail("m1"); got != "queued{behind} → typing → in-input → accepted → in-turn → done" &&
		got != "typing → in-input → accepted → in-turn → done" {
		t.Fatalf("trail: %s", got)
	}
	if n := len(r.events(wire.EvTurnFinished)); n != 1 {
		t.Fatalf("%d turn_finished", n)
	}
	snap := r.snap()
	var user *wire.Entry
	for i, e := range snap.Entries {
		if e.T == wire.EntryUser {
			user = &snap.Entries[i]
		}
	}
	if user == nil || user.ClientID == nil || *user.ClientID != "m1" {
		t.Fatalf("the user entry does not carry the message: %+v", user)
	}
	if len(snap.Turns) != 1 || snap.Turns[0].Status != wire.TurnDone || snap.Turns[0].AnswerEntryID == nil {
		t.Fatalf("turns: %+v", snap.Turns)
	}
}

// §6: a busy agent: the message waits as agent-busy with no term, and goes when the turn ends.
func TestBusyAgentQueuesUntilTheTurnEnds(t *testing.T) {
	r := newRig(t)
	r.user("first")
	r.busy()
	r.open()
	r.settle(wire.StateWorking)
	r.agentTakes()

	r.send("m1", "next please", wire.ModeQueue)
	m := r.message("m1")
	if m.State.K != wire.MsgQueued || m.State.Reason != wire.QueuedAgentBusy || m.State.Wait != nil {
		t.Fatalf("queued: %+v", m.State)
	}
	if len(r.pane.calls) != 0 {
		t.Fatalf("typed into a busy agent: %v", r.pane.calls)
	}
	r.say("done")
	r.turnEnd()
	r.idle()
	r.hook("stop")
	if m := r.message("m1"); m.State.K != wire.MsgInTurn {
		t.Fatalf("after the turn: %s (%v)", m.State.K, r.pane.calls)
	}
}

// §6: the agent asks: waiting-question with the question's id; a message is not typed over the dialog; the answer
// goes as keys and the gate is answered when the transcript shows the result.
func TestQuestionOpenAndAnswered(t *testing.T) {
	r := newRig(t)
	r.user("ask me")
	r.busy()
	r.open()
	r.settle(wire.StateWorking)

	r.ask("toolu_q1")
	r.pane.screen = tui(t, "claude-ask-preview-question.txt")
	r.tick(time.Second)
	st := r.state()
	if st.K != wire.StateWaitingQuestion || st.QuestionID != "q:toolu_q1" {
		t.Fatalf("state: %+v", st)
	}
	snap := r.snap()
	if len(snap.Questions) != 1 || snap.Questions[0].State.K != wire.GateStateOpen || len(snap.Questions[0].Items) != 1 {
		t.Fatalf("questions: %+v", snap.Questions)
	}
	if n := len(r.events(wire.EvQuestionAsked)); n != 1 {
		t.Fatalf("%d question_asked", n)
	}

	bad := r.do(wire.AnswerCmd{OpID: "a0", ConversationID: r.id, QuestionID: "q:toolu_q1",
		Answers: []wire.QuestionAnswer{{I: 0, Choices: []int{5}}}})
	if bad.R != wire.ResultRefused || bad.Code != wire.RefuseOptionUnknown {
		t.Fatalf("an option it does not have: %+v", bad)
	}
	r.pane.onSend = func(call string) {
		if call == "keys:2" {
			r.idle()
		}
	}
	res := r.do(wire.AnswerCmd{OpID: "a1", ConversationID: r.id, QuestionID: "q:toolu_q1",
		Answers: []wire.QuestionAnswer{{I: 0, Choices: []int{1}}}})
	if res.R != wire.ResultAccepted {
		t.Fatalf("answer: %+v", res)
	}
	if g := r.snap().Questions[0].State; g.K != wire.GateStateAnswering || g.ByDevice != "dev-1" || g.Wait == nil {
		t.Fatalf("gate while the agent takes it: %+v", g)
	}
	again := r.do(wire.AnswerCmd{OpID: "a2", ConversationID: r.id, QuestionID: "q:toolu_q1",
		Answers: []wire.QuestionAnswer{{I: 0, Choices: []int{0}}}})
	if again.Code != wire.RefuseGateAnswered {
		t.Fatalf("a second answer: %+v", again)
	}
	r.result("toolu_q1", "User answered: Blue")
	r.busy()
	r.tick(time.Second)
	if g := r.snap().Questions[0].State; g.K != wire.GateStateAnswered || g.OpID != "a1" {
		t.Fatalf("gate after the result: %+v", g)
	}
	if k := r.state().K; k != wire.StateWorking {
		t.Fatalf("after the answer the agent is %s", k)
	}
}

// An answer whose keys did not take opens the gate again by its deadline: no endless "answering".
func TestAnswerThatDidNotTakeOpensTheGateAgain(t *testing.T) {
	r := newRig(t)
	r.user("ask me")
	r.busy()
	r.open()
	r.settle(wire.StateWorking)
	r.ask("toolu_q1")
	r.pane.screen = tui(t, "claude-ask-preview-question.txt")
	r.tick(time.Second)

	r.pane.fail = "keys:"
	res := r.do(wire.AnswerCmd{OpID: "a1", ConversationID: r.id, QuestionID: "q:toolu_q1",
		Answers: []wire.QuestionAnswer{{I: 0, Choices: []int{0}}}})
	if res.R != wire.ResultAccepted {
		t.Fatalf("answer: %+v", res)
	}
	if g := r.snap().Questions[0].State; g.K != wire.GateStateOpen {
		t.Fatalf("keys failed, gate %s", g.K)
	}
	r.pane.fail = ""
	r.pane.onSend = nil
	res = r.do(wire.AnswerCmd{OpID: "a2", ConversationID: r.id, QuestionID: "q:toolu_q1",
		Answers: []wire.QuestionAnswer{{I: 0, Choices: []int{0}}}})
	if res.R != wire.ResultAccepted {
		t.Fatalf("second answer: %+v", res)
	}
	r.tick(time.Duration(wire.AnswerDeadline) * time.Millisecond)
	if g := r.snap().Questions[0].State; g.K != wire.GateStateOpen {
		t.Fatalf("past the answer's term the gate is %s", g.K)
	}
}

// §6: Claude's permission menu: waiting-permission on the pending call, its options off the screen; the queue does
// not type over the menu; a decision presses the option's number.
func TestPermissionMenu(t *testing.T) {
	r := newRig(t)
	r.user("clean up")
	r.busy()
	r.open()
	r.settle(wire.StateWorking)
	r.tool("toolu_rm", "rm -rf build")
	r.pane.screen = permissionScreen
	if err := r.rt.Hook(r.id, Hook{Kind: "notification", Notification: "permission_prompt"}); err != nil {
		t.Fatal(err)
	}
	st := r.state()
	if st.K != wire.StateWaitingPermission || st.PermissionID != "p:toolu_rm" {
		t.Fatalf("state: %+v", st)
	}
	p := r.snap().Permissions[0]
	if len(p.Options) != 3 || p.Options[1].Scope != wire.ScopeAlways || p.Options[2].Scope != wire.ScopeDeny ||
		p.Tool == nil || *p.Tool != "Bash" {
		t.Fatalf("permission: %+v", p)
	}

	r.send("m1", "also this", wire.ModeQueue)
	if m := r.message("m1"); m.State.K != wire.MsgQueued || m.State.Reason != wire.QueuedBlockedMenu {
		t.Fatalf("queued over the menu: %+v", m.State)
	}
	r.pane.onSend = func(call string) {
		if call == "keys:1" {
			r.busy()
		}
	}
	res := r.do(wire.DecideCmd{OpID: "d1", ConversationID: r.id, PermissionID: "p:toolu_rm", OptionID: "1"})
	if res.R != wire.ResultAccepted || !strings.Contains(strings.Join(r.pane.calls, ","), "keys:1") {
		t.Fatalf("decide: %+v %v", res, r.pane.calls)
	}
	r.result("toolu_rm", "")
	r.tick(time.Second)
	if g := r.snap().Permissions[0].State; g.K != wire.GateStateAnswered {
		t.Fatalf("gate: %+v", g)
	}
	if k := r.state().K; k != wire.StateWorking {
		t.Fatalf("state %s", k)
	}
	for _, c := range r.pane.calls {
		if strings.Contains(c, "also this") {
			t.Fatalf("the message was typed over the menu: %v", r.pane.calls)
		}
	}
}

// §6: foreign text in the box: nothing is typed, the message waits blocked-text with its term, and goes once the
// box is clear.
func TestForeignTextBlocks(t *testing.T) {
	r := newRig(t)
	r.open()
	r.settle(wire.StateReady)
	r.pane.screen = withInput(t, "someone else's draft")

	r.send("m1", "mine", wire.ModeQueue)
	m := r.message("m1")
	if m.State.K != wire.MsgQueued || m.State.Reason != wire.QueuedBlockedText || m.State.Wait == nil {
		t.Fatalf("over foreign text: %+v %v %s", m.State, r.pane.calls, r.trail("m1"))
	}
	if len(r.pane.calls) != 0 {
		t.Fatalf("typed: %v", r.pane.calls)
	}
	r.idle()
	r.agentTakes()
	for range 30 {
		if r.message("m1").State.K == wire.MsgInTurn {
			break
		}
		r.tick(time.Second)
	}
	if m := r.message("m1"); m.State.K != wire.MsgInTurn {
		t.Fatalf("after the box cleared: %+v (%v)", m.State, r.pane.calls)
	}
}

// §6: the prod screen of five pictures whose last reference the box wrapped mid-way: the pictures are the message's
// own, only the text is typed, nothing is pasted twice.
func TestWrappedPicturesAreOwn(t *testing.T) {
	r := newRig(t)
	r.open()
	r.settle(wire.StateReady)
	c := r.rt.actor(r.id).c
	images := []string{"/u/1.png", "/u/2.png", "/u/3.png", "/u/4.png", "/u/5.png"}
	ch, code := c.box.Send(outbox.Draft{ClientID: "m1", Text: "look at these", Images: images, Mode: wire.ModeQueue,
		Kind: wire.KindPrompt, Attachments: []wire.AttachmentRef{}}, c.rec.State, r.clock.Now())
	if code != "" {
		t.Fatal(code)
	}
	r.pane.screen = tui(t, "claude-pictures-wrapped-mid-ref.ansi.txt")
	busy := tui(t, "claude-busy-spinner.ansi.txt")
	r.pane.onSend = func(call string) {
		if call == "keys:Enter" || strings.HasPrefix(call, "line:") {
			r.user("look at these")
			r.pane.screen = busy
		}
	}
	if err := r.rt.on(r.rt.actor(r.id), func(c *conv, now time.Time) { c.change(ch, now); c.pump(now) }); err != nil {
		t.Fatal(err)
	}
	for _, call := range r.pane.calls {
		if strings.HasPrefix(call, "paste:/u/") {
			t.Fatalf("pasted a picture the box holds: %v", r.pane.calls)
		}
	}
	r.tick(time.Second)
	if m := r.message("m1"); m.State.K != wire.MsgInTurn {
		t.Fatalf("message: %+v (%v)", m.State, r.pane.calls)
	}
}

// inInputThenStop leaves m1 in input — the line went in, the agent wrote nothing yet — and stops the runtime.
func inInputThenStop(t *testing.T, r *rig) int {
	t.Helper()
	r.open()
	r.settle(wire.StateReady)
	r.pane.onSend = func(call string) {
		if strings.HasPrefix(call, "line:") {
			r.idle()
		}
	}
	r.send("m1", "do it", wire.ModeQueue)
	if k := r.message("m1").State.K; k != wire.MsgInInput {
		t.Fatalf("before the restart: %s", k)
	}
	r.rt.Stop()
	return len(r.pane.calls)
}

func (r *rig) restart() {
	r.t.Helper()
	r.rt = r.runtime()
	if err := r.rt.Start(context.Background()); err != nil {
		r.t.Fatal(err)
	}
}

// §6, §4.5: a restart while a message was in input finds its text in the box: the runtime comes back unknown and
// presses only Enter; the message is not typed twice.
func TestRestartMidTypingDoesNotRetype(t *testing.T) {
	r := newRig(t)
	typedBefore := inInputThenStop(t, r)

	r.pane.screen = withInput(t, "do it")
	r.pane.onSend = func(call string) {
		if call == "keys:Enter" {
			r.user("do it")
			r.busy()
		}
	}
	r.restart()
	for range 10 {
		if r.message("m1").State.K == wire.MsgInTurn {
			break
		}
		r.tick(time.Second)
	}
	after := r.pane.calls[typedBefore:]
	for _, c := range after {
		if strings.HasPrefix(c, "line:") || strings.HasPrefix(c, "paste:") {
			t.Fatalf("retyped after the restart: %v", after)
		}
	}
	if len(after) == 0 || after[0] != "keys:Enter" {
		t.Fatalf("keys after the restart: %v", after)
	}
	if m := r.message("m1"); m.State.K != wire.MsgInTurn {
		t.Fatalf("after the restart: %+v (%v)", m.State, after)
	}
}

// A restart that finds the user entry already written accepts the message without a key.
func TestRestartFindsTheEntry(t *testing.T) {
	r := newRig(t)
	typedBefore := inInputThenStop(t, r)
	r.clock.Sleep(time.Second)
	r.user("do it")
	r.busy()

	r.restart()
	m := r.message("m1")
	if m.State.K != wire.MsgAccepted && m.State.K != wire.MsgInTurn {
		t.Fatalf("after the restart: %+v", m.State)
	}
	if len(r.pane.calls) != typedBefore {
		t.Fatalf("keys after the restart: %v", r.pane.calls[typedBefore:])
	}
}

// A restart that finds neither the entry nor the text queues the message again at the head, and it is typed once.
func TestRestartWithNothingQueuesAgain(t *testing.T) {
	r := newRig(t)
	inInputThenStop(t, r)
	r.restart()
	if m := r.message("m1"); m.State.K != wire.MsgQueued && m.State.K != wire.MsgTyping && m.State.K != wire.MsgInInput {
		t.Fatalf("after the restart: %+v", m.State)
	}
}

// §6: Stop pauses the queue and presses Escape once; a second Stop does not press it again; the interrupt ends the
// turn and the queue waits for queue.resume.
func TestStopPausesTheQueue(t *testing.T) {
	r := newRig(t)
	r.user("long job")
	r.busy()
	r.open()
	r.settle(wire.StateWorking)
	r.send("m1", "after that", wire.ModeQueue)

	res := r.do(wire.InterruptCmd{OpID: "i1", ConversationID: r.id})
	if res.R != wire.ResultAccepted {
		t.Fatalf("interrupt: %+v", res)
	}
	if again := r.do(wire.InterruptCmd{OpID: "i2", ConversationID: r.id}); again.Code != wire.RefuseNotWorking {
		t.Fatalf("a second stop: %+v", again)
	}
	escapes := 0
	for _, c := range r.pane.calls {
		if c == "keys:Escape" {
			escapes++
		}
	}
	if escapes != 1 {
		t.Fatalf("%d escapes: %v", escapes, r.pane.calls)
	}
	r.interruptLine()
	r.idle()
	r.tick(time.Second)
	if k := r.state().K; k != wire.StateIdle {
		t.Fatalf("after the interrupt: %s", k)
	}
	snap := r.snap()
	if snap.Queue.Paused == nil || snap.Queue.Paused.Reason != wire.PausedInterrupted {
		t.Fatalf("queue: %+v", snap.Queue)
	}
	if last := snap.Turns[len(snap.Turns)-1]; last.Status != wire.TurnInterrupted {
		t.Fatalf("turn: %+v", last)
	}
	if m := r.message("m1"); m.State.K != wire.MsgQueued || m.State.Reason != wire.QueuedPaused {
		t.Fatalf("message: %+v", m.State)
	}
	r.agentTakes()
	if res := r.do(wire.QueueResumeCmd{OpID: "r1", ConversationID: r.id}); res.R != wire.ResultAccepted {
		t.Fatalf("resume: %+v", res)
	}
	r.tick(time.Second)
	if m := r.message("m1"); m.State.K != wire.MsgInTurn {
		t.Fatalf("after resume: %+v (%v)", m.State, r.pane.calls)
	}
}

// §6: the queue's limit and the text's: refused with their codes, nothing queued.
func TestLimits(t *testing.T) {
	r := newRig(t)
	r.user("busy")
	r.busy()
	r.open()
	r.settle(wire.StateWorking)
	for i := range wire.DefaultLimits.MaxQueue {
		id := "m" + itoa(int64(i))
		if res := r.send(id, "x "+id, wire.ModeQueue); res.R != wire.ResultQueued {
			t.Fatalf("%s: %+v", id, res)
		}
	}
	if res := r.send("over", "one more", wire.ModeQueue); res.Code != wire.RefuseQueueFull {
		t.Fatalf("over the queue: %+v", res)
	}
	long := strings.Repeat("a", wire.DefaultLimits.MaxText+1)
	if res := r.send("long", long, wire.ModeQueue); res.Code != wire.RefuseTextTooLong && res.Code != wire.RefuseBadRequest {
		t.Fatalf("a text too long: %+v", res)
	}
	if n := len(r.snap().Queue.Items); n != wire.DefaultLimits.MaxQueue {
		t.Fatalf("queue of %d", n)
	}
}

// §6: the machine's tmux session is gone: gone{tmux-lost}, the turn failed, the queue paused, a send refused.
func TestMachineGone(t *testing.T) {
	r := newRig(t)
	r.user("work")
	r.busy()
	r.open()
	r.settle(wire.StateWorking)
	r.send("m1", "later", wire.ModeQueue)

	r.machine.probes["s1"] = Probe{}
	r.tick(time.Second)
	st := r.state()
	if st.K != wire.StateGone || st.Reason != string(wire.GoneTmuxLost) {
		t.Fatalf("state: %+v", st)
	}
	if n := len(r.events(wire.EvTurnFailed)); n != 1 {
		t.Fatalf("%d turn_failed", n)
	}
	if q := r.snap().Queue; q.Paused == nil || q.Paused.Reason != wire.PausedAgentGone {
		t.Fatalf("queue: %+v", q)
	}
	// A session not found may be tmux that failed to answer on a loaded machine: the message waits for the pane.
	if res := r.send("m2", "now?", wire.ModeQueue); res.Code != "" {
		t.Fatalf("send to a lost agent: %+v", res)
	}

	// The pane is there after all: the agent is back and the paused queue goes on.
	r.machine.probes["s1"] = Probe{Session: true, Foreground: true}
	r.tick(time.Second)
	if st := r.state(); st.K == wire.StateGone {
		t.Fatalf("state after the pane came back: %+v", st)
	}
	if q := r.snap().Queue; q.Paused != nil || len(q.Items) != 2 {
		t.Fatalf("queue after the pane came back: %+v", q)
	}
}

// a stopped non-resumable tab with a queued message must keep PausedAgentGone across repeated
// Shell probes and ticks instead of resuming and immediately re-pausing in a rev++ storm.
func TestStoppedNonResumableDoesNotLoopAgentGone(t *testing.T) {
	r := newRig(t)
	r.user("work")
	r.busy()
	r.open()
	r.settle(wire.StateWorking)
	r.send("m1", "queued task", wire.ModeQueue)

	// Agent exits to shell with no session to resume: state becomes stopped{resumable:false} and queue pauses agent-gone.
	r.machine.probes["s1"] = Probe{Session: true, Shell: true, Resumable: false}
	r.tick(time.Second)
	st := r.state()
	if st.K != wire.StateStopped || st.Resumable {
		t.Fatalf("expected stopped non-resumable, got %+v", st)
	}
	if q := r.snap().Queue; q.Paused == nil || q.Paused.Reason != wire.PausedAgentGone {
		t.Fatalf("expected PausedAgentGone, got %+v", q)
	}

	// Repeated ticks / shell probes must not flip-flop pause/resume or advance Rev.
	revBefore := r.snap().Agent.Rev
	evBefore := len(r.events(wire.EvQueueChanged))
	for i := 0; i < 10; i++ {
		r.tick(time.Second)
	}
	if got := r.snap().Agent.Rev; got != revBefore {
		t.Fatalf("rev grew during stopped non-resumable ticks: before=%d after=%d", revBefore, got)
	}
	if got := len(r.events(wire.EvQueueChanged)); got != evBefore {
		t.Fatalf("queue_changed events grew during stopped non-resumable ticks: before=%d after=%d", evBefore, got)
	}
	if q := r.snap().Queue; q.Paused == nil || q.Paused.Reason != wire.PausedAgentGone {
		t.Fatalf("pause lost while stopped non-resumable: %+v", q)
	}

	// Once the agent actually comes back, the pause lifts and the queued message can proceed.
	r.machine.probes["s1"] = Probe{Session: true, Foreground: true}
	r.tick(time.Second)
	if q := r.snap().Queue; q.Paused != nil {
		t.Fatalf("pause did not lift after agent returned: %+v", q)
	}
}

// A closed tab is gone for good: a send is refused.
func TestClosedTabRefusesSend(t *testing.T) {
	r := newRig(t)
	r.rt.d.Closer = &fakeCloser{}
	r.open()
	r.settle(wire.StateReady)
	r.do(wire.ConversationDeleteCmd{OpID: "del", ID: r.id})
	r.do(wire.ConversationRestoreCmd{OpID: "res", ID: r.id})
	if res := r.send("m1", "hi", wire.ModeQueue); res.Code != wire.RefuseAgentGone {
		t.Fatalf("send to a closed tab: %+v", res)
	}
}

// The op answers: the same opId and body give the same answer, another body conflict.
func TestOpIdempotency(t *testing.T) {
	r := newRig(t)
	r.open()
	first := r.do(wire.ConversationRenameCmd{OpID: "o1", ID: r.id, Title: "new name"})
	if first.R != wire.ResultAccepted || first.Ch != wire.ChannelConvs || first.Rev == nil {
		t.Fatalf("rename: %+v", first)
	}
	upserts := len(r.events(wire.EvConversationUpsert))
	again := r.do(wire.ConversationRenameCmd{OpID: "o1", ID: r.id, Title: "new name"})
	if again.Seq != first.Seq || *again.Rev != *first.Rev || len(r.events(wire.EvConversationUpsert)) != upserts {
		t.Fatalf("the same op again: %+v, %d upserts", again, len(r.events(wire.EvConversationUpsert))-upserts)
	}
	if other := r.do(wire.ConversationRenameCmd{OpID: "o1", ID: r.id, Title: "other"}); other.Code != wire.RefuseConflict {
		t.Fatalf("another body: %+v", other)
	}
	r.rt.Stop()
	r.rt = r.runtime()
	if err := r.rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if again := r.do(wire.ConversationRenameCmd{OpID: "o1", ID: r.id, Title: "new name"}); again.Seq != first.Seq {
		t.Fatalf("after a restart: %+v", again)
	}
}

// seen, pin, delete and restore: the convs channel carries each; a deleted conversation is out of the list and its
// snapshot, restore brings it back.
func TestRecordCommands(t *testing.T) {
	r := newRig(t)
	r.open()
	r.clock.Sleep(time.Second)
	// A mark from a clock ahead of the machine's reads only up to the machine's now: the next answer is still new.
	if res := r.do(wire.SeenCmd{OpID: "s1", ConversationID: wire.SeenAll, UpTo: wire.Ms(r.clock.Now().UnixMilli()) + 5000}); res.R != wire.ResultAccepted {
		t.Fatalf("seen: %+v", res)
	}
	if n := len(r.events(wire.EvConversationSeen)); n != 1 {
		t.Fatalf("%d conversation_seen", n)
	}
	r.do(wire.ConversationPinCmd{OpID: "p1", ID: r.id, Pinned: true})
	if res := r.do(wire.ConversationDeleteCmd{OpID: "d1", ID: r.id}); res.R != wire.ResultAccepted {
		t.Fatalf("delete: %+v", res)
	}
	cs, _ := r.rt.Conversations(context.Background())
	if len(cs.Conversations) != 0 {
		t.Fatalf("a deleted conversation is listed")
	}
	if _, err := r.rt.Conversation(context.Background(), r.id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("snapshot of a deleted one: %v", err)
	}
	if res := r.do(wire.ConversationRestoreCmd{OpID: "r1", ID: r.id}); res.R != wire.ResultAccepted {
		t.Fatalf("restore: %+v", res)
	}
	cs, _ = r.rt.Conversations(context.Background())
	if len(cs.Conversations) != 1 || !cs.Conversations[0].Pinned || cs.Conversations[0].SeenAt != wire.Ms(r.clock.Now().UnixMilli()) {
		t.Fatalf("restored: %+v", cs.Conversations)
	}
}

// conversation.create: starting with its term; the first message goes with the launch as the agent's first prompt, never
// typed, and the agent's prompt-submit accepts it.
func TestCreateLaunchesWithTheFirstMessage(t *testing.T) {
	r := newRig(t)
	res := r.do(wire.ConversationCreateCmd{OpID: "c1", Cwd: "/w", Provider: wire.ProviderClaude,
		First: &wire.FirstMessage{ClientID: "first", Text: "start here", AttachmentIDs: []string{}}})
	if res.R != wire.ResultAccepted || res.ID == nil || !wire.ValidConvID(*res.ID) {
		t.Fatalf("create: %+v", res)
	}
	r.id = r.made(res)
	st := r.state()
	if st.K != wire.StateStarting || st.Wait == nil {
		t.Fatalf("state: %+v", st)
	}
	if m := r.message("first"); m.State.K != wire.MsgInInput || m.State.Wait == nil {
		t.Fatalf("first: %+v", m.State)
	}
	if len(r.launcher.launched) != 1 || r.launcher.launched[0].First != "start here" {
		t.Fatalf("launched %+v", r.launcher.launched)
	}
	r.agentTakes()
	if err := r.rt.Attach(r.id, "s1", r.path, "sess"); err != nil {
		t.Fatal(err)
	}
	r.tick(5 * time.Second)
	r.hook("session-start")
	r.tick(time.Second)
	// Nothing is typed into the starting terminal, whatever it shows.
	if m := r.message("first"); m.State.K != wire.MsgInInput || len(r.pane.calls) != 0 {
		t.Fatalf("first before the prompt is taken: %+v %v", m.State, r.pane.calls)
	}
	r.hook("prompt-submit")
	if m := r.message("first"); m.State.K != wire.MsgAccepted && m.State.K != wire.MsgInTurn {
		t.Fatalf("first after the agent took it: %+v", m.State)
	}
}

// A message sent to a starting agent after its launch (nothing carried it) waits queued{launching}; the prompt box on the
// screen makes the agent idle and the message is typed.
func TestMessageToAStartingAgentIsTypedWhenItIsReady(t *testing.T) {
	r := newRig(t)
	res := r.do(wire.ConversationCreateCmd{OpID: "c2", Cwd: "/w", Provider: wire.ProviderClaude})
	r.id = r.made(res)
	r.send("m1", "start here", wire.ModeQueue)
	if m := r.message("m1"); m.State.K != wire.MsgQueued || m.State.Reason != wire.QueuedLaunching {
		t.Fatalf("first: %+v", m.State)
	}
	r.agentTakes()
	if err := r.rt.Attach(r.id, "s1", r.path, "sess"); err != nil {
		t.Fatal(err)
	}
	r.tick(time.Second)
	// The prompt box just drawn is not ready yet: the agent counts once the screen has stood still.
	if st := r.state(); st.K != wire.StateStarting {
		t.Fatalf("ready on the first look of the box: %+v", st)
	}
	r.tick(BootSettle)
	if m := r.message("m1"); m.State.K != wire.MsgInTurn {
		t.Fatalf("first after the launch: %+v (%s, %v)", m.State, r.state().K, r.pane.calls)
	}
}

// A launch that fails takes the carried message back into the line: queued, paused, to be retried by the person.
func TestCarriedMessageGoesBackWhenTheLaunchFails(t *testing.T) {
	r := newRig(t)
	res := r.do(wire.ConversationCreateCmd{OpID: "c1", Cwd: "/w", Provider: wire.ProviderClaude,
		First: &wire.FirstMessage{ClientID: "first", Text: "start here", AttachmentIDs: []string{}}})
	r.id = r.made(res)
	r.rt.LaunchFailed(r.id, wire.LaunchFailedCliMissing)
	r.tick(time.Second)
	if m := r.message("first"); m.State.K != wire.MsgQueued || m.State.Reason != wire.QueuedPaused {
		t.Fatalf("first: %+v", m.State)
	}
}

// A conversation whose first launch failed has no session to resume: «Continue sending» launches the agent anew with
// the first message of the line as its first prompt, instead of pausing the queue again.
func TestResumeAfterAFailedFirstLaunchStartsFresh(t *testing.T) {
	r := newRig(t)
	res := r.do(wire.ConversationCreateCmd{OpID: "c1", Cwd: "/w", Provider: wire.ProviderClaude,
		First: &wire.FirstMessage{ClientID: "first", Text: "start here", AttachmentIDs: []string{}}})
	r.id = r.made(res)
	r.rt.LaunchFailed(r.id, wire.LaunchFailedCliMissing)
	r.tick(time.Second)
	if st := r.state(); st.K != wire.StateLaunchFailed || r.snap().Queue.Paused == nil {
		t.Fatalf("not failed and paused: %+v %+v", st, r.snap().Queue)
	}
	if res := r.do(wire.QueueResumeCmd{OpID: "r1", ConversationID: r.id}); res.R != wire.ResultAccepted {
		t.Fatalf("resume: %+v", res)
	}
	if st := r.state(); st.K != wire.StateStarting {
		t.Fatalf("state after resume: %+v", st)
	}
	if n := len(r.launcher.launched); n != 2 || r.launcher.launched[1].First != "start here" || len(r.launcher.resumed) != 0 {
		t.Fatalf("launched %+v resumed %v", r.launcher.launched, r.launcher.resumed)
	}
	if m := r.message("first"); m.State.K != wire.MsgInInput {
		t.Fatalf("first: %+v", m.State)
	}
	if r.snap().Queue.Paused != nil {
		t.Fatalf("queue still paused: %+v", r.snap().Queue)
	}
}

// A launch whose CLI exits at once leaves a bare shell in its pane: the launch fails once that shell stays past
// LaunchNoAgent, not at the far deadline, so «Continue sending» finds it failed and starts the agent anew.
func TestLaunchWithAShellLeftFailsAndResumeStartsFresh(t *testing.T) {
	r := newRig(t)
	res := r.do(wire.ConversationCreateCmd{OpID: "c1", Cwd: "/w", Provider: wire.ProviderClaude,
		First: &wire.FirstMessage{ClientID: "first", Text: "start here", AttachmentIDs: []string{}}})
	r.id = r.made(res)
	if err := r.rt.Attach(r.id, "s1", "", ""); err != nil {
		t.Fatal(err)
	}
	r.machine.probes["s1"] = Probe{Session: true, Shell: true}
	r.tick(5 * time.Second)
	if st := r.state(); st.K != wire.StateStarting {
		t.Fatalf("a shell for a moment is the launch line: %+v", st)
	}
	r.tick(LaunchNoAgent)
	if st := r.state(); st.K != wire.StateLaunchFailed || st.Reason != string(wire.LaunchFailedExited) {
		t.Fatalf("state: %+v", st)
	}
	if res := r.do(wire.QueueResumeCmd{OpID: "r1", ConversationID: r.id}); res.R != wire.ResultAccepted {
		t.Fatalf("resume: %+v", res)
	}
	if n := len(r.launcher.launched); n != 2 || r.launcher.launched[1].First != "start here" {
		t.Fatalf("launched %+v", r.launcher.launched)
	}
}

// A new message to such a conversation starts it fresh too, with the oldest message of the line.
func TestMessageAfterAFailedFirstLaunchStartsFresh(t *testing.T) {
	r := newRig(t)
	res := r.do(wire.ConversationCreateCmd{OpID: "c1", Cwd: "/w", Provider: wire.ProviderClaude,
		First: &wire.FirstMessage{ClientID: "first", Text: "start here", AttachmentIDs: []string{}}})
	r.id = r.made(res)
	r.rt.LaunchFailed(r.id, wire.LaunchFailedCliMissing)
	r.tick(time.Second)
	r.send("m2", "and this", wire.ModeQueue)
	if st := r.state(); st.K != wire.StateStarting {
		t.Fatalf("state after a message: %+v", st)
	}
	if n := len(r.launcher.launched); n != 2 || r.launcher.launched[1].First != "start here" {
		t.Fatalf("launched %+v", r.launcher.launched)
	}
	if m := r.message("m2"); m.State.K != wire.MsgQueued || m.State.Reason != wire.QueuedLaunching {
		t.Fatalf("m2: %+v", m.State)
	}
}

// A launch whose prompt box never shows fails at its deadline: launch-failed, the queue paused.
func TestLaunchDeadline(t *testing.T) {
	r := newRig(t)
	res := r.do(wire.ConversationCreateCmd{OpID: "c1", Cwd: "/w", Provider: wire.ProviderClaude})
	r.id = r.made(res)
	r.tick(time.Duration(wire.LaunchDeadline) * time.Millisecond)
	if st := r.state(); st.K != wire.StateLaunchFailed || st.Reason != string(wire.LaunchFailedNoPromptBox) {
		t.Fatalf("state: %+v", st)
	}
}

// A launch whose agent CLI is up in the pane but slow to draw its box (a loaded machine starts Claude in minutes) is
// not failed at the deadline, and the message it carries is not failed while it starts: the agent takes it when up.
func TestASlowLaunchWithItsAgentUpKeepsStarting(t *testing.T) {
	r := newRig(t)
	res := r.do(wire.ConversationCreateCmd{OpID: "c1", Cwd: "/w", Provider: wire.ProviderClaude,
		First: &wire.FirstMessage{ClientID: "first", Text: "start here", AttachmentIDs: []string{}}})
	r.id = r.made(res)
	if err := r.rt.Attach(r.id, "s1", "", ""); err != nil {
		t.Fatal(err)
	}
	r.machine.probes["s1"] = Probe{Session: true, Foreground: true}
	r.pane.screen = "Claude Code is starting…"
	for range 5 {
		r.tick(time.Minute)
	}
	if st := r.state(); st.K != wire.StateStarting {
		t.Fatalf("a slow start failed: %+v", st)
	}
	if m := r.message("first"); m.State.K != wire.MsgInInput {
		t.Fatalf("first while starting: %+v", m.State)
	}
	for range 6 {
		r.tick(time.Minute)
	}
	if st := r.state(); st.K != wire.StateLaunchFailed {
		t.Fatalf("a start past LaunchAliveFor: %+v", st)
	}
}

// Legacy's queue file: its messages become the conversation's, legacy-<id>, a day-old one failed{expired}.
func TestImportLegacyQueue(t *testing.T) {
	r := newRig(t)
	file := r.dir + "/prompt-queue.json"
	now := r.clock.Now().UnixMilli()
	body := `{"` + r.id + `":[{"id":"a1","text":"first","images":[],"createdAt":` + itoa(now-1000) + `},` +
		`{"id":"a2","text":"old","images":[],"createdAt":` + itoa(now-25*3600*1000) + `},` +
		`{"id":"a3","text":"gave up","images":[],"createdAt":` + itoa(now-1000) + `,"status":"failed","reason":"x"},` +
		`{"id":7,"text":"broken"}]}`
	if err := writeFile(file, body); err != nil {
		t.Fatal(err)
	}
	queues, err := LegacyQueue(file)
	if err != nil {
		t.Fatal(err)
	}
	r.user("busy")
	r.busy()
	if n := r.rt.Import([]ImportTab{{ID: r.id, Session: "s1", Provider: wire.ProviderClaude, TranscriptPath: r.path}}, queues); n != 1 {
		t.Fatalf("imported %d", n)
	}
	if n := r.rt.Import([]ImportTab{{ID: r.id, Session: "s1", Provider: wire.ProviderClaude, TranscriptPath: r.path}}, queues); n != 0 {
		t.Fatalf("imported again %d", n)
	}
	snap := r.snap()
	if len(snap.Queue.Items) != 1 || snap.Queue.Items[0] != "legacy-a1" {
		t.Fatalf("queue: %+v", snap.Queue)
	}
	for _, id := range []string{"legacy-a2", "legacy-a3"} {
		if m := r.message(id); m.State.K != wire.MsgFailed || m.State.Code != wire.MsgFailedExpired {
			t.Fatalf("%s: %+v", id, m.State)
		}
	}
}

// A Legacy layout tab: Claude's ids from agentState or the older top-level keys, a panel without an agent skipped.
func TestTabFromLayout(t *testing.T) {
	tab := jsvalue.NewObject("id", "tab-x1", "sessionName", "ws-1-x1", "name", "fix", "panelType", "claude-code",
		"claudeJsonlPath", "/h/.claude/projects/p/0b8f3c3e-1111-4222-8333-444455556666.jsonl")
	got, ok := TabFromLayout(tab, "/w", "meta")
	if !ok || got.Provider != wire.ProviderClaude || got.Session != "ws-1-x1" ||
		got.AgentSessionID != "0b8f3c3e-1111-4222-8333-444455556666" || got.TranscriptPath == "" {
		t.Fatalf("claude tab: %+v %v", got, ok)
	}
	codex := jsvalue.NewObject("id", "tab-x2", "panelType", "codex-cli",
		"agentState", jsvalue.NewObject("providerId", "codex", "sessionId", "s-1", "jsonlPath", "/c.jsonl"))
	if got, ok := TabFromLayout(codex, "/w", "meta"); !ok || got.TranscriptPath != "/c.jsonl" || got.AgentSessionID != "s-1" {
		t.Fatalf("codex tab: %+v", got)
	}
	if _, ok := TabFromLayout(jsvalue.NewObject("id", "tab-x3", "panelType", "terminal"), "/w", "meta"); ok {
		t.Fatal("a terminal is not a conversation")
	}
}

// Security review: a decision presses a number only on the menu the person saw. The screen changed to
// another tool call's menu under the gate: no key goes in, the stale gate closes, and the screen's own menu opens a
// gate of its own.
func TestDecideOnAMenuThatChangedPressesNothing(t *testing.T) {
	r := newRig(t)
	r.user("clean up")
	r.busy()
	r.open()
	r.settle(wire.StateWorking)
	r.tool("toolu_rm", "rm -rf build")
	r.pane.screen = permissionScreen
	if err := r.rt.Hook(r.id, Hook{Kind: "notification", Notification: "permission_prompt"}); err != nil {
		t.Fatal(err)
	}
	if k := r.state().K; k != wire.StateWaitingPermission {
		t.Fatalf("state %s", k)
	}
	r.tool("toolu_git", "git push --force")
	r.pane.screen = strings.NewReplacer("rm -rf build", "git push --force", "rm commands", "git commands").Replace(permissionScreen)
	res := r.do(wire.DecideCmd{OpID: "d1", ConversationID: r.id, PermissionID: "p:toolu_rm", OptionID: "1"})
	if res.R != wire.ResultAccepted {
		t.Fatalf("decide: %+v", res)
	}
	for _, c := range r.pane.calls {
		if strings.HasPrefix(c, "keys:") {
			t.Fatalf("a key went into another menu: %v", r.pane.calls)
		}
	}
	var stale, fresh *wire.Permission
	for _, p := range r.snap().Permissions {
		if p.ID == "p:toolu_rm" {
			stale = &p
		} else {
			fresh = &p
		}
	}
	if stale == nil || stale.State.K != wire.GateStateClosed || stale.State.Reason != wire.ClosedAgentMovedOn {
		t.Fatalf("the stale gate: %+v", stale)
	}
	if fresh == nil || fresh.State.K != wire.GateStateOpen || len(fresh.Options) != 3 {
		t.Fatalf("the screen's own gate: %+v", fresh)
	}
}

// The same call asks with other options: no key goes in either, and its gate opens again, saying the page's decision
// did not reach the menu so the person decides in the terminal.
func TestDecideOnTheSameCallWithOtherOptionsOpensTheGateAgain(t *testing.T) {
	r := newRig(t)
	r.user("clean up")
	r.busy()
	r.open()
	r.settle(wire.StateWorking)
	r.tool("toolu_rm", "rm -rf build")
	r.pane.screen = permissionScreen
	if err := r.rt.Hook(r.id, Hook{Kind: "notification", Notification: "permission_prompt"}); err != nil {
		t.Fatal(err)
	}
	r.pane.screen = strings.Replace(permissionScreen, "Yes, and don't ask again", "Yes, and allow all", 1)
	r.do(wire.DecideCmd{OpID: "d1", ConversationID: r.id, PermissionID: "p:toolu_rm", OptionID: "2"})
	for _, c := range r.pane.calls {
		if strings.HasPrefix(c, "keys:") {
			t.Fatalf("a key went in: %v", r.pane.calls)
		}
	}
	if g := r.snap().Permissions[0].State; g.K != wire.GateStateOpen || g.Refused == nil || *g.Refused != wire.GateRefusedMenuUnmatched {
		t.Fatalf("gate: %+v", g)
	}
}

// A conversation that began in v2 learns its transcript late: the agent writes it after the first prompt and the sync
// finds it later still. A short turn can be over by then; the late transcript hands over its user entry to the message
// and its turn is not news: the conversation stays ready.
func TestATranscriptFoundAfterTheTurnEnded(t *testing.T) {
	r := newRig(t)
	r.rt.Import([]ImportTab{{ID: r.id, Session: "s1", Title: "work", Provider: wire.ProviderClaude, Cwd: "/w"}}, nil)
	r.settle(wire.StateReady)
	r.agentTakes()
	r.send("m1", "hello there", wire.ModeQueue)
	r.tick(time.Second)
	r.hook("prompt-submit")
	r.say("Hi!")
	r.turnEnd()
	r.idle()
	r.hook("stop")
	if k := r.state().K; k != wire.StateReady {
		t.Fatalf("after stop: %s", k)
	}

	if err := r.rt.Attach(r.id, "s1", r.path, ""); err != nil {
		t.Fatal(err)
	}
	r.tick(time.Second)
	if k := r.state().K; k != wire.StateReady {
		t.Fatalf("the late transcript moved the conversation to %s", k)
	}
	snap := r.snap()
	if m := r.message("m1"); m.State.K != wire.MsgDone {
		t.Fatalf("the message is %s: %s", m.State.K, r.trail("m1"))
	}
	if len(snap.Turns) != 1 || snap.Turns[0].Status != wire.TurnDone {
		t.Fatalf("turns: %+v", snap.Turns)
	}
}

// The Stop hook can come before the transcript has the agent's last lines: the answer read after it still belongs to
// the turn the hook ended, with its counters, and the page is told the turn's record again.
func TestAnswerReadAfterTheStopHookStaysInItsTurn(t *testing.T) {
	r := newRig(t)
	r.open()
	r.settle(wire.StateReady)
	r.agentTakes()
	r.send("m1", "hello there", wire.ModeQueue)
	r.tick(time.Second)
	r.hook("prompt-submit")
	r.hook("stop")
	r.idle()
	r.tick(time.Second)
	if k := r.state().K; k != wire.StateReady {
		t.Fatalf("after stop: %s", k)
	}
	r.say("Hi!")
	r.turnEnd()
	r.tick(time.Second)
	snap := r.snap()
	if len(snap.Turns) != 1 || snap.Turns[0].Status != wire.TurnDone || snap.Turns[0].AnswerEntryID == nil {
		t.Fatalf("turns: %+v", snap.Turns)
	}
	for _, e := range snap.Entries {
		if e.TurnID == nil || *e.TurnID != snap.Turns[0].ID {
			t.Fatalf("entry outside its turn: %+v", e)
		}
	}
	ended := r.events(wire.EvTurnFinished)
	if last := ended[len(ended)-1].e.(wire.TurnFinishedEv).Turn; last.AnswerEntryID == nil {
		t.Fatalf("the last turn_finished does not know the answer: %+v", last)
	}
	if k := r.state().K; k != wire.StateReady {
		t.Fatalf("the late answer moved the conversation to %s", k)
	}
}

// A Legacy tab keeps the title Legacy showed for it: not the tab's name «Claude Code». One an earlier import named after
// the tab gets that title too; a title the person typed in v2 stays.
func TestImportedTitlesAreLegacys(t *testing.T) {
	tab := jsvalue.NewObject("id", "tab-x1", "name", "Claude Code", "title", "acme", "panelType", "claude-code",
		"agentState", jsvalue.NewObject("providerId", "claude", "summary", "Доступ к dev-машине"))
	if got, _ := TabFromLayout(tab, "/w", "meta"); got.Title != "Доступ к dev-машине" || got.Name != "Claude Code" {
		t.Fatalf("from the summary: %+v", got)
	}
	bare := jsvalue.NewObject("id", "tab-x2", "name", "Claude Code", "title", "acme", "panelType", "claude-code")
	if got, _ := TabFromLayout(bare, "/w", "meta"); got.Title != "" || got.Pane != "acme" {
		t.Fatalf("the tab's terminal title names no chat: %+v", got)
	}

	r := newRig(t)
	r.rt.Import([]ImportTab{{ID: r.id, Session: "s1", Title: "Claude Code", Name: "Claude Code", Provider: wire.ProviderClaude, Cwd: "/w"}}, nil)
	if err := r.rt.call(context.Background(), r.id, func(c *conv, now time.Time) { c.rec.TitleSource = wire.TitleFromUser }); err != nil {
		t.Fatal(err)
	}
	r.rt.RetitleImported(ImportTab{ID: r.id, Title: "Почини сборку", Name: "Claude Code"})
	if c := r.rec(); c.Title != "Почини сборку" || c.TitleSource != wire.TitleFromAgent {
		t.Fatalf("named after the tab: %q %s", c.Title, c.TitleSource)
	}
	r.do(wire.ConversationRenameCmd{OpID: "rn", ID: r.id, Title: "Мой чат"})
	r.rt.RetitleImported(ImportTab{ID: r.id, Title: "Другое", Name: "Claude Code"})
	if c := r.rec(); c.Title != "Мой чат" {
		t.Fatalf("typed by the person: %q", c.Title)
	}
}

// A tab with no title of the agent and no message of its own is named by its first message, never by what the terminal
// shows («claude», the folder): imported so, and renamed so when an earlier import took the label.
func TestImportedChatWithoutTitleTakesItsFirstMessage(t *testing.T) {
	r := newRig(t)
	r.user("Почини сборку в CI")
	r.say("Смотрю")
	r.rt.Import([]ImportTab{{ID: r.id, Session: "s1", Name: "claude", Pane: "projects", Provider: wire.ProviderClaude,
		Cwd: "/home/x/projects", TranscriptPath: r.path}}, nil)
	if c := r.rec(); c.Title != "Почини сборку в CI" || c.TitleSource != wire.TitleFromFirstMessage {
		t.Fatalf("named by the first message: %q %s", c.Title, c.TitleSource)
	}

	// An earlier import left the terminal's label as the title; the next one puts the first message there.
	old := newRig(t)
	old.user("Сделай отчёт")
	old.say("Готовлю")
	old.rt.Import([]ImportTab{{ID: old.id, Session: "s1", Title: "projects", Provider: wire.ProviderClaude,
		Cwd: "/home/x/projects", TranscriptPath: old.path}}, nil)
	if c := old.rec(); c.Title != "projects" {
		t.Fatalf("the setup keeps the label: %q", c.Title)
	}
	old.rt.RetitleImported(ImportTab{ID: old.id, Name: "claude", Pane: "projects", Cwd: "/home/x/projects"})
	if c := old.rec(); c.Title != "Сделай отчёт" {
		t.Fatalf("the label is replaced: %q", c.Title)
	}
	// A title the person typed is never replaced by the message.
	old.do(wire.ConversationRenameCmd{OpID: "rn", ID: old.id, Title: "Мой отчёт"})
	old.rt.RetitleImported(ImportTab{ID: old.id, Name: "claude", Pane: "projects"})
	if c := old.rec(); c.Title != "Мой отчёт" {
		t.Fatalf("the person's title stays: %q", c.Title)
	}
}

func (r *rig) rec() wire.Conversation {
	r.t.Helper()
	all, err := r.rt.Conversations(context.Background())
	if err != nil {
		r.t.Fatal(err)
	}
	for _, c := range all.Conversations {
		if c.ID == r.id {
			return c
		}
	}
	r.t.Fatalf("no conversation %s", r.id)
	return wire.Conversation{}
}

// a working agent whose spinner the screen does not show (a long todo list pushed it up) goes quiet for the
// runtime, its summary under the turn. Its turn ends as done, never as stopped by the person, and the lines the agent writes on open it again.
func TestQuietAgentThatWritesOnWorksAgain(t *testing.T) {
	r := newRig(t)
	r.user("build it")
	r.tool("t1", "make")
	r.busy()
	r.open()
	r.settle(wire.StateWorking)

	r.done()
	for range 20 {
		r.tick(time.Second)
	}
	if k := r.state().K; k != wire.StateIdle {
		t.Fatalf("after the silence: %s", k)
	}
	snap := r.snap()
	if len(snap.Turns) != 1 || snap.Turns[0].Status != wire.TurnDone {
		t.Fatalf("the quiet turn: %+v", snap.Turns)
	}

	r.result("t1", "ok")
	r.say("Built.")
	r.tick(time.Second)
	if k := r.state().K; k != wire.StateWorking {
		t.Fatalf("the agent writes on, the state is %s", k)
	}
	snap = r.snap()
	if len(snap.Turns) != 1 || snap.Turns[0].Status != wire.TurnLive || snap.Turns[0].EndedAt != nil {
		t.Fatalf("the turn did not open again: %+v", snap.Turns)
	}
	for _, e := range snap.Entries {
		if e.TurnID == nil || *e.TurnID != snap.Turns[0].ID {
			t.Fatalf("entry outside its turn: %+v", e)
		}
	}

	r.turnEnd()
	r.hook("stop")
	r.tick(time.Second)
	if k := r.state().K; k != wire.StateReady {
		t.Fatalf("after its stop: %s", k)
	}
	if st := r.snap().Turns[0].Status; st != wire.TurnDone {
		t.Fatalf("the turn ends as %s", st)
	}
}

// The spinner seen again after the silence opens the turn again too.
func TestQuietAgentSeenBusyWorksAgain(t *testing.T) {
	r := newRig(t)
	r.user("build it")
	r.tool("t1", "make")
	r.busy()
	r.open()
	r.settle(wire.StateWorking)
	r.idle()
	for range 20 {
		r.tick(time.Second)
	}
	r.busy()
	r.tick(time.Second)
	if k := r.state().K; k != wire.StateWorking {
		t.Fatalf("the spinner is back, the state is %s", k)
	}
	if st := r.snap().Turns[0].Status; st != wire.TurnLive {
		t.Fatalf("the turn is %s", st)
	}
}

// Our Escape still stops: the turn is the person's stop and the screen at rest does not open it again.
func TestEscapedTurnStaysInterrupted(t *testing.T) {
	r := newRig(t)
	r.user("build it")
	r.busy()
	r.open()
	r.settle(wire.StateWorking)
	r.interruptLine()
	r.idle()
	for range 20 {
		r.tick(time.Second)
	}
	if st := r.snap().Turns[0].Status; st != wire.TurnInterrupted {
		t.Fatalf("the escaped turn is %s", st)
	}
	if k := r.state().K; k != wire.StateIdle {
		t.Fatalf("after the escape: %s", k)
	}
}

// compactTurn starts the rig on a working agent mid-turn: a prompt, a tool run, the spinner on screen.
func compactTurn(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	r.user("build it")
	r.tool("t1", "make")
	r.result("t1", "ok")
	r.busy()
	r.open()
	r.settle(wire.StateWorking)
	return r
}

// stepsSaid is the say entries the conv channel published, by text, with their turns.
func (r *rig) stepsSaid() map[string]string {
	out := map[string]string{}
	for _, p := range r.events(wire.EvStep) {
		ev := p.e.(wire.StepEv)
		if ev.Entry.T == wire.EntrySay && ev.Entry.TurnID != nil {
			out[ev.Entry.MD] = *ev.Entry.TurnID
		}
	}
	return out
}

// assertNoSummaryAsUser: the compaction's summary is no message of the person's.
func (r *rig) assertNoSummaryAsUser() {
	r.t.Helper()
	for _, e := range r.snap().Entries {
		if e.T == wire.EntryUser && strings.Contains(e.Text, "continued from a previous conversation") {
			r.t.Fatalf("the compaction summary shows as a user message: %+v", e)
		}
	}
}

// auto-compact посреди хода. Claude compacts for ~50 s: PreCompact, nothing written to the transcript, the
// screen showing only "✻ Compacting conversation…" (a narrow pane: no "esc to interrupt"). Then compact_boundary, the
// summary and the agent's new lines. The turn stays open throughout, the new lines land in it, and Stop ends it.
func TestAutoCompactMidTurn(t *testing.T) {
	r := compactTurn(t)
	turn := r.snap().Turns[0].ID

	r.hook("pre-compact")
	if st := r.state(); st.K != wire.StateWorking || !st.Compacting {
		t.Fatalf("after pre-compact: %+v", st)
	}
	r.compactingScreen()
	for i := range 50 {
		r.tick(time.Second)
		if k := r.state().K; k != wire.StateWorking {
			t.Fatalf("%ds into the compaction the state is %s", i+1, k)
		}
	}
	if n := len(r.events(wire.EvTurnFinished)); n != 0 {
		t.Fatalf("the turn finished %d times while compacting", n)
	}

	r.compactBoundary(48000)
	r.compactSummary()
	r.hook("post-compact")
	r.hook("session-start")
	r.say("Back to it after the compaction.")
	r.tool("t2", "make test")
	r.busy()
	r.tick(time.Second)

	st := r.state()
	if st.K != wire.StateWorking || st.Compacting || st.TurnID == nil || *st.TurnID != turn {
		t.Fatalf("after the compaction: %+v", st)
	}
	snap := r.snap()
	if len(snap.Turns) != 1 || snap.Turns[0].ID != turn || snap.Turns[0].Status != wire.TurnLive {
		t.Fatalf("turns after the compaction: %+v", snap.Turns)
	}
	var compaction bool
	for _, e := range snap.Entries {
		if e.TurnID == nil || *e.TurnID != turn {
			t.Fatalf("entry outside the turn: %+v", e)
		}
		if e.T == wire.EntryCompaction {
			compaction = e.TokensBefore != nil && *e.TokensBefore == 604330
		}
	}
	if !compaction {
		t.Fatalf("no compaction entry with its tokens: %+v", snap.Entries)
	}
	r.assertNoSummaryAsUser()
	if got := r.stepsSaid()["Back to it after the compaction."]; got != turn {
		t.Fatalf("the line after the compaction went out in turn %q", got)
	}

	r.result("t2", "ok")
	r.say("Done.")
	r.turnEnd()
	r.hook("stop")
	r.idle()
	r.tick(time.Second)
	if k := r.state().K; k != wire.StateReady {
		t.Fatalf("after its stop: %s", k)
	}
	if fin := r.events(wire.EvTurnFinished); len(fin) != 1 || fin[0].e.(wire.TurnFinishedEv).Turn.Status != wire.TurnDone {
		t.Fatalf("the turn finished as %+v", fin)
	}
}

// Compacting holds the silence off even when the screen says nothing (the spinner unread), and the transcript's
// compaction line ends it when the PostCompact hook never comes: silence counts again after it.
func TestCompactingHoldsQuietUntilTheBoundary(t *testing.T) {
	r := compactTurn(t)
	r.hook("pre-compact")
	r.done()
	for range 60 {
		r.tick(time.Second)
	}
	if st := r.state(); st.K != wire.StateWorking || !st.Compacting || r.snap().Turns[0].Status != wire.TurnLive {
		t.Fatalf("a minute into the compaction: %+v", st)
	}

	r.compactBoundary(60000)
	r.compactSummary()
	r.tick(time.Second)
	if st := r.state(); st.K != wire.StateWorking || st.Compacting {
		t.Fatalf("the boundary did not end the compaction: %+v", st)
	}
	r.assertNoSummaryAsUser()

	for range 20 {
		r.tick(time.Second)
	}
	if k := r.state().K; k != wire.StateIdle {
		t.Fatalf("silence after the compaction: %s", k)
	}
}

// A SessionStart (source "compact") ends a compaction whose PostCompact is lost.
func TestSessionStartEndsCompaction(t *testing.T) {
	r := compactTurn(t)
	r.hook("pre-compact")
	r.hook("session-start")
	if st := r.state(); st.K != wire.StateWorking || st.Compacting {
		t.Fatalf("after session-start: %+v", st)
	}
}

// A compaction whose end no one reports holds the silence off for CompactHold, not forever.
func TestCompactHoldLetsGo(t *testing.T) {
	r := compactTurn(t)
	r.hook("pre-compact")
	r.done()
	for range 9 {
		r.tick(time.Minute)
	}
	if k := r.state().K; k != wire.StateWorking {
		t.Fatalf("within the hold: %s", k)
	}
	r.tick(time.Minute)
	for range 20 {
		r.tick(time.Second)
	}
	if k := r.state().K; k != wire.StateIdle {
		t.Fatalf("past the hold: %s", k)
	}
}

// No compaction hooks and no spinner read (an older Claude, a pane that hides it): the silence and a summary end the turn, and the
// lines after the compaction open it again — the same turn, every line shown.
func TestQuietTurnReopensAfterCompaction(t *testing.T) {
	r := compactTurn(t)
	turn := r.snap().Turns[0].ID
	r.done()
	for range 50 {
		r.tick(time.Second)
	}
	if k := r.state().K; k != wire.StateIdle {
		t.Fatalf("after 50 s of silence: %s", k)
	}

	r.compactBoundary(48000)
	r.compactSummary()
	r.say("Back to it after the compaction.")
	r.tick(time.Second)
	st := r.state()
	if st.K != wire.StateWorking || st.TurnID == nil || *st.TurnID != turn {
		t.Fatalf("the lines after the compaction did not open the turn again: %+v", st)
	}
	snap := r.snap()
	if len(snap.Turns) != 1 || snap.Turns[0].Status != wire.TurnLive {
		t.Fatalf("turns: %+v", snap.Turns)
	}
	if started := r.events(wire.EvTurnStarted); len(started) == 0 || started[len(started)-1].e.(wire.TurnStartedEv).Turn.ID != turn {
		t.Fatalf("no turn_started for the reopened turn: %+v", started)
	}
	if got := r.stepsSaid()["Back to it after the compaction."]; got != turn {
		t.Fatalf("the line after the compaction went out in turn %q", got)
	}
	r.assertNoSummaryAsUser()

	r.say("Done.")
	r.turnEnd()
	r.hook("stop")
	r.tick(time.Second)
	if k := r.state().K; k != wire.StateReady {
		t.Fatalf("after its stop: %s", k)
	}
	if s := r.snap().Turns[0].Status; s != wire.TurnDone {
		t.Fatalf("the turn ends as %s", s)
	}
}

// A PreCompact after the silence ended the turn opens it again: the agent compacts mid-turn, it is at work.
func TestPreCompactReopensQuietTurn(t *testing.T) {
	r := compactTurn(t)
	turn := r.snap().Turns[0].ID
	r.done()
	for range 20 {
		r.tick(time.Second)
	}
	if k := r.state().K; k != wire.StateIdle {
		t.Fatalf("after the silence: %s", k)
	}
	r.hook("pre-compact")
	st := r.state()
	if st.K != wire.StateWorking || !st.Compacting || st.TurnID == nil || *st.TurnID != turn {
		t.Fatalf("after pre-compact: %+v", st)
	}
	if s := r.snap().Turns[0].Status; s != wire.TurnLive {
		t.Fatalf("the turn is %s", s)
	}
	for range 50 {
		r.tick(time.Second)
	}
	if k := r.state().K; k != wire.StateWorking {
		t.Fatalf("during the compaction: %s", k)
	}
}

// A chat no one picked a model for shows the model its agent answers with; one picked stays as picked.
func TestModelFromTheTranscript(t *testing.T) {
	r := newRig(t)
	r.user("hi")
	r.line(`"type":"assistant","message":{"role":"assistant","model":"claude-opus-5-5","content":[{"type":"text","text":"Hello"}],"usage":{"input_tokens":3,"output_tokens":1}}`)
	r.open()
	r.settle(wire.StateWorking)
	cs, err := r.rt.Conversations(context.Background())
	if err != nil || len(cs.Conversations) != 1 {
		t.Fatalf("conversations: %v", err)
	}
	if m := cs.Conversations[0].Model; m == nil || m.ID != "claude-opus-5-5" || m.Effort != nil {
		t.Fatalf("model: %+v", m)
	}
}

// The window is as full as the agent's last answer was asked with.
func TestContextIsTheLastAnswersInput(t *testing.T) {
	r := newRig(t)
	r.user("hi")
	r.line(`"type":"assistant","message":{"role":"assistant","model":"claude-opus-5-5","content":[{"type":"text","text":"Hello"}],"usage":{"input_tokens":12,"cache_creation_input_tokens":1000,"cache_read_input_tokens":40000,"output_tokens":5}}`)
	r.open()
	r.settle(wire.StateWorking)
	got, err := r.rt.Context(context.Background(), r.id)
	if err != nil || got.UsedTokens != 41012 || got.LimitTokens != wire.ContextWindow {
		t.Fatalf("context: %+v %v", got, err)
	}
}

// The window is the one the agent reports, not a guess from the model id: a model without the [1m] suffix may run with
// the long window, and a Codex chat has its own.
func TestContextLimitIsTheWindowTheAgentReports(t *testing.T) {
	r := newRig(t)
	r.deps = func(d *Deps) {
		d.Window = func(p wire.Provider, sid, path string) (int64, int64) { return 0, 1_000_000 }
	}
	r.rt = r.runtime()
	r.user("hi")
	r.line(`"type":"assistant","message":{"role":"assistant","model":"claude-opus-5-5","content":[{"type":"text","text":"Hello"}],"usage":{"input_tokens":12,"cache_creation_input_tokens":1000,"cache_read_input_tokens":40000,"output_tokens":5}}`)
	r.open()
	r.settle(wire.StateWorking)
	got, err := r.rt.Context(context.Background(), r.id)
	if err != nil || got.UsedTokens != 41012 || got.LimitTokens != 1_000_000 {
		t.Fatalf("context: %+v %v", got, err)
	}
}

// Claude set to a smaller auto-compact window (autoCompactWindow) counts from it: the ring shows that window and the
// point it compacts at (the window less Claude's 33k reserve), not the model's 1M.
func TestContextFollowsClaudesAutoCompactWindow(t *testing.T) {
	r := newRig(t)
	var asked struct{ cwd, model string }
	r.deps = func(d *Deps) {
		d.Window = func(p wire.Provider, sid, path string) (int64, int64) { return 0, 1_000_000 }
		d.Compact = func(p wire.Provider, cwd, model string) (int64, int64) {
			asked.cwd, asked.model = cwd, model
			return 400_000, 0
		}
	}
	r.rt = r.runtime()
	r.user("hi")
	r.line(`"type":"assistant","message":{"role":"assistant","model":"claude-opus-5-5","content":[{"type":"text","text":"Hello"}],"usage":{"input_tokens":12,"cache_creation_input_tokens":1000,"cache_read_input_tokens":40000,"output_tokens":5}}`)
	r.open()
	r.settle(wire.StateWorking)
	got, err := r.rt.Context(context.Background(), r.id)
	if err != nil || got.LimitTokens != 400_000 || got.CompactAtTokens != 367_000 {
		t.Fatalf("context: %+v %v", got, err)
	}
	if asked.model != "claude-opus-5-5" {
		t.Fatalf("asked for model %q", asked.model)
	}
}

func TestContextOf(t *testing.T) {
	for _, c := range []struct {
		name                     string
		p                        wire.Provider
		used, limit, window, at  int64
		wantLimit, wantCompactAt int64
	}{
		{"claude, nothing set", wire.ProviderClaude, 10, 200_000, 0, 0, 200_000, 167_000},
		{"claude, 1M capped to 400k", wire.ProviderClaude, 289_000, 1_000_000, 400_000, 0, 400_000, 367_000},
		{"claude, window above the model's is the model's", wire.ProviderClaude, 10, 200_000, 400_000, 0, 200_000, 167_000},
		{"claude, already past the setting keeps the real window", wire.ProviderClaude, 450_000, 1_000_000, 400_000, 0, 1_000_000, 967_000},
		{"codex, limit set", wire.ProviderCodex, 10, 272_000, 0, 200_000, 272_000, 200_000},
		{"codex, nothing set", wire.ProviderCodex, 10, 272_000, 0, 0, 272_000, 0},
		{"codex, limit above the window", wire.ProviderCodex, 10, 272_000, 0, 300_000, 272_000, 0},
	} {
		got := contextOf(c.p, c.used, c.limit, c.window, c.at)
		if got.LimitTokens != c.wantLimit || got.CompactAtTokens != c.wantCompactAt || got.UsedTokens != c.used {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
}

// A send the page repeats — its answer was lost, a gateway answered 502 in front of the runtime, the runtime restarted
// in a rollout — is the same message: the same answer, no second copy in the queue, no second event. A refusal that is
// only «no time» or «not now» (timeout, internal) is not kept as the answer, so the repeat is tried again.
func TestASendRepeatedByThePageIsTheSameMessage(t *testing.T) {
	r := newRig(t)
	r.open()
	first := r.send("m1", "once", wire.ModeQueue)
	if first.R != wire.ResultAccepted && first.R != wire.ResultQueued {
		t.Fatalf("send: %+v", first)
	}
	events := len(r.events(wire.EvMessageUpsert)) + len(r.events(wire.EvPromptState))
	for i, step := range []string{"again", "after a restart"} {
		if step == "after a restart" {
			r.rt.Stop()
			r.rt = r.runtime()
			if err := r.rt.Start(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		again := r.send("m1", "once", wire.ModeQueue)
		if again.R != first.R || again.Seq != first.Seq || again.Ch != first.Ch {
			t.Fatalf("%d (%s): %+v, the first was %+v", i, step, again, first)
		}
		if step == "again" {
			if n := len(r.events(wire.EvMessageUpsert)) + len(r.events(wire.EvPromptState)); n != events {
				t.Fatalf("the repeat published %d more events", n-events)
			}
		}
	}
	count := 0
	for _, m := range r.snap().Messages {
		if m.ClientID == "m1" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("%d copies of the message", count)
	}
}

// Claude ends a turn whose call to the model was refused (the login expired) with a plain stop and the refusal as its
// last line: the turn failed with what Claude said, it is not a finished turn with nothing in it.
func TestATurnThatStopsOnTheModelsRefusalFailed(t *testing.T) {
	r := newRig(t)
	r.open()
	r.settle(wire.StateReady)
	r.agentTakes()
	r.send("m1", "read a file", wire.ModeQueue)
	r.tick(time.Second)
	r.hook("prompt-submit")
	r.line(`"type":"assistant","isApiErrorMessage":true,"error":"authentication_failed","message":{"role":"assistant","model":"<synthetic>","content":[{"type":"text","text":"Login expired · Please run /login"}]}`)
	r.idle()
	r.hook("stop")
	if k := r.state().K; k != wire.StateReady {
		t.Fatalf("after stop: %s", k)
	}
	snap := r.snap()
	if len(snap.Turns) != 1 || snap.Turns[0].Status != wire.TurnFailed || snap.Turns[0].Failure == nil {
		t.Fatalf("turns: %+v", snap.Turns)
	}
	f := snap.Turns[0].Failure
	if f.Code != wire.TurnFailedApiError || f.Detail == nil || *f.Detail != "Login expired · Please run /login" {
		t.Fatalf("failure: %+v", f)
	}
	if n := len(r.events(wire.EvTurnFailed)); n != 1 {
		t.Fatalf("%d turn_failed", n)
	}
}

// The same refusal when the transcript ends the turn itself (its turn_duration line) before any Stop hook.
func TestATurnTheTranscriptEndsOnTheModelsRefusalFailed(t *testing.T) {
	r := newRig(t)
	r.open()
	r.settle(wire.StateReady)
	r.agentTakes()
	r.send("m1", "read a file", wire.ModeQueue)
	r.tick(time.Second)
	r.hook("prompt-submit")
	r.line(`"type":"assistant","isApiErrorMessage":true,"error":"authentication_failed","message":{"role":"assistant","model":"<synthetic>","content":[{"type":"text","text":"Login expired · Please run /login"}]}`)
	r.line(`"type":"system","subtype":"turn_duration","durationMs":400`)
	r.idle()
	r.tick(time.Second)
	if k := r.state().K; k != wire.StateReady {
		t.Fatalf("after stop: %s", k)
	}
	snap := r.snap()
	if len(snap.Turns) != 1 || snap.Turns[0].Status != wire.TurnFailed || snap.Turns[0].Failure == nil {
		t.Fatalf("turns: %+v", snap.Turns)
	}
	f := snap.Turns[0].Failure
	if f.Code != wire.TurnFailedApiError || f.Detail == nil || *f.Detail != "Login expired · Please run /login" {
		t.Fatalf("failure: %+v", f)
	}
	if n := len(r.events(wire.EvTurnFailed)); n != 1 {
		t.Fatalf("%d turn_failed", n)
	}
}

// The person logs in again (/login) and Claude answers in the same turn: it did not fail after all.
func TestATurnAnsweredAfterTheModelsRefusalDidNotFail(t *testing.T) {
	r := newRig(t)
	r.open()
	r.settle(wire.StateReady)
	r.agentTakes()
	r.send("m1", "hello", wire.ModeQueue)
	r.tick(time.Second)
	r.hook("prompt-submit")
	r.line(`"type":"assistant","isApiErrorMessage":true,"error":"authentication_failed","message":{"role":"assistant","model":"<synthetic>","content":[{"type":"text","text":"Login expired · Please run /login"}]}`)
	r.idle()
	r.hook("stop-failure")
	if snap := r.snap(); len(snap.Turns) != 1 || snap.Turns[0].Status != wire.TurnFailed {
		t.Fatalf("before the login: %+v", snap.Turns)
	}
	r.line(`"type":"system","subtype":"local_command","content":"<command-name>/login</command-name>"`)
	r.line(`"type":"system","subtype":"local_command","content":"<local-command-stdout>Login successful</local-command-stdout>"`)
	r.line(`"type":"assistant","message":{"role":"assistant","model":"claude-sonnet-5-5","content":[{"type":"text","text":"Hello! How can I help?"}],"stop_reason":"end_turn"}`)
	r.line(`"type":"system","subtype":"turn_duration","durationMs":400`)
	r.hook("stop")
	r.tick(20 * time.Second)
	snap := r.snap()
	if len(snap.Turns) != 1 || snap.Turns[0].Status != wire.TurnDone || snap.Turns[0].Failure != nil {
		t.Fatalf("turns: %+v", snap.Turns)
	}
	if n := len(r.events(wire.EvTurnFinished)); n == 0 {
		t.Fatal("no turn_finished")
	}
}

// A conversation delegated by another one names it as its parent and takes the title it was given; a parent the
// runtime does not have is refused.
func TestCreateUnderAParent(t *testing.T) {
	r := newRig(t)
	parent := r.do(wire.ConversationCreateCmd{OpID: "p", Cwd: "/w", Provider: wire.ProviderClaude})
	res := r.do(wire.ConversationCreateCmd{OpID: "c", Cwd: "/w", Provider: wire.ProviderCodex, ParentID: *parent.ID,
		Title: "  Review the parser  ", First: &wire.FirstMessage{ClientID: "f", Text: "look at parse.go", AttachmentIDs: []string{}}})
	rec, ok := r.rt.Record(*res.ID)
	if !ok || rec.ParentID == nil || *rec.ParentID != *parent.ID {
		t.Fatalf("parent: %+v", rec.ParentID)
	}
	if rec.Title != "Review the parser" || rec.TitleSource != wire.TitleFromUser {
		t.Fatalf("title: %q %s", rec.Title, rec.TitleSource)
	}
	if err := rec.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := r.do(wire.ConversationCreateCmd{OpID: "x", Cwd: "/w", Provider: wire.ProviderClaude, ParentID: "tab-nope"}); got.R != wire.ResultRefused || got.Code != wire.RefuseNotFound {
		t.Fatalf("unknown parent: %+v", got)
	}
}

// conversation.apps: the list goes on the record when every app is one the machine has for a chat; one it has not is
// refused and leaves the list; a runtime without apps refuses any.
func TestAppsCommand(t *testing.T) {
	r := newRig(t)
	r.deps = func(d *Deps) {
		d.AppsOK = func(ids []string) string {
			for _, id := range ids {
				if id != "acme.cashback" && id != "acme.mr-review" {
					return id
				}
			}
			return ""
		}
	}
	r.rt = r.runtime()
	r.open()
	record := func() wire.Conversation {
		cs, _ := r.rt.Conversations(context.Background())
		return cs.Conversations[0]
	}
	if res := r.do(wire.ConversationAppsCmd{OpID: "a1", ID: r.id, Apps: []string{"acme.cashback", "acme.mr-review"}}); res.R != wire.ResultAccepted {
		t.Fatalf("apps: %+v", res)
	}
	if got := record().Apps; !slices.Equal(got, []string{"acme.cashback", "acme.mr-review"}) {
		t.Fatalf("record: %v", got)
	}
	if res := r.do(wire.ConversationAppsCmd{OpID: "a2", ID: r.id, Apps: []string{"acme.nope"}}); res.Code != wire.RefuseNotFound {
		t.Fatalf("unknown app: %+v", res)
	}
	if got := record().Apps; len(got) != 2 {
		t.Fatalf("a refused change touched the record: %v", got)
	}
	if res := r.do(wire.ConversationAppsCmd{OpID: "a3", ID: r.id, Apps: []string{}}); res.R != wire.ResultAccepted || record().Apps != nil {
		t.Fatalf("all off: %+v %v", res, record().Apps)
	}

	bare := newRig(t)
	bare.open()
	if res := bare.do(wire.ConversationAppsCmd{OpID: "b1", ID: bare.id, Apps: []string{"acme.cashback"}}); res.Code != wire.RefuseUnsupported {
		t.Fatalf("no apps on the runtime: %+v", res)
	}
}

// A tab started by the CLI (harnessly tab create) keeps the apps of its launch when it becomes a conversation: the chat's
// switches and its next launch see what its agent runs with.
func TestImportKeepsTheLaunchApps(t *testing.T) {
	tab := jsvalue.NewObject("id", "tab-ap1", "sessionName", "ws-1-ap1", "panelType", "claude-code",
		"meta", jsvalue.NewObject("launch", jsvalue.NewObject("apps", []any{"acme.meter"})))
	got, ok := TabFromLayout(tab, "/w", "meta")
	if !ok || !slices.Equal(got.Apps, []string{"acme.meter"}) {
		t.Fatalf("tab: %+v", got)
	}
	r := newRig(t)
	r.deps = func(d *Deps) { d.AppsOK = func([]string) string { return "" } }
	r.rt = r.runtime()
	if n := r.rt.Import([]ImportTab{got}, nil); n != 1 {
		t.Fatalf("imported %d", n)
	}
	if rec, _ := r.rt.Record("tab-ap1"); !slices.Equal(rec.Apps, []string{"acme.meter"}) {
		t.Fatalf("apps: %v", rec.Apps)
	}
	// An app that is gone from the machine is not turned on by the import.
	r.deps = func(d *Deps) { d.AppsOK = func(ids []string) string { return ids[0] } }
	r.rt = r.runtime()
	got.ID, got.Session = "tab-ap2", "ws-1-ap2"
	r.rt.Import([]ImportTab{got}, nil)
	if rec, _ := r.rt.Record("tab-ap2"); len(rec.Apps) != 0 {
		t.Fatalf("gone app: %v", rec.Apps)
	}
	// A Codex tab keeps them too: Codex chats run apps.
	r.deps = func(d *Deps) { d.AppsOK = func([]string) string { return "" } }
	r.rt = r.runtime()
	cx, ok := TabFromLayout(jsvalue.NewObject("id", "tab-ap3", "sessionName", "ws-1-ap3", "panelType", "codex-cli",
		"meta", jsvalue.NewObject("launch", jsvalue.NewObject("apps", []any{"acme.meter"}))), "/w", "meta")
	if !ok || cx.Provider != wire.ProviderCodex {
		t.Fatalf("codex tab: %+v", cx)
	}
	r.rt.Import([]ImportTab{cx}, nil)
	if rec, _ := r.rt.Record("tab-ap3"); !slices.Equal(rec.Apps, []string{"acme.meter"}) {
		t.Fatalf("codex apps: %v", rec.Apps)
	}
}

// A new chat, Claude Code or Codex, starts with the apps that ask to be on in every chat.
func TestCreateStartsWithAlwaysApps(t *testing.T) {
	r := newRig(t)
	r.deps = func(d *Deps) {
		d.AppsOK = func([]string) string { return "" }
		d.AlwaysApps = func() []string { return []string{"acme.meter"} }
	}
	r.rt = r.runtime()
	res := r.do(wire.ConversationCreateCmd{OpID: "c1", Cwd: "/w", Provider: wire.ProviderClaude})
	if res.R != wire.ResultAccepted || res.ID == nil {
		t.Fatalf("create: %+v", res)
	}
	if rec, _ := r.rt.Record(*res.ID); !slices.Equal(rec.Apps, []string{"acme.meter"}) {
		t.Fatalf("claude chat apps: %v", rec.Apps)
	}
	// The first launch carries them too, not only a relaunch: else the chat lists the app and its agent runs without it.
	if len(r.launcher.launched) != 1 || !slices.Equal(r.launcher.launched[0].Apps, []string{"acme.meter"}) {
		t.Fatalf("launched %+v", r.launcher.launched)
	}
	res = r.do(wire.ConversationCreateCmd{OpID: "c2", Cwd: "/w", Provider: wire.ProviderCodex})
	if res.R != wire.ResultAccepted || res.ID == nil {
		t.Fatalf("create codex: %+v", res)
	}
	if rec, _ := r.rt.Record(*res.ID); !slices.Equal(rec.Apps, []string{"acme.meter"}) {
		t.Fatalf("codex chat apps: %v", rec.Apps)
	}
}

// Apps can be turned on in a Codex chat (they used to be refused): the record carries them to the launch.
func TestAppsCommandInCodexChat(t *testing.T) {
	r := newRig(t)
	r.deps = func(d *Deps) { d.AppsOK = func([]string) string { return "" } }
	r.rt = r.runtime()
	res := r.do(wire.ConversationCreateCmd{OpID: "c1", Cwd: "/w", Provider: wire.ProviderCodex})
	if res.R != wire.ResultAccepted || res.ID == nil {
		t.Fatalf("create codex: %+v", res)
	}
	on := r.do(wire.ConversationAppsCmd{OpID: "a1", ID: *res.ID, Apps: []string{"acme.cashback"}})
	if on.R != wire.ResultAccepted {
		t.Fatalf("apps in a codex chat: %+v", on)
	}
	cs, _ := r.rt.Conversations(context.Background())
	found := false
	for _, c := range cs.Conversations {
		if c.ID == *res.ID {
			found = true
			if !slices.Equal(c.Apps, []string{"acme.cashback"}) {
				t.Fatalf("record: %v", c.Apps)
			}
		}
	}
	if !found {
		t.Fatal("the codex chat is not listed")
	}
}

// A first launch whose prompt box never shows while no agent is in its pane (a shell hung on its rc file) fails with
// its session ended, so the shell cannot run the launch line later into an agent with no chat; the first message is
// back in the line, and «Continue sending» launches with it again.
func TestAHungLaunchEndsItsSessionAndKeepsTheFirstMessage(t *testing.T) {
	r := newRig(t)
	res := r.do(wire.ConversationCreateCmd{OpID: "c1", Cwd: "/w", Provider: wire.ProviderClaude,
		First: &wire.FirstMessage{ClientID: "first", Text: "start here", AttachmentIDs: []string{}}})
	r.id = r.made(res)
	if err := r.rt.Attach(r.id, "s1", "", ""); err != nil {
		t.Fatal(err)
	}
	r.machine.probes["s1"] = Probe{Session: true}
	r.pane.screen = ""
	r.tick(time.Second)
	if len(r.launcher.ended) != 0 {
		t.Fatalf("a starting launch lost its session: %v", r.launcher.ended)
	}
	for at := time.Duration(0); at < time.Duration(wire.LaunchDeadline)*time.Millisecond; at += 10 * time.Second {
		r.tick(10 * time.Second)
	}
	if st := r.state(); st.K != wire.StateLaunchFailed || st.Reason != string(wire.LaunchFailedNoPromptBox) {
		t.Fatalf("state: %+v", st)
	}
	if len(r.launcher.ended) != 1 || r.launcher.ended[0] != "s1" {
		t.Fatalf("ended %v", r.launcher.ended)
	}
	if m := r.message("first"); m.State.K != wire.MsgQueued || m.State.Reason != wire.QueuedPaused || m.State.Position != 1 {
		t.Fatalf("first after the failed launch: %+v", m.State)
	}
	delete(r.machine.probes, "s1")
	if res := r.do(wire.QueueResumeCmd{OpID: "r1", ConversationID: r.id}); res.R != wire.ResultAccepted {
		t.Fatalf("resume: %+v", res)
	}
	if n := len(r.launcher.launched); n != 2 || r.launcher.launched[1].First != "start here" {
		t.Fatalf("launched %+v", r.launcher.launched)
	}
}

// A failed launch whose agent is in its pane after all is not launched again beside itself: one chat has one agent.
// It is waited for as a starting one, and the first message stays in the line for it.
func TestALaunchIsNotMadeBesideALiveAgent(t *testing.T) {
	r := newRig(t)
	res := r.do(wire.ConversationCreateCmd{OpID: "c1", Cwd: "/w", Provider: wire.ProviderClaude,
		First: &wire.FirstMessage{ClientID: "first", Text: "start here", AttachmentIDs: []string{}}})
	r.id = r.made(res)
	if err := r.rt.Attach(r.id, "s1", "", ""); err != nil {
		t.Fatal(err)
	}
	r.machine.probes["s1"] = Probe{Session: true, Foreground: true}
	r.pane.screen = "Claude Code is starting…"
	r.rt.LaunchFailed(r.id, wire.LaunchFailedNoSession)
	r.tick(time.Second)
	if st := r.state(); st.K != wire.StateLaunchFailed {
		t.Fatalf("state: %+v", st)
	}
	r.send("m2", "and this", wire.ModeQueue)
	if st := r.state(); st.K != wire.StateStarting {
		t.Fatalf("state after a message: %+v", st)
	}
	if n := len(r.launcher.launched); n != 1 || len(r.launcher.ended) != 0 {
		t.Fatalf("launched %d times, ended %v", n, r.launcher.ended)
	}
	if m := r.message("first"); m.State.K != wire.MsgQueued {
		t.Fatalf("first: %+v", m.State)
	}
	// A session that holds only a shell is ended before the launch made anew.
	r.rt.LaunchFailed(r.id, wire.LaunchFailedNoSession)
	r.tick(time.Second)
	r.machine.probes["s1"] = Probe{Session: true, Shell: true}
	if res := r.do(wire.QueueResumeCmd{OpID: "r1", ConversationID: r.id}); res.R != wire.ResultAccepted {
		t.Fatalf("resume: %+v", res)
	}
	if n := len(r.launcher.launched); n != 2 || r.launcher.launched[1].First != "start here" || len(r.launcher.ended) != 1 || r.launcher.ended[0] != "s1" {
		t.Fatalf("launched %+v, ended %v", r.launcher.launched, r.launcher.ended)
	}
}

// A chat an app started for the person keeps the app's mark and name until the person moves it.
func TestImportKeepsTheAppMarkUntilMoved(t *testing.T) {
	tab := jsvalue.NewObject("id", "tab-fr1", "sessionName", "ws-1-fr1", "panelType", "claude-code",
		"meta", jsvalue.NewObject("from", jsvalue.NewObject("app", " inbox ", "label", "Inbox", "title", "Review the fix")))
	got, ok := TabFromLayout(tab, "/w", "meta")
	if !ok || got.From == nil || got.From.App != "inbox" || got.From.Label != "Inbox" {
		t.Fatalf("tab: %+v", got)
	}
	r := newRig(t)
	if n := r.rt.Import([]ImportTab{got}, nil); n != 1 {
		t.Fatalf("imported %d", n)
	}
	rec, _ := r.rt.Record("tab-fr1")
	if rec.From == nil || rec.From.App != "inbox" || rec.Title != "Review the fix" || rec.TitleSource != wire.TitleFromUser {
		t.Fatalf("record: from %+v title %q (%s)", rec.From, rec.Title, rec.TitleSource)
	}
	r.id = "tab-fr1"
	r.do(wire.ConversationMoveCmd{OpID: "m1", ID: "tab-fr1"})
	if rec, _ := r.rt.Record("tab-fr1"); rec.From != nil || rec.Title != "Review the fix" {
		t.Fatalf("after the move: from %+v title %q", rec.From, rec.Title)
	}
	// A tab without an app in its mark is an ordinary one.
	plain, _ := TabFromLayout(jsvalue.NewObject("id", "tab-fr2", "sessionName", "ws-1-fr2", "panelType", "claude-code",
		"meta", jsvalue.NewObject("from", jsvalue.NewObject("label", "x"))), "/w", "meta")
	if plain.From != nil {
		t.Fatalf("plain: %+v", plain.From)
	}
}

// The hub's Dot worker chat (meta.from.hidden) lands as a background chat the sidebar leaves out.
func TestImportHiddenAppRunIsBackground(t *testing.T) {
	tab := jsvalue.NewObject("id", "tab-dot1", "sessionName", "ws-1-dot1", "panelType", "claude-code",
		"meta", jsvalue.NewObject("mode", "automation", "from", jsvalue.NewObject("app", "dot", "label", "Дот", "hidden", true)))
	got, ok := TabFromLayout(tab, "/w", "meta")
	if !ok || !got.Test || got.From == nil || got.From.App != "dot" {
		t.Fatalf("tab: %+v", got)
	}
	r := newRig(t)
	if n := r.rt.Import([]ImportTab{got}, nil); n != 1 {
		t.Fatalf("imported %d", n)
	}
	if rec, _ := r.rt.Record("tab-dot1"); !rec.Test || rec.From == nil {
		t.Fatalf("record: test %v from %+v", rec.Test, rec.From)
	}
	shown, _ := TabFromLayout(jsvalue.NewObject("id", "tab-dot2", "sessionName", "ws-1-dot2", "panelType", "claude-code",
		"meta", jsvalue.NewObject("from", jsvalue.NewObject("app", "routines", "label", "R"))), "/w", "meta")
	if shown.Test {
		t.Fatalf("an app chat without hidden is shown: %+v", shown)
	}
}

// GitHub #108: a chat asked to start in a folder that is gone is refused at once; nothing is launched or queued.
func TestCreateInAGoneFolderIsRefused(t *testing.T) {
	r := newRig(t)
	r.rt.d.FolderGone = func(dir string) wire.RefuseCode {
		switch dir {
		case "/gone":
			return wire.RefuseNotFound
		case "/hung":
			return wire.RefuseTimeout
		}
		return ""
	}
	res := r.do(wire.ConversationCreateCmd{OpID: "c1", Cwd: "/gone", Provider: wire.ProviderClaude,
		First: &wire.FirstMessage{ClientID: "first", Text: "start here", AttachmentIDs: []string{}}})
	if res.R != wire.ResultRefused || res.Code != wire.RefuseNotFound || len(r.launcher.launched) != 0 {
		t.Fatalf("create in a gone folder: %+v, launched %v", res, r.launcher.launched)
	}
	// a folder on a network disk that does not answer refuses the chat with timeout, nothing launched.
	if res := r.do(wire.ConversationCreateCmd{OpID: "c3", Cwd: "/hung", Provider: wire.ProviderClaude}); res.R != wire.ResultRefused ||
		res.Code != wire.RefuseTimeout || len(r.launcher.launched) != 0 {
		t.Fatalf("create in a folder that does not answer: %+v, launched %v", res, r.launcher.launched)
	}
	if res := r.do(wire.ConversationCreateCmd{OpID: "c2", Cwd: "/w", Provider: wire.ProviderClaude}); res.R != wire.ResultAccepted {
		t.Fatalf("create in a folder that is there: %+v", res)
	}
}

// GitHub #112: a first message whose file is not on the machine (a hub:<sha> id the page did not hand over) refuses the
// chat, instead of a chat that says it started while its first message is dropped.
func TestCreateRefusesAFirstMessageWhoseFileIsNotHere(t *testing.T) {
	r := newRig(t)
	res := r.do(wire.ConversationCreateCmd{OpID: "c1", Cwd: "/w", Provider: wire.ProviderClaude,
		First: &wire.FirstMessage{ClientID: "first", Text: "see the file", AttachmentIDs: []string{"hub:abc"}}})
	if res.R != wire.ResultRefused || res.Code != wire.RefuseAttachmentMissing {
		t.Fatalf("create: %+v", res)
	}
	if len(r.launcher.launched) != 0 {
		t.Fatalf("launched %+v", r.launcher.launched)
	}
}

// A chat named a transcript its agent had not written yet (Antigravity's bridge names transcript.jsonl at session/new),
// and the agent's first lines landed in another file the chat was then moved to (transcript_full.jsonl, written a
// moment before): the page has seen nothing of the first file, so the second one's lines go out as they would from the
// start — the person's message among them, confirmed by its entry — instead of waiting for a reload.
func TestAMoveFromATranscriptNeverWrittenShowsTheTurn(t *testing.T) {
	r := newRig(t)
	res := r.do(wire.ConversationCreateCmd{OpID: "c1", Cwd: "/w", Provider: wire.ProviderClaude,
		First: &wire.FirstMessage{ClientID: "first", Text: "start here", AttachmentIDs: []string{}}})
	r.id = r.made(res)
	if err := r.rt.Attach(r.id, "s1", filepath.Join(r.dir, "not-written-yet.jsonl"), "sess"); err != nil {
		t.Fatal(err)
	}
	r.tick(time.Second)
	r.user("start here")
	r.say("thinking it over")
	if err := r.rt.Attach(r.id, "s1", r.path, "sess"); err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, p := range r.events(wire.EvStep) {
		e := p.e.(wire.StepEv).Entry
		said = append(said, string(e.T)+":"+e.Text)
	}
	if !slices.Contains(said, "user:start here") {
		t.Fatalf("the person's message never reached the page: %q", said)
	}
	if m := r.message("first"); m.State.K != wire.MsgAccepted && m.State.K != wire.MsgInTurn {
		t.Fatalf("first after the move: %+v", m.State)
	}
}
