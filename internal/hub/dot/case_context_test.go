package dot

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
)

// caseRun queues an event the way the bus does and marks it running; it returns the run and its token.
func caseRun(t *testing.T, s *Service, ev BusDeltaContext, sourceKind string) (WorkerRun, string) {
	t.Helper()
	ctx := context.Background()
	raw, _ := json.Marshal(ev)
	run, err := s.QueueRun(ctx, "u1", TriggerDelta, sourceKind, "bus:"+ev.Source+":"+ev.Thread+":"+ev.EventID, "", string(raw))
	if err != nil {
		t.Fatal(err)
	}
	tok, hash := newToken()
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status = ?, result_token_hash = ?, machine_id = 'm1' WHERE id = ?`,
		RunRunning, hash, run.ID); err != nil {
		t.Fatal(err)
	}
	run.SafetyMode = SafetyModeFor(sourceKind)
	return run, tok
}

func caseReport(t *testing.T, s *Service, run WorkerRun, tok, summary, outcome string, artifacts ...map[string]any) {
	t.Helper()
	if err := s.takeMachineReport(context.Background(), "m1", machineReport{RunID: run.ID, ResultToken: tok, Summary: summary,
		Outcome: outcome, Artifacts: artifacts}); err != nil {
		t.Fatal(err)
	}
}

// Control case «теннис Серёги» (Раунд 3): an own Telegram message «в четверг в 19 на корте — буду» becomes a reminder
// with an alarm; the conversation is linked to it, and when the alarm wakes a worker its prompt carries the case with
// the conversation to check for a cancellation.
func TestCaseControlTennisAlarmCarriesConversation(t *testing.T) {
	s, links, now, _ := setupDot(t)
	ctx := context.Background()
	links.online["m1"] = true
	ev := BusDeltaContext{EventID: "ev1", Type: "chat.message", Source: "telegram-account", Mine: true, Thread: "tg:5001",
		Summary: "в четверг в 19 на корте — буду"}
	run, tok := caseRun(t, s, ev, SourceOwn)
	prompt := s.buildWorkerPrompt(run)
	for _, want := range []string{"Связанного дела нет.", "собственное сообщение человека", "Ищи контекст вокруг события"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt misses %q:\n%s", want, prompt)
		}
	}
	thursday := time.Date(2026, 12, 3, 14, 50, 0, 0, time.UTC) // 17:50 МСК, 70 min before the court
	caseReport(t, s, run, tok, "Теннис в четверг в 19:00 — поставил будильник", "quiet", map[string]any{
		"kind": "watch_upsert", "watchKind": "reminder", "title": "Теннис в четверг в 19:00", "wake": thursday.Format(time.RFC3339),
		"notes": "корт, дорога 40 минут"})
	items, _ := s.ListWatchItems(ctx, "u1")
	if len(items) != 1 || items[0].WakeAt != thursday.UnixMilli() {
		t.Fatalf("reminder: %+v", items)
	}
	if !hasLink(items[0], RefThread, "telegram-account:tg:5001") || !hasLink(items[0], RefEvent, "ev1") {
		t.Fatalf("the conversation is not linked: %+v", items[0].Links)
	}

	*now = thursday.Add(time.Minute)
	if err := s.FireDueAlarms(ctx); err != nil {
		t.Fatal(err)
	}
	var wake WorkerRun
	if err := s.d.DB.QueryRow(ctx, `SELECT id, user_id, trigger_kind, watch_item_id, prompt_context, safety_mode FROM dot_worker_runs
		WHERE trigger_kind = ?`, TriggerWake).Scan(&wake.ID, &wake.UserID, &wake.TriggerKind, &wake.WatchItemID, &wake.PromptContext, &wake.SafetyMode); err != nil {
		t.Fatal(err)
	}
	prompt = s.buildWorkerPrompt(wake)
	for _, want := range []string{"Дело [" + items[0].ID + "]", "разговор telegram-account:tg:5001", "Это будильник дела", "Отменили", "--outcome urgent"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("wake prompt misses %q:\n%s", want, prompt)
		}
	}
}

// Control case «закрытая ABC-1386»: an event of a closed task and an event of a task with an open chat never reach a
// worker (0 slots), even when a case of that task exists.
func TestCaseControlClosedTaskCutByCode(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	if _, err := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: KindCase, Title: "ABC-1386: починить выплаты", ExternalRef: "ABC-1386"}); err != nil {
		t.Fatal(err)
	}
	dec, run, err := s.IngestDelta(ctx, "u1", DeltaEvent{Source: "youtrack", ExternalRef: "ABC-1386", ExternalStatus: "Done",
		Title: "ABC-1386 закрыта", UpdatedAt: now.UnixMilli()})
	if err != nil || dec.Allow || run != nil {
		t.Fatalf("closed task passed the filter: %+v %v %v", dec, run, err)
	}
	dec = EvaluateDelta(DeltaEvent{Source: "youtrack", ExternalRef: "ABC-1386", ExternalStatus: "Open", Title: "ABC-1386",
		UpdatedAt: now.UnixMilli()}, *now, map[string]bool{"ABC-1386": true})
	if dec.Allow {
		t.Fatalf("a task with an open chat passed: %+v", dec)
	}
	var n int
	_ = s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_worker_runs`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d runs queued", n)
	}
}

// Control case «упал CI / партнёр про выплату»: a red pipeline of an MR is bound to the case of its task by the key;
// a partner's message about a payout is a foreign input (read and draft only) and lands in the payout case by its
// conversation, so the worker reads the case before it drafts the answer.
func TestCaseControlCIAndPartnerPayout(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	ciCase, _ := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: KindCase, Title: "ABC-1827: дела в хабе", ExternalRef: "ABC-1827"})
	ci, _ := caseRun(t, s, BusDeltaContext{EventID: "ci1", Type: "webhook.received", Source: "gitlab", Mine: true,
		Ext: "MR !812", Summary: "Pipeline failed: ABC-1827 case binding", Facts: map[string]string{"kind": "ci.failed"}}, SourceOwn)
	prompt := s.buildWorkerPrompt(ci)
	if !strings.Contains(prompt, "Дело ["+ciCase.ID+"]") || !strings.Contains(prompt, "ссылка дела ABC-1827") {
		t.Fatalf("CI event not bound to its task's case:\n%s", prompt)
	}

	first, tok := caseRun(t, s, BusDeltaContext{EventID: "p1", Type: "chat.message", Source: "telegram-account", Actor: "Партнёр Ф",
		Thread: "tg:777", Summary: "когда будет выплата за ноябрь?"}, SourceExternal)
	caseReport(t, s, first, tok, "Партнёр спрашивает про выплату за ноябрь", "", map[string]any{
		"kind": "watch_upsert", "watchKind": "case", "title": "Выплата партнёру Ф за ноябрь", "notes": "ждёт ответа: когда выплата"})
	second, _ := caseRun(t, s, BusDeltaContext{EventID: "p2", Type: "chat.message", Source: "telegram-account", Actor: "Партнёр Ф",
		Thread: "tg:777", Summary: "ау?"}, SourceExternal)
	if second.SafetyMode != SafetyReadOnlyDraft {
		t.Fatalf("partner input is not read-only: %s", second.SafetyMode)
	}
	prompt = s.buildWorkerPrompt(second)
	for _, want := range []string{"Выплата партнёру Ф за ноябрь", "тот же разговор", "в работе", "ждёт ответа: когда выплата", "kind=message"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("partner prompt misses %q:\n%s", want, prompt)
		}
	}
}

// The «Цветы для Элджернона → РАМТ» case: an own message makes a case; a message of another chat that names the same
// play is offered as possibly related by its words, so the worker looks there.
func TestCaseBindsAnotherChatByWords(t *testing.T) {
	s, _, _, _ := setupDot(t)
	own, tok := caseRun(t, s, BusDeltaContext{EventID: "m1", Type: "chat.message", Source: "telegram-account", Mine: true,
		Thread: "tg:mom", Summary: "Мам, пойдёшь на «Цветы для Элджернона»?"}, SourceOwn)
	caseReport(t, s, own, tok, "Спектакль «Цветы для Элджернона»", "", map[string]any{
		"kind": "watch_upsert", "watchKind": "case", "title": "Цветы для Элджернона — билеты маме", "notes": "ищем, где идёт"})
	other, _ := caseRun(t, s, BusDeltaContext{EventID: "m2", Type: "chat.message", Source: "telegram-account", Actor: "Соня",
		Thread: "tg:sonya", Summary: "«Цветы для Элджернона» идут в РАМТ, билеты на сайте"}, SourceExternal)
	prompt := s.buildWorkerPrompt(other)
	if !strings.Contains(prompt, "Возможно связано (похоже по словам") || !strings.Contains(prompt, "Цветы для Элджернона — билеты маме") {
		t.Fatalf("the other chat is not offered:\n%s", prompt)
	}
	noise, _ := caseRun(t, s, BusDeltaContext{EventID: "m3", Type: "chat.message", Source: "telegram-account", Actor: "Бот",
		Thread: "tg:shop", Summary: "Скидки на кроссовки до воскресенья"}, SourceExternal)
	if p := s.buildWorkerPrompt(noise); !strings.Contains(p, "Связанного дела нет.") {
		t.Fatalf("noise bound to a case:\n%s", p)
	}
}

// Binding is by code only and stays small: two strong cards, three weak ones, an event's links capped per case.
func TestMatchCasesRanksAndCaps(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	items := []WatchItem{
		{ID: "a", Kind: KindCase, Status: StatusActive, Title: "Оплаты организатора", UpdatedAt: now.Add(-time.Hour).UnixMilli(),
			Links: []ItemLink{{RefKind: RefThread, RefID: "telegram-account:tg:9"}}},
		{ID: "b", Kind: KindCase, Status: StatusActive, Title: "ABC-58 диск", ExternalRef: "ABC-58", UpdatedAt: now.Add(-20 * 24 * time.Hour).UnixMilli()},
		{ID: "c", Kind: KindCase, Status: StatusDone, Title: "ABC-58 старое", ExternalRef: "ABC-58"},
	}
	ev, _ := caseEventOf(WorkerRun{TriggerKind: TriggerDelta, PromptContext: `{"eventId":"e","type":"chat.message","source":"telegram-account","thread":"tg:9","summary":"и ABC-58 тоже"}`})
	hits := matchCases(ev, items)
	if len(hits) != 2 || hits[0].item.ID != "b" || !hits[0].strong || hits[1].item.ID != "a" || hits[1].strong {
		t.Fatalf("hits: %+v", hits)
	}
	if got := caseActivity(items[1], now); !strings.Contains(got, "давно не трогали") {
		t.Fatalf("stale case reads %q", got)
	}
	if got := caseActivity(items[0], now); !strings.Contains(got, "в работе") {
		t.Fatalf("active case reads %q", got)
	}
}

func TestCaseEvidenceKeepsEventLinksCapped(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	it, _ := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: KindCase, Title: "Шумное дело", ExternalRef: "ABC-1"})
	for i := 0; i < caseEventLinksKeep+5; i++ {
		run, tok := caseRun(t, s, BusDeltaContext{EventID: "e" + string(rune('A'+i)), Type: eventbus.TypeConnectionReady + ".x",
			Source: "radar", Ext: "ABC-1", Summary: "ABC-1 снова"}, SourceExternal)
		caseReport(t, s, run, tok, "тихо", "quiet")
	}
	links, _ := s.ListItemLinks(ctx, "u1", it.ID)
	events := 0
	for _, ln := range links {
		if ln.RefKind == RefEvent {
			events++
		}
	}
	if events != caseEventLinksKeep {
		t.Fatalf("%d event links kept", events)
	}
}

func hasLink(it WatchItem, kind, id string) bool {
	for _, ln := range it.Links {
		if ln.RefKind == kind && ln.RefID == id {
			return true
		}
	}
	return false
}
