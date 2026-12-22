package convo

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

const (
	agySession = "33333333-4444-5555-8666-777777777777"
	agyUser    = `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-20T15:10:00Z","content":"<USER_REQUEST>plan it</USER_REQUEST>"}`
	agyAsks    = `{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-20T15:11:00Z","content":"Pick one","tool_calls":[{"name":"ask_question","args":{"questions":"[{\"question\":\"Audience?\",\"options\":[\"VC\",\"Angel\"]}]"}}]}`
)

// agyChat is an Antigravity chat beside its bridge, with a turn under way.
type agyChat struct {
	*rig
	in   *fakeConfigInput
	path string
}

func newAgyChat(t *testing.T) *agyChat {
	t.Helper()
	a := &agyChat{rig: newRig(t), in: &fakeConfigInput{}}
	a.deps = func(d *Deps) { d.Input = a.in }
	a.rt = a.runtime()
	home := t.TempDir()
	t.Setenv("HOME", home)
	a.path = filepath.Join(home, ".gemini", "antigravity-cli", "brain", agySession, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(a.path), 0o700); err != nil {
		t.Fatal(err)
	}
	a.says(agyUser)
	a.rt.Import([]ImportTab{{ID: a.id, Session: "s1", Provider: wire.ProviderAntigravity, AgentSessionID: agySession, TranscriptPath: a.path}}, nil)
	a.hook("session-start")
	a.rt.InputReady(a.id)
	a.starts()
	return a
}

func (a *agyChat) says(line string) {
	a.t.Helper()
	f, err := os.OpenFile(a.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		a.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString(line + "\n"); err != nil {
		a.t.Fatal(err)
	}
}

func (a *agyChat) starts() {
	a.t.Helper()
	if err := a.rt.InputTurnStarted(a.id); err != nil {
		a.t.Fatal(err)
	}
}

func (a *agyChat) ends() {
	a.t.Helper()
	if err := a.rt.InputTurnEnded(a.id, false, ""); err != nil {
		a.t.Fatal(err)
	}
}

func (a *agyChat) waits() wire.Question {
	a.t.Helper()
	q := a.question()
	if st := a.state(); st.K != wire.StateWaitingQuestion || st.QuestionID != q.ID || q.State.K != wire.GateStateOpen {
		a.t.Fatalf("state %+v, card %+v", st, q.State)
	}
	return q
}

// The bridge tells the turn's end over its socket before the CLI has written the question to its transcript.
func TestAnAntigravityQuestionWrittenAfterTheTurnsEnd(t *testing.T) {
	a := newAgyChat(t)
	a.ends()
	if k := a.state().K; k != wire.StateReady {
		t.Fatalf("state %s", k)
	}
	a.says(agyAsks)
	a.tick(time.Second)
	a.waits()
}

// The answer is given in the bridge's terminal: the card closes and says so.
func TestAnAntigravityQuestionAnsweredInTheTerminal(t *testing.T) {
	for name, line := range map[string]string{
		"as a message": `{"step_index":2,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-20T15:12:00Z","content":"<USER_REQUEST>Angel</USER_REQUEST>"}`,
		"as a result":  `{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-20T15:12:00Z","content":"Duration: 1s\nA1: Angel"}`,
	} {
		a := newAgyChat(t)
		a.says(agyAsks)
		a.tick(time.Second)
		a.ends()
		a.waits()
		a.starts()
		a.says(line)
		a.tick(time.Second)
		if st := a.question().State; st.K != wire.GateStateClosed || st.Reason != wire.ClosedInTerminal {
			t.Errorf("%s: the card is %+v", name, st)
		}
		if k := a.state().K; k != wire.StateWorking {
			t.Errorf("%s: state %s", name, k)
		}
	}
}

// A message written in the chat past the card is the answer: Antigravity reads the next prompt as one.
func TestAMessageAnswersAnAntigravityQuestion(t *testing.T) {
	a := newAgyChat(t)
	a.says(agyAsks)
	a.tick(time.Second)
	a.ends()
	a.waits()
	a.send("m1", "Neither, a bank", wire.ModeQueue)
	a.tick(time.Second)
	if len(a.in.got) != 1 || a.in.got[0].Text != "Neither, a bank" {
		t.Fatalf("the bridge got %+v", a.in.got)
	}
	if st := a.question().State; st.K == wire.GateStateOpen {
		t.Fatalf("the card is %+v", st)
	}
}

// The turn has ended and the question stands when the runtime comes back: the chat waits for the answer still.
func TestAnAntigravityQuestionOutlivesTheRuntime(t *testing.T) {
	a := newAgyChat(t)
	a.says(agyAsks)
	a.tick(time.Second)
	a.ends()
	a.waits()
	a.rt.Stop()
	a.restart()
	a.rt.InputReady(a.id)
	a.ends()
	a.tick(time.Second)
	a.waits()
}

// An answer the machine refuses to send leaves the question open, not answered with nothing.
func TestARefusedAntigravityAnswerKeepsTheQuestion(t *testing.T) {
	a := newAgyChat(t)
	a.says(agyAsks)
	a.tick(time.Second)
	a.ends()
	q := a.waits()
	a.poke(func(c *conv) { c.d.TerminalOff = func() bool { return true } })
	words := "! make deploy"
	res := a.do(wire.AnswerCmd{OpID: "a1", ConversationID: a.id, QuestionID: q.ID, Answers: []wire.QuestionAnswer{{I: 0, Choices: []int{}, Text: &words}}})
	if res.R != wire.ResultRefused {
		t.Fatalf("%+v", res)
	}
	a.waits()
}

// The bridge tells again what waits for the person when the runtime comes back: the same call is one card.
func TestAnAntigravityAskOutlivesTheRuntime(t *testing.T) {
	a := newAgyChat(t)
	ask := PermissionAsk{Tool: "Bash", Input: json.RawMessage(`{"command":"make deploy"}`), Suggestions: json.RawMessage(`[{"type":"antigravity-always"}]`)}
	ctx, over := context.WithCancel(context.Background())
	first := a.permissionHook(ctx, ask)
	a.waitCards(1)
	over()
	answered(t, first)
	a.rt.Stop()
	a.restart()
	a.rt.InputReady(a.id)
	a.starts()
	again, cancel := context.WithCancel(context.Background())
	defer cancel()
	second := a.permissionHook(again, ask)
	for range 200 {
		if ps := a.snap().Permissions; len(ps) > 0 && len(ps[len(ps)-1].Options) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	var open []wire.Permission
	for _, p := range a.snap().Permissions {
		if p.State.K == wire.GateStateOpen {
			open = append(open, p)
		}
	}
	if len(open) != 1 {
		t.Fatalf("%d open cards for one ask: %+v", len(open), open)
	}
	if st := a.state(); st.K != wire.StateWaitingPermission || st.PermissionID != open[0].ID {
		t.Fatalf("state %+v", st)
	}
	if res := a.do(wire.DecideCmd{OpID: "d1", ConversationID: a.id, PermissionID: open[0].ID, OptionID: open[0].Options[0].ID}); res.R != wire.ResultAccepted {
		t.Fatalf("%+v", res)
	}
	if got := answered(t, second); !got.ok || got.reply.Behavior != "allow" {
		t.Fatalf("the bridge got %+v", got)
	}
}
