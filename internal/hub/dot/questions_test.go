package dot

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
)

// an answer to a question of a case is a fact of the case from the person with confidence 1, and knowledge.
func TestQuestionAnswerIsCaseKnowledge(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = time.Date(2026, 12, 8, 7, 0, 0, 0, time.UTC) // 10:00 MSK
	c := newCase(t, s, "Ярмарка: стенд у партнёра")
	q, err := s.EnqueueQuestion(ctx, "u1", Question{CaseID: c.ID, Subject: "Жорен", Text: "Кто такой Жорен из чата «Квант x Ладья»?",
		Default: "организатор со стороны партнёра", Why: "понимать его сообщения", Tried: []string{"чат", "CRM"}})
	if err != nil || q.Status != QuestionQueued {
		t.Fatalf("%+v %v", q, err)
	}
	*now = now.Add(50 * time.Minute)
	msg, err := s.FlushQuestions(ctx, "u1")
	if err != nil || msg == nil || !strings.Contains(msg.Body, "Жорен") || !strings.Contains(msg.Body, "Молчишь — считаю: организатор") {
		t.Fatalf("message %+v %v", msg, err)
	}
	ack, ok := s.answerFromReply(ctx, "u1", msg.ID, "нет, он подрядчик по свету")
	if !ok || !strings.Contains(ack, "Жорен") {
		t.Fatalf("ack %q %v", ack, ok)
	}
	got := caseOf(t, s, c.ID)
	found := false
	for _, f := range got.Facts {
		if f.SourceKind == "person" && f.Confidence == 1 && strings.Contains(f.Text, "подрядчик") && f.Subject == "Жорен" {
			found = true
		}
	}
	if !found {
		t.Fatalf("case facts %+v", got.Facts)
	}
	if !s.knows(ctx, "u1", subjectKey("жорен")) {
		t.Fatal("knowledge of the subject")
	}
	// What is known is not asked again.
	again, _ := s.EnqueueQuestion(ctx, "u1", Question{Subject: "ЖОРЕН", Text: "Жорен — кто он?", Default: "x", Tried: []string{"чат"}})
	if again.Status != QuestionDropped || again.Reason != "known" {
		t.Fatalf("again %+v", again)
	}
}

// A conflict of sources of a case comes into the same queue; silence takes the newer fact.
func TestCaseConflictGoesThroughQueue(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = time.Date(2026, 12, 8, 8, 0, 0, 0, time.UTC)
	c := newCase(t, s, "Ремонт на Лесной")
	id1, _ := s.AddCaseFact(ctx, "u1", c.ID, CaseFact{Subject: "срок", Text: "Срок — 20.12", SourceKind: "event", Confidence: 0.9}, "r1")
	*now = now.Add(time.Minute)
	id2, _ := s.AddCaseFact(ctx, "u1", c.ID, CaseFact{Subject: "срок", Text: "Срок — 22.12", SourceKind: "meeting", Confidence: 0.9}, "r2")
	s.tickQuestions(ctx)
	open, _ := s.ListQuestions(ctx, "u1", false)
	if len(open) != 1 || open[0].Source != questionSourceCase || open[0].CaseID != c.ID {
		t.Fatalf("queue %+v", open)
	}
	// A worker's question about the same case merges into it: one question per case.
	merged, _ := s.EnqueueQuestion(ctx, "u1", Question{CaseID: c.ID, Subject: "бригада", Text: "Бригада та же?", Default: "та же", Tried: []string{"чат"}})
	if merged.Status != QuestionQueued || !strings.Contains(merged.Text, "20.12") || !strings.Contains(merged.Text, "Бригада") {
		t.Fatalf("merged %+v", merged)
	}
	*now = now.Add(time.Hour)
	s.questionSweep.Store(0)
	s.tickQuestions(ctx)
	*now = now.Add(49 * time.Hour)
	s.questionSweep.Store(0)
	s.tickQuestions(ctx)
	got := caseOf(t, s, c.ID)
	for _, f := range got.Facts {
		if f.ID == id1 && f.ReplacedBy != id2 {
			t.Fatalf("the older fact stays replaced by the newer: %+v", f)
		}
	}
	q, _ := s.getQuestion(ctx, "u1", merged.ID)
	if q.Status != QuestionDefaulted {
		t.Fatalf("defaulted %+v", q)
	}
}

// Only the person's own reply answers a question; an external event that «answers» is ignored.
func TestReportQuestionsAndAnswers(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = time.Date(2026, 12, 8, 8, 0, 0, 0, time.UTC)
	arts := []map[string]any{{"kind": dotreport.QuestionKind, "question": map[string]any{"text": "Встреча с Тиро в пятницу в силе?", "subject": "Тиро",
		"default": "да", "why": "ставлю напоминание", "tried": []any{"чат"}}}}
	s.enqueueReportQuestions(ctx, WorkerRun{ID: "r1", UserID: "u1", SourceKind: SourceExternal, TriggerKind: TriggerDelta}, arts)
	open, _ := s.ListQuestions(ctx, "u1", false)
	if len(open) != 1 {
		t.Fatalf("queued %+v", open)
	}
	answer := []map[string]any{{"kind": dotreport.AnswersKind, "answers": map[string]any{open[0].ID: "нет, перенесли"}}}
	s.enqueueReportQuestions(ctx, WorkerRun{ID: "r2", UserID: "u1", SourceKind: SourceExternal, TriggerKind: TriggerDelta}, answer)
	if q, _ := s.getQuestion(ctx, "u1", open[0].ID); q.Status != QuestionQueued {
		t.Fatalf("an external event answered: %+v", q)
	}
	prompt := s.buildWorkerPrompt(WorkerRun{ID: "r3", UserID: "u1", SourceKind: SourceOwn, TriggerKind: TriggerUserReply, PromptContext: "про Тиро"})
	if !strings.Contains(prompt, "Вопрос человеку — последнее средство") || !strings.Contains(prompt, open[0].ID) || !strings.Contains(prompt, "--answers") {
		t.Fatal("the worker sees the rule and the open questions")
	}
	s.enqueueReportQuestions(ctx, WorkerRun{ID: "r3", UserID: "u1", SourceKind: SourceOwn, TriggerKind: TriggerUserReply}, answer)
	if q, _ := s.getQuestion(ctx, "u1", open[0].ID); q.Status != QuestionAnswered || q.AnswerVia != "reply" {
		t.Fatalf("the person's reply: %+v", q)
	}
	prompt = s.buildWorkerPrompt(WorkerRun{ID: "r4", UserID: "u1", SourceKind: SourceExternal, TriggerKind: TriggerDelta, PromptContext: "Тиро пишет про пятницу"})
	if !strings.Contains(prompt, "Что Метис знает") || !strings.Contains(prompt, "перенесли") {
		t.Fatal("the knowledge reaches the next worker")
	}
}

func TestInspectQuestions(t *testing.T) {
	report := func(q map[string]any) dotreport.Report {
		return dotreport.Report{Summary: "x", Outcome: "quiet", Artifacts: []map[string]any{{"kind": dotreport.QuestionKind, "question": q}}}
	}
	_, problems := dotreport.Inspect(dotreport.Policy{}, report(map[string]any{"text": "Переподключи коннектор почты"}))
	if len(problems) != 1 || !strings.Contains(problems[0], "технические") {
		t.Fatalf("technical %v", problems)
	}
	_, problems = dotreport.Inspect(dotreport.Policy{}, report(map[string]any{"text": "Кто такой Брен?"}))
	if len(problems) != 3 {
		t.Fatalf("default, tried, why %v", problems)
	}
	_, problems = dotreport.Inspect(dotreport.Policy{}, report(map[string]any{"text": "Кто такой Брен?", "default": "подрядчик", "tried": []any{"чат"}, "why": "дальше"}))
	if len(problems) != 0 {
		t.Fatalf("clean %v", problems)
	}
}

// A conflict answered in the case itself leaves the queue with its reason.
func TestSettledConflictLeavesQueue(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = time.Date(2026, 12, 8, 8, 0, 0, 0, time.UTC)
	c := newCase(t, s, "Поход Карелия")
	_, _ = s.AddCaseFact(ctx, "u1", c.ID, CaseFact{Subject: "выезд", Text: "Выезд 3-го", SourceKind: "event", Confidence: 0.9}, "r1")
	*now = now.Add(time.Minute)
	id2, _ := s.AddCaseFact(ctx, "u1", c.ID, CaseFact{Subject: "выезд", Text: "Выезд 4-го", SourceKind: "meeting", Confidence: 0.9}, "r2")
	s.tickQuestions(ctx)
	open, _ := s.ListQuestions(ctx, "u1", false)
	if len(open) != 1 {
		t.Fatalf("queue %+v", open)
	}
	if err := s.AnswerCaseQuestion(ctx, "u1", c.ID, id2, ""); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Hour)
	if msg, _ := s.FlushQuestions(ctx, "u1"); msg != nil {
		t.Fatalf("a settled conflict was asked: %s", msg.Body)
	}
	if q, _ := s.getQuestion(ctx, "u1", open[0].ID); q.Status != QuestionDropped || q.Reason != "settled in the case" {
		t.Fatalf("%+v", q)
	}
}

// E.2 of the roast: the evening list is deterministic — deadlines of the week, late promises, unanswered questions —
// once a day after 20:30 MSK, and nothing when there is nothing.
func TestEveningList(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = time.Date(2026, 12, 8, 7, 0, 0, 0, time.UTC) // 10:00 MSK
	if msg, _ := s.SendEvening(ctx, "u1"); msg != nil {
		t.Fatal("not before the evening")
	}
	c := newCase(t, s, "Ремонт на Лесной")
	if _, _, err := s.UpsertMark(ctx, "u1", c.ID, CaseMark{Kind: MarkDeadline, Label: "сдать смету", At: now.Add(3 * 24 * time.Hour).UnixMilli()}, "", ""); err != nil {
		t.Fatal(err)
	}
	far := newCase(t, s, "Отпуск")
	_, _, _ = s.UpsertMark(ctx, "u1", far.ID, CaseMark{Kind: MarkDeadline, Label: "визы", At: now.Add(20 * 24 * time.Hour).UnixMilli()}, "", "")
	alarm := newCase(t, s, "Баскетбол")
	_, _, _ = s.UpsertMark(ctx, "u1", alarm.ID, CaseMark{Kind: MarkDeadline, Label: "будильник: Баскетбол", At: now.Add(2 * 24 * time.Hour).UnixMilli(),
		SourceKind: "agent", SourceRef: "wake_at"}, "", "")
	q, _ := s.EnqueueQuestion(ctx, "u1", Question{Subject: "Брен", Text: "Кто такой Брен?", Default: "подрядчик", Tried: []string{"чат"}})
	*now = now.Add(time.Hour)
	if _, err := s.FlushQuestions(ctx, "u1"); err != nil {
		t.Fatal(err)
	}
	*now = time.Date(2026, 12, 9, 17, 40, 0, 0, time.UTC) // 20:40 MSK the next day
	msg, err := s.SendEvening(ctx, "u1")
	if err != nil || msg == nil {
		t.Fatalf("%v %v", msg, err)
	}
	for _, want := range []string{"Могло потеряться", "сдать смету", "Кто такой Брен", "молчишь — подрядчик"} {
		if !strings.Contains(msg.Body, want) {
			t.Fatalf("%q misses %q", msg.Body, want)
		}
	}
	if strings.Contains(msg.Body, "Баскетбол") {
		t.Fatal("an alarm of Metis is not a deadline of the person")
	}
	if strings.Contains(msg.Body, "проверь") {
		t.Fatal("the card hands a check to the person")
	}
	if strings.Contains(msg.Body, "визы") {
		t.Fatal("a deadline beyond the week")
	}
	if again, _ := s.SendEvening(ctx, "u1"); again != nil {
		t.Fatal("once a day")
	}
	_ = q
}
