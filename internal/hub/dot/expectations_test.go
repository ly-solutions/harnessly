package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/designkit/kitadd"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/scriptbox"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == kitadd.SandboxHelperArg {
		if err := kitadd.RunSandboxHelper(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return
	}
	os.Exit(m.Run())
}

func TestExpectationMatchesNewEventAndClosesOnce(t *testing.T) {
	if !scriptbox.Available() {
		t.Skip("requires Node and Landlock")
	}
	s, links, now, _ := setupDot(t)
	// Dispatch explicitly in this test to exercise the exact worker operation and report token.
	s.d.Links = nil
	s.d.Bus = eventbus.New(s.d.DB, s.d.Log, s.d.Now)
	ctx := context.Background()
	appendEvent := func(id, summary string) eventbus.Event {
		t.Helper()
		e, _, err := s.d.Bus.Append(ctx, eventbus.Event{Owner: "u1", Type: "feed.item", Source: "mcp:example",
			Ext: id, Via: []string{eventbus.ViaConnector}, Facts: map[string]string{"summary": summary}})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	seed := appendEvent("old", "ready")
	*now = now.Add(time.Second)
	plan := watchPlan{Type: "feed.item", Source: "mcp:example", Condition: "сборку", Action: "покажу итог",
		Script: `event => ({decision: event.facts.summary === "ready" ? "match" : "skip", reason:"status"})`,
		Examples: []watchExample{
			{Event: json.RawMessage(`{"type":"feed.item","source":"mcp:example","facts":{"summary":"ready"}}`), Expect: "match"},
			{Event: json.RawMessage(`{"type":"feed.item","source":"mcp:example","facts":{"summary":"waiting"}}`), Expect: "skip"},
		},
	}
	bad := plan
	bad.Script = `() => ({decision:"skip"})`
	if _, err := s.createExpectation(ctx, "u1", "Дождись сборки", bad); err == nil {
		t.Fatal("enabled a filter with a failing example")
	}
	item, err := s.createExpectation(ctx, "u1", "Дождись сборки", plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range []eventbus.Event{seed, appendEvent("pending", "waiting")} {
		if err := s.ingestExpectations(ctx, event); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.evaluateQueuedExpectations(ctx); err != nil {
		t.Fatal(err)
	}
	var queued int
	if err := s.d.DB.QueryRow(ctx, "SELECT COUNT(*) FROM dot_worker_runs WHERE watch_item_id = ?", item.ID).Scan(&queued); err != nil || queued != 0 {
		t.Fatalf("queued=%d err=%v", queued, err)
	}

	e := appendEvent("new", "ready")
	for range 2 {
		if err := s.ingestExpectations(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.evaluateQueuedExpectations(ctx); err != nil {
		t.Fatal(err)
	}
	s.d.Links = links
	links.online["m1"] = true
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	if len(links.calls) != 1 {
		t.Fatalf("expected one worker; got %d", len(links.calls))
	}
	p := links.calls[0]
	if !strings.Contains(p["prompt"].(string), `"summary":"ready"`) {
		t.Fatalf("worker did not get the event: %q", p["prompt"])
	}
	rep := WorkerReport{RunID: p["runId"].(string), ResultToken: p["resultToken"].(string), Body: "Сборка готова"}
	if msg, err := s.HandleReport(ctx, rep); err != nil || msg == nil || msg.WatchItemID != item.ID {
		t.Fatalf("report: %+v %v", msg, err)
	}
	if _, err := s.HandleReport(ctx, rep); err == nil {
		t.Fatal("replayed report was accepted")
	}
	current, err := s.GetWatchItem(ctx, "u1", item.ID)
	if err != nil || current.Status != StatusDone {
		t.Fatalf("item: %+v %v", current, err)
	}
}

func TestWatchForwardTarget(t *testing.T) {
	for text, want := range map[string]string{
		"Дождись сообщения и перешли @test_recipient":                "@test_recipient",
		"Дождись сообщения, не перешли @test_recipient":              "",
		"Дождись сообщения от @test_sender и перешли Фёдору":         "фёдору",
		"Дождись сообщения и перешли @test_one, и перешли @test_two": "",
	} {
		if got := watchForwardTarget(text); got != want {
			t.Errorf("%q: got %q want %q", text, got, want)
		}
	}
}
