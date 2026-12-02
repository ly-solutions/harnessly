package automations

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// A routine that continues a chat.
func continuing(t *testing.T, s *Service) Rule {
	t.Helper()
	r, ok, err := s.addRule(context.Background(), Rule{OwnerID: "u1", Name: "Выкат ветки", Trigger: Trigger{Source: "alert"},
		PromptTemplate: "проверь, что выкат сошёлся", Enabled: true,
		Routine: &Routine{ChatID: "conv-7", Context: ContextContinue, Machine: "m1"}})
	if err != nil || !ok {
		t.Fatalf("addRule: %v %v", ok, err)
	}
	return r
}

func TestContinueRoutineNeedsItsChat(t *testing.T) {
	if err := checkRoutine(&Routine{Context: ContextContinue}); err == nil {
		t.Fatal("continue without a chat was taken")
	}
	if err := checkRoutine(&Routine{Context: "elsewhere"}); err == nil {
		t.Fatal("an unknown context was taken")
	}
	rt := &Routine{Context: ContextNew}
	if err := checkRoutine(rt); err != nil || rt.Context != "" {
		t.Fatalf("new: %v %q", err, rt.Context)
	}
}

func TestContinueRoutineRunGoesIntoItsChat(t *testing.T) {
	s, links, _ := dispatcher(t)
	ctx := context.Background()
	r := continuing(t, s)
	out, err := s.queueRun(ctx, r, "manual:1", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	links.online["m1"] = true
	if !s.Dispatch(ctx) {
		t.Fatal("not dispatched")
	}
	if len(links.ops) != 1 || links.ops[0] != hubproto.OpConversationsSend {
		t.Fatalf("op: %v", links.ops)
	}
	p := links.params[0].(map[string]any)
	if p["conversationId"] != "conv-7" || p["runId"] != out.RunID || p["resultToken"] == "" {
		t.Fatalf("params: %v", p)
	}
	prompt := p["prompt"].(string)
	if !strings.Contains(prompt, `. "`+hubproto.RunEnvMark+`" && curl`) || !strings.Contains(prompt, "в этом чате") {
		t.Fatalf("prompt does not source the run's file or say it is this chat:\n%s", prompt)
	}
	if _, has := p["model"]; has {
		t.Fatal("a run into a chat changes the chat's model")
	}
}

func TestNewRoutinePromptKeepsTheTokenInItsVariable(t *testing.T) {
	s, _, _ := dispatcher(t)
	r := Rule{Name: "d", PromptTemplate: "x", Routine: &Routine{}}
	prompt := s.buildRoutinePrompt(r, Run{ID: "r1"}, "")
	if strings.Contains(prompt, hubproto.RunEnvMark) || !strings.Contains(prompt, "$HARNESS_AUTOMATION_RESULT_TOKEN") {
		t.Fatalf("prompt:\n%s", prompt)
	}
}

func TestContinueRoutineWaitsForTheChatsMachine(t *testing.T) {
	s, links, _ := dispatcher(t)
	ctx := context.Background()
	r := continuing(t, s)
	links.online["m-on"] = true
	if _, err := s.machineFor(ctx, r); err == nil {
		t.Fatal("a run into the chat went to another machine")
	}
	links.online["m1"] = true
	if got, err := s.machineFor(ctx, r); err != nil || got != "m1" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestContinueRoutinePausesWhenItsChatIsGone(t *testing.T) {
	s, links, _ := dispatcher(t)
	ctx := context.Background()
	r := continuing(t, s)
	out, err := s.queueRun(ctx, r, "manual:1", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	links.online["m1"] = true
	links.fail = httpx.New(404, "not_found", "Машина не нашла такую операцию").With("agentError", hubproto.SendChatGone)
	if s.Dispatch(ctx) {
		t.Fatal("dispatched")
	}
	run := statusOf(t, s, out.RunID)
	if run.Status != "failed" || run.Outcome != OutcomeFailed {
		t.Fatalf("run: %s %s", run.Status, run.Outcome)
	}
	got, err := s.ruleByID(ctx, r.ID)
	if err != nil || got.Enabled || !strings.Contains(got.PausedReason, "удалён") {
		t.Fatalf("rule: on=%v reason=%q %v", got.Enabled, got.PausedReason, err)
	}
	// The sweep does not count it a second time.
	s.sweepRoutines(ctx)
	if got, _ := s.ruleByID(ctx, r.ID); got.FailStreak != 0 {
		t.Fatalf("streak %d", got.FailStreak)
	}
}

func TestRunByHandKeepsAContinueRoutineOnItsChatsMachine(t *testing.T) {
	s, links, _ := dispatcher(t)
	ctx := context.Background()
	r := continuing(t, s)
	links.online["m1"], links.online["m-on"] = true, true
	if _, err := s.MachineCall(ctx, "u1", "u1@example.com", "m-on", hubproto.RoutinesCall{Op: "run", ID: r.ID}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.ruleByID(ctx, r.ID)
	if got.Routine.Machine != "m1" {
		t.Fatalf("machine moved to %q", got.Routine.Machine)
	}
}
