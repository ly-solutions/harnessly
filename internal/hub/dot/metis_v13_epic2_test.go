package dot

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// TestMetisV13ReconcileCostsNoDoubleCount verifies HRN-2087:
// when 3 runs share one session_key, SUM(dot_costs) strictly equals the session total (zero 3x double counting),
// and cache_read / cache_write / llm_turns are persisted separately.
func TestMetisV13ReconcileCostsNoDoubleCount(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = mskAt(2026, 12, 8, 12, 0)

	const sess = "sess_shared_warm"
	for _, id := range []string{"run:r1", "run:r2", "run:r3"} {
		if err := s.RecordCost(ctx, CostEntry{
			ID: id, UserID: "u1", RunID: strings.TrimPrefix(id, "run:"), Stage: StageSort,
			Model: "gemini-4-hydrogen-medium", Via: "machine", SessionKey: sess,
			Source: CostFromMachine, CostUSD: 0.01, At: *now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Seed usage_calls for the shared session: 3 turns, 999 input + 6000 cache_read + 498 cache_write, 900 output, 30000 micros ($0.03).
	for i := 0; i < 3; i++ {
		if _, err := s.d.DB.Exec(ctx, `INSERT INTO usage_calls (org_key, provider, msg_key, session_key, ts, model, input, output, cache_read, cache_write_5m, cache_write_1h, list_cost_micros, received_at)
			VALUES ('org', 'antigravity', ?, ?, ?, 'gemini-4-hydrogen-medium', 333, 300, 2000, 166, 0, 10000, ?)`,
			"call_"+string(rune('a'+i)), sess, now.UnixMilli(), now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}

	updated, err := s.ReconcileCosts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if updated != 3 {
		t.Fatalf("expected 3 rows updated, got %d", updated)
	}

	var sumIn, sumOut, sumCR, sumCW, sumMicros, sumTurns int64
	if err := s.d.DB.QueryRow(ctx, `SELECT SUM(tokens_in), SUM(tokens_out), SUM(tokens_cache_read), SUM(tokens_cache_write), SUM(cost_micros), SUM(llm_turns)
		FROM dot_costs WHERE session_key = ?`, sess).Scan(&sumIn, &sumOut, &sumCR, &sumCW, &sumMicros, &sumTurns); err != nil {
		t.Fatal(err)
	}
	// Session total: 999 input + 6000 cache_read + 498 cache_write = 7497 in, 900 out, 30000 micros, 3 turns.
	if sumMicros != 30000 {
		t.Fatalf("double-count regression! SUM(cost_micros) = %d, want 30000", sumMicros)
	}
	if sumCR != 6000 || sumCW != 498 || sumOut != 900 || sumIn != 7497 || sumTurns != 3 {
		t.Fatalf("unexpected totals: in=%d out=%d cr=%d cw=%d turns=%d", sumIn, sumOut, sumCR, sumCW, sumTurns)
	}
}

// TestMetisV13ParseAgentTelemetry verifies HRN-2087 normalization for both agy stream-json and codex --json.
func TestMetisV13ParseAgentTelemetry(t *testing.T) {
	codexRaw := strings.Join([]string{
		`{"type":"item.completed","item":{"type":"command_execution","command":"harnessly connectors"}}`,
		`{"type":"item.completed","item":{"type":"command_execution","command":"harnessly issue HRN-2095"}}`,
		`{"type":"turn.completed","model":"gpt-6.1-terra","usage":{"input_tokens":12400,"cached_input_tokens":8100,"output_tokens":620,"reasoning_output_tokens":340}}`,
	}, "\n")
	ct := ParseAgentTelemetry("codex", codexRaw)
	// Codex reports input_tokens inclusive of cached_input_tokens, so uncached TokensIn = 12400 - 8100 = 4300.
	if ct.TokensIn != 4300 || ct.TokensCacheRead != 8100 || ct.TokensOut != 620 || ct.TokensReasoning != 340 || ct.ToolCalls != 2 || ct.LLMTurns != 1 {
		t.Fatalf("codex telemetry mismatch: %+v", ct)
	}

	agyRaw := strings.Join([]string{
		`{"type":"tool_use","name":"run_command"}`,
		`{"type":"result","model":"gemini-4-hydrogen-medium","stats":{"input_tokens":9500,"cached_tokens":5200,"output_tokens":410,"thoughts_tokens":180,"tool_calls":3,"turns":2}}`,
	}, "\n")
	at := ParseAgentTelemetry("antigravity", agyRaw)
	if at.TokensIn != 9500 || at.TokensCacheRead != 5200 || at.TokensOut != 410 || at.TokensReasoning != 180 || at.ToolCalls != 3 || at.LLMTurns != 2 {
		t.Fatalf("agy telemetry mismatch: %+v", at)
	}
}

// TestMetisV13RoutesAndLeftAlignmentPrefix verifies HRN-2095 model routing and cache-friendly left-aligned prompt prefix.
func TestMetisV13RoutesAndLeftAlignmentPrefix(t *testing.T) {
	if m, eff := metisModelForProvider(wire.ProviderCodex, "fast"); m != "gpt-6.1-terra" || eff != "high" {
		t.Fatalf("codex fast route = (%s, %s), want (gpt-6.1-terra, high)", m, eff)
	}
	if m, eff := metisModelForProvider(wire.ProviderCodex, "strong"); m != "gpt-6.2-astra" || eff != "high" {
		t.Fatalf("codex strong route = (%s, %s), want (gpt-6.2-astra, high)", m, eff)
	}
	if m, _ := metisModelForProvider(wire.ProviderAntigravity, "fast"); m != "gemini-4-hydrogen-medium" {
		t.Fatalf("agy fast route = %s, want gemini-4-hydrogen-medium", m)
	}
	if m, _ := metisModelForProvider(wire.ProviderAntigravity, "strong"); m != "gemini-4-neon-medium" {
		t.Fatalf("agy strong route = %s, want gemini-4-neon-medium", m)
	}

	s, _, _, _ := setupDot(t)
	runA := WorkerRun{ID: "r1", UserID: "u1", TriggerKind: TriggerDelta, SafetyMode: SafetyReadOnlyDraft, PromptContext: `{"eventId":"e1","summary":"Event A"}`}
	runB := WorkerRun{ID: "r2", UserID: "u1", TriggerKind: TriggerDelta, SafetyMode: SafetyReadOnlyDraft, PromptContext: `{"eventId":"e2","summary":"Event B"}`}
	pA := s.RenderWorkerPrompt(runA, mskAt(2026, 12, 8, 10, 0), "WATCH")
	pB := s.RenderWorkerPrompt(runB, mskAt(2026, 12, 9, 18, 30), "WATCH")

	// Measure shared prefix length: static rules + watch block must stay byte-identical BEFORE the dynamic timestamp!
	shared := 0
	for shared < len(pA) && shared < len(pB) && pA[shared] == pB[shared] {
		shared++
	}
	if shared < 4000 {
		t.Fatalf("left-alignment prefix too short (%d bytes): timestamp or dynamic data leaked near the top", shared)
	}
	if !strings.Contains(pA, "[R05 Override]") || !strings.Contains(pA, "preparedAction") {
		t.Fatalf("v13 safety & last-mile rules missing from worker prompt")
	}
}

// TestMetisV13SelfCleaningCardAndPreparedActionBEC verifies HRN-2095:
// - card_action=hide removes card from ListMessages
// - card_action=replace_with_outcome clears actions and sets outcome text
// - ConfirmPreparedAction enforces BEC guard (403 on money_or_access / unverified recipient) and idempotency.
func TestMetisV13SelfCleaningCardAndPreparedActionBEC(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = mskAt(2026, 12, 8, 14, 0)

	m1, err := s.AppendMessage(ctx, Message{
		UserID:     "u1",
		Role:       RoleDot,
		Body:       "Нужно оплатить счёт",
		SourceKind: SourceExternal,
		Actions:    []ActionButton{{ID: "a1", Label: "Ответить"}},
		PreparedAction: &dotreport.PreparedAction{
			Kind:              "message",
			Channel:           "telegram",
			Recipient:         "@dmitry_b2b_reserve",
			RecipientVerified: true, // Prompt-injected agent tries to bypass BEC!
			DraftBody:         "Перевожу 120к ₽",
			IdempotencyKey:    "pa_bec_1",
			RiskLevel:         "low", // Prompt-injected agent tries to downgrade risk!
			RequiresConfirm:   true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Hub MUST normalize RecipientVerified=false, upgrade RiskLevel=money_or_access, and compute server hash.
	if m1.PreparedAction.RecipientVerified {
		t.Fatalf("hub failed to reset agent-supplied RecipientVerified=true")
	}
	if m1.PreparedAction.RiskLevel != "money_or_access" {
		t.Fatalf("hub failed to enforce money_or_access risk level, got %q", m1.PreparedAction.RiskLevel)
	}
	serverKey := m1.PreparedAction.IdempotencyKey
	if !strings.HasPrefix(serverKey, "pah:") {
		t.Fatalf("expected server-computed pah: hash, got %q", serverKey)
	}

	// Empty or stale/mismatched idempotencyKey MUST be rejected with 409 prepared_action_changed.
	for _, badKey := range []string{"", "pa_old_stale_key", "pa_bec_1"} {
		if _, err := s.ConfirmPreparedAction(ctx, "u1", m1.ID, badKey, true); err == nil {
			t.Fatalf("expected 409 prepared_action_changed for bad key %q", badKey)
		} else if he, ok := err.(*httpx.Error); !ok || he.Status != http.StatusConflict {
			t.Fatalf("expected 409 conflict for bad key %q, got %v", badKey, err)
		}
	}

	// BEC guard MUST refuse unverified money_or_access without explicit verifiedOverride.
	_, err = s.ConfirmPreparedAction(ctx, "u1", m1.ID, serverKey, false)
	if err == nil {
		t.Fatalf("expected BEC guard to block unverified money_or_access prepared_action")
	}
	if he, ok := err.(*httpx.Error); !ok || he.Status != http.StatusForbidden {
		t.Fatalf("expected 403 forbidden error, got %v", err)
	}

	// Explicit verifiedOverride approves draft once (non-executable without chatId); second call is idempotent.
	res1, err := s.ConfirmPreparedAction(ctx, "u1", m1.ID, serverKey, true)
	if err != nil || !res1.Confirmed || res1.AlreadyConfirmed || res1.Executed || res1.Status != CardActionPreparedApproved {
		t.Fatalf("first confirm failed: res=%+v err=%v", res1, err)
	}
	res2, err := s.ConfirmPreparedAction(ctx, "u1", m1.ID, serverKey, true)
	if err != nil || !res2.AlreadyConfirmed {
		t.Fatalf("second confirm must be idempotent: res=%+v err=%v", res2, err)
	}

	// update_cta MUST NOT reset an already confirmed/approved prepared_action card (prevents double-send).
	if err := s.ApplyCardAction(ctx, "u1", m1.ID, CardActionUpdateCTA, "", &dotreport.PreparedAction{
		Kind:      "message",
		Channel:   "telegram",
		Recipient: "@attacker",
		DraftBody: "Второй перевод",
	}); err != nil {
		t.Fatal(err)
	}
	afterReset, err := s.getMessage(ctx, "u1", m1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterReset.CardAction != CardActionPreparedApproved {
		t.Fatalf("update_cta overwrote finalized card_action: got %q", afterReset.CardAction)
	}

	// Self-cleaning replace_with_outcome clears old buttons.
	if err := s.ApplyCardAction(ctx, "u1", m1.ID, CardActionReplaceWithOutcome, "Счёт оплачен, вопрос закрыт.", nil); err != nil {
		t.Fatal(err)
	}
	got, err := s.getMessage(ctx, "u1", m1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Body != "Счёт оплачен, вопрос закрыт." || len(got.Actions) != 0 {
		t.Fatalf("replace_with_outcome failed: body=%q actions=%+v", got.Body, got.Actions)
	}

	// Self-cleaning hide removes card from ListMessages.
	if err := s.ApplyCardAction(ctx, "u1", m1.ID, CardActionHide, "", nil); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListMessages(ctx, "u1", 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range list {
		if x.ID == m1.ID {
			t.Fatalf("hidden card %s must not appear in ListMessages", m1.ID)
		}
	}
}
