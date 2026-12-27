package dot

import (
	"context"
	"testing"
	"time"
)

// TestUnifiedRailsModelChainHierarchyAndPayer verifies HRN-2100:
// - System -> Org (allow/deny + budget cap) -> Person (reorders within allowed) -> Routine override
// - Strict payer isolation (never silently falling back across different payers)
func TestUnifiedRailsModelChainHierarchyAndPayer(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

	// Org denies claude and caps budget at $0.80.
	if _, err := s.SaveModelChainPolicy(ctx, "org", "org1", "admin1", ModelChainPolicy{
		DenyProviders: []string{"claude"},
		MaxUsdPerRun:  0.80,
	}); err != nil {
		t.Fatal(err)
	}

	// Person tries to put claude first, raise budget to $5.00, and mix an org payer step.
	if _, err := s.SaveModelChainPolicy(ctx, "person", "u1", "u1", ModelChainPolicy{
		Tiers: map[string][]ModelChainStep{
			"fast": {
				{Provider: "claude", Model: "sonnet", Payer: "personal"},
				{Provider: "codex", Model: "gpt-6.1-terra", Effort: "high", Payer: "personal"},
				{Provider: "antigravity", Model: "gemini-4-hydrogen-medium", Payer: "personal"},
				{Provider: "antigravity", Model: "gemini-4-neon-medium", Payer: "org"},
			},
		},
		MaxUsdPerRun: 5.0,
	}); err != nil {
		t.Fatal(err)
	}

	res := s.ResolveModelChain(ctx, "org1", "u1", "fast", nil)
	if res.MaxUsdPerRun != 0.80 {
		t.Fatalf("org budget cap must win over person cap, got %.2f", res.MaxUsdPerRun)
	}
	if len(res.Steps) != 2 {
		t.Fatalf("expected claude denied by org and org-payer step stripped by payer isolation; got %+v", res.Steps)
	}
	if res.Steps[0].Provider != "codex" || res.Steps[1].Provider != "antigravity" {
		t.Fatalf("expected person reorder within allowed (codex -> antigravity), got %+v", res.Steps)
	}

	if code, hint := ClassifyRunError("HTTP 429 rate limit exceeded"); code != "rate_limit" || hint == "" {
		t.Fatalf("unexpected classification: code=%q hint=%q", code, hint)
	}
}

// TestUnifiedRailsEvidenceRegistry verifies HRN-2101 & HRN-2102:
// - the hub keeps the reads of a run, the failed ones too
func TestUnifiedRailsEvidenceRegistry(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

	ev1, err := s.RecordRunEvidence(ctx, RunEvidence{
		ID:         "ev_graf_1",
		RunID:      "dr_ops_1",
		UserID:     "u1",
		SourceKind: "grafana",
		SourceURL:  "https://grafana.example.internal/d/pg-main",
		ToolName:   "query_prometheus",
		Status:     "ok",
		Summary:    "pg-main-data 96.4%",
	})
	if err != nil || ev1.ID != "ev_graf_1" {
		t.Fatalf("RecordRunEvidence ok failed: %+v err=%v", ev1, err)
	}
	_, err = s.RecordRunEvidence(ctx, RunEvidence{
		ID:         "ev_ph_fail",
		RunID:      "dr_ops_1",
		UserID:     "u1",
		SourceKind: "posthog",
		ToolName:   "exec",
		Status:     "timeout",
		Summary:    "503 timeout",
	})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := s.ListRunEvidence(ctx, "u1", "dr_ops_1")
	if err != nil || len(reg) != 2 {
		t.Fatalf("expected 2 evidence rows, got %d err=%v", len(reg), err)
	}
}
