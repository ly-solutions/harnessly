package dot

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// A successful transport with no chat id cannot complete a manual button
// or authorize an automatic retry of the same task.
type receiptTestLinks struct {
	*fakeLinks
	ack    json.RawMessage
	starts int
}

func (l *receiptTestLinks) Do(ctx context.Context, machine, op string, args any, timeout time.Duration) (json.RawMessage, error) {
	if op == opConversationsStart {
		l.starts++
		return l.ack, nil
	}
	return l.fakeLinks.Do(ctx, machine, op, args, timeout)
}

func TestStartReceiptNeedsAConversation(t *testing.T) {
	ctx := context.Background()
	s, links, _, _ := setupDot(t)
	links.online["m1"] = true
	l := &receiptTestLinks{fakeLinks: links}
	s.d.Links = l
	for _, answer := range []string{"", `{}`, `null`, `{"conversationId":" "}`, `{"conversationId":42}`, `{"conversationId":"id"} trailing`} {
		l.ack = json.RawMessage(answer)
		_, chat, err := s.startRunner(ctx, "m1", "", "test", false)
		if !errors.Is(err, errTaskStartUnconfirmed) || chat.Conv != "" {
			t.Errorf("accepted missing or corrupt acknowledgement %q", answer)
		}
	}
	l.starts = 0
	l.ack = json.RawMessage(`{}`)
	run := WorkerRun{ID: "r", UserID: "u1", MachineID: "m1", TriggerKind: TriggerDelta, PromptContext: `{"eventId":"e","actor":"sender"}`}
	for range 2 {
		rep := WorkerReport{AutoStartTask: true, Body: "Беру в работу APP-123"}
		enrichTaskWorkAction(&rep, `{"type":"issue.changed","ext":"issue.APP-123"}`)
		s.maybeAutoStartTask(ctx, run, &rep, "dw_test")
		presentTaskStart(&rep, true)
		if rep.AutoStartTask || len(rep.Actions) == 0 || rep.Actions[0].Done || !strings.Contains(rep.Body, pendingStart) || !strings.Contains(rep.Body, "APP-123") {
			t.Fatal("unconfirmed action appeared to start or lost the task")
		}
	}
	if l.starts != 1 {
		t.Errorf("expected a single attempt after an ambiguous acknowledgement, got %d", l.starts)
	}
}

func TestStartReceiptCorrectsTheDisplayedCardOnly(t *testing.T) {
	tree := json.RawMessage(`{"type":"card","props":{"title":"Промокод"},"children":[{"type":"kv","props":{"items":[{"label":"Скидка","value":"30%"},{"label":"Статус","value":"беру в работу: текст и промокод готовлю"},{"label":"Цитата","value":"Беру в работу"}]}},{"type":"notice","props":{"text":"Отправка после согласования","tone":"info"}}]}`)
	result := &Result{Kind: "tree", Title: "Промокод", Tree: tree}
	original := WorkerReport{
		Body:     "Согласовали скидку. Текст ещё не написан, беру его и промокод в работу. Подтверждение обязательно.",
		StepNote: "Источник — чат\nГотовлю промокод", Result: result,
		Actions: []ActionButton{{Kind: "start_task", Payload: `{"brief":"Беру в работу"}`}},
	}
	pending := original
	presentTaskStart(&pending, true)
	if pending.Result == nil || !strings.Contains(string(pending.Result.Tree), pendingStart) || strings.Contains(string(pending.Result.Tree), "текст и промокод готовлю") {
		t.Fatal("unconfirmed status survived in the widget")
	}
	for _, f := range []string{"30%", "Отправка после согласования", "Беру в работу"} {
		if !strings.Contains(string(pending.Result.Tree), f) {
			t.Errorf("lost unrelated fact %q", f)
		}
	}
	for _, f := range []string{pendingStart, "Согласовали скидку", "Текст ещё не написан", "Подтверждение обязательно"} {
		if !strings.Contains(pending.Body, f) {
			t.Errorf("lost %q in %q", f, pending.Body)
		}
	}
	if strings.Contains(pending.Body, "беру его") || strings.Contains(pending.StepNote, "Готовлю") || !strings.Contains(pending.StepNote, "Источник") ||
		pending.Actions[0].Payload != `{"brief":"Беру в работу"}` || string(result.Tree) != string(tree) {
		t.Fatal("source, payload or original receipt corrupted")
	}
	for _, confirmed := range []bool{false, true} {
		keep := original
		if confirmed {
			keep.Actions = []ActionButton{{Kind: "start_task", Done: true, Chat: &TaskChat{Conv: "chat"}}}
		}
		presentTaskStart(&keep, confirmed)
		if keep.Body != original.Body || keep.StepNote != original.StepNote || keep.Result != original.Result {
			t.Fatal("ordinary or acknowledged result changed")
		}
	}
}

func TestStartReceiptPreservesThirdPartyStatus(t *testing.T) {
	draft := &Result{Kind: "message", Text: "Беру в работу"}
	report := WorkerReport{Result: draft}
	presentTaskStart(&report, true)
	if report.Result != draft || report.Result.Text != "Беру в работу" {
		t.Fatal("an outgoing draft is not the worker's own status")
	}
	for _, s := range []string{"Статус в трекере — в работе", "Клиент написал «беру в работу»", "Срок завтра. Жду ответа.", "Готовлюсь к встрече"} {
		if pendingCopy(s) != s {
			t.Error("unrelated change", s)
		}
	}
}

func TestStartReceiptPersistsTheSameStateOnTheButtonAndCard(t *testing.T) {
	ctx := context.Background()
	for _, on := range []bool{false, true} {
		s, links, _, _ := setupDot(t)
		links.online["m1"] = true
		const who = "|alice@example.com"
		s.d.Gate = mapGate{Switch + who: true, SwitchCodeWork + who: true, SwitchPromises + who: on}
		run := routedEvent(t, s, BusDeltaContext{EventID: "deed", Type: "chat.message", Actor: "partner"})
		raw, hash := newToken()
		if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status=?, result_token_hash=?, machine_id='m1' WHERE id=?`, RunRunning, hash, run.ID); err != nil {
			t.Fatal(err)
		}
		tree := tn("card", tnode{"title": "Скидка"},
			tn("kv", tnode{"items": []any{
				tnode{"label": "Условия", "value": "30%"},
				tnode{"label": "Статус", "value": "беру в работу"},
			}}))
		if err := s.takeMachineReport(ctx, "m1", machineReport{
			RunID: run.ID, ResultToken: raw, Summary: "Условия согласованы, беру промокод в работу.",
			Artifacts: []map[string]any{
				{"kind": "watch_upsert", "watchKind": "start_deed", "title": "Промокод"},
				{"kind": "dot_result", "result": tree},
			},
		}); err != nil {
			t.Fatal(err)
		}
		msgs, err := s.ListMessages(ctx, "u1", 5)
		if err != nil || len(msgs) != 1 || msgs[0].Result == nil {
			t.Fatalf("missing stored card: %v", err)
		}
		m := msgs[0]
		if len(m.Actions) == 0 || m.Actions[0].Kind != "start_task" || m.Actions[0].Done != on || (m.Actions[0].Chat != nil) != on {
			t.Fatalf("inconsistent action, enabled=%t", on)
		}
		widget := string(m.Result.Tree)
		if !strings.Contains(widget, "30%") || strings.Contains(widget, "беру в работу") != on ||
			strings.Contains(m.Body, "беру промокод в работу") != on ||
			strings.Contains(widget, pendingStart) == on || strings.Contains(m.Body, pendingStart) == on {
			t.Fatalf("inconsistent rendered status, enabled=%t", on)
		}
	}
}
