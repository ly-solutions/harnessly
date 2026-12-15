package dot

import (
	"context"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func TestWorkerRulesFollowTheActualPrompt(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	if err := s.d.DB.S().CreateUser(ctx, &store.User{ID: "u2", Email: "other@example.com", Name: "Other"}); err != nil {
		t.Fatal(err)
	}
	if s.CurrentWorkerRules(ctx, "") != nil || New(Deps{}).CurrentWorkerRules(ctx, "u1") != nil {
		t.Fatal("a missing profile should have no report")
	}
	u, err := s.d.DB.S().UserByID(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	who := "|" + strings.ToLower(u.Email)
	run := WorkerRun{ID: "r1", UserID: "u1", TriggerKind: TriggerDelta, SafetyMode: SafetyReadOnlyDraft, PromptContext: `{"eventId":"e1","stage":"work"}`}
	for bits := range 8 {
		s.d.Gate = mapGate{
			SwitchCodeWork + who: bits&1 != 0, SwitchPromises + who: bits&2 != 0, SwitchIncidents + who: bits&4 != 0,
		}
		rules := s.CurrentWorkerRules(ctx, "u1")
		prompt := s.RenderWorkerPrompt(run, mskAt(2026, 12, 11, 23, 3), "")
		if rules == nil || rules.CodeWork != (bits&1 != 0) || rules.Promises != (bits&3 == 3) || rules.Incidents != (bits&5 == 5) ||
			rules.Promises != strings.Contains(prompt, strings.TrimSpace(promiseRule)) || rules.Incidents != strings.Contains(prompt, strings.TrimSpace(incidentRule)) {
			t.Errorf("mask %d: effective rules %+v disagree with the prompt", bits, rules)
		}
		if other := s.CurrentWorkerRules(ctx, "u2"); other == nil || other.CodeWork || other.Promises || other.Incidents {
			t.Errorf("mask %d: other profile changed", bits)
		}
	}
}
