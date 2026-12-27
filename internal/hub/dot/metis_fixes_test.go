package dot

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func TestCoalesceChatQueuedDebounceAndSingleActivePerChat(t *testing.T) {
	s, links, now, _ := setupDot(t)
	s.d.ChatDebounce = 25 * time.Second
	links.online["m1"] = true
	ctx := context.Background()

	ev1, _ := json.Marshal(BusDeltaContext{
		EventID: "ev1", Type: "chat.message", Source: "telegram-account",
		Actor: "Александр", Thread: "tg:736955111", Ext: "736955111:1",
		At: now.Format(time.RFC3339), Facts: map[string]string{"chat": "private", "text": "Можно ли платить в донгах?"},
	})
	ev2, _ := json.Marshal(BusDeltaContext{
		EventID: "ev2", Type: "chat.message", Source: "telegram-account",
		Actor: "Александр", Thread: "tg:736955111", Ext: "736955111:2",
		At: now.Add(5 * time.Second).Format(time.RFC3339), Facts: map[string]string{"chat": "private", "text": "И картами Вьетнама?"},
	})
	r1, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "bus:tg:1", "", string(ev1))
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(5 * time.Second)
	r2, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "bus:tg:2", "", string(ev2))
	if err != nil {
		t.Fatal(err)
	}
	// Mark addressed as filterQueued would.
	for _, id := range []string{r1.ID, r2.ID} {
		_, _ = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET filter_verdict='{"rule":"addressed","passed":true,"p":1}', accepted_as='passed' WHERE id=?`, id)
	}

	// Within the 25s debounce window, nothing starts yet.
	*now = now.Add(10 * time.Second)
	queued, err := s.queuedWorkers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ready := s.coalesceChatQueued(ctx, queued)
	if len(ready) != 0 {
		t.Fatalf("expected debounce to hold burst, got %d ready runs", len(ready))
	}

	// After 25s of quiet, both messages coalesce into 1 run (r2 as lead, r1 in Batch).
	*now = now.Add(20 * time.Second)
	ready = s.coalesceChatQueued(ctx, queued)
	if len(ready) != 1 || ready[0].ID != r2.ID {
		t.Fatalf("expected 1 coalesced lead run %s, got %+v", r2.ID, ready)
	}
	var lead BusDeltaContext
	if err := json.Unmarshal([]byte(ready[0].PromptContext), &lead); err != nil {
		t.Fatal(err)
	}
	if len(lead.Batch) != 1 || lead.Batch[0].EventID != "ev1" {
		t.Fatalf("expected ev1 inside lead.Batch, got %+v", lead.Batch)
	}
	var st, skipReason, outcome string
	if err := s.d.DB.QueryRow(ctx, `SELECT status, skip_reason, COALESCE(report_outcome,'') FROM dot_worker_runs WHERE id=?`, r1.ID).Scan(&st, &skipReason, &outcome); err != nil {
		t.Fatal(err)
	}
	if st != RunSkipped || skipReason != "coalesced" || outcome != "coalesced:"+r2.ID {
		t.Fatalf("coalesced run state = (%q, %q, %q)", st, skipReason, outcome)
	}

	// While r2 is mid-start (running with empty conversation_id), a third message for the same chat must wait.
	_, _ = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status=?, conversation_id='', started_at=? WHERE id=?`, RunRunning, store.Ms(*now), r2.ID)
	ev3, _ := json.Marshal(BusDeltaContext{
		EventID: "ev3", Type: "chat.message", Source: "telegram-account",
		Actor: "Александр", Thread: "tg:736955111", Ext: "736955111:3",
		At: now.Format(time.RFC3339), Facts: map[string]string{"chat": "private", "text": "Уточню оборот"},
	})
	r3, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "bus:tg:3", "", string(ev3))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET filter_verdict='{"rule":"addressed","passed":true,"p":1}', accepted_as='passed' WHERE id=?`, r3.ID)
	*now = now.Add(30 * time.Second)
	queued, _ = s.queuedWorkers(ctx)
	ready = s.coalesceChatQueued(ctx, queued)
	if len(ready) != 0 {
		t.Fatalf("expected mid-start run to block parallel launch for same chat, got %d ready", len(ready))
	}
}

func TestEventLeadIncludesRecentThreadAndBatchMessages(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	s.d.Bus = eventbus.New(s.d.DB, s.d.Log, s.d.Now)
	if _, _, err := s.d.Bus.Append(ctx, eventbus.Event{
		ID: "prev1", Owner: "u1", Type: "chat.message", Source: "telegram-account", Via: []string{"connector"},
		Actor: "Илья", Thread: "tg:1091230160", Ext: "1091230160:1", At: now.Add(-2 * time.Minute),
		Facts: map[string]string{"chat": "private", "text": "Слушай, у меня баг с входом"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.d.Bus.Append(ctx, eventbus.Event{
		ID: "prev2", Owner: "u1", Type: "chat.message", Source: "telegram-account", Via: []string{"connector"},
		Actor: "me", Mine: true, Thread: "tg:1091230160", Ext: "1091230160:2", At: now.Add(-1 * time.Minute),
		Facts: map[string]string{"chat": "private", "text": "Ща гляну"},
	}); err != nil {
		t.Fatal(err)
	}
	delta := BusDeltaContext{
		EventID: "cur2", Type: "chat.message", Source: "telegram-account",
		Actor: "me", Mine: true, Thread: "tg:1091230160", Ext: "1091230160:4",
		At: now.Format(time.RFC3339), Facts: map[string]string{"chat": "private", "text": "Починил, проверь"},
		Batch: []BusDeltaContext{{
			EventID: "cur1", Type: "chat.message", Source: "telegram-account",
			Actor: "Илья", Thread: "tg:1091230160", Ext: "1091230160:3",
			At: now.Add(-20 * time.Second).Format(time.RFC3339), Facts: map[string]string{"chat": "private", "text": "Щас умру хаха"},
		}},
	}
	raw, _ := json.Marshal(delta)
	lead := s.eventLead(WorkerRun{UserID: "u1", TriggerKind: TriggerDelta, PromptContext: string(raw)}, *now)
	for _, want := range []string{"Недавние сообщения этого чата", "баг с входом", "Ща гляну", "Сообщения этой серии", "Щас умру хаха", "Починил, проверь"} {
		if !strings.Contains(lead, want) {
			t.Errorf("eventLead missing %q:\n%s", want, lead)
		}
	}
}

func TestRecentFeedContextBlockAndDirectHistoryContinuity(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()

	// Earlier direct user<->Metis exchange buried under 16 proactive cards.
	uMsg, err := s.AppendMessage(ctx, Message{UserID: "u1", Role: RoleUser, Body: "Запомни, по Вьетнаму я сам отвечу Александру", CreatedAt: store.Ms(now.Add(-2 * time.Hour))})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendMessage(ctx, Message{UserID: "u1", Role: RoleDot, ReplyTo: uMsg.ID, Body: "Понял, не дублирую про Вьетнам.", CreatedAt: store.Ms(now.Add(-119 * time.Minute))}); err != nil {
		t.Fatal(err)
	}
	for i := range 16 {
		if _, err := s.AppendMessage(ctx, Message{
			UserID: "u1", Role: RoleDot, Importance: 4,
			Body:      "Карточка " + string(rune('A'+i)),
			CreatedAt: store.Ms(now.Add(-time.Duration(100-i) * time.Minute)),
		}); err != nil {
			t.Fatal(err)
		}
	}

	// 1) Worker prompt for delta sees recent feed cards.
	prompt := s.buildWorkerPrompt(WorkerRun{UserID: "u1", TriggerKind: TriggerDelta, PromptContext: `{"eventId":"e1","type":"chat.message"}`})
	if !strings.Contains(prompt, "Что ты (Метис) уже написал человеку в ленте за последние 48 ч") || !strings.Contains(prompt, "Карточка P") {
		t.Fatalf("expected recent feed block in worker prompt, got:\n%s", prompt)
	}

	// 2) Direct user<->Metis exchange survives even under 16 newer feed cards.
	hist, err := s.recentConversationHistory(ctx, "u1", "")
	if err != nil {
		t.Fatal(err)
	}
	var joined strings.Builder
	for _, m := range hist {
		joined.WriteString(m.Body + "\n")
	}
	if !strings.Contains(joined.String(), "по Вьетнаму я сам отвечу") || !strings.Contains(joined.String(), "не дублирую про Вьетнам") {
		t.Fatalf("direct conversation was pushed out of history:\n%s", joined.String())
	}
}

func TestFormatFeedBodyNeverRendersEmptyLink(t *testing.T) {
	got := formatFeedBodyWithFallback("У Тимофея пустая страница.", dotreport.Metadata{
		Action:     "Посмотри видео",
		Source:     "",
		SourceName: "Тимофей · Telegram",
		At:         "2026-12-07T08:00:00Z",
	}, "")
	if strings.Contains(got, "]()") {
		t.Fatalf("broken empty markdown link: %q", got)
	}
	if !strings.Contains(got, "_Откуда: Тимофей · Telegram · 7 дек, 11:00_") {
		t.Fatalf("unexpected origin line: %q", got)
	}
	withURL := formatFeedBodyWithFallback("У Тимофея пустая страница.", dotreport.Metadata{
		Action:     "Посмотри видео",
		Source:     "https://t.me/timofeyakov1",
		SourceName: "Тимофей",
		At:         "2026-12-07T08:00:00Z",
	}, "")
	if !strings.Contains(withURL, "_Откуда: [Тимофей](https://t.me/timofeyakov1) · 7 дек, 11:00_") {
		t.Fatalf("unexpected linked origin: %q", withURL)
	}
}

func TestRequestWatchRejectsHelpFlags(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	for _, raw := range []string{"--help", "-h", "help"} {
		if _, err := s.RequestWatch(ctx, "u1", raw); err == nil {
			t.Errorf("RequestWatch(%q) should fail", raw)
		}
	}
}

func TestEveningLinesDeduplicatesTitleAndRespects48hHorizon(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()

	c1, err := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: KindCase, Title: "Отчёт Александру"})
	if err != nil {
		t.Fatal(err)
	}
	c2, err := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: KindCase, Title: "Баскетбол через 4 дня"})
	if err != nil {
		t.Fatal(err)
	}
	// Outgoing promise whose label equals case title: must not print "(Title, ...)" twice.
	_, err = s.d.DB.Exec(ctx, `INSERT INTO dot_case_marks (id, user_id, case_id, kind, label, at, await_dir, wait_ms, status, created_at, updated_at)
		VALUES ('mk_1', 'u1', ?, ?, 'Отчёт Александру', ?, 'out', 0, ?, ?, ?)`,
		c1.ID, MarkAwaiting, store.Ms(*now), MarkFuture, store.Ms(*now), store.Ms(*now))
	if err != nil {
		t.Fatal(err)
	}
	// Deadline 4 days out: beyond 48h evening horizon, must not appear in "Могло потеряться".
	_, err = s.d.DB.Exec(ctx, `INSERT INTO dot_case_marks (id, user_id, case_id, kind, label, at, status, created_at, updated_at)
		VALUES ('mk_2', 'u1', ?, ?, 'Баскетбол', ?, ?, ?, ?)`,
		c2.ID, MarkDeadline, store.Ms(now.Add(96*time.Hour)), MarkFuture, store.Ms(*now), store.Ms(*now))
	if err != nil {
		t.Fatal(err)
	}
	lines, err := s.EveningLines(ctx, "u1", *now)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 {
		t.Fatalf("expected 1 line (48h horizon), got %+v", lines)
	}
	if strings.Count(lines[0].Text, "Отчёт Александру") != 1 {
		t.Fatalf("duplicated title in evening line: %q", lines[0].Text)
	}
}

func TestImportanceFloorSkipsPrivateBots(t *testing.T) {
	bot := WorkerRun{TriggerKind: TriggerDelta, PromptContext: `{"type":"chat.message","facts":{"chat":"private","bot":"true"}}`}
	if n, _ := importanceFloor(bot, 2, ""); n != 2 {
		t.Fatalf("private bot message lifted to %d, want 2", n)
	}
}
