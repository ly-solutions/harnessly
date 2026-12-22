package convo

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

type channelAnswer struct {
	answers []wire.QuestionAnswer
	ok      bool
}

// channelAsk is a question of the agent's structured channel, waiting off the actor as the channel's does.
func (r *rig) channelAsk(ctx context.Context, id string) <-chan channelAnswer {
	r.t.Helper()
	out := make(chan channelAnswer, 1)
	items := []wire.QuestionItem{{Header: "Next", Question: "Go on?", Options: []wire.QuestionOption{{Label: "Yes, go on"}, {Label: "No, stop"}}}}
	go func() {
		answers, ok := r.rt.QuestionRequest(ctx, r.id, id, items)
		out <- channelAnswer{answers, ok}
	}()
	for range 200 {
		if held := r.held("q:" + id); held {
			return out
		}
		time.Sleep(5 * time.Millisecond)
	}
	r.t.Fatalf("the channel holds no card: %+v", r.snap().Questions)
	return nil
}

// held: the channel waits on this card.
func (r *rig) held(id string) (yes bool) {
	_ = r.rt.on(r.rt.actor(r.id), func(c *conv, _ time.Time) { g := c.gates[id]; yes = g != nil && g.replyQ != nil })
	return yes
}

func (r *rig) channelSaid(c <-chan channelAnswer) channelAnswer {
	r.t.Helper()
	select {
	case a := <-c:
		return a
	case <-time.After(3 * time.Second):
		r.t.Fatal("the channel waits on")
		return channelAnswer{}
	}
}

func askingOverTheChannel(t *testing.T, ctx context.Context) (*rig, <-chan channelAnswer) {
	t.Helper()
	r := codexRig(t, &fakeInput{})
	r.codexTurn("start")
	r.pane.screen = codexAsk
	r.codexAsks()
	return r, r.channelAsk(ctx, "call_q1")
}

// The channel and the transcript tell of the same question: one card, answered once, over the channel.
func TestAQuestionOfTheChannelIsAnsweredOnce(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, wait := askingOverTheChannel(t, ctx)
	id := r.question().ID
	cmd := wire.AnswerCmd{OpID: "a1", ConversationID: r.id, QuestionID: id, Answers: []wire.QuestionAnswer{{I: 0, Choices: []int{1}}}}
	if res := r.do(cmd); res.R != wire.ResultAccepted {
		t.Fatalf("%+v", res)
	}
	if a := r.channelSaid(wait); !a.ok || len(a.answers) != 1 || a.answers[0].Choices[0] != 1 {
		t.Fatalf("the channel got %+v", a)
	}
	cmd.OpID = "a2"
	if res := r.do(cmd); res.R != wire.ResultRefused || res.Code != wire.RefuseGateAnswered {
		t.Fatalf("a second answer: %+v", res)
	}
	r.codexAnswered(`{"answers":{"go":{"answers":["No, stop"]}}}`)
	if st := r.question().State; st.K != wire.GateStateAnswered || len(r.pane.calls) != 0 {
		t.Fatalf("the card is %+v, keys %q", st, r.pane.calls)
	}
}

// The connection broke while Codex asks: its dialog still stands in the terminal, so the card stays and the answer
// goes there; a connection that is back holds the same card.
func TestALostChannelKeepsTheQuestion(t *testing.T) {
	ctx, lose := context.WithCancelCause(context.Background())
	r, wait := askingOverTheChannel(t, ctx)
	lose(errors.New("connection ended"))
	if a := r.channelSaid(wait); a.ok {
		t.Fatalf("answered by a lost channel: %+v", a)
	}
	if st := r.state(); st.K != wire.StateWaitingQuestion || r.question().State.K != wire.GateStateOpen {
		t.Fatalf("state %+v, card %+v", st, r.question().State)
	}
	again, cancel := context.WithCancel(context.Background())
	defer cancel()
	wait = r.channelAsk(again, "call_q1")
	if n := len(r.snap().Questions); n != 1 {
		t.Fatalf("%d cards after the channel is back", n)
	}
	r.do(wire.AnswerCmd{OpID: "a1", ConversationID: r.id, QuestionID: r.question().ID, Answers: []wire.QuestionAnswer{{I: 0, Choices: []int{0}}}})
	if a := r.channelSaid(wait); !a.ok {
		t.Fatal("the channel that is back got no answer")
	}
}

// Somebody answered in the terminal: the server says only that the ask is over, the transcript says the rest.
func TestAQuestionAnsweredPastTheChannel(t *testing.T) {
	ctx, over := context.WithCancel(context.Background())
	r, wait := askingOverTheChannel(t, ctx)
	r.pane.screen = "• Working (3s • esc to interrupt)\n\n› \n"
	over()
	r.channelSaid(wait)
	if st := r.question().State; st.K != wire.GateStateClosed {
		t.Fatalf("the card is %+v", st)
	}
	r.codexAnswered(`{"answers":{"go":{"answers":["Yes, go on"]}}}`)
	if st := r.question().State; st.Reason != wire.ClosedInTerminal {
		t.Fatalf("the card is %+v", st)
	}
}

// «Chat about it» has no word on the channel: Codex waits on until its own dialog is left.
func TestChatAboutLeavesCodexsDialog(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, wait := askingOverTheChannel(t, ctx)
	r.pane.onSend = func(call string) {
		if call == "keys:Escape" {
			r.pane.screen = tui(t, "codex-idle-placeholder.ansi.txt")
		}
	}
	if res := r.do(wire.AnswerCmd{OpID: "a1", ConversationID: r.id, QuestionID: r.question().ID, ChatAbout: true}); res.R != wire.ResultAccepted {
		t.Fatalf("%+v", res)
	}
	if got := strings.Join(r.pane.calls, " "); got != "keys:Escape" {
		t.Fatalf("keys %q", got)
	}
	if a := r.channelSaid(wait); a.ok {
		t.Fatalf("the channel got %+v", a)
	}
	if st := r.question().State; st.K != wire.GateStateClosed || st.Reason != wire.ClosedChatAbout {
		t.Fatalf("the card is %+v", st)
	}
}
