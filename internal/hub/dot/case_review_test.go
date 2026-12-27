package dot

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"

	"github.com/ly-solutions/harnessly/internal/dotreport"
)

func layersArtifact(l dotreport.Layers) map[string]any {
	raw, _ := json.Marshal(l)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return map[string]any{"kind": dotreport.LayersKind, "layers": m}
}

func conf(v float64) dotreport.Scores {
	return dotreport.Scores{Confidence: &v, Relevance: &v, Novelty: &v}
}

// sortInCase queues an event of the case's chat, dispatches it and returns the run with its result token.
func sortInCase(t *testing.T, s *Service, links *fakeLinks, now *time.Time, e BusDeltaContext) (WorkerRun, string) {
	t.Helper()
	ctx := context.Background()
	run := routedEvent(t, s, e)
	for try := 0; try < 3; try++ {
		if err := s.DispatchQueued(ctx); err != nil {
			t.Fatal(err)
		}
		for i, op := range links.ops {
			if (op == opConversationsStart || op == hubproto.OpConversationsStartReadOnly) && links.calls[i]["runId"] == run.ID {
				_ = s.d.DB.QueryRow(ctx, `SELECT watch_item_id FROM dot_worker_runs WHERE id = ?`, run.ID).Scan(&run.WatchItemID)
				return run, links.calls[i]["resultToken"].(string)
			}
		}
		*now = now.Add(2 * time.Minute)
	}
	var st, skip string
	_ = s.d.DB.QueryRow(ctx, `SELECT status, COALESCE(skip_reason,'') FROM dot_worker_runs WHERE id = ?`, run.ID).Scan(&st, &skip)
	t.Fatalf("not started: %s %s ops %v", st, skip, links.ops)
	return run, ""
}

// reportInCase reports a run; a sorting that passes the bar goes on to its work step, which reports the same.
func reportInCase(t *testing.T, s *Service, links *fakeLinks, run WorkerRun, token string, rep WorkerReport) *Message {
	t.Helper()
	ctx := context.Background()
	rep.RunID, rep.ResultToken = run.ID, token
	msg, err := s.HandleReport(ctx, rep)
	if err != nil {
		t.Fatal(err)
	}
	var st string
	_ = s.d.DB.QueryRow(ctx, `SELECT status FROM dot_worker_runs WHERE id = ?`, run.ID).Scan(&st)
	if st != RunQueued {
		return msg
	}
	n := len(links.ops)
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	for i := n; i < len(links.ops); i++ {
		if links.calls[i]["runId"] == run.ID && links.calls[i]["resultToken"] != nil {
			rep.ResultToken = links.calls[i]["resultToken"].(string)
		}
	}
	msg, err = s.HandleReport(ctx, rep)
	if err != nil {
		t.Fatal(err)
	}
	return msg
}

func cardsOf(t *testing.T, s *Service, caseID string) []string {
	t.Helper()
	rows, err := s.d.DB.Query(context.Background(), `SELECT id FROM dot_messages WHERE watch_item_id = ?`, caseID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	return ids
}

// A sorting inside a case: «moved» edits the structure and redraws THE SAME card with «Обновлено после…»;
// an item without a verbatim quote is refused; the same event again changes nothing; «unchanged» keeps the card.
func TestSortingInsideCaseEditsTheSameCard(t *testing.T) {
	s, links, now, _ := setupDot(t)
	links.online["m1"] = true
	ctx := context.Background()
	c := newCase(t, s, "ТЗ от лида: экспорт отчётов")
	_, _ = s.AddCaseKeys(ctx, "u1", c.ID, []CaseKey{{KeyThread, "telegram:-1000000000701"}, {KeyIssue, "ABC-701"}})
	_, _ = s.AddCaseFact(ctx, "u1", c.ID, CaseFact{Subject: "форматы", Text: "Форматы: CSV и PDF", SourceKind: "message", Confidence: 0.9}, "")
	card, _ := s.AppendMessage(ctx, Message{UserID: "u1", Role: RoleDot, Body: "ТЗ: CSV и PDF до 15.12", WatchItemID: c.ID})
	if _, err := s.patchCaseState(ctx, s.d.DB, c.ID, 0, casePatch{CardMessageID: &card.ID}); err != nil {
		t.Fatal(err)
	}

	text := "Созвон: PDF убираем, вместо него XLSX. Срок сдвигаем на 18.12."
	ev := BusDeltaContext{EventID: "call-1", Type: "chat.message", Source: "telegram", Thread: "-1000000000701", Summary: "ABC-701", Actor: "Лид",
		At: "2026-12-05T15:00:00Z", Facts: map[string]string{"chat": "private", "text": text}}
	run, token := sortInCase(t, s, links, now, ev)
	if run.WatchItemID != c.ID {
		t.Fatalf("routed to %q", run.WatchItemID)
	}
	l := dotreport.Layers{
		Knowledge: []dotreport.Item{
			{Text: "Форматы: CSV и XLSX", Kind: "fact", Subject: "форматы", Status: FactSupersede, Why: "лид поменял на созвоне",
				Quote: "PDF убираем, вместо него XLSX", Scores: conf(0.9)},
			{Text: "Бюджет 500 тысяч", Kind: "fact", Subject: "бюджет", Quote: "бюджет 500 тысяч", Scores: conf(0.9)},
		},
		Temporal:  []dotreport.Item{{Text: "сдать ТЗ", Kind: "deadline", Label: "сдача ТЗ", When: "18.12", Quote: "Срок сдвигаем на 18.12", Scores: conf(0.9)}},
		Case:      &dotreport.CaseOutcome{Outcome: dotreport.CaseMoved, Why: "состав и срок поменялись"},
		Attention: &dotreport.Attention{Importance: 3, Scores: conf(0.9)},
	}
	arts := append(checkedFeedArtifacts("Проверь новое ТЗ"), layersArtifact(l))
	msg := reportInCase(t, s, links, run, token, WorkerReport{Body: "ТЗ поменялось", Importance: 3,
		ImportanceWhy: "срок и состав", RoutineArtifacts: arts})
	var err error
	if msg == nil {
		g := caseOf(t, s, c.ID)
		var st, skip string
		_ = s.d.DB.QueryRow(ctx, `SELECT status, COALESCE(skip_reason,'') FROM dot_worker_runs WHERE id = ?`, run.ID).Scan(&st, &skip)
		b, _ := json.MarshalIndent(g.Log, "", " ")
		t.Fatalf("report: %v run %s %s facts %d marks %d log %s", err, st, skip, len(g.Facts), len(g.Marks), b)
	}
	if msg.ID != card.ID || len(cardsOf(t, s, c.ID)) != 1 {
		t.Fatalf("one card per case: got %s, cards %v", msg.ID, cardsOf(t, s, c.ID))
	}
	if !strings.Contains(msg.Body, "ТЗ поменялось") || !strings.Contains(msg.Body, "XLSX") {
		t.Fatalf("card body %q", msg.Body)
	}
	got := caseOf(t, s, c.ID)
	var live []string
	for _, f := range got.Facts {
		if f.ReplacedBy == "" {
			live = append(live, f.Text)
		}
	}
	if strings.Join(live, "|") != "Форматы: CSV и XLSX" {
		t.Fatalf("facts %v (the invented budget must be refused)", live)
	}
	ms := liveMarks(got)
	if len(ms) != 1 || ms[0].Kind != MarkDeadline || !strings.Contains(describeMark(ms[0], s.d.Now()), "18.12.2026") {
		t.Fatalf("marks %+v", ms)
	}
	if got.State.Version < 2 {
		t.Fatalf("version %d", got.State.Version)
	}

	// The update of an existing card owes exactly the same work step as first publication.
	if err = s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	var workID string
	if err = s.d.DB.QueryRow(ctx, `SELECT id FROM dot_worker_runs WHERE dedupe_key=? AND user_id=?`, run.DedupeKey+":work", run.UserID).Scan(&workID); err != nil {
		t.Fatal(err)
	}
	var workToken string
	for _, call := range links.calls {
		if call["runId"] == workID {
			workToken, _ = call["resultToken"].(string)
		}
	}
	worked, err := s.HandleReport(ctx, WorkerReport{RunID: workID, ResultToken: workToken, Body: "Итог сверки: XLSX", Importance: 3, ImportanceWhy: "срок и состав", RoutineArtifacts: checkedFeedArtifacts("Проверь новое ТЗ")})
	if err != nil || worked == nil || worked.ID != card.ID || worked.CaseVersion != msg.CaseVersion+1 {
		t.Fatalf("work did not enrich the live card: %+v %v", worked, err)
	}
	// A redelivery maps to the completed run and must not start another worker.
	starts := len(links.calls)
	run2 := routedEvent(t, s, ev)
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	if run2.ID != run.ID || len(links.calls) != starts {
		t.Fatal("redelivery started another worker")
	}
	if _, err := s.HandleReport(ctx, WorkerReport{RunID: run.ID, ResultToken: token, Body: "replayed report"}); err == nil {
		t.Fatal("spent report token accepted")
	}
	if cs := cardsOf(t, s, c.ID); len(cs) != 1 {
		t.Fatalf("a repeated event made a card: %v", cs)
	}
	if again := caseOf(t, s, c.ID); len(again.Facts) != len(got.Facts) || len(again.Marks) != len(got.Marks) {
		t.Fatalf("edits applied twice: facts %d→%d marks %d→%d", len(got.Facts), len(again.Facts), len(got.Marks), len(again.Marks))
	}

	// Nothing changed: no new card, the old one stays as it is.
	ev3 := BusDeltaContext{EventID: "thanks-1", Type: "chat.message", Source: "telegram", Thread: "-1000000000701", Summary: "ABC-701", Actor: "Лид",
		At: "2026-12-05T15:30:00Z", Facts: map[string]string{"chat": "private", "text": "спасибо 👍"}}
	run3, token3 := sortInCase(t, s, links, now, ev3)
	before := caseOf(t, s, c.ID)
	m3 := reportInCase(t, s, links, run3, token3, WorkerReport{Body: "Ничего нового", Importance: 1,
		ImportanceWhy: "спасибо", RoutineArtifacts: []map[string]any{layersArtifact(dotreport.Layers{Case: &dotreport.CaseOutcome{Outcome: dotreport.CaseUnchanged},
			Attention: &dotreport.Attention{Importance: 1, Scores: conf(0.9)}})}})
	if m3 != nil && m3.ID != card.ID {
		t.Fatalf("unchanged made a card %+v", m3)
	}
	current, err := s.getMessage(ctx, "u1", card.ID)
	if err != nil || current.CaseVersion != worked.CaseVersion || current.CreatedAt != worked.CreatedAt {
		t.Fatalf("unchanged bumped card: %+v %v", current, err)
	}
	after := caseOf(t, s, c.ID)
	if len(cardsOf(t, s, c.ID)) != 1 || len(after.Facts) != len(before.Facts) {
		t.Fatalf("unchanged touched the case: cards %v facts %d→%d msg %+v", cardsOf(t, s, c.ID), len(before.Facts), len(after.Facts), m3)
	}
}

func TestV14EndingTimeMarkCannotGuessOrCreate(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	c := newCase(t, s, "Active fixture")
	run := WorkerRun{ID: "test-run", UserID: "u1", WatchItemID: c.ID, TriggerKind: TriggerDelta}
	add := func(key string) CaseMark {
		m, _, err := s.UpsertMark(ctx, "u1", c.ID, CaseMark{Key: key, EpisodeID: key, Kind: MarkDeadline, Label: "Оплатить счёт", At: now.Add(time.Hour).UnixMilli()}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	first := add("one")
	check := func(it dotreport.Item, want bool) {
		t.Helper()
		it.Status = "done"
		it.Kind = "deadline"
		err := s.applyBoundMarkItem(ctx, run, c.ID, it, "event", "demo", *now, nil)
		if (err == nil) != want {
			t.Fatalf("mark %+v: %v", it, err)
		}
	}
	check(dotreport.Item{Key: "no-such-id", Label: first.Label}, false)
	check(dotreport.Item{EpisodeID: "different", Key: first.Key}, false)
	check(dotreport.Item{Text: "Проверка совсем другого счёта"}, false)
	second := add("two")
	check(dotreport.Item{Label: first.Label}, false)
	check(dotreport.Item{Key: second.ID, Text: "отменено"}, true)
	current := caseOf(t, s, c.ID)
	for _, m := range current.Marks {
		if m.ID == first.ID && m.Status != MarkFuture || m.ID == second.ID && m.Status != MarkDone {
			t.Fatal(m.ID, m.Status)
		}
	}
	if got := s.findLayerCase(ctx, run, "Never opened", nil, false); got != "" {
		t.Fatalf("created an empty case %s", got)
	}
	if got := s.findLayerCase(ctx, run, c.Title, nil, false); got != c.ID {
		t.Fatal("no exact case")
	}
	newCase(t, s, c.Title)
	if got := s.findLayerCase(ctx, run, c.Title, nil, false); got != "" {
		t.Fatal("ambiguous title closed a mark")
	}
}
