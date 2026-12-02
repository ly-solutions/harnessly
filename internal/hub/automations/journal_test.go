package automations

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// With the bus on, a machine's connector event is journaled for its owner, once per fingerprint, without its text,
// and the rules still take it as before.
func TestConnectorEventIsJournaled(t *testing.T) {
	s := newSvc(t, noon())
	s.bus = eventbus.New(s.db, nil, s.now)
	ctx := context.Background()
	if _, ok, err := s.addRule(ctx, Rule{OwnerID: "u1", Name: "feed", Trigger: Trigger{Source: "feed"}, PromptTemplate: "x", Model: "sonnet", Enabled: true}); err != nil || !ok {
		t.Fatal(err)
	}
	m := store.Machine{ID: "m1", CreatedBy: "u1"}
	raw := []byte(`{"source":"feed","fingerprint":"rss:c1:g1","data":{"type":"feed.item","connector":"rss","connection":"c1","id":"g1",
		"at":"2026-01-05T08:00:00Z","actor":"Ann","title":"secret subject","excerpt":"the whole letter","ref":"item id=g1","mine":false,
		"facts":{"list":"true"}}}`)
	for range 2 {
		results, err := s.machineEvent(ctx, m, raw)
		if err != nil || len(results) != 1 {
			t.Fatalf("rules: %v %v", results, err)
		}
	}
	events, err := s.bus.List(ctx, eventbus.Query{Owner: "u1"})
	if err != nil || len(events) != 1 {
		t.Fatalf("journal: %+v %v", events, err)
	}
	e := events[0]
	if e.Type != "feed.item" || e.Source != "rss" || e.Connection != "c1" || e.Ext != "g1" || e.Machine != "m1" ||
		e.Ref != "item id=g1" || e.Facts["list"] != "true" || !e.At.Equal(time.Date(2026, 1, 5, 8, 0, 0, 0, time.UTC)) {
		t.Fatalf("event: %+v", e)
	}
	b, _ := json.Marshal(e)
	if strings.Contains(string(b), "secret subject") || strings.Contains(string(b), "the whole letter") {
		t.Fatalf("the journal kept text: %s", b)
	}
	// Another owner sees nothing of it.
	if other, _ := s.bus.List(ctx, eventbus.Query{Owner: "u2"}); len(other) != 0 {
		t.Fatalf("u2 sees %+v", other)
	}
}

// Without the bus nothing changes and nothing is written.
func TestNoBusNoJournal(t *testing.T) {
	s := newSvc(t, noon())
	m := store.Machine{ID: "m1", CreatedBy: "u1"}
	if _, err := s.machineEvent(context.Background(), m, []byte(`{"source":"feed","fingerprint":"f","data":{"type":"feed.item","id":"g"}}`)); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(context.Background(), `SELECT COUNT(*) FROM bus_events`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d %v", n, err)
	}
}

// A trigger in the mode «agent» queues one run per event, under one rule per trigger that no outside event matches.
func TestAgentForEvent(t *testing.T) {
	s := newSvc(t, noon())
	ctx := context.Background()
	e := eventbus.Event{ID: "ev1", Owner: "u1", Type: "issue.assigned", Source: "youtrack", Connection: "c1"}
	for range 2 {
		if err := s.AgentForEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	rules, err := s.rules(ctx, "u1", true)
	if err != nil || len(rules) != 1 || rules[0].Trigger.Source != SourceBus {
		t.Fatalf("rules: %+v %v", rules, err)
	}
	var n int
	if err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM automation_runs WHERE rule_id = ?`, rules[0].ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("runs %d %v", n, err)
	}
	// An outside event may not pass for the bus.
	if _, err := s.machineEvent(ctx, store.Machine{ID: "m1", CreatedBy: "u1"}, []byte(`{"source":"bus","fingerprint":"x","data":{"type":"issue.assigned"}}`)); err == nil {
		t.Fatal("an outside event took the bus's source")
	}
}

// A recipe's «mode» fact is its trigger's first mode, not a fact of the journal.
func TestRecipeModeIsTheStartMode(t *testing.T) {
	e := machineBusEvent(store.Machine{ID: "m1", CreatedBy: "u1"}, "feed", "f1", map[string]any{"type": "feed.item", "connector": "mcp-recipe",
		"connection": "c1", "id": "x", "facts": map[string]any{"trigger": "message.new", "mode": "notify"}})
	if e.StartMode != "notify" || e.Facts["mode"] != "" || e.Facts["trigger"] != "message.new" {
		t.Fatalf("%+v", e)
	}
	other := machineBusEvent(store.Machine{ID: "m1", CreatedBy: "u1"}, "feed", "f2", map[string]any{"type": "feed.item", "connector": "rss",
		"facts": map[string]any{"mode": "notify"}})
	if other.StartMode != "" || other.Facts["mode"] != "notify" {
		t.Fatalf("not a recipe: %+v", other)
	}
}

// The hub's half of a recipe's way: the envelope a machine sends for a recipe's new thing is journaled as
// came by poll, its trigger's mode «agent» starts it, and the agent's run is queued once even when the machine resends.
func TestRecipeEventReachesTheAgent(t *testing.T) {
	s := newSvc(t, noon())
	s.bus = eventbus.New(s.db, nil, s.now)
	ctx := context.Background()
	m := store.Machine{ID: "m1", CreatedBy: "u1"}
	raw := []byte(`{"source":"feed","fingerprint":"mcp-recipe:c1:issue.new:2","data":{"type":"feed.item","connector":"mcp-recipe",
		"connection":"c1","id":"issue.new:2","at":"2026-11-28T10:00:00Z","title":"a secret issue",
		"facts":{"trigger":"issue.new","server":"linear","mode":"agent","status":"open"}}}`)
	for range 2 {
		if _, err := s.machineEvent(ctx, m, raw); err != nil {
			t.Fatal(err)
		}
	}
	events, err := s.bus.List(ctx, eventbus.Query{Owner: "u1"})
	if err != nil || len(events) != 1 {
		t.Fatalf("journal: %+v %v", events, err)
	}
	e := events[0]
	if e.Source != "mcp-recipe" || e.Facts["trigger"] != "issue.new" || e.Facts["status"] != "open" || e.Facts["mode"] != "" ||
		!slices.Contains(e.Via, eventbus.ViaPoll) || !slices.Contains(e.Via, eventbus.ViaConnector) {
		t.Fatalf("event: %+v", e)
	}
	if mode := s.bus.ModeOf(ctx, e); mode != eventbus.ModeAgent {
		t.Fatalf("mode %q", mode)
	}
	for range 2 {
		if err := s.AgentForEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM automation_runs r JOIN automation_rules u ON u.id = r.rule_id WHERE u.owner_id = ?`, "u1").Scan(&n); err != nil || n != 1 {
		t.Fatalf("runs %d %v", n, err)
	}
	// Not a recipe: no poll.
	other := machineBusEvent(m, "feed", "f2", map[string]any{"type": "feed.item", "connector": "rss", "id": "g"})
	if slices.Contains(other.Via, eventbus.ViaPoll) {
		t.Fatalf("rss came by poll: %+v", other)
	}
}
