package dot

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hub/store/storetest"
)

func TestShouldIngestBusEventFiltersNoiseAndClassifiesTrust(t *testing.T) {
	cases := []struct {
		name       string
		ev         eventbus.Event
		wantAllow  bool
		wantSource string
		wantDedupe string
		wantReason string
	}{
		{
			name:       "no owner dropped",
			ev:         eventbus.Event{Type: "revision.committed", Source: "harnessly"},
			wantAllow:  false,
			wantReason: "skipped_no_owner",
		},
		{
			name: "scouted event with only its trigger dropped",
			ev: eventbus.Event{Owner: "u1", Type: "event.new", Source: "mcp:radar-msk", Ext: "abc",
				Facts: map[string]string{"trigger": "event.new", "summary": "event.new", "server": "radar-msk"}},
			wantAllow:  false,
			wantReason: "skipped_empty",
		},
		{
			name: "scouted event with a headline kept",
			ev: eventbus.Event{Owner: "u1", Type: "event.new", Source: "mcp:radar-msk", Ext: "abc",
				Facts: map[string]string{"trigger": "event.new", "summary": "event.new · Back-off restarting", "server": "radar-msk"}},
			wantAllow:  true,
			wantSource: SourceExternal,
			wantDedupe: "bus:mcp:radar-msk:abc",
		},
		{
			name:       "internal signal dropped",
			ev:         eventbus.Event{Owner: "u1", Type: "access.changed", Source: "harnessly"},
			wantAllow:  false,
			wantReason: "skipped_internal_signal",
		},
		{
			name: "bot chat dropped",
			ev: eventbus.Event{
				Owner: "u1", Type: "chat.message", Source: "telegram-account",
				Facts: map[string]string{"chat": "private", "bot": "true"},
			},
			wantAllow:  false,
			wantReason: "skipped_bot",
		},
		{
			name: "archived chat dropped",
			ev: eventbus.Event{
				Owner: "u1", Type: "chat.message", Source: "telegram-account",
				Facts: map[string]string{"chat": "private", "archived": "true"},
			},
			wantAllow:  false,
			wantReason: "skipped_archived",
		},
		{
			name: "group talk without a mention goes to sorting (HRN-2005)",
			ev: eventbus.Event{
				Owner: "u1", Type: "chat.message", Source: "telegram-account", Thread: "tg:-1003",
				Facts: map[string]string{"chat": "group", "reply": "true", "muted": "true", "unread": "4000"},
			},
			wantAllow:  true,
			wantSource: SourceExternal,
			wantDedupe: "bus:telegram-account:tg:-1003",
		},
		{
			name: "a work group the person reads comes without a mention",
			ev: eventbus.Event{
				Owner: "u1", Type: "chat.message", Source: "telegram-account", Thread: "tg:-5080026710",
				Facts: map[string]string{"chat": "group", "unread": "0"},
			},
			wantAllow:  true,
			wantSource: SourceExternal,
			wantDedupe: "bus:telegram-account:tg:-5080026710",
		},
		{
			name: "a bot in a followed group stays out",
			ev: eventbus.Event{
				Owner: "u1", Type: "chat.message", Source: "telegram-account",
				Facts: map[string]string{"chat": "group", "unread": "0", "bot": "true"},
			},
			wantAllow:  false,
			wantReason: "skipped_bot",
		},
		{
			name: "group mention allowed as external",
			ev: eventbus.Event{
				Owner: "u1", Type: "chat.message", Source: "telegram-account", Thread: "tg:-1001",
				Facts: map[string]string{"chat": "group", "mention": "true"},
			},
			wantAllow:  true,
			wantSource: SourceExternal,
			wantDedupe: "bus:telegram-account:tg:-1001",
		},
		{
			name: "group mentioned (tgaccount fact key) allowed as external",
			ev: eventbus.Event{
				Owner: "u1", Type: "chat.message", Source: "telegram-account", Thread: "tg:-1002",
				Facts: map[string]string{"chat": "group", "mentioned": "true"},
			},
			wantAllow:  true,
			wantSource: SourceExternal,
			wantDedupe: "bus:telegram-account:tg:-1002",
		},
		{
			name: "incoming private DM allowed as external",
			ev: eventbus.Event{
				Owner: "u1", Type: "chat.message", Source: "telegram-account", Thread: "tg:42", Mine: false,
				Facts: map[string]string{"chat": "private"},
			},
			wantAllow:  true,
			wantSource: SourceExternal,
			wantDedupe: "bus:telegram-account:tg:42",
		},
		{
			name: "own private DM allowed as own",
			ev: eventbus.Event{
				Owner: "u1", Type: "chat.message", Source: "telegram-account", Thread: "tg:42", Mine: true,
				Facts: map[string]string{"chat": "private"},
			},
			wantAllow:  true,
			wantSource: SourceOwn,
			wantDedupe: "bus:telegram-account:tg:42",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			allow, src, dedupe, reason := ShouldIngestBusEvent(tc.ev)
			if allow != tc.wantAllow || src != tc.wantSource || dedupe != tc.wantDedupe || reason != tc.wantReason {
				t.Fatalf("got (%v,%q,%q,%q), want (%v,%q,%q,%q)",
					allow, src, dedupe, reason, tc.wantAllow, tc.wantSource, tc.wantDedupe, tc.wantReason)
			}
		})
	}
}

type fakeGate map[string]bool

func (g fakeGate) On(_ context.Context, feature, person, _ string) bool {
	return g[feature+":"+person]
}

func TestHandleBusEventRespectsGateAndThreadCooldown(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	db := storetest.Open(t)
	if err := db.S().CreateUser(ctx, &store.User{ID: "u1", Email: "alex@example.com", Name: "Alex"}); err != nil {
		t.Fatalf("seed user u1: %v", err)
	}
	if err := db.S().CreateUser(ctx, &store.User{ID: "u2", Email: "off@example.com", Name: "Off"}); err != nil {
		t.Fatalf("seed user u2: %v", err)
	}
	s := New(Deps{
		DB:   db,
		Gate: fakeGate{Switch + ":alex@example.com": true},
		Now:  func() time.Time { return now },
	})

	// User without hub-dot switch gets 0 runs.
	if err := s.HandleBusEvent(ctx, eventbus.Event{
		ID: "e0", Owner: "u2", Type: "chat.message", Source: "telegram-account",
		Thread: "tg:99", Facts: map[string]string{"chat": "private"}, At: now,
	}); err != nil {
		t.Fatalf("u2 event: %v", err)
	}
	var count int
	_ = db.QueryRow(ctx, `SELECT COUNT(*) FROM dot_worker_runs WHERE user_id = 'u2'`).Scan(&count)
	if count != 0 {
		t.Fatalf("expected 0 runs for disabled user, got %d", count)
	}

	// Enabled user gets 1 run for a burst of 3 messages in the same thread within 10 minutes.
	for _, id := range []string{"e1", "e2", "e3"} {
		if err := s.HandleBusEvent(ctx, eventbus.Event{
			ID: id, Owner: "u1", Type: "chat.message", Source: "telegram-account",
			Thread: "tg:42", Ref: "harnessly connector read cx1 message chat=42 id=" + id,
			Facts: map[string]string{"chat": "private"}, At: now,
		}); err != nil {
			t.Fatalf("u1 event %s: %v", id, err)
		}
	}
	_ = db.QueryRow(ctx, `SELECT COUNT(*) FROM dot_worker_runs WHERE user_id = 'u1'`).Scan(&count)
	if count != 1 {
		t.Fatalf("expected 1 batched run for thread burst, got %d", count)
	}

	// Verify external DM queued in read_only_draft mode.
	var safety string
	_ = db.QueryRow(ctx, `SELECT safety_mode FROM dot_worker_runs WHERE user_id = 'u1'`).Scan(&safety)
	if safety != SafetyReadOnlyDraft {
		t.Fatalf("expected safety_mode=%q, got %q", SafetyReadOnlyDraft, safety)
	}

	// Mark run done, advance 11 minutes -> next message in same thread queues a fresh run.
	_, _ = db.Exec(ctx, `UPDATE dot_worker_runs SET status = ? WHERE user_id = 'u1'`, RunDone)
	now = now.Add(BusThreadCooldown + time.Minute)
	if err := s.HandleBusEvent(ctx, eventbus.Event{
		ID: "e4", Owner: "u1", Type: "chat.message", Source: "telegram-account",
		Thread: "tg:42", Mine: true, Facts: map[string]string{"chat": "private"}, At: now,
	}); err != nil {
		t.Fatalf("u1 event after cooldown: %v", err)
	}
	_ = db.QueryRow(ctx, `SELECT COUNT(*) FROM dot_worker_runs WHERE user_id = 'u1'`).Scan(&count)
	if count != 2 {
		t.Fatalf("expected 2 runs after cooldown elapsed, got %d", count)
	}
}

func TestReportArtifactsCreateWatchAndDraft(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	db := storetest.Open(t)
	if err := db.S().CreateUser(ctx, &store.User{ID: "u1", Email: "alex@example.com", Name: "Alex"}); err != nil {
		t.Fatalf("seed user u1: %v", err)
	}
	s := New(Deps{DB: db, Now: func() time.Time { return now }})

	run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "bus:tg:1", "", "{}")
	if err != nil {
		t.Fatalf("QueueRun: %v", err)
	}
	rawTok, tokHash := newToken()
	_, err = db.Exec(ctx, `UPDATE dot_worker_runs SET status = ?, result_token_hash = ?, machine_id = 'm1' WHERE id = ?`,
		RunRunning, tokHash, run.ID)
	if err != nil {
		t.Fatalf("mark running: %v", err)
	}

	raw, _ := json.Marshal(machineReport{
		RunID:       run.ID,
		ResultToken: rawTok,
		Summary:     "Договорились о теннисе на субботу в 18:00 — поставил напоминание и подготовил ответ.",
		Body:        "Проверил переписку в Telegram",
		Artifacts: []map[string]any{
			{
				"kind":        "watch_upsert",
				"watchKind":   "reminder",
				"title":       "Теннис с партнёром",
				"wake":        "+2d",
				"externalRef": "tg:42:tennis",
			},
			{
				"kind":   "draft",
				"title":  "Ответ в Telegram",
				"target": "Alex",
				"body":   "Да, в субботу в 18:00 отлично, договорились!",
			},
		},
	})
	if err := s.takeMachineReport(ctx, "m1", func() machineReport {
		var mr machineReport
		_ = json.Unmarshal(raw, &mr)
		return mr
	}()); err != nil {
		t.Fatalf("takeMachineReport: %v", err)
	}

	items, err := s.ListWatchItems(ctx, "u1")
	if err != nil || len(items) != 1 {
		t.Fatalf("expected 1 watch item, got %v (err=%v)", items, err)
	}
	if items[0].Title != "Теннис с партнёром" || items[0].WakeAt != now.Add(48*time.Hour).UnixMilli() {
		t.Fatalf("unexpected watch item: %+v", items[0])
	}

	msgs, err := s.ListMessages(ctx, "u1", 10)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %v (err=%v)", msgs, err)
	}
	if msgs[0].Attachment == nil || msgs[0].Attachment.Kind != "draft" || msgs[0].WatchItemID != items[0].ID {
		t.Fatalf("unexpected message: %+v", msgs[0])
	}
	if len(msgs[0].Actions) < 1 || msgs[0].Actions[0].Kind != "copy" {
		t.Fatalf("expected copy action on draft message, got %+v", msgs[0].Actions)
	}
}

func TestConnectedMachineSkipsRecentlyFailedPreferred(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	db := storetest.Open(t)
	if err := db.S().CreateUser(ctx, &store.User{ID: "u1", Email: "alex@example.com", Name: "Alex"}); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	for _, id := range []string{"m-bad", "m-good"} {
		if err := db.S().CreateMachine(ctx, &store.Machine{ID: id, Name: id, KeyPub: "pk-" + id, CreatedBy: "u1"}); err != nil {
			t.Fatalf("seed machine %s: %v", id, err)
		}
	}
	links := &fakeLinks{online: map[string]bool{"m-bad": true, "m-good": true}}
	s := New(Deps{DB: db, Links: links, Now: func() time.Time { return now }})

	// When both machines are healthy, preferred wins.
	if got := s.connectedMachineFor(ctx, "u1", "m-bad"); got != "m-bad" {
		t.Fatalf("both healthy: got %q, want m-bad", got)
	}

	// After m-bad fails recently, Dot automatically routes around it to healthy m-good.
	_, err := db.Exec(ctx, `INSERT INTO dot_worker_runs (id, user_id, trigger_kind, source_kind, safety_mode, status, machine_id, error, created_at, finished_at)
		VALUES ('dr_fail1', 'u1', 'delta', 'own', 'full', ?, 'm-bad', 'timeout_15m', ?, ?)`,
		RunFailed, now.Add(-20*time.Minute).UnixMilli(), now.Add(-5*time.Minute).UnixMilli())
	if err != nil {
		t.Fatalf("seed failed run: %v", err)
	}
	if got := s.connectedMachineFor(ctx, "u1", "m-bad"); got != "m-good" {
		t.Fatalf("m-bad recently failed: got %q, want m-good", got)
	}
}

func TestBusDropsSystemTelegramAndNoiseWebhooks(t *testing.T) {
	if allow, _, _, reason := ShouldIngestBusEvent(eventbus.Event{
		Owner: "u1", Type: "chat.message", Source: "telegram-account", Actor: "Telegram", Thread: "tg:777000",
		Facts: map[string]string{"chat": "private"},
	}); allow || reason != "skipped_system_chat" {
		t.Fatalf("tg:777000: got (%v,%q)", allow, reason)
	}
	for _, kind := range []string{"ci.passed", "ci.canceled", "push", "gitlab.release"} {
		if allow, _, _, reason := ShouldIngestBusEvent(eventbus.Event{
			Owner: "u1", Type: "webhook.received", Source: "webhook", Ext: "e1",
			Facts: map[string]string{"kind": kind},
		}); allow || reason != "skipped_webhook_noise" {
			t.Fatalf("webhook %s: got (%v,%q)", kind, allow, reason)
		}
	}
	if allow, _, _, _ := ShouldIngestBusEvent(eventbus.Event{
		Owner: "u1", Type: "webhook.received", Source: "webhook", Ext: "e2",
		Facts: map[string]string{"kind": "ci.failed"},
	}); !allow {
		t.Fatalf("ci.failed should be allowed")
	}
}

func TestTelegramDraftActionSendsOnClick(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	db := storetest.Open(t)
	if err := db.S().CreateUser(ctx, &store.User{ID: "u1", Email: "alex@example.com", Name: "Alex"}); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	var sentChat, sentText string
	s := New(Deps{
		DB:  db,
		Now: func() time.Time { return now },
		SendTelegram: func(_ context.Context, _, chatID, text string) error {
			sentChat, sentText = chatID, text
			return nil
		},
	})
	promptCtx, _ := json.Marshal(BusDeltaContext{Source: "telegram-account", Thread: "tg:98765"})
	run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "bus:tg:98765", "", string(promptCtx))
	if err != nil {
		t.Fatalf("QueueRun: %v", err)
	}
	rawTok, tokHash := newToken()
	_, _ = db.Exec(ctx, `UPDATE dot_worker_runs SET status = ?, result_token_hash = ?, machine_id = 'm1' WHERE id = ?`,
		RunRunning, tokHash, run.ID)

	if err := s.takeMachineReport(ctx, "m1", machineReport{
		RunID:       run.ID,
		ResultToken: rawTok,
		Summary:     "Стас спрашивает, занят ли ты.",
		Artifacts: []map[string]any{
			{"kind": "draft", "title": "Черновик ответа", "body": "Привет! Свободен, что случилось?"},
		},
	}); err != nil {
		t.Fatalf("takeMachineReport: %v", err)
	}

	msgs, err := s.ListMessages(ctx, "u1", 5)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %v %v", msgs, err)
	}
	if len(msgs[0].Actions) == 0 || msgs[0].Actions[0].Kind != "send_tg" {
		t.Fatalf("expected primary send_tg button, got %+v", msgs[0].Actions)
	}
	if msgs[0].Attachment == nil || msgs[0].Attachment.Meta["telegramChat"] != "98765" {
		t.Fatalf("expected telegramChat=98765 in meta, got %+v", msgs[0].Attachment)
	}

	updated, err := s.CompleteMessageAction(ctx, "u1", msgs[0].ID, "send_tg", "")
	if err != nil {
		t.Fatalf("CompleteMessageAction send_tg: %v", err)
	}
	if sentChat != "98765" || sentText != "Привет! Свободен, что случилось?" {
		t.Fatalf("unexpected telegram send: chat=%q text=%q", sentChat, sentText)
	}
	if !updated.Actions[0].Done {
		t.Fatalf("expected send_tg action marked done")
	}
}

func TestTaskWorkActionStartsFullVisibleChatOnClick(t *testing.T) {
	s, links, _, _ := setupDot(t)
	ctx := context.Background()

	promptCtx, _ := json.Marshal(BusDeltaContext{
		Type:   "feed.item",
		Source: "mcp-recipe",
		Ext:    "issue.assigned:ACME-245",
		URL:    "https://tracker.example.com/issue/ACME-245",
	})
	run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "bus:yt:ACME-245", "", string(promptCtx))
	if err != nil {
		t.Fatalf("QueueRun: %v", err)
	}
	rawTok, tokHash := newToken()
	_, _ = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status = ?, result_token_hash = ?, machine_id = 'm1' WHERE id = ?`,
		RunRunning, tokHash, run.ID)

	if err := s.takeMachineReport(ctx, "m1", machineReport{
		RunID:       run.ID,
		ResultToken: rawTok,
		Summary:     "ACME-245 ждёт запуска: ежедневная разведка Дота.",
	}); err != nil {
		t.Fatalf("takeMachineReport: %v", err)
	}

	msgs, err := s.ListMessages(ctx, "u1", 5)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %v %v", msgs, err)
	}
	if len(msgs[0].Actions) < 2 || msgs[0].Actions[0].Kind != "start_task" || !msgs[0].Actions[0].Primary {
		t.Fatalf("expected primary start_task action, got %+v", msgs[0].Actions)
	}

	// Offline machine fails cleanly without marking done.
	if _, err := s.CompleteMessageAction(ctx, "u1", msgs[0].ID, "start_task", ""); err == nil {
		t.Fatalf("expected error when no machine is online")
	}

	// Online machine starts a full, visible coding chat.
	links.online["m1"] = true
	updated, err := s.CompleteMessageAction(ctx, "u1", msgs[0].ID, "start_task", "")
	if err != nil {
		t.Fatalf("CompleteMessageAction start_task: %v", err)
	}
	if !updated.Actions[0].Done || updated.Actions[0].DoneText != "В работе · ACME-245" {
		t.Fatalf("unexpected action state: %+v", updated.Actions[0])
	}
	if len(links.ops) != 1 || links.ops[0] != opConversationsStart {
		t.Fatalf("expected full conversations.start op, got %v", links.ops)
	}
	// The feed knows the runner it started, to draw its live work.
	if c := updated.Actions[0].Chat; c == nil || c.Machine != "m1" || c.Conv == "" || c.Key != "ACME-245" || c.StartedAt == 0 {
		t.Fatalf("the started runner is not kept: %+v", updated.Actions[0].Chat)
	}
	call := links.calls[0]
	if call["safetyMode"] != SafetyFull {
		t.Fatalf("expected safetyMode=full, got %v", call["safetyMode"])
	}
	from, _ := call["from"].(map[string]any)
	if from == nil || from["hidden"] != false {
		t.Fatalf("expected visible chat (from.hidden=false), got %+v", call["from"])
	}
	if prompt, _ := call["prompt"].(string); !strings.Contains(prompt, "ACME-245") || !strings.Contains(prompt, "harnessly issue ACME-245") || !strings.Contains(prompt, "TodoWrite") {
		t.Fatalf("unexpected task prompt: %q", prompt)
	}
}

func TestTaskAutoStartOnReadyIssue(t *testing.T) {
	s, links, _, _ := setupDot(t)
	ctx := context.Background()
	links.online["m1"] = true

	promptCtx, _ := json.Marshal(BusDeltaContext{
		Type:   "feed.item",
		Source: "mcp-recipe",
		Ext:    "issue.assigned:ACME-301",
		URL:    "https://tracker.example.com/issue/ACME-301",
	})
	run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "bus:yt:ACME-301", "", string(promptCtx))
	if err != nil {
		t.Fatalf("QueueRun: %v", err)
	}
	rawTok, tokHash := newToken()
	_, _ = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status = ?, result_token_hash = ?, machine_id = 'm1' WHERE id = ?`,
		RunRunning, tokHash, run.ID)

	if err := s.takeMachineReport(ctx, "m1", machineReport{
		RunID:       run.ID,
		ResultToken: rawTok,
		Summary:     "Взял в работу ACME-301: ежедневный пересмотр подключений.",
		Artifacts: []map[string]any{
			{"kind": "watch_upsert", "watchKind": "start_task", "title": "ACME-301: пересмотр подключений", "externalRef": "ACME-301"},
		},
	}); err != nil {
		t.Fatalf("takeMachineReport: %v", err)
	}

	if len(links.ops) != 1 || links.ops[0] != opConversationsStart {
		t.Fatalf("expected auto-start via conversations.start, got %v", links.ops)
	}
	call := links.calls[0]
	if call["safetyMode"] != SafetyFull {
		t.Fatalf("expected safetyMode=full, got %v", call["safetyMode"])
	}
	from, _ := call["from"].(map[string]any)
	if from == nil || from["hidden"] != false {
		t.Fatalf("expected visible chat (from.hidden=false), got %+v", call["from"])
	}

	msgs, err := s.ListMessages(ctx, "u1", 5)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %v %v", msgs, err)
	}
	if len(msgs[0].Actions) != 1 || !msgs[0].Actions[0].Done || msgs[0].Actions[0].DoneText != "В работе · ACME-301" {
		t.Fatalf("expected completed auto-start badge, got %+v", msgs[0].Actions)
	}

	// Second report for the same key within 24h must NOT launch a duplicate coding chat.
	run2, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "bus:yt:ACME-301:2", "", string(promptCtx))
	if err != nil {
		t.Fatalf("QueueRun 2: %v", err)
	}
	rawTok2, tokHash2 := newToken()
	_, _ = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status = ?, result_token_hash = ?, machine_id = 'm1' WHERE id = ?`,
		RunRunning, tokHash2, run2.ID)
	if err := s.takeMachineReport(ctx, "m1", machineReport{
		RunID:       run2.ID,
		ResultToken: rawTok2,
		Summary:     "Повторное событие ACME-301.",
		Outcome:     "start_task",
	}); err != nil {
		t.Fatalf("takeMachineReport 2: %v", err)
	}
	if len(links.ops) != 1 {
		t.Fatalf("expected no duplicate auto-start within 24h, got %d ops", len(links.ops))
	}
}

func TestWatchParentEpicGroupingAndNoSelfClose(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()

	run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "bus:yt:ACME-101", "", "{}")
	if err != nil {
		t.Fatal(err)
	}
	rawTok, tokHash := newToken()
	_, _ = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status = ?, result_token_hash = ?, machine_id = 'm1' WHERE id = ?`,
		RunRunning, tokHash, run.ID)

	if err := s.takeMachineReport(ctx, "m1", machineReport{
		RunID:       run.ID,
		ResultToken: rawTok,
		Summary:     "Взял в работу ACME-101.",
		Artifacts: []map[string]any{
			{
				"kind":        "watch_upsert",
				"watchKind":   "case",
				"title":       "ACME-101: ускорить очередь",
				"externalRef": "ACME-101",
				"notes":       "parent:ACME-100|Платформа уведомлений\nНужно уложиться в 3 минуты",
			},
			{"kind": "watch_done", "id": "ACME-101"},
			{"kind": "watch_done", "id": "ACME-100"},
		},
	}); err != nil {
		t.Fatalf("takeMachineReport: %v", err)
	}

	items, err := s.ListWatchItems(ctx, "u1")
	if err != nil || len(items) != 2 {
		t.Fatalf("expected epic + child (2 items), got %d err=%v", len(items), err)
	}
	var epic, child WatchItem
	for _, it := range items {
		if it.ExternalRef == "ACME-100" {
			epic = it
		} else if it.ExternalRef == "ACME-101" {
			child = it
		}
	}
	if epic.ID == "" || epic.ParentID != "" || epic.Status != StatusActive {
		t.Fatalf("unexpected epic: %+v", epic)
	}
	if child.ID == "" || child.ParentID != epic.ID || child.Status != StatusActive {
		t.Fatalf("unexpected child: %+v", child)
	}
	if child.Notes != "Нужно уложиться в 3 минуты" {
		t.Fatalf("expected parent directive stripped from notes, got %q", child.Notes)
	}
	tree := s.formatActiveWatchList("u1")
	if !strings.Contains(tree, "ACME-100") || !strings.Contains(tree, "  └─ [") || !strings.Contains(tree, "ACME-101") {
		t.Fatalf("expected tree formatting with epic -> child, got:\n%s", tree)
	}
}

func TestAutoLinkChatsSyncsThreeLineSummary(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()

	item, err := s.CreateWatchItem(ctx, "u1", WatchItem{
		Kind:        KindCase,
		Title:       "ACME-200: ускорить тесты",
		ExternalRef: "ACME-200",
		SourceKind:  SourceExternal,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddItemLink(ctx, "u1", item.ID, ItemLink{
		RefKind: RefChat,
		RefID:   "tab-summary-1",
		Title:   "В работе · ACME-200",
	}); err != nil {
		t.Fatal(err)
	}
	rec, _ := json.Marshal(map[string]any{
		"title": "ACME-200: ускорение тестов",
		"recap": map[string]any{"text": "Ускорил три медленных теста.\nВремя упало с 90с до 64с.\nКоммит в ветке ACME-200.\nЛишняя четвёртая строка."},
	})
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO history_conversations (machine_id, conv_id, owner_id, record, updated_at)
		VALUES ('m1', 'tab-summary-1', 'u1', ?, ?)`, string(rec), store.Ms(*now)); err != nil {
		t.Fatal(err)
	}
	if err := s.AutoLinkChats(ctx); err != nil {
		t.Fatalf("AutoLinkChats: %v", err)
	}
	links, err := s.ListItemLinks(ctx, "u1", item.ID)
	if err != nil || len(links) != 1 {
		t.Fatalf("expected 1 link, got %+v err=%v", links, err)
	}
	if !strings.Contains(links[0].Summary3Lines, "Ускорил три медленных теста.") || strings.Contains(links[0].Summary3Lines, "Лишняя четвёртая строка.") {
		t.Fatalf("unexpected 3-line summary: %q", links[0].Summary3Lines)
	}
}

func TestWorkerTierSelectionFastForTriageAndScout(t *testing.T) {
	s, links, _, _ := setupDot(t)
	ctx := context.Background()
	links.online["m1"] = true

	if _, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "k-radar", "", `{"source":"mcp:radar"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.QueueRun(ctx, "u1", TriggerUserReply, SourceOwn, "k-reply", "", "что нового?"); err != nil {
		t.Fatal(err)
	}
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	if len(links.calls) != 2 {
		t.Fatalf("expected 2 dispatched runs, got %d", len(links.calls))
	}
	// user_reply dispatches first (priority 0) with balanced/sonnet; read-only delta dispatches with fast/haiku.
	if links.calls[0]["tier"] != "balanced" || links.calls[0]["model"] != "sonnet" {
		t.Fatalf("user_reply tier/model: %+v", links.calls[0])
	}
	if links.calls[1]["tier"] != "fast" || links.calls[1]["model"] != "haiku" {
		t.Fatalf("read-only delta tier/model: %+v", links.calls[1])
	}
	if tier, model := workerTierAndModel(WorkerRun{TriggerKind: TriggerScout, SafetyMode: SafetyReadOnlyDraft}); tier != "fast" || model != "haiku" {
		t.Fatalf("scout tier/model: %s/%s", tier, model)
	}
}

func TestWorkerPlacementUsesTierFallbackWhenAllClaudeUnavailable(t *testing.T) {
	s, links, _, _ := setupDot(t)
	ctx := context.Background()
	links.online["m1"] = true
	links.loggedOut = map[string]bool{"m1": true}
	links.tierFallback = map[string]bool{"m1": true}

	if _, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "k-fallback", "", `{"source":"mcp:radar"}`); err != nil {
		t.Fatal(err)
	}
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	if len(links.calls) != 1 {
		t.Fatalf("expected fallback dispatch, got %d calls", len(links.calls))
	}
	if links.calls[0]["tier"] != "fast" {
		t.Fatalf("expected fast tier on fallback dispatch, got %+v", links.calls[0])
	}
}
