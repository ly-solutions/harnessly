package dot

import (
	"context"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func TestCalibratePromptThreshold(t *testing.T) {
	if got := CalibratePromptThreshold(store.PromptSuggestionStats{Impressed: 5, DismissRate: 0.8}); got != defaultPromptConfidence {
		t.Fatalf("too few samples should keep default: got %v", got)
	}
	if got := CalibratePromptThreshold(store.PromptSuggestionStats{Impressed: 25, AcceptanceRate: 0.55, DismissRate: 0.08}); got >= defaultPromptConfidence {
		t.Fatalf("high acceptance should lower threshold: got %v", got)
	}
	if got := CalibratePromptThreshold(store.PromptSuggestionStats{Impressed: 25, AcceptanceRate: 0.10, DismissRate: 0.35}); got <= defaultPromptConfidence {
		t.Fatalf("high dismiss should raise threshold: got %v", got)
	}
}

func TestSourceAffinityAndPreferenceSummary(t *testing.T) {
	ctx := context.Background()
	svc, _, _, _ := setupDot(t)
	db := svc.d.DB.S()

	entries := []store.PromptSuggestion{
		{ID: "a1", UserID: "u1", Source: "metis_case", SuggestedText: "проверь MR", ActualText: "проверь MR и запусти тесты", Outcome: store.PromptOutcomeAcceptedEdited, DwellMs: 1200, GeneratedAt: 1000, CreatedAt: 1000, UpdatedAt: 1000},
		{ID: "a2", UserID: "u1", Source: "metis_case", SuggestedText: "ответь Глебу", Outcome: store.PromptOutcomeAcceptedExact, DwellMs: 1100, GeneratedAt: 2000, CreatedAt: 2000, UpdatedAt: 2000},
		{ID: "a3", UserID: "u1", Source: "metis_case", SuggestedText: "посмотри пайп", Outcome: store.PromptOutcomeAcceptedExact, DwellMs: 1000, GeneratedAt: 3000, CreatedAt: 3000, UpdatedAt: 3000},
		{ID: "b1", UserID: "u1", Source: "small_model", SuggestedText: "поясни логи", ActualText: "перезапусти джобу", Outcome: store.PromptOutcomeDismissedEsc, DwellMs: 900, GeneratedAt: 4000, CreatedAt: 4000, UpdatedAt: 4000},
		{ID: "b2", UserID: "u1", Source: "small_model", SuggestedText: "напиши дока", Outcome: store.PromptOutcomeDismissedEsc, DwellMs: 900, GeneratedAt: 5000, CreatedAt: 5000, UpdatedAt: 5000},
		{ID: "b3", UserID: "u1", Source: "small_model", SuggestedText: "обнови readme", Outcome: store.PromptOutcomeDismissedEsc, DwellMs: 900, GeneratedAt: 6000, CreatedAt: 6000, UpdatedAt: 6000},
		{ID: "o1", UserID: "u1", Source: "small_model", SuggestedText: "сделай коммит", ActualText: "почини падающий e2e", Outcome: store.PromptOutcomeOverridden, DwellMs: 1500, GeneratedAt: 7000, CreatedAt: 7000, UpdatedAt: 7000},
	}
	for _, e := range entries {
		if err := db.UpsertPromptSuggestion(ctx, e); err != nil {
			t.Fatalf("upsert %s: %v", e.ID, err)
		}
	}

	aff, err := SourceAffinity(ctx, db, "u1", 0)
	if err != nil {
		t.Fatalf("affinity: %v", err)
	}
	if aff["metis_case"] <= 0 {
		t.Fatalf("expected positive affinity for metis_case, got %v", aff["metis_case"])
	}
	if aff["small_model"] >= 0 {
		t.Fatalf("expected negative affinity for small_model, got %v", aff["small_model"])
	}

	summary, err := BuildPreferenceSummary(ctx, db, "u1", 0)
	if err != nil {
		t.Fatalf("summary: %v", err)
	}
	if summary == "" || strings.Contains(summary, "проверь MR") || strings.Contains(summary, "почини падающий") {
		t.Fatal("expected aggregate preferences without chat contents")
	}
}

func TestTargetPromptDoesNotExposeSensitiveCaseData(t *testing.T) {
	for _, bad := range []string{
		"private@example.com", "https://example.com/secret", "token=synthetic-fixture",
		"unsafe\u202edirection", strings.Repeat("x ", 130) + "password: fixture",
	} {
		if got := buildTargetPrompt("Check", "Issue", bad); got != "" {
			t.Fatal("sensitive case detail became a suggestion")
		}
	}
	if got := buildTargetPrompt("Check", "Issue", "Issue"); got != "Check: Issue" {
		t.Fatalf("expected one copy of the title, got %q", got)
	}
}
