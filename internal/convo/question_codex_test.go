package convo

import (
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// codexAsk is Codex's question dialog on its screen (codex-rs/tui, request_user_input).
const codexAsk = "• One thing to ask first.\n\n  Question 1/1 (1 unanswered)\n  Go on?\n\n  › 1. Yes, go on         Now.\n    2. No, stop           Later.\n    3. None of the above  Optionally, add details in notes (tab)\n\n  tab to add notes | enter to submit answer | esc to interrupt\n"

func (r *rig) codexTurn(text string) {
	r.t.Helper()
	r.line(`"type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}`)
	r.line(`"type":"event_msg","payload":{"type":"user_message","message":%q}`, text)
	r.tick(time.Second)
}

func (r *rig) codexAsks() {
	r.t.Helper()
	r.line(`"type":"response_item","payload":{"type":"function_call","call_id":"call_q1","name":"request_user_input","arguments":%q}`,
		`{"questions":[{"id":"go","header":"Next","question":"Go on?","options":[{"label":"Yes, go on","description":"Now."},{"label":"No, stop","description":"Later."}]}]}`)
	r.tick(time.Second)
}

func (r *rig) codexAnswered(output string) {
	r.t.Helper()
	r.line(`"type":"response_item","payload":{"type":"function_call_output","call_id":"call_q1","output":%q}`, output)
	r.tick(time.Second)
}

func (r *rig) question() wire.Question {
	r.t.Helper()
	qs := r.snap().Questions
	if len(qs) != 1 {
		r.t.Fatalf("%d questions: %+v", len(qs), qs)
	}
	return qs[0]
}

// The dialog is drawn before its line is in the transcript, and its options read «Yes» and «No»: it is a question, not
// a permission to give, and it makes one card.
func TestACodexQuestionIsOneCard(t *testing.T) {
	r := codexRig(t, nil)
	r.codexTurn("start")
	r.pane.screen = codexAsk
	r.tick(time.Second)
	r.tick(time.Second)
	r.codexAsks()
	r.tick(time.Second)
	if p := r.snap().Permissions; len(p) != 0 {
		t.Fatalf("a permission card for a question: %+v", p)
	}
	if st := r.state(); st.K != wire.StateWaitingQuestion || st.QuestionID != r.question().ID {
		t.Fatalf("state %+v", st)
	}
}

// The person answered in the terminal a moment before the page did: no key goes into what stands there now, and the
// card says the terminal is ahead.
func TestACodexQuestionThatLeftTheScreenGetsNoKey(t *testing.T) {
	r := codexRig(t, nil)
	r.codexTurn("start")
	r.pane.screen = codexAsk
	r.codexAsks()
	r.pane.screen = "• Working (3s • esc to interrupt)\n\n› \n"
	if res := r.do(wire.AnswerCmd{OpID: "a1", ConversationID: r.id, QuestionID: r.question().ID, Answers: []wire.QuestionAnswer{{I: 0, Choices: []int{0}}}}); res.R != wire.ResultAccepted {
		t.Fatalf("%+v", res)
	}
	if len(r.pane.calls) != 0 {
		t.Fatalf("keys %q", r.pane.calls)
	}
	if st := r.question().State; st.K != wire.GateStateOpen || st.Refused == nil || *st.Refused != wire.GateRefusedMenuUnmatched {
		t.Fatalf("the card is %+v", st)
	}
	r.codexAnswered(`{"answers":{"go":{"answers":["No, stop"]}}}`)
	if st := r.question().State; st.K != wire.GateStateClosed {
		t.Fatalf("the card is %+v", st)
	}
}

// Own words are one answer: they go into the dialog's note and nothing of them into the input box.
func TestACodexQuestionTakesOwnWords(t *testing.T) {
	r := codexRig(t, nil)
	r.codexTurn("start")
	r.pane.screen = codexAsk
	r.codexAsks()
	step := 0
	r.pane.onSend = func(call string) {
		step++
		switch {
		case call == "keys:Down" && step == 1:
			r.pane.screen = strings.NewReplacer("› 1", "  1", "  2. No", "› 2. No").Replace(codexAsk)
		case call == "keys:Down":
			r.pane.screen = strings.NewReplacer("› 1", "  1", "  3. None", "› 3. None").Replace(codexAsk)
		case call == "keys:Tab":
			r.pane.screen = "  Question 1/1 (1 unanswered)\n  Go on?\n\n    1. Yes, go on\n    2. No, stop\n  › 3. None of the above\n\n  › Add notes\n\n  tab or esc to clear notes | enter to submit answer\n"
		case strings.HasPrefix(call, "paste:"):
			r.pane.screen = strings.Replace(r.pane.screen, "Add notes", strings.TrimPrefix(call, "paste:"), 1)
		case call == "keys:Enter":
			r.pane.screen = "• Working (3s • esc to interrupt)\n\n› \n"
		}
	}
	text := "only the first half"
	if res := r.do(wire.AnswerCmd{OpID: "a1", ConversationID: r.id, QuestionID: r.question().ID, Answers: []wire.QuestionAnswer{{I: 0, Choices: []int{}, Text: &text}}}); res.R != wire.ResultAccepted {
		t.Fatalf("%+v", res)
	}
	if got := strings.Join(r.pane.calls, " "); got != "keys:Down keys:Down keys:Tab paste:only the first half keys:Enter" {
		t.Fatalf("keys %s", got)
	}
	r.codexAnswered(`{"answers":{"go":{"answers":["None of the above","user_note: only the first half"]}}}`)
	if st := r.question().State; st.K != wire.GateStateAnswered || st.ByDevice != "dev-1" {
		t.Fatalf("the card is %+v", st)
	}
}

// Answered in the terminal, or left until its time ran out: the card closes and says which, and the answers are in the
// feed as Claude's are.
func TestACodexQuestionEndsInTheTerminal(t *testing.T) {
	for name, c := range map[string]struct {
		output string
		reason wire.GateCloseReason
		answer string
	}{
		"answered":  {`{"answers":{"go":{"answers":["No, stop"]}}}`, wire.ClosedInTerminal, "No, stop"},
		"own words": {`{"answers":{"go":{"answers":["None of the above","user_note: later today"]}}}`, wire.ClosedInTerminal, "later today"},
		"expired":   {`{"answers":{}}`, wire.ClosedExpired, ""},
		"cancelled": {"request_user_input was cancelled before receiving a response", wire.ClosedAgentMovedOn, ""},
	} {
		r := codexRig(t, nil)
		r.codexTurn("start")
		r.pane.screen = codexAsk
		r.codexAsks()
		r.pane.screen = "• Working (3s • esc to interrupt)\n\n› \n"
		r.codexAnswered(c.output)
		if st := r.question().State; st.K != wire.GateStateClosed || st.Reason != c.reason {
			t.Errorf("%s: the card is %+v", name, st)
		}
		if k := r.state().K; k != wire.StateWorking {
			t.Errorf("%s: state %s", name, k)
		}
		got := ""
		for _, e := range r.snap().Entries {
			if e.T == wire.EntryAnswers {
				got = e.Pairs[0].Q + " " + e.Pairs[0].A
			}
		}
		if want := strings.TrimSpace("Go on? " + c.answer); c.answer != "" && got != want || c.answer == "" && got != "" {
			t.Errorf("%s: the feed says %q", name, got)
		}
	}
}

// Claude's AskUserQuestion with askUserQuestionTimeout on goes on without an answer when the time is over.
func TestAClaudeQuestionExpires(t *testing.T) {
	r := newRig(t)
	r.open()
	r.settle(wire.StateReady)
	r.user("start")
	r.tick(time.Second)
	r.ask("toolu_q1")
	r.tick(time.Second)
	if k := r.state().K; k != wire.StateWaitingQuestion {
		t.Fatalf("state %s", k)
	}
	r.result("toolu_q1", "No response after 60s — the user may be away from keyboard. Proceed using your best judgment based on the context so far.")
	r.tick(time.Second)
	if st := r.question().State; st.K != wire.GateStateClosed || st.Reason != wire.ClosedExpired {
		t.Fatalf("the card is %+v", st)
	}
}

// The question stands while the runtime is away: the card is read again from the transcript, once, and closes if it was
// answered in the terminal meanwhile.
func TestACodexQuestionOutlivesTheRuntime(t *testing.T) {
	r := codexRig(t, nil)
	r.codexTurn("start")
	r.pane.screen = codexAsk
	r.codexAsks()
	id := r.question().ID
	r.restart()
	r.open()
	r.settle(wire.StateWaitingQuestion)
	if qs := r.snap().Questions; len(qs) != 1 || qs[0].ID != id || qs[0].State.K != wire.GateStateOpen {
		t.Fatalf("after the restart: %+v", qs)
	}
	r.pane.screen = "• Working (3s • esc to interrupt)\n\n› \n"
	r.codexAnswered(`{"answers":{"go":{"answers":["Yes, go on"]}}}`)
	if st := r.question().State; st.K != wire.GateStateClosed || st.Reason != wire.ClosedInTerminal {
		t.Fatalf("the card is %+v", st)
	}
}

// Two questions stand at once (an agent and its subagent): the answer of one leaves the chat waiting on the other.
func TestTheSecondQuestionKeepsTheChatWaiting(t *testing.T) {
	r := newRig(t)
	r.open()
	r.settle(wire.StateReady)
	r.user("start")
	r.tick(time.Second)
	r.ask("toolu_q1")
	r.ask("toolu_q2")
	r.tick(time.Second)
	r.result("toolu_q1", "answered")
	r.tick(time.Second)
	if st := r.state(); st.K != wire.StateWaitingQuestion || st.QuestionID != "q:toolu_q2" {
		t.Fatalf("state %+v", st)
	}
	r.result("toolu_q2", "answered")
	r.tick(time.Second)
	if st := r.state(); st.K != wire.StateWorking {
		t.Fatalf("state %+v", st)
	}
}
