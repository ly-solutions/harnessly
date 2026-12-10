package dot

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// TestUnifiedRailsModelChainHierarchyPayerAndBreaker verifies HRN-2100:
// - System -> Org (allow/deny + budget cap) -> Person (reorders within allowed) -> Routine override
// - Strict payer isolation (never silently falling back across different payers)
// - Shared DB circuit-breaker skips open providers in cooldown and restores on success
// - ShouldFallbackError strictly limits fallback to provider_* failures.
func TestUnifiedRailsModelChainHierarchyPayerAndBreaker(t *testing.T) {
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

	// Trip DB circuit-breaker for personal:u1 codex -> codex skipped, antigravity becomes #1.
	if err := s.RecordProviderFailure(ctx, "personal:u1", "codex", "quota", 900); err != nil {
		t.Fatal(err)
	}
	resAfterTrip := s.ResolveModelChain(ctx, "org1", "u1", "fast", nil)
	if len(resAfterTrip.Steps) != 1 || resAfterTrip.Steps[0].Provider != "antigravity" || len(resAfterTrip.Skipped) != 1 {
		t.Fatalf("expected codex skipped by open DB breaker, got steps=%+v skipped=%+v", resAfterTrip.Steps, resAfterTrip.Skipped)
	}

	// Recovery closes breaker.
	if err := s.RecordProviderSuccess(ctx, "personal:u1", "codex"); err != nil {
		t.Fatal(err)
	}
	resRecovered := s.ResolveModelChain(ctx, "org1", "u1", "fast", nil)
	if len(resRecovered.Steps) != 2 || resRecovered.Steps[0].Provider != "codex" {
		t.Fatalf("expected codex restored after success, got %+v", resRecovered.Steps)
	}

	// Strict fallback error policy: provider_* = true, task/schema/mid-run timeout = false.
	if !ShouldFallbackError("quota", true) || !ShouldFallbackError("rate_limit", true) || !ShouldFallbackError("5xx", false) {
		t.Fatalf("expected provider errors to trigger fallback")
	}
	if !ShouldFallbackError("timeout", false) {
		t.Fatalf("expected zero-output timeout to trigger fallback")
	}
	if ShouldFallbackError("timeout", true) || ShouldFallbackError("schema_invalid", false) || ShouldFallbackError("tool_error", false) {
		t.Fatalf("task errors and mid-run timeouts must NOT trigger provider fallback")
	}
	if code, hint := ClassifyRunError("HTTP 429 rate limit exceeded"); code != "rate_limit" || hint == "" {
		t.Fatalf("unexpected classification: code=%q hint=%q", code, hint)
	}
}

// TestUnifiedRailsEvidenceRegistryAndEnvelopeValidation verifies HRN-2101 & HRN-2102:
// - Hub Evidence Registry blocks fabricated evidenceRef IDs
// - Strict tech_ops_digest rejects status=ok with empty dataGaps when a trusted source failed
// - WatcherSlotKey produces identical UTC slot keys across timezones
// - RoutineStyleCatalog exposes all 10 curated styles.
func TestUnifiedRailsEvidenceRegistryAndEnvelopeValidation(t *testing.T) {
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

	// Fabricated evidenceRef + hidden failed read MUST be rejected.
	badEnv := RoutineEnvelope{
		SchemaKind:   "tech_ops_digest",
		Status:       "ok",
		Summary:      "Всё штатно",
		Wake:         true,
		EvidenceRefs: []string{"ev_fake_invented"},
	}
	probs := ValidateRoutineEnvelope(badEnv, "tech_ops_digest", reg)
	if len(probs) < 2 {
		t.Fatalf("expected >=2 validation errors (fabricated ref + hidden dataGap), got %v", probs)
	}

	// Valid envelope with verified evidenceRef, explicit dataGap, and linked HTML artifact passes cleanly.
	goodEnv := RoutineEnvelope{
		SchemaKind:   "tech_ops_digest",
		Status:       "partial",
		Summary:      "pg-main-data 96.4% (критично); PostHog недоступен (503).",
		Wake:         true,
		EvidenceRefs: []string{"ev_graf_1", "ev_ph_fail"},
		DataGaps:     []string{"PostHog 503 timeout"},
		Artifacts:    []EnvelopeArtifact{{Kind: "html", Ref: "art_ops_1", Title: "Ops Digest"}},
		Data:         json.RawMessage(`{"incidents":1}`),
	}
	if probs := ValidateRoutineEnvelope(goodEnv, "tech_ops_digest", reg); len(probs) != 0 {
		t.Fatalf("expected valid envelope, got problems: %v", probs)
	}

	// DST-safe UTC slot key matches regardless of local timezone representation.
	msk := time.FixedZone("MSK", 3*3600)
	utc := time.Date(2026, 12, 9, 6, 0, 42, 0, time.UTC)
	if WatcherSlotKey("w_1", utc) != WatcherSlotKey("w_1", utc.In(msk)) {
		t.Fatalf("slot keys diverged across timezones")
	}

	// All 10 routine styles must be present in catalog.
	styles := RoutineStyleCatalog()
	if len(styles) != 10 {
		t.Fatalf("expected 10 routine styles, got %d", len(styles))
	}
}
