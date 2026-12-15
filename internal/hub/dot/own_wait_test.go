package dot

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/watchspec"
)

func TestV14OwnerWaitScopesTheQuestionAndChecksItsAnswer(t *testing.T) {
	r := newWatcherRig(t)
	const text = "Когда сдашь макет?"
	e := BusDeltaContext{Type: "chat.message", EventID: "first", Source: "telegram-account", Thread: "tg:-51:3", Ext: "-51:10",
		MachineID: "m1", Connection: "my-account", Mine: true, At: r.now.Format(time.RFC3339), Facts: map[string]string{"chat": "group", "text": text}}
	if !strings.Contains(authorshipLead(e, "", *r.now), "kind=awaiting") {
		t.Fatal("missing instructions")
	}
	send := func(id string) {
		t.Helper()
		raw, _ := json.Marshal(e)
		run := WorkerRun{ID: id, UserID: "u1", TriggerKind: TriggerDelta, SourceKind: SourceOwn, PromptContext: string(raw), DedupeKey: "source-" + id}
		report := WorkerReport{RunID: id, Quiet: true, RoutineArtifacts: []map[string]any{layersArtifact(dotreport.Layers{
			Temporal: []dotreport.Item{{Kind: MarkAwaiting, Thread: e.Thread, Text: text, Case: "Макет", Quote: text, Scores: conf(.91)}},
		})}}
		r.s.applyCaseReport(r.ctx, run, &report, nil)
	}
	send("first")
	cc, err := r.s.ListCases(r.ctx, "u1", false)
	if err != nil || len(cc) != 1 || len(cc[0].Marks) != 1 {
		t.Fatalf("expected one persisted wait: %v %d", err, len(cc))
	}
	m := cc[0].Marks[0]
	if m.AwaitMessage != "10" || m.AwaitThread != e.Thread || m.AwaitDir != AwaitIn || m.WatcherID == "" || cc[0].WakeAt <= r.now.UnixMilli() {
		t.Fatalf("wait not armed: %+v", m)
	}
	w, err := r.s.Watcher(r.ctx, "u1", m.WatcherID)
	if err != nil || w.Spec.Listen == nil || w.Spec.Check == nil || len(w.Spec.Steps) != 0 {
		t.Fatal("incomplete check", err)
	}
	answer := eventbus.Event{Actor: "Аня", Connection: e.Connection, Machine: e.MachineID, Thread: e.Thread, Facts: map[string]string{"msg": "11", "reply_to": "10", "content": "Макет сдам завтра"}}
	r.p[watchspec.CheckModels["jev"]], r.p[watchspec.CheckModels["deepseek"]] = .99, .99
	for _, alter := range []func(*eventbus.Event){
		func(q *eventbus.Event) { q.Connection = "another-account" },
		func(q *eventbus.Event) { q.Machine = "another-machine" },
		func(q *eventbus.Event) { q.Thread = "tg:-51:5" },
		func(q *eventbus.Event) { q.Source = "telegram" },
		func(q *eventbus.Event) { q.Mine = true },
		func(q *eventbus.Event) { q.Facts = map[string]string{"msg": "9"} },
	} {
		q := answer
		alter(&q)
		r.event(q)
		r.evaluate()
	}
	if len(r.checks) != 0 {
		t.Fatal("foreign reply reached the model")
	}
	r.event(answer)
	r.evaluate()
	final, err := r.s.getMark(r.ctx, r.s.d.DB, "u1", m.ID)
	if err != nil || final.live() || len(r.checks) != 2 {
		t.Fatalf("expected a verified answer: %s checks=%d %v", final.Status, len(r.checks), err)
	}
}

func TestV14QuestionCannotMoveBetweenMessages(t *testing.T) {
	s, _, now, _ := setupDot(t)
	e := BusDeltaContext{Type: "chat.message", Source: "telegram-account", EventID: "x", Connection: "local", Thread: "tg:4", Mine: true, Ext: "4:5", Facts: map[string]string{"text": "Нужна ли доверенность?"}}
	check := func(ev BusDeltaContext, item dotreport.Item, ok bool) *journalKey {
		t.Helper()
		raw, _ := json.Marshal(ev)
		src, why := s.ownWaitOrigin(t.Context(), WorkerRun{UserID: "u1", TriggerKind: TriggerDelta, PromptContext: string(raw)}, item)
		if (src != nil) != ok || (why == "") != ok {
			t.Fatalf("bound=%v, expected=%v, reason=%q", src != nil, ok, why)
		}
		return src
	}
	tmp := dotreport.Item{Kind: "awaiting", Thread: e.Thread, Text: e.Facts["text"], Quote: e.Facts["text"]}
	src := check(e, tmp, true)
	for _, alter := range []func(*dotreport.Item){
		func(v *dotreport.Item) { v.Thread = "tg:9" },
		func(v *dotreport.Item) { v.Message = "6" },
		func(v *dotreport.Item) { v.Quote = "чужой вопрос" },
	} {
		v := tmp
		alter(&v)
		check(e, v, false)
	}
	for _, facts := range []map[string]string{{"chat": "saved"}, {"forwarded": "true"}, {"sent_by": "metis"}, {"msg": "9"}} {
		other := e
		other.Facts = facts
		check(other, tmp, false)
		if strings.Contains(authorshipLead(other, "", *now), "kind=awaiting") {
			t.Fatal("not an outgoing question")
		}
	}
	c := newCase(t, s, "Проверка двух сообщений")
	insert := func(key *journalKey) string {
		t.Helper()
		m := CaseMark{Kind: MarkAwaiting, At: now.UnixMilli(), Label: tmp.Text}
		m.bindQuestion(key)
		got, _, err := s.UpsertMark(t.Context(), "u1", c.ID, m, "", "")
		if err != nil {
			t.Fatal(err)
		}
		return got.ID
	}
	id := insert(src)
	if id != insert(src) {
		t.Fatal("the same question was saved twice")
	}
	e.Ext = "4:6"
	if id == insert(check(e, tmp, true)) {
		t.Fatal("different message merged")
	}
	e.Ext = "4:5"
	e.Connection = "another"
	if id == insert(check(e, tmp, true)) {
		t.Fatal("different account merged")
	}
	h, err := s.GetCase(t.Context(), "u1", c.ID)
	if err != nil || len(h.Marks) != 3 {
		t.Fatal("wait count", err, len(h.Marks))
	}
	for _, m := range h.Marks {
		if !m.live() {
			t.Fatal("wait silently superseded")
		}
	}
}

func TestV14OnlyVerifiedOwnerWaitHasALowRelevanceTarget(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*dotreport.Item, *BusDeltaContext)
		want   int
	}{
		{"quiet question", func(*dotreport.Item, *BusDeltaContext) {}, 1},
		{"different thread", func(i *dotreport.Item, _ *BusDeltaContext) { i.Thread = "tg:9" }, 0},
		{"not a question wait", func(i *dotreport.Item, _ *BusDeltaContext) { i.Kind = MarkDeadline; i.Due = "2026-12-09" }, 0},
		{"missing evidence", func(i *dotreport.Item, _ *BusDeltaContext) { i.Quote = "" }, 0},
		{"not the owner", func(_ *dotreport.Item, e *BusDeltaContext) { e.Mine = false }, 0},
		{"uncertain", func(i *dotreport.Item, _ *BusDeltaContext) { i.Scores = conf(.2) }, 0},
		{"not directed", func(i *dotreport.Item, _ *BusDeltaContext) { i.Dir = "" }, 0},
		{"note to self", func(_ *dotreport.Item, e *BusDeltaContext) { e.Facts["chat"] = "saved" }, 0},
		{"forwarded", func(_ *dotreport.Item, e *BusDeltaContext) { e.Facts["forwarded"] = "true" }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newWatcherRig(t)
			const body = "Кто подтвердит срок 9 декабря?"
			event := BusDeltaContext{Type: "chat.message", EventID: "x", Source: "telegram-account", Thread: "tg:7", Connection: "local", Mine: true, Ext: "7:14", Facts: map[string]string{"chat": "group", "text": body, "signals": "question"}, At: r.now.Format(time.RFC3339)}
			low := .25
			item := dotreport.Item{Kind: MarkAwaiting, Text: body, Quote: body, Thread: event.Thread, Dir: AwaitIn, Scores: conf(.95)}
			item.Relevance = &low
			tc.change(&item, &event)
			run := routedEvent(t, r.s, event)
			report := WorkerReport{RunID: run.ID, Quiet: true, RoutineArtifacts: []map[string]any{layersArtifact(dotreport.Layers{Temporal: []dotreport.Item{item}})}}
			r.s.applyCaseReport(r.ctx, run, &report, nil)
			if n := r.count(`SELECT COUNT(*) FROM dot_case_marks WHERE user_id='u1'`); n != tc.want {
				t.Fatalf("wrote %d marks, want %d", n, tc.want)
			}
			if n := r.count(`SELECT COUNT(*) FROM dot_watchers`); n != tc.want {
				t.Fatalf("registered %d waits, want %d", n, tc.want)
			}
			if n := r.count(`SELECT COUNT(*) FROM dot_messages`); n != 0 {
				t.Fatal("quiet wait produced a card")
			}
		})
	}
}

func TestV14LegacyCheckPreservesSimpleReplyWatches(t *testing.T) {
	now := time.Now()
	req := CaseWatchSpec{Kind: "reply", NotMine: true, Thread: "tg:7", AfterMsg: "14", MarkID: "mk1"}
	old, err := caseWatcherSpec("release", req, now)
	if err != nil || len(old.Steps) != 1 || old.Steps[0].Then != watchspec.OutcomeAccept {
		t.Fatal(err)
	}
	req.Question = "Кто выпускает релиз?"
	cur, err := caseWatcherSpec("release", req, now)
	if err != nil || cur.Check == nil {
		t.Fatal(err)
	}
	test := func(spec watchspec.Spec, n int) {
		t.Helper()
		compiled, err := compileStored(spec, now.UnixMilli())
		if err != nil || len(compiled.Spec.Steps) != n || compiled.Spec.When != old.When {
			t.Fatalf("steps=%d: %v", n, err)
		}
	}
	test(old, 1)
	old.Check = cur.Check
	test(old, 0)
	if len(old.Steps) != 1 {
		t.Fatal("stored input mutated")
	}
	old.State = nil
	test(old, 1)
}

func TestV14OwnerWaitKeepsTheQuestionInsteadOfAnInvertedParaphrase(t *testing.T) {
	r := newWatcherRig(t)
	const question = "Ты придёшь завтра на созвон в 12:00?"
	const inverted = "Павел уточнит, придёшь ли ты завтра на созвон в 12:00"
	e := BusDeltaContext{Type: "chat.message", EventID: "x", Source: "telegram-account", Thread: "tg:8", Ext: "8:20",
		Connection: "local", Mine: true, At: r.now.Format(time.RFC3339), Facts: map[string]string{"chat": "private", "chat_name": "Павел", "text": question}}
	run := routedEvent(t, r.s, e)
	report := WorkerReport{RunID: run.ID, Quiet: true, RoutineArtifacts: []map[string]any{layersArtifact(dotreport.Layers{
		Temporal: []dotreport.Item{{Kind: MarkAwaiting, Thread: e.Thread, Dir: AwaitIn, Text: inverted, Quote: question, Scores: conf(.9)}},
	})}}
	r.s.applyCaseReport(r.ctx, run, &report, nil)
	cc, err := r.s.ListCases(r.ctx, run.UserID, false)
	if err != nil || len(cc) != 1 || len(cc[0].Marks) != 1 {
		t.Fatal("missing wait", err)
	}
	m := cc[0].Marks[0]
	if m.Label != question || !strings.Contains(cc[0].Title, question) || strings.Contains(cc[0].Title, inverted) {
		t.Fatal(cc[0].Title, m.Label)
	}
	w, err := r.s.Watcher(r.ctx, run.UserID, m.WatcherID)
	if err != nil || w.Spec.Check == nil {
		t.Fatal("missing check", err)
	}
	q := w.Spec.Check.Question
	if !strings.Contains(q, question) || !strings.Contains(q, "Явный отказ тоже ответ") || strings.Contains(q, inverted) {
		t.Fatal(q)
	}
	for _, text := range []string{"{{{actor}}}", "Срок {{bad}}?", strings.Repeat("😀", 240), strings.Repeat("{", 240)} {
		plain := ownerAnswerCheck(text)
		if len(plain) > 1000 || strings.Contains(plain, "{{") {
			t.Fatal("unsafe or overlong question")
		}
	}
}
