package store

import (
	"context"
	"testing"
)

func TestPromptSuggestionsSQLite(t *testing.T)   { exercisePromptSuggestions(t, openTest(t)) }
func TestPromptSuggestionsPostgres(t *testing.T) { exercisePromptSuggestions(t, openPostgres(t)) }

func exercisePromptSuggestions(t *testing.T, db *DB) {
	ctx := context.Background()
	s := db.S()

	if _, err := db.Exec(ctx, `INSERT INTO users (id, email, name, created_at) VALUES ('alice', 'alice@example.com', 'Alice', 1), ('bob', 'bob@example.com', 'Bob', 2)`); err != nil {
		t.Fatalf("seed users: %v", err)
	}

	conf := 0.82
	if err := s.UpsertPromptSuggestion(ctx, PromptSuggestion{
		ID:             "ps-1",
		UserID:         "alice",
		MachineID:      "m-1",
		ConversationID: "conv-1",
		TurnID:         "turn-1",
		Surface:        PromptSurfaceChatReply,
		Source:         "small_model",
		Provider:       "codex",
		SuggestedText:  "прогони тесты и запушь",
		Confidence:     &conf,
		SafetyClass:    "local_edit",
		GeneratedAt:    1000,
		CreatedAt:      1000,
		UpdatedAt:      1000,
	}); err != nil {
		t.Fatalf("insert ps-1: %v", err)
	}

	// Bob cannot overwrite Alice's row even with the same ID.
	if err := s.UpsertPromptSuggestion(ctx, PromptSuggestion{
		ID:          "ps-1",
		UserID:      "bob",
		Outcome:     PromptOutcomeDismissedEsc,
		ActualText:  "hijack",
		GeneratedAt: 1000,
		CreatedAt:   1000,
		UpdatedAt:   1200,
	}); err != nil {
		t.Fatalf("bob upsert: %v", err)
	}

	// Alice resolves her suggestion as accepted_edited.
	edit := 0.25
	if err := s.UpsertPromptSuggestion(ctx, PromptSuggestion{
		ID:             "ps-1",
		UserID:         "alice",
		Outcome:        PromptOutcomeAcceptedEdited,
		ActualText:     "прогони тесты и запушь в main",
		EditRatio:      &edit,
		DwellMs:        1500,
		TimeToActionMs: 1400,
		ShownAt:        1100,
		ResolvedAt:     2500,
		GeneratedAt:    1000,
		CreatedAt:      1000,
		UpdatedAt:      2500,
	}); err != nil {
		t.Fatalf("resolve ps-1: %v", err)
	}

	// Add a dismissed new_chat suggestion with source_ref and a skipped one.
	if err := s.UpsertPromptSuggestion(ctx, PromptSuggestion{
		ID:            "ps-2",
		UserID:        "alice",
		Surface:       PromptSurfaceNewChat,
		Source:        "metis_case",
		SourceRef:     "case-42",
		SuggestedText: "Ответь Глебу по релизу",
		Outcome:       PromptOutcomeDismissedEsc,
		DwellMs:       900,
		ShownAt:       3000,
		ResolvedAt:    3900,
		GeneratedAt:   2900,
		CreatedAt:     2900,
		UpdatedAt:     3900,
	}); err != nil {
		t.Fatalf("insert ps-2: %v", err)
	}
	if err := s.UpsertPromptSuggestion(ctx, PromptSuggestion{
		ID:          "ps-3",
		UserID:      "alice",
		Surface:     PromptSurfaceChatReply,
		SkipReason:  "suppressed_done",
		Outcome:     PromptOutcomeSuppressedDone,
		GeneratedAt: 4000,
		CreatedAt:   4000,
		UpdatedAt:   4000,
	}); err != nil {
		t.Fatalf("insert ps-3: %v", err)
	}

	rows, err := s.ListPromptSuggestions(ctx, "alice", "conv-1", "", 0, 10)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != 1 || rows[0].Outcome != PromptOutcomeAcceptedEdited || rows[0].ActualText != "прогони тесты и запушь в main" {
		t.Fatalf("unexpected alice rows: %+v", rows)
	}
	bobRows, err := s.ListPromptSuggestions(ctx, "bob", "", "", 0, 10)
	if err != nil {
		t.Fatalf("list bob: %v", err)
	}
	if len(bobRows) != 0 {
		t.Fatalf("expected bob isolation, got %+v", bobRows)
	}

	refs, err := s.RecentSettledPromptRefs(ctx, "alice", 0)
	if err != nil {
		t.Fatalf("refs: %v", err)
	}
	if refs["case-42"] != PromptOutcomeDismissedEsc {
		t.Fatalf("expected case-42 dismissed, got %+v", refs)
	}

	stats, err := s.PromptSuggestionStatsFor(ctx, "alice", 0)
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if stats.Total != 3 || stats.Impressed != 2 || stats.AcceptedEdited != 1 || stats.DismissedEsc != 1 || stats.SuppressedDone != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	if stats.AcceptanceRate != 0.5 || stats.DismissRate != 0.5 {
		t.Fatalf("unexpected rates: accept=%v dismiss=%v", stats.AcceptanceRate, stats.DismissRate)
	}
	if stats.SkipReasons["suppressed_done"] != 1 {
		t.Fatalf("expected suppressed_done skip reason, got %+v", stats.SkipReasons)
	}
}
