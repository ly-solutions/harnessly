package dot

import (
	"context"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

type mapGate map[string]bool

func (g mapGate) On(_ context.Context, feature, person, _ string) bool {
	return g[feature+"|"+strings.ToLower(person)]
}

func TestCodeWorkSwitchEnablesFullModeOnlyForOptedInUser(t *testing.T) {
	s, links, _, _ := setupDot(t)
	links.online["m1"] = true
	ctx := context.Background()

	// Create a second user without the switch.
	if err := s.d.DB.S().CreateUser(ctx, &store.User{ID: "u2", Email: "other@example.com", Name: "Other"}); err != nil {
		t.Fatal(err)
	}
	if err := s.d.DB.S().CreateMachine(ctx, &store.Machine{ID: "m2", KeyPub: "pk-m2", CreatedBy: "u2"}); err != nil {
		t.Fatal(err)
	}
	links.online["m2"] = true

	var u1Email string
	if err := s.d.DB.QueryRow(ctx, `SELECT email FROM users WHERE id = 'u1'`).Scan(&u1Email); err != nil {
		t.Fatal(err)
	}
	s.d.Gate = mapGate{
		Switch + "|" + strings.ToLower(u1Email):         true,
		SwitchCodeWork + "|" + strings.ToLower(u1Email): true,
		Switch + "|other@example.com":                   true,
	}

	// u1 gets SafetyFull and full implementation prompt.
	if _, _, err := s.startTaskRunner(ctx, "u1", Message{Body: "Фикс бага"}, `{"key":"HRN-2063"}`); err != nil {
		t.Fatalf("u1 startTaskRunner: %v", err)
	}
	if len(links.calls) == 0 {
		t.Fatal("expected conversations.start call for u1")
	}
	u1Call := links.calls[len(links.calls)-1]
	if u1Call["safetyMode"] != SafetyFull {
		t.Fatalf("u1 safetyMode = %v, want %s", u1Call["safetyMode"], SafetyFull)
	}
	if p, _ := u1Call["prompt"].(string); !strings.Contains(p, "Режим «Метис пишет код» включён") {
		t.Fatalf("u1 prompt missing enabled text: %s", p)
	}
	if wPrompt := s.RenderWorkerPrompt(WorkerRun{UserID: "u1", TriggerKind: TriggerUserReply}, s.d.Now(), ""); !strings.Contains(wPrompt, "Режим «Метис пишет код» включён") {
		t.Fatalf("u1 worker prompt should reflect enabled code work")
	}

	// u2 stays in SafetyReadOnlyDraft.
	if _, _, err := s.startTaskRunner(ctx, "u2", Message{Body: "Фикс бага"}, `{"key":"HRN-2064"}`); err != nil {
		t.Fatalf("u2 startTaskRunner: %v", err)
	}
	u2Call := links.calls[len(links.calls)-1]
	if u2Call["safetyMode"] != SafetyReadOnlyDraft {
		t.Fatalf("u2 safetyMode = %v, want %s", u2Call["safetyMode"], SafetyReadOnlyDraft)
	}
	if p, _ := u2Call["prompt"].(string); !strings.Contains(p, "Режим «Метис пишет код» выключен") {
		t.Fatalf("u2 prompt missing disabled text: %s", p)
	}
}

func TestEnrichTaskWorkActionPreservesExplicitAutoStartWithOtherActions(t *testing.T) {
	rep := WorkerReport{
		AutoStartTask: true,
		Body:          "Взял в работу HRN-2063: включить свитч",
		Actions:       []ActionButton{{ID: "open", Label: "Открыть", Kind: "open"}},
		WatchUpserts:  []WatchUpsertSpec{{Kind: KindCase, Title: "HRN-2063: свитч", ExternalRef: "HRN-2063"}},
	}
	enrichTaskWorkAction(&rep, `{"type":"chat.message","ext":"msg:1"}`)
	if len(rep.Actions) < 2 || rep.Actions[0].Kind != "start_task" {
		t.Fatalf("expected explicit AutoStartTask to prepend start_task button, got %+v", rep.Actions)
	}
}

func TestAutoStartAllowsOwnTaskWithAgentConsentTag(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	var email string
	if err := s.d.DB.QueryRow(ctx, `SELECT email FROM users WHERE id = 'u1'`).Scan(&email); err != nil {
		t.Fatal(err)
	}
	withoutTag := WorkerRun{
		UserID: "u1", TriggerKind: TriggerDelta,
		PromptContext: `{"type":"feed.item","ext":"issue.created:HRN-900","actor":"` + email + `","facts":{"tags":"backend"}}`,
	}
	if why := s.autoStartRefusal(ctx, withoutTag); why == "" {
		t.Fatal("own task without agent tag must be refused")
	}
	withTag := WorkerRun{
		UserID: "u1", TriggerKind: TriggerDelta,
		PromptContext: `{"type":"feed.item","ext":"issue.created:HRN-901","actor":"` + email + `","facts":{"tags":"backend, agent"}}`,
	}
	if why := s.autoStartRefusal(ctx, withTag); why != "" {
		t.Fatalf("own task with agent tag should be allowed, got refusal: %q", why)
	}
}
