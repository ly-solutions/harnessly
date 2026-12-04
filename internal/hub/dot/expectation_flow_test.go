package dot

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/scriptbox"
)

func TestWatchManagedEventSkipRepairAndOneDraft(t *testing.T) {
	if !scriptbox.Available() {
		t.Skip("requires Node and Landlock")
	}
	s, links, now, _ := setupDot(t)
	s.d.Links = nil
	s.d.Bus = eventbus.New(s.d.DB, s.d.Log, s.d.Now)
	ctx := context.Background()
	appendEvent := func(id, summary, actor, sender string) {
		t.Helper()
		facts := map[string]string{"summary": summary}
		if sender != "" {
			facts["sender"] = sender
		}
		e, _, err := s.d.Bus.Append(ctx, eventbus.Event{Owner: "u1", Type: "chat.message", Source: "api:example-watch",
			Actor: actor, Ext: id, Via: []string{eventbus.ViaSDK}, Facts: facts})
		if err != nil {
			t.Fatal(err)
		}
		s.d.Links = nil
		if err := s.ingestExpectations(ctx, e); err != nil {
			t.Fatal(err)
		}
		if err := s.evaluateQueuedExpectations(ctx); err != nil {
			t.Fatal(err)
		}
	}
	dispatch := func() map[string]any {
		t.Helper()
		s.d.Links = links
		links.online["m1"] = true
		n := len(links.calls)
		if err := s.DispatchQueued(ctx); err != nil || len(links.calls) != n+1 {
			t.Fatalf("dispatch: calls=%d want %d err=%v", len(links.calls), n+1, err)
		}
		return links.calls[n]
	}
	report := func(p map[string]any, r WorkerReport) *Message {
		t.Helper()
		r.RunID, r.ResultToken = p["runId"].(string), p["resultToken"].(string)
		m, err := s.HandleReport(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}

	appendEvent("before-watch", "бюджет", "Саша", "")
	*now = now.Add(time.Second)
	plan := watchPlan{Type: "chat.message", Source: "api:example-watch", Condition: "сообщение про бюджет",
		Action: "черновик пересылки", Script: `event => ({decision: !event.actor ? "unknown" : event.actor === "Саша" ? "match" : "skip"})`,
		Examples: []watchExample{
			{Event: json.RawMessage(`{"type":"chat.message","source":"api:example-watch","actor":"Саша"}`), Expect: "match"},
			{Event: json.RawMessage(`{"type":"chat.message","source":"api:example-watch","actor":"Петя"}`), Expect: "skip"},
		},
	}
	item, err := s.createExpectation(ctx, "u1", "Дождись сообщения от Саши про бюджет и сделай черновик пересылки", plan)
	if err != nil {
		t.Fatal(err)
	}
	appendEvent("other-actor", "бюджет", "Петя", "")
	var queued int
	if err := s.d.DB.QueryRow(ctx, "SELECT COUNT(*) FROM dot_worker_runs WHERE watch_item_id = ?", item.ID).Scan(&queued); err != nil || queued != 0 {
		t.Fatalf("wrong actor woke the model: count=%d err=%v", queued, err)
	}

	appendEvent("irrelevant", "обед", "Саша", "")
	if msg := report(dispatch(), WorkerReport{Quiet: true}); msg != nil {
		t.Fatalf("unrelated event produced a result: %+v", msg)
	}

	appendEvent("schema-changed", "встреча", "", "Петя")
	fix, _ := json.Marshal(map[string]string{"script": `event => ({decision: (event.actor || event.facts?.sender) === "Саша" ? "match" : "skip"})`, "expect": "skip"})
	if msg := report(dispatch(), WorkerReport{WatchPlan: fix}); msg != nil {
		t.Fatalf("repair produced an action: %+v", msg)
	}
	var version int
	if err := s.d.DB.QueryRow(ctx, "SELECT version FROM dot_expectations WHERE item_id = ?", item.ID).Scan(&version); err != nil || version != 2 {
		t.Fatalf("repair did not create version 2: version=%d err=%v", version, err)
	}

	s.d.Links = nil
	if err := s.evaluateQueuedExpectations(ctx); err != nil {
		t.Fatal(err)
	}
	appendEvent("wanted", "бюджет", "", "Саша")
	if msg := report(dispatch(), WorkerReport{Body: "Черновик готов", Attachment: &Attachment{Kind: "draft", Preview: "бюджет"}}); msg == nil || msg.Attachment == nil {
		t.Fatal("wanted message did not produce the draft")
	}
	appendEvent("after-close", "бюджет", "", "Саша")
	msgs, err := s.ListMessages(ctx, "u1", 10)
	if err != nil || len(msgs) != 1 || msgs[0].WatchItemID != item.ID {
		t.Fatalf("expected one result: %+v %v", msgs, err)
	}
	current, err := s.GetWatchItem(ctx, "u1", item.ID)
	if err != nil || current.Status != StatusDone {
		t.Fatalf("expectation did not close: %+v %v", current, err)
	}
}
