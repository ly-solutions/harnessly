package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/link"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hub/store/storetest"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

type fakeLinks struct {
	online       map[string]bool
	calls        []map[string]any
	ops          []string
	loggedOut    map[string]bool
	tierFallback map[string]bool
}

func (f *fakeLinks) Get(id string) *link.Link {
	if f.online[id] {
		return &link.Link{MachineID: id}
	}
	return nil
}

func (f *fakeLinks) Do(_ context.Context, machine string, op string, params any, _ time.Duration) (json.RawMessage, error) {
	if op == hubproto.OpAgentsStatus {
		login := hubproto.LoggedIn
		if f.loggedOut[machine] {
			login = hubproto.LoggedOut
		}
		resp := map[string]any{"agents": []hubproto.AgentStatus{{Provider: hubproto.ProviderClaude, Installed: true, Login: login}}}
		if f.tierFallback[machine] {
			resp["tierFallback"] = true
		}
		return json.Marshal(resp)
	}
	f.ops = append(f.ops, op)
	if m, ok := params.(map[string]any); ok {
		f.calls = append(f.calls, m)
		if m["ordinaryThread"] == true {
			return json.RawMessage(fmt.Sprintf(`{"conversationId":"tab-thread-%d"}`, len(f.calls))), nil
		}
	}
	return json.RawMessage(`{"conversationId":"hidden-c-1"}`), nil
}

func setupDot(t *testing.T) (*Service, *fakeLinks, *time.Time, *int) {
	t.Helper()
	db := storetest.Open(t)
	ctx := context.Background()
	if err := db.S().CreateUser(ctx, &store.User{ID: "u1", Email: "alice@example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := db.S().CreateMachine(ctx, &store.Machine{ID: "m1", Name: "dev-2", KeyPub: "pk-1", CreatedBy: "u1"}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 3, 17, 50, 0, 0, time.UTC)
	links := &fakeLinks{online: map[string]bool{}}
	rings := 0
	s := New(Deps{
		DB:    db,
		Links: links,
		Now:   func() time.Time { return now },
		Bell: func(_ context.Context, _, _, _, _, _, _, _ string) bool {
			rings++
			return true
		},
	})
	return s, links, &now, &rings
}

// an alarm that fires with the laptop asleep reaches Telegram too, and the message says so only when the
// push was taken; with no Telegram connection the bell still rings and TelegramSentAt stays empty.
func TestOfflineAlarmGoesToTelegram(t *testing.T) {
	for _, took := range []bool{true, false} {
		s, _, now, rings := setupDot(t)
		var pushed []string
		s.d.Telegram = func(_ context.Context, userID, text string) bool {
			pushed = append(pushed, userID+": "+text)
			return took
		}
		ctx := context.Background()
		if _, err := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: KindReminder, Title: "В 19:00 теннис", Notes: "выезжать через 10 мин",
			WakeAt: now.UnixMilli()}); err != nil {
			t.Fatal(err)
		}
		s.Tick(ctx)
		if *rings != 1 || len(pushed) != 1 || pushed[0] != "u1: В 19:00 теннис — выезжать через 10 мин" {
			t.Fatalf("took=%v: rings %d, pushed %q", took, *rings, pushed)
		}
		msgs, err := s.ListMessages(ctx, "u1", 10)
		if err != nil || len(msgs) != 1 || (msgs[0].TelegramSentAt != 0) != took {
			t.Fatalf("took=%v: messages %+v err=%v", took, msgs, err)
		}
	}
}

// the worker's prompt says when its line is urgent (it goes to Telegram).
func TestWorkerPromptCarriesUrgentRule(t *testing.T) {
	s, _, _, _ := setupDot(t)
	if p := s.buildWorkerPrompt(WorkerRun{ID: "r1"}); !strings.Contains(p, UrgentRule) || strings.Contains(p, "%!") {
		t.Fatalf("prompt: %s", p)
	}
}

func TestEvaluateDeltaFilter(t *testing.T) {
	now := time.Date(2026, 12, 3, 17, 50, 0, 0, time.UTC)

	// 1. Empty payload dropped (0 tokens).
	if d := EvaluateDelta(DeltaEvent{Source: "telegram"}, now, nil); d.Allow || d.Reason != "skipped_empty" {
		t.Fatalf("empty delta should drop, got %+v", d)
	}

	// 2. Closed/Done task dropped.
	if d := EvaluateDelta(DeltaEvent{Source: "youtrack", ExternalRef: "PROJ-10", ExternalStatus: "Done", Title: "Fix"}, now, nil); d.Allow || d.Reason != "skipped_done" {
		t.Fatalf("done delta should drop, got %+v", d)
	}

	// 3. Stale >14d backlog dropped.
	stale := now.Add(-15 * 24 * time.Hour).UnixMilli()
	if d := EvaluateDelta(DeltaEvent{Source: "youtrack", Title: "Old ticket", UpdatedAt: stale}, now, nil); d.Allow || d.Reason != "skipped_stale" {
		t.Fatalf("stale delta should drop, got %+v", d)
	}

	// 4. Open active chat on same ref dropped.
	if d := EvaluateDelta(DeltaEvent{Source: "youtrack", ExternalRef: "PROJ-1912", Title: "Fresh", ActiveChatRefs: []string{"proj-1912"}}, now, nil); d.Allow || d.Reason != "skipped_active_chat" {
		t.Fatalf("active chat delta should drop, got %+v", d)
	}

	// 5. External source forces read_only_draft in code.
	ext := EvaluateDelta(DeltaEvent{Source: "partner-tg", Title: "Partner Acme", Text: "Почему пришло меньше?"}, now, nil)
	if !ext.Allow || ext.SourceKind != SourceExternal || ext.SafetyMode != SafetyReadOnlyDraft {
		t.Fatalf("external source must enforce read_only_draft, got %+v", ext)
	}

	// 6. Own CI source gets full mode.
	own := EvaluateDelta(DeltaEvent{Source: "gitlab", Title: "CI failed on main"}, now, nil)
	if !own.Allow || own.SourceKind != SourceOwn || own.SafetyMode != SafetyFull {
		t.Fatalf("own source must allow full mode, got %+v", own)
	}
}

func TestExtractRefsAndAutoLink(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()

	// Create one active case with PROJ-2890; verify level-1 child allowed and level-2 rejected.
	root, err := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: KindCase, Title: "RFC лояльность", ExternalRef: "PROJ-2890"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: KindCase, ParentID: root.ID, Title: "Ledger сервис"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: KindCase, ParentID: child.ID, Title: "Слишком глубоко"}); err == nil {
		t.Fatal("expected level-2 nesting to be rejected")
	}

	// AutoLinkText links to existing active case and NEVER creates new cases for unknown keys.
	n, err := s.AutoLinkText(ctx, "u1", RefChat, "chat-42", "Обсудили PROJ-2890 и PROJ-9999", "https://boards.example.com/b/abc", "Решили ledger")
	if err != nil || n != 1 {
		t.Fatalf("AutoLinkText want 1 link, got %d err=%v", n, err)
	}
	items, err := s.ListWatchItems(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("AutoLinkText must not silently create new cases, want 2 items got %d", len(items))
	}
	links, err := s.ListItemLinks(ctx, "u1", root.ID)
	if err != nil || len(links) != 1 || links[0].RefID != "chat-42" {
		t.Fatalf("expected chat-42 linked to root case, got %+v err=%v", links, err)
	}
}

func TestOfflineAlarmAndReminderTTL(t *testing.T) {
	s, _, now, rings := setupDot(t)
	ctx := context.Background()

	// Schedule tennis alarm at now; machine m1 is OFFLINE (laptop sleeping).
	rem, err := s.CreateWatchItem(ctx, "u1", WatchItem{
		Kind:   KindReminder,
		Title:  "В 19:00 теннис с Андреем",
		Notes:  "выезжать через 10 мин",
		WakeAt: now.UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}

	s.Tick(ctx)

	if *rings != 1 {
		t.Fatalf("expected urgent ring while laptop offline, got %d", *rings)
	}
	msgs, err := s.ListMessages(ctx, "u1", 10)
	if err != nil || len(msgs) != 1 || !strings.Contains(msgs[0].Body, "теннис с Андреем") {
		t.Fatalf("expected offline reminder message in Dot chat, got %+v err=%v", msgs, err)
	}

	// Verify 14-day TTL cleans up the fired reminder once expired.
	*now = now.Add(15 * 24 * time.Hour)
	if err := s.CleanupExpired(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetWatchItem(ctx, "u1", rem.ID); err == nil {
		t.Fatal("expected fired reminder to be deleted after 14d TTL")
	}
}

func TestWorkerPoolMax2SlotsTimeoutAndReport(t *testing.T) {
	s, links, now, rings := setupDot(t)
	ctx := context.Background()
	links.online["m1"] = true

	// Queue MaxActiveSlotsPerUser + 1 runs: at most MaxActiveSlotsPerUser must dispatch simultaneously.
	for i := 0; i < MaxActiveSlotsPerUser+1; i++ {
		txt := "ci-" + string(rune('a'+i))
		dec, run, err := s.IngestDelta(ctx, "u1", DeltaEvent{Source: "gitlab", Title: txt, DedupeKey: txt})
		if err != nil || !dec.Allow || run == nil {
			t.Fatalf("ingest %d failed: dec=%+v err=%v", i, dec, err)
		}
	}
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	active, err := s.ActiveSlotCount(ctx, "u1")
	if err != nil || active != MaxActiveSlotsPerUser {
		t.Fatalf("expected hard cap of %d active slots, got %d (err=%v)", MaxActiveSlotsPerUser, active, err)
	}
	if len(links.calls) != MaxActiveSlotsPerUser {
		t.Fatalf("expected %d machine calls, got %d", MaxActiveSlotsPerUser, len(links.calls))
	}
	// Verify limitContinue=false and hidden=true on dispatched params.
	p0 := links.calls[0]
	if p0["limitContinue"] != false {
		t.Fatalf("expected limitContinue=false, got %v", p0["limitContinue"])
	}
	from, _ := p0["from"].(map[string]any)
	if from["hidden"] != true {
		t.Fatalf("expected hidden worker chat, got %+v", from)
	}

	// Worker reports back with its signed token -> frees slot and posts message + urgent ring.
	runID, _ := p0["runId"].(string)
	tok, _ := p0["resultToken"].(string)
	msg, err := s.HandleReport(ctx, WorkerReport{
		RunID:       runID,
		ResultToken: tok,
		Body:        "Починил гонку в TestStoreSync, тесты зелёные.",
		Urgent:      true,
		Actions:     []ActionButton{{ID: "merge", Label: "Влить !1184", Primary: true, Kind: "merge"}},
	})
	if err != nil || msg == nil {
		t.Fatalf("HandleReport failed: msg=%+v err=%v", msg, err)
	}
	if *rings != 1 {
		t.Fatalf("expected urgent ring on worker report, got %d", *rings)
	}

	// Advance clock by 16m -> remaining running worker is reaped by 15m hard timeout.
	*now = now.Add(16 * time.Minute)
	if err := s.ReapTimeouts(ctx); err != nil {
		t.Fatal(err)
	}
	active, _ = s.ActiveSlotCount(ctx, "u1")
	if active != 0 {
		t.Fatalf("expected timed-out slot reaped to 0, got %d", active)
	}
}

// The worker's report comes back the way a routine's does: the machine agent's automations.result, taken only from the
// machine the run was started on.
func TestMachineReportRoutesDotRuns(t *testing.T) {
	s, links, _, _ := setupDot(t)
	ctx := context.Background()
	links.online["m1"] = true
	if _, _, err := s.IngestDelta(ctx, "u1", DeltaEvent{Source: "gitlab", Title: "ci-red", DedupeKey: "ci-red"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DispatchQueued(ctx); err != nil || len(links.calls) != 1 {
		t.Fatalf("dispatch: %v, calls %d", err, len(links.calls))
	}
	p := links.calls[0]
	runID, _ := p["runId"].(string)
	tok, _ := p["resultToken"].(string)
	prompt, _ := p["prompt"].(string)
	if !IsRun(runID) || !strings.Contains(prompt, "/automations/report") || !strings.Contains(prompt, "$AGENT_REPORT_PORT") ||
		strings.Contains(prompt, tok) {
		t.Fatalf("run %q prompt %q", runID, prompt)
	}
	if s.MachineReport("m1", json.RawMessage(`{"event":"automations.result","runId":"ar_1","resultToken":"x","summary":"s"}`)) {
		t.Fatal("a routine's report is not Dot's")
	}
	rep := machineReport{RunID: runID, ResultToken: tok, Summary: "Пайплайн уже зелёный", Outcome: "quiet"}
	if err := s.takeMachineReport(ctx, "m2", rep); err == nil {
		t.Fatal("another machine reported the run")
	}
	if err := s.takeMachineReport(ctx, "m1", rep); err != nil {
		t.Fatal(err)
	}
	if active, _ := s.ActiveSlotCount(ctx, "u1"); active != 0 {
		t.Fatalf("slot not freed: %d", active)
	}
	var n int
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_messages`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a quiet report wrote %d messages (%v)", n, err)
	}
	if r := ReportOf("dr_x", "t", " итог ", " URGENT ", "", ""); !r.Urgent || r.Quiet || r.Body != "итог" {
		t.Fatalf("report of: %+v", r)
	}
}
