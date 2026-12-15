package dot

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func newCase(t *testing.T, s *Service, title string) Case {
	t.Helper()
	it, err := s.CreateWatchItem(context.Background(), "u1", WatchItem{Kind: KindCase, Title: title})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.GetCase(context.Background(), "u1", it.ID)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func caseOf(t *testing.T, s *Service, id string) Case {
	t.Helper()
	c, err := s.GetCase(context.Background(), "u1", id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func liveMarks(c Case) []CaseMark {
	var out []CaseMark
	for _, m := range c.Marks {
		if m.live() {
			out = append(out, m)
		}
	}
	return out
}

// The trip Bali → Singapore → Moscow and the moved flight: the same plan with a new time moves the mark (the old one
// stays as «moved» in the history), the same time again changes nothing, the alarm follows.
func TestCaseFlightMovedIsTheSameMark(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	c := newCase(t, s, "Поездка Бали → Сингапур → Москва")
	bali := CaseMark{Kind: MarkWindow, Label: "Бали", At: mskAt(2026, 12, 27, 0, 0).UnixMilli(), EndAt: mskAt(2027, 1, 9, 23, 59).UnixMilli(), Precision: PrecDay}
	flight := CaseMark{Kind: MarkEvent, Label: "Рейс в Сингапур", At: mskAt(2027, 1, 9, 7, 15).UnixMilli()}
	stay := CaseMark{Kind: MarkDuration, Label: "Сингапур", DurationMs: 5 * 86400000}
	for _, m := range []CaseMark{bali, flight, stay} {
		if _, _, err := s.UpsertMark(ctx, "u1", c.ID, m, "план поездки", ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, moved, err := s.UpsertMark(ctx, "u1", c.ID, flight, "то же", ""); err != nil || moved {
		t.Fatalf("same time again: moved=%v err=%v", moved, err)
	}
	if got := len(caseOf(t, s, c.ID).Marks); got != 3 {
		t.Fatalf("marks %d, want 3", got)
	}
	flight.At = mskAt(2027, 1, 10, 7, 15).UnixMilli()
	flight.Label = "рейс  в сингапур"
	nm, moved, err := s.UpsertMark(ctx, "u1", c.ID, flight, "авиакомпания перенесла рейс", "")
	if err != nil || !moved {
		t.Fatalf("moved=%v err=%v", moved, err)
	}
	got := caseOf(t, s, c.ID)
	if len(got.Marks) != 4 || len(liveMarks(got)) != 3 {
		t.Fatalf("marks %d live %d", len(got.Marks), len(liveMarks(got)))
	}
	var old CaseMark
	for _, m := range got.Marks {
		if m.Status == MarkMoved {
			old = m
		}
	}
	if old.SupersededBy != nm.ID || old.At != mskAt(2027, 1, 9, 7, 15).UnixMilli() {
		t.Fatalf("old version %+v", old)
	}
	found := false
	for _, e := range got.Log {
		if strings.Contains(e.Summary, "отметка перенесена") && strings.Contains(e.Summary, "10.01.2027") && e.Undoable {
			found = true
		}
	}
	if !found {
		t.Fatalf("log %+v", got.Log)
	}
	// The case's alarm is its nearest wake point: the start of Bali (a window wakes at its start).
	if got.WakeAt != bali.At || got.Time.Alarm != bali.At {
		t.Fatalf("alarm %v", time.UnixMilli(got.WakeAt).In(mskLoc))
	}
	// A move rolls back: the old flight is live again, the new one is undone and kept.
	for _, e := range got.Log {
		if strings.Contains(e.Summary, "отметка перенесена") {
			if err := s.UndoCaseLog(ctx, "u1", e.ID, "person"); err != nil {
				t.Fatal(err)
			}
		}
	}
	back := caseOf(t, s, c.ID)
	if len(back.Marks) != 4 {
		t.Fatal("undo deletes nothing")
	}
	for _, m := range back.Marks {
		if m.ID == old.ID && m.Status != MarkFuture {
			t.Fatalf("old flight not back: %+v", m)
		}
		if m.ID == nm.ID && m.Status != MarkCancelled {
			t.Fatalf("new flight not undone: %+v", m)
		}
	}
	_ = now
}

// Knowledge: the same text is one fact; another source saying otherwise of the same subject is a conflict and one
// question; «supersede» with why replaces; the person's word wins; removal is a status; undo deletes nothing.
func TestCaseFactsConflictSupersedeRemove(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	c := newCase(t, s, "ТЗ от лида: экспорт отчётов")
	id1, err := s.AddCaseFact(ctx, "u1", c.ID, CaseFact{Subject: "срок", Text: "Срок — 20.12", SourceKind: "event", Confidence: 0.9, Quote: "до 20.12"}, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := s.AddCaseFact(ctx, "u1", c.ID, CaseFact{Subject: "срок", Text: "срок — 20.12", SourceKind: "event"}, "r1"); again != id1 {
		t.Fatal("same text is the same fact")
	}
	id2, _ := s.AddCaseFact(ctx, "u1", c.ID, CaseFact{Subject: "срок", Text: "Срок — 22.12", SourceKind: "meeting", Confidence: 0.9}, "r2")
	got := caseOf(t, s, c.ID)
	q, ok := caseQuestion(got)
	if !ok || !strings.Contains(q.Text, "20.12") || !strings.Contains(q.Text, "22.12") || len(q.Facts) != 2 {
		t.Fatalf("one question of the conflict: %+v %v", q, ok)
	}
	// A second conflict of the same case joins the same question: at most one question per case.
	_, _ = s.AddCaseFact(ctx, "u1", c.ID, CaseFact{Subject: "формат", Text: "Формат CSV", SourceKind: "event", Confidence: 0.9}, "r1")
	_, _ = s.AddCaseFact(ctx, "u1", c.ID, CaseFact{Subject: "формат", Text: "Формат XLSX", SourceKind: "meeting", Confidence: 0.9}, "r2")
	qs, _ := s.CaseQuestions(ctx, "u1")
	if len(qs) != 1 || len(qs[0].Facts) != 4 {
		t.Fatalf("questions %+v", qs)
	}
	if err := s.AnswerCaseQuestion(ctx, "u1", c.ID, id2, ""); err != nil {
		t.Fatal(err)
	}
	got = caseOf(t, s, c.ID)
	for _, f := range got.Facts {
		if f.ID == id1 && f.ReplacedBy != id2 {
			t.Fatalf("answered: %+v", f)
		}
		if f.ID == id2 && (f.DisputedWith != "" || f.Confidence != 1) {
			t.Fatalf("kept: %+v", f)
		}
	}
	// The thing changed: supersede with why replaces without a question.
	id3, _ := s.AddCaseFact(ctx, "u1", c.ID, CaseFact{Subject: "срок", Text: "Срок — 25.12", SourceKind: "meeting", Status: FactSupersede, Why: "лид перенёс на созвоне"}, "r3")
	got = caseOf(t, s, c.ID)
	for _, f := range got.Facts {
		if f.ID == id2 && f.ReplacedBy != id3 {
			t.Fatalf("superseded: %+v", f)
		}
	}
	// Removal is a status with a reason.
	if _, err := s.AddCaseFact(ctx, "u1", c.ID, CaseFact{Text: "Срок — 25.12", Status: FactRemoved, Why: "ТЗ отменили"}, "r4"); err != nil {
		t.Fatal(err)
	}
	got = caseOf(t, s, c.ID)
	for _, f := range got.Facts {
		if f.ID == id3 && f.ReplacedBy != FactRemoved {
			t.Fatalf("removed: %+v", f)
		}
	}
	// Undo of the removal brings it back; undo of an addition keeps the row as «undone».
	var n int
	for i := len(got.Log) - 1; i >= 0; i-- {
		if got.Log[i].Undoable && got.Log[i].RunID == "r4" {
			if err := s.UndoCaseLog(ctx, "u1", got.Log[i].ID, "person"); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, f := range caseOf(t, s, c.ID).Facts {
		if f.ID == id3 && f.ReplacedBy != "" {
			t.Fatalf("removal not undone: %+v", f)
		}
	}
	_ = s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_case_facts WHERE case_id = ?`, c.ID).Scan(&n)
	if n != 5 {
		t.Fatalf("facts rows %d: nothing is ever deleted", n)
	}
	// The person's word replaces even a surer fact.
	pid, _ := s.AddCaseFact(ctx, "u1", c.ID, CaseFact{Subject: "срок", Text: "Срок — 27.12", SourceKind: "person"}, "")
	for _, f := range caseOf(t, s, c.ID).Facts {
		if f.ID == id3 && f.ReplacedBy != pid {
			t.Fatalf("person: %+v", f)
		}
	}
	if _, err := s.AddCaseFact(ctx, "u1", c.ID, CaseFact{Text: "   "}, ""); err == nil {
		t.Fatal("empty fact")
	}
}

// State under compare-and-set; a stale version loses; closing closes the head, reopening opens it.
func TestCaseStateCASAndPhase(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	c := newCase(t, s, "дз4 по матану")
	v := c.State.Version
	if err := s.SetCasePhase(ctx, "u1", c.ID, PhaseInProgress, "", "начал", "agent", v); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCasePhase(ctx, "u1", c.ID, PhaseWaiting, "", "", "agent", v); err != ErrCaseChanged {
		t.Fatalf("stale version: %v", err)
	}
	if err := s.SetCasePhase(ctx, "u1", c.ID, "nonsense", "", "", "agent", 0); err == nil {
		t.Fatal("bad phase")
	}
	if err := s.SetCasePhase(ctx, "u1", c.ID, PhaseResolved, "сдал дз4", "сдано", "agent", 0); err != nil {
		t.Fatal(err)
	}
	got := caseOf(t, s, c.ID)
	if got.Status != StatusDone || got.State.Phase != PhaseResolved || got.State.Resolution != "сдал дз4" || got.State.Version <= v+1 {
		t.Fatalf("closed: %+v %+v", got.WatchItem, got.State)
	}
	if err := s.SetCasePhase(ctx, "u1", c.ID, PhaseOpen, "", "снова", "person", 0); err != nil {
		t.Fatal(err)
	}
	got = caseOf(t, s, c.ID)
	reopened := false
	for _, e := range got.Log {
		reopened = reopened || e.Kind == "reopen"
	}
	if got.Status != StatusActive || !reopened {
		t.Fatalf("reopen: %s %+v", got.Status, got.Log)
	}
}

// A conditional mark waits for its anchor; when the anchor is done it gets its time (anchor + offset). The awaited
// reply's watcher fulfils its mark.
func TestConditionalAndAwaitingFulfilled(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	c := newCase(t, s, "Выкат и проверка")
	deploy, _, _ := s.UpsertMark(ctx, "u1", c.ID, CaseMark{Kind: MarkDeadline, Label: "выкат", At: now.Add(48 * time.Hour).UnixMilli()}, "", "")
	check, _, err := s.UpsertMark(ctx, "u1", c.ID, CaseMark{Kind: MarkConditional, Label: "проверить метрики", AnchorMark: deploy.ID, OffsetMs: 2 * 86400000}, "", "")
	if err != nil || check.At != 0 {
		t.Fatalf("conditional waits: %+v %v", check, err)
	}
	var hooked []caseWatchRequest
	oldHook := caseWatchHook
	caseWatchHook = func(_ context.Context, _ *Service, _, _ string, spec caseWatchRequest) (string, error) {
		hooked = append(hooked, spec)
		return "dw_watch1", nil
	}
	defer func() { caseWatchHook = oldHook }()
	aw, _, _ := s.UpsertMark(ctx, "u1", c.ID, CaseMark{Kind: MarkAwaiting, Label: "ответ про слоты", AwaitFrom: "tg:@kirill", AwaitThread: "telegram:-1000000000401",
		AwaitMessage: "55", At: now.UnixMilli(), WaitMs: 86400000}, "", "")
	if len(hooked) != 1 || hooked[0].Kind != "reply" || !hooked[0].NotMine || hooked[0].MarkID != aw.ID || hooked[0].Until != now.UnixMilli()+86400000 {
		t.Fatalf("watcher request %+v", hooked)
	}
	if _, err := s.SetMarkStatus(ctx, "u1", deploy.ID, MarkDone, "выкатили", "agent"); err != nil {
		t.Fatal(err)
	}
	got := caseOf(t, s, c.ID)
	for _, m := range got.Marks {
		if m.ID == check.ID && m.At != now.UnixMilli()+2*86400000 {
			t.Fatalf("conditional resolved at %v", m.At)
		}
		if m.ID == aw.ID && m.WatcherID != "dw_watch1" {
			t.Fatalf("watcher id kept: %+v", m)
		}
	}
	if err := s.MarkFulfilled(ctx, "u1", aw.ID, "Глеб ответил: слоты в среду"); err != nil {
		t.Fatal(err)
	}
	for _, m := range caseOf(t, s, c.ID).Marks {
		if m.ID == aw.ID && m.Status != MarkDone {
			t.Fatalf("awaited reply done: %+v", m)
		}
	}
}

// Time passes: the deadline becomes «просрочено», the awaited reply «так и не ответили», both in the history once;
// the alarm of the case woke it at the lead time.
func TestTickMarksOverdueAndUnanswered(t *testing.T) {
	s, links, now, _ := setupDot(t)
	links.online["m1"] = true
	ctx := context.Background()
	c := newCase(t, s, "дз5")
	_, _, _ = s.UpsertMark(ctx, "u1", c.ID, CaseMark{Kind: MarkDeadline, Label: "дз5", At: now.Add(2 * time.Hour).UnixMilli()}, "", "")
	_, _, _ = s.UpsertMark(ctx, "u1", c.ID, CaseMark{Kind: MarkAwaiting, Label: "ответ Тимофея", AwaitFrom: "Тимофей", At: now.UnixMilli(), WaitMs: 3600000}, "", "")
	c = caseOf(t, s, c.ID)
	if c.WakeAt != now.Add(time.Hour).UnixMilli() {
		t.Fatalf("alarm at the awaited reply's end: %v", time.UnixMilli(c.WakeAt))
	}
	*now = now.Add(3 * time.Hour)
	s.Tick(ctx)
	s.Tick(ctx)
	got := caseOf(t, s, c.ID)
	if len(got.Time.Overdue) != 1 || len(got.Time.Unanswered) != 1 {
		t.Fatalf("overdue %d unanswered %d", len(got.Time.Overdue), len(got.Time.Unanswered))
	}
	nOver, nUn := 0, 0
	for _, e := range got.Log {
		if strings.HasPrefix(e.Summary, "срок прошёл") {
			nOver++
		}
		if strings.HasPrefix(e.Summary, "так и не ответили") {
			nUn++
		}
	}
	if nOver != 1 || nUn != 1 {
		t.Fatalf("logged once: %d %d", nOver, nUn)
	}
	if !strings.Contains(caseWakeReason(got, *now), "так и не ответили") {
		t.Fatal("wake reason")
	}
}

// A wake set by hand (a snooze, --watch-wake) is kept when it comes before the marks' alarm (HRN-1916 keeps working).
func TestManualWakeSurvivesMarks(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	c := newCase(t, s, "Созвон с подрядчиком")
	manual := now.Add(30 * time.Minute).UnixMilli()
	if _, err := s.UpdateWatchItem(ctx, "u1", c.ID, WatchPatch{WakeAt: &manual}); err != nil {
		t.Fatal(err)
	}
	_, _, _ = s.UpsertMark(ctx, "u1", c.ID, CaseMark{Kind: MarkDeadline, Label: "договор", At: now.Add(72 * time.Hour).UnixMilli()}, "", "")
	if got := caseOf(t, s, c.ID); got.WakeAt != manual {
		t.Fatalf("manual wake lost: %v", got.WakeAt)
	}
	later := now.Add(100 * time.Hour).UnixMilli()
	_, _ = s.UpdateWatchItem(ctx, "u1", c.ID, WatchPatch{WakeAt: &later})
	s.refreshCaseAlarm(ctx, "u1", c.ID)
	if got := caseOf(t, s, c.ID); got.WakeAt != got.Time.Alarm {
		t.Fatalf("the marks' alarm comes first: %v vs %v", got.WakeAt, got.Time.Alarm)
	}
}

func routedEvent(t *testing.T, s *Service, e BusDeltaContext) WorkerRun {
	t.Helper()
	raw, _ := json.Marshal(e)
	run, err := s.QueueRun(context.Background(), "u1", TriggerDelta, SourceExternal, "ev:"+e.EventID, "", string(raw))
	if err != nil {
		t.Fatal(err)
	}
	return run
}

// The router binds only on a sure object key. A thread by itself is a suggestion; two cases
// of one chat and no key → a new sorting; one event with the keys of two cases → both; resolved and merged cases
// never.
func TestRouteCaseSureMatchOnly(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	a := newCase(t, s, "Отчёты: экспорт")
	b := newCase(t, s, "Оплата партнёру")
	_, _ = s.AddCaseKeys(ctx, "u1", a.ID, []CaseKey{{KeyIssue, "abc-101"}, {KeyThread, "telegram:-1000000000501"}})
	_, _ = s.AddCaseKeys(ctx, "u1", b.ID, []CaseKey{{KeyIssue, "ABC-202"}, {KeyThread, "telegram:-1000000000501"}})
	ids := func(rs []caseRoute) string {
		var out []string
		for _, r := range rs {
			out = append(out, r.caseID)
		}
		return strings.Join(out, ",")
	}
	// One chat, two cases, no key: no sure case.
	run := routedEvent(t, s, BusDeltaContext{EventID: "e1", Type: "chat.message", Source: "telegram", Thread: "-1000000000501", Summary: "привет"})
	if got := s.routeCase(ctx, run); len(got) != 0 {
		t.Fatalf("doubt binds nothing: %s", ids(got))
	}
	// A key decides.
	run = routedEvent(t, s, BusDeltaContext{EventID: "e2", Type: "chat.message", Source: "telegram", Thread: "-1000000000501", Summary: "по ABC-101 готово"})
	if got := ids(s.routeCase(ctx, run)); got != a.ID {
		t.Fatalf("key: %s", got)
	}
	// Two keys: both cases, the one of the conversation first.
	run = routedEvent(t, s, BusDeltaContext{EventID: "e3", Type: "meeting.summary", Source: "granola", Summary: "обсудили ABC-101 и ABC-202"})
	if got := s.routeCase(ctx, run); len(got) != 2 {
		t.Fatalf("two cases: %s", ids(got))
	}
	routed, sorted := s.routeToCase(ctx, run)
	if !sorted || routed.WatchItemID == "" {
		t.Fatalf("routed %+v", routed)
	}
	if cs := s.casesOfRun(ctx, routed); len(cs) != 2 {
		t.Fatalf("cases of run %d", len(cs))
	}
	// A single case of a conversation is only a reading suggestion.
	c := newCase(t, s, "Баскетбол")
	_, _ = s.AddCaseKeys(ctx, "u1", c.ID, []CaseKey{{KeyThread, "telegram:-1000000000777"}})
	run = routedEvent(t, s, BusDeltaContext{EventID: "e4", Type: "chat.message", Source: "telegram", Thread: "-1000000000777", Summary: "+"})
	if got := s.routeCase(ctx, run); len(got) != 1 || got[0].caseID != c.ID || !got[0].soft || s.eventOfOpenCase(ctx, run) {
		t.Fatalf("conversation must not bind: %+v", got)
	}
	// Resolved cases do not take events.
	_ = s.SetCasePhase(ctx, "u1", c.ID, PhaseResolved, "сыграли", "", "agent", 0)
	if got := s.routeCase(ctx, run); len(got) != 0 {
		t.Fatalf("resolved: %s", ids(got))
	}
	// A segment of a chat routes by the keys of all its messages.
	seg := s.RouteSegment(ctx, "u1", []BusDeltaContext{{EventID: "s1", Type: "chat.message", Source: "telegram", Thread: "-1000000000999", Summary: "ну что"},
		{EventID: "s2", Type: "chat.message", Source: "telegram", Thread: "-1000000000999", Summary: "ABC-202 оплатили"}})
	if len(seg.CaseIDs) != 1 || seg.CaseIDs[0] != b.ID {
		t.Fatalf("segment %+v", seg)
	}
	if !s.eventOfOpenCase(ctx, routedEvent(t, s, BusDeltaContext{EventID: "e5", Type: "chat.message", Source: "telegram", Summary: "ABC-202"})) {
		t.Fatal("an event of an open case passes the filter")
	}
}

// The cheap check: the person answered in the chat of a case that waits for them → no sorting, the case leaves the
// focus; an unsure check → the sorting runs inside the case.
func TestAnsweredInChatLeavesFocus(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	c := newCase(t, s, "Глеб переспрашивает про 4-е")
	_, _ = s.AddCaseKeys(ctx, "u1", c.ID, []CaseKey{{KeyThread, "telegram:-1000000000601"}, {KeyIssue, "ABC-601"}})
	if err := s.setAttention(ctx, "u1", c.ID, AttnWaitsMe, "Глеб спрашивает: ты 4-го улетаешь?", now.Add(6*time.Hour).UnixMilli(), "agent", ""); err != nil {
		t.Fatal(err)
	}
	f, _ := s.CaseFocus(ctx, "u1")
	if len(f.Items) != 1 || f.Items[0].Why != "Глеб спрашивает: ты 4-го улетаешь?" {
		t.Fatalf("focus %+v", f)
	}
	p := 0.4
	caseCheapAsk = func(context.Context, *Service, string, string) (float64, error) { return p, nil }
	defer func() { caseCheapAsk = nil }()
	own := BusDeltaContext{EventID: "own1", Type: "chat.message", Source: "telegram", Thread: "-1000000000601", Summary: "ABC-601", Mine: true, Facts: map[string]string{"text": "да, 4-го вечером"}}
	run := routedEvent(t, s, own)
	if r, sorted := s.routeToCase(ctx, run); !sorted || r.WatchItemID != c.ID {
		t.Fatal("unsure: sorted inside the case")
	}
	p = 0.9
	own.EventID = "own2"
	run = routedEvent(t, s, own)
	if _, sorted := s.routeToCase(ctx, run); sorted {
		t.Fatal("sure: no sorting")
	}
	var status, reason string
	_ = s.d.DB.QueryRow(ctx, `SELECT status, skip_reason FROM dot_worker_runs WHERE id = ?`, run.ID).Scan(&status, &reason)
	if status != RunSkipped || reason != "case_answered:"+c.ID {
		t.Fatalf("run %s %s", status, reason)
	}
	if f, _ = s.CaseFocus(ctx, "u1"); len(f.Items) != 0 {
		t.Fatalf("focus after the answer %+v", f.Items)
	}
}

// Attention expires quietly; an important one goes to «могло потеряться»; the person's «уже ответил» and
// «неактуально» are marks too; the focus is at most 7 lines, overdue and nearest deadline first.
func TestAttentionExpiryAndFocusOrder(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	var ids []string
	for i := 0; i < 9; i++ {
		c := newCase(t, s, "дело "+string(rune('A'+i)))
		ids = append(ids, c.ID)
		imp := i % 5
		_, _ = s.patchCaseState(ctx, s.d.DB, c.ID, 0, casePatch{Importance: &imp})
		_ = s.setAttention(ctx, "u1", c.ID, AttnWaitsMe, "ждут ответ "+c.Title, now.Add(time.Hour).UnixMilli(), "agent", "")
	}
	_, _, _ = s.UpsertMark(ctx, "u1", ids[8], CaseMark{Kind: MarkDeadline, Label: "срок", At: now.Add(-time.Hour).UnixMilli()}, "", "")
	_, _, _ = s.UpsertMark(ctx, "u1", ids[7], CaseMark{Kind: MarkDeadline, Label: "срок", At: now.Add(5 * time.Hour).UnixMilli()}, "", "")
	f, _ := s.CaseFocus(ctx, "u1")
	if len(f.Items) != FocusMax || f.Items[0].CaseID != ids[8] || !f.Items[0].Overdue || f.Items[1].CaseID != ids[7] {
		t.Fatalf("focus %d first %+v", len(f.Items), f.Items[:2])
	}
	if err := s.DismissAttention(ctx, "u1", ids[0], "answered"); err != nil {
		t.Fatal(err)
	}
	if err := s.DismissAttention(ctx, "u1", ids[1], "irrelevant"); err != nil {
		t.Fatal(err)
	}
	if c := caseOf(t, s, ids[1]); c.State.Phase != PhaseCancelled || c.Status != StatusArchived {
		t.Fatalf("irrelevant cancels: %+v", c.State)
	}
	*now = now.Add(2 * time.Hour)
	if err := s.TickAttention(ctx); err != nil {
		t.Fatal(err)
	}
	f, _ = s.CaseFocus(ctx, "u1")
	if len(f.Items) != 0 {
		t.Fatalf("expired attention stays: %+v", f.Items)
	}
	missed, _ := s.MissedCases(ctx, "u1", now.Add(-24*time.Hour))
	if len(missed) != 1 || missed[0].CaseID != ids[4] { // importance 4 of the ones that expired (ids[9] does not exist)
		t.Fatalf("missed %+v", missed)
	}
}

// Merging moves everything into the receiver without breaking links; the merged case answers with the receiver; undo
// puts it all back.
func TestMergeCasesAndUndo(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	a := newCase(t, s, "Оплата организатору X")
	b := newCase(t, s, "Оплата организатору X")
	_, _ = s.AddCaseKeys(ctx, "u1", a.ID, []CaseKey{{KeyIssue, "ABC-7"}})
	_, _ = s.AddCaseKeys(ctx, "u1", b.ID, []CaseKey{{KeyIssue, "ABC-7"}, {KeyThread, "telegram:-1000000000801"}})
	_, _ = s.AddCaseFact(ctx, "u1", b.ID, CaseFact{Text: "Платёж ушёл 05.12"}, "")
	_, _, _ = s.UpsertMark(ctx, "u1", b.ID, CaseMark{Kind: MarkDeadline, Label: "выплата", At: now.Add(48 * time.Hour).UnixMilli()}, "", "")
	if _, err := s.AddItemLink(ctx, "u1", b.ID, ItemLink{RefKind: RefThread, RefID: "telegram:-1000000000801"}); err != nil {
		t.Fatal(err)
	}
	child, _ := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: KindCase, ParentID: b.ID, Title: "проверить выписку"})
	msg, _ := s.AppendMessage(ctx, Message{UserID: "u1", Role: RoleDot, Body: "карточка Б", WatchItemID: b.ID})
	cands := mergeCandidates([]Case{caseOf(t, s, a.ID), caseOf(t, s, b.ID)})
	if len(cands) != 1 || !cands[0].Sure {
		t.Fatalf("sure duplicate: %+v", cands)
	}
	if err := s.MergeCases(ctx, "u1", b.ID, a.ID, "это то же дело", "person"); err != nil {
		t.Fatal(err)
	}
	got := caseOf(t, s, b.ID) // resolves to the receiver
	if got.ID != a.ID || len(got.Facts) != 1 || len(liveMarks(got)) != 1 || len(got.Keys) != 2 {
		t.Fatalf("receiver %+v", got)
	}
	var parent, wid string
	_ = s.d.DB.QueryRow(ctx, `SELECT parent_id FROM dot_watch_items WHERE id = ?`, child.ID).Scan(&parent)
	_ = s.d.DB.QueryRow(ctx, `SELECT watch_item_id FROM dot_messages WHERE id = ?`, msg.ID).Scan(&wid)
	links, _ := s.ListItemLinks(ctx, "u1", a.ID)
	if parent != a.ID || wid != a.ID || len(links) != 1 {
		t.Fatalf("links moved: parent %s card %s links %d", parent, wid, len(links))
	}
	var status string
	_ = s.d.DB.QueryRow(ctx, `SELECT status FROM dot_watch_items WHERE id = ?`, b.ID).Scan(&status)
	if status != StatusArchived {
		t.Fatalf("merged head %s", status)
	}
	if err := s.MergeCases(ctx, "u1", b.ID, a.ID, "", "person"); err == nil {
		t.Fatal("merged twice")
	}
	// Undo: everything goes back.
	for _, e := range caseOf(t, s, a.ID).Log {
		if e.Kind == "merge" && e.Undoable {
			if err := s.UndoCaseLog(ctx, "u1", e.ID, "person"); err != nil {
				t.Fatal(err)
			}
		}
	}
	back := caseOf(t, s, b.ID)
	if back.ID != b.ID || len(back.Facts) != 1 || len(liveMarks(back)) != 1 || back.Status != StatusActive {
		t.Fatalf("undo: %+v", back.WatchItem)
	}
	_ = s.d.DB.QueryRow(ctx, `SELECT parent_id FROM dot_watch_items WHERE id = ?`, child.ID).Scan(&parent)
	if parent != b.ID {
		t.Fatal("child back")
	}
	if len(caseOf(t, s, a.ID).Facts) != 0 {
		t.Fatal("receiver gave back the facts")
	}
}

// Merge candidates: precision first — different tasks with similar words are not merged; a shared key with another
// title is only a doubt.
func TestMergeCandidatesPrecision(t *testing.T) {
	mk := func(id, title string, keys ...CaseKey) Case {
		return Case{WatchItem: WatchItem{ID: id, Title: title}, Keys: keys}
	}
	cs := []Case{
		mk("a", "Отчёты: экспорт PDF", CaseKey{KeyIssue, "ABC-1"}),
		mk("b", "Отчёты: экспорт XLSX", CaseKey{KeyIssue, "ABC-2"}),
		mk("c", "Демо для партнёра", CaseKey{KeyIssue, "ABC-1"}),
		mk("d", "Отчёты: экспорт PDF", CaseKey{KeyIssue, "ABC-1"}),
	}
	got := mergeCandidates(cs)
	sure := map[string]bool{}
	for _, mc := range got {
		if mc.Sure {
			sure[mc.A+mc.B] = true
		}
	}
	if !sure["ad"] || sure["ab"] || sure["ac"] || sure["cd"] || len(sure) != 1 {
		t.Fatalf("sure pairs %v", sure)
	}
}

// Upkeep: daily merges sure duplicates and closes cases whose result was given; weekly closes quiet cases and
// releases watch items under closed cases; both are idempotent.
func TestCaseUpkeepDailyWeekly(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	a := newCase(t, s, "Билеты в Сингапур")
	b := newCase(t, s, "билеты в сингапур")
	_, _ = s.AddCaseKeys(ctx, "u1", a.ID, []CaseKey{{KeyURL, "https://tickets.example.com/order/42"}})
	_, _ = s.AddCaseKeys(ctx, "u1", b.ID, []CaseKey{{KeyURL, "https://tickets.example.com/order/42/"}})
	done := newCase(t, s, "дз3")
	m, _, _ := s.UpsertMark(ctx, "u1", done.ID, CaseMark{Kind: MarkDeadline, Label: "дз3", At: now.Add(time.Hour).UnixMilli()}, "", "")
	_, _ = s.SetMarkStatus(ctx, "u1", m.ID, MarkDone, "сдал", "agent")
	quiet := newCase(t, s, "Идея про подкаст")
	waits := newCase(t, s, "Ответить Ане")
	_ = s.setAttention(ctx, "u1", waits.ID, AttnWaitsMe, "Аня ждёт ответ", 0, "agent", "")
	watch, _ := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: KindCase, ParentID: quiet.ID, Title: "наблюдатель"})
	*now = now.Add(22 * 24 * time.Hour)
	rep, err := s.DailyCaseUpkeep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Merged) != 1 || !strings.Contains(strings.Join(rep.Closed, ","), done.ID) {
		t.Fatalf("daily %+v", rep)
	}
	again, _ := s.DailyCaseUpkeep(ctx)
	if len(again.Merged) != 0 || len(again.Closed) != 0 {
		t.Fatalf("daily twice %+v", again)
	}
	wrep, err := s.WeeklyCaseUpkeep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	closed := strings.Join(wrep.Closed, ",")
	if !strings.Contains(closed, quiet.ID) || strings.Contains(closed, waits.ID) {
		t.Fatalf("weekly closed %s", closed)
	}
	if len(wrep.Released) != 1 || wrep.Released[0] != watch.ID {
		t.Fatalf("released %+v", wrep.Released)
	}
	w2, _ := s.WeeklyCaseUpkeep(ctx)
	if len(w2.Closed) != 0 || len(w2.Released) != 0 {
		t.Fatalf("weekly twice %+v", w2)
	}
	c := caseOf(t, s, quiet.ID)
	if c.State.CloseReason == "" || !strings.Contains(c.State.CloseReason, "затихло") {
		t.Fatalf("reason %+v", c.State)
	}
}

// Carry-over of the cases from before: keys, people and facts from links and notes, a mark from wake_at, attention
// «просто знать»; mirrors of tracker tasks go to the archive by status; nothing of the old rows changes otherwise;
// running it twice changes nothing.
func TestCarryOverLegacyCases(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	old, _ := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: KindCase, Title: "Учёба: SE", Notes: "Домашки по SE\n04.12 · решение: сдаём в паре с Аней",
		WakeAt: now.Add(24 * time.Hour).UnixMilli()})
	_, _ = s.AddItemLink(ctx, "u1", old.ID, ItemLink{RefKind: RefThread, RefID: "telegram:-1000000000901"})
	_, _ = s.AddItemLink(ctx, "u1", old.ID, ItemLink{RefKind: RefPerson, RefID: "telegram:anya", Title: "Аня"})
	mirror, _ := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: KindCase, Title: "ABC-55 Экспорт", ExternalRef: "ABC-55"})
	if err := s.CarryOverCases(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.CarryOverCases(ctx); err != nil {
		t.Fatal(err)
	}
	c := caseOf(t, s, old.ID)
	if len(c.Keys) != 2 || len(c.Members) != 1 || len(c.Facts) != 1 || len(liveMarks(c)) != 1 || c.State.Attention != AttnFYI {
		t.Fatalf("carried %+v", c)
	}
	if c.Notes != old.Notes {
		t.Fatal("notes untouched")
	}
	mc := caseOf(t, s, mirror.ID)
	if mc.State.Phase != PhaseCancelled || mc.Status != StatusArchived || !strings.Contains(mc.State.CloseReason, "зеркало") {
		t.Fatalf("mirror %+v %s", mc.State, mc.Status)
	}
	var created int
	_ = s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_case_log WHERE case_id = ? AND kind = 'created'`, old.ID).Scan(&created)
	if created != 1 {
		t.Fatalf("carried twice: %d", created)
	}
}

// A wrong link event ↔ case comes off, and what that run changed in the case rolls back.
func TestUnlinkRollsBackTheRunsEdits(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	c := newCase(t, s, "Ремонт")
	run := routedEvent(t, s, BusDeltaContext{EventID: "ev-x", Type: "chat.message", Source: "telegram", Summary: "x"})
	ev, _ := caseEventOf(run)
	s.linkCaseEvent(ctx, run, c.ID, ev, "по словам", 0.5)
	fid, _ := s.AddCaseFact(ctx, "u1", c.ID, CaseFact{Text: "Плитку привезут в среду"}, run.ID)
	n, err := s.UnlinkCaseEvent(ctx, "u1", c.ID, "ev-x", "не про это")
	if err != nil || n != 1 {
		t.Fatalf("undone %d %v", n, err)
	}
	for _, f := range caseOf(t, s, c.ID).Facts {
		if f.ID == fid && f.ReplacedBy != FactUndone {
			t.Fatalf("fact kept as undone: %+v", f)
		}
	}
}

// Delivery rules of a case's urgent push: once per rise of urgency, not more often than every 6 hours, not at night.
func TestCaseRingRules(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	c := newCase(t, s, "Пожар с оплатами")
	*now = time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC) // 12:00 MSK
	if !s.caseRingAllowed(ctx, "u1", c.ID, 4, false) {
		t.Fatal("silent bell")
	}
	if !s.caseRingAllowed(ctx, "u1", c.ID, 4, true) {
		t.Fatal("first ring: the silent bell does not count")
	}
	if s.caseRingAllowed(ctx, "u1", c.ID, 4, true) {
		t.Fatal("same urgency again")
	}
	*now = now.Add(time.Hour)
	if !s.caseRingAllowed(ctx, "u1", c.ID, 5, true) {
		t.Fatal("rise to 5 rings")
	}
	*now = time.Date(2026, 12, 5, 21, 0, 0, 0, time.UTC) // 00:00 MSK
	c2 := newCase(t, s, "Ночное")
	if s.caseRingAllowed(ctx, "u1", c2.ID, 4, true) {
		t.Fatal("quiet hours")
	}
	if !s.caseRingAllowed(ctx, "u1", "", 4, true) {
		t.Fatal("no case: no rule")
	}
}
