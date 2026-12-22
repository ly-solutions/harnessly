package switches

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hub/store/storetest"
)

func open(t *testing.T) *store.DB {
	t.Helper()
	db := storetest.Open(t)
	return db
}

func TestMostSpecificRowWins(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1000, 0)
	g := New(open(t), func() time.Time { return now })

	if g.On(ctx, "f", "a@example.com", "m1") {
		t.Fatal("no row must mean off")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(g.Set(ctx, "f", "", "", true, "everyone", "test"))
	if !g.On(ctx, "f", "a@example.com", "m1") {
		t.Fatal("the * row must turn it on")
	}
	// The person's row beats the machine's, the pair's beats both.
	must(g.Set(ctx, "f", "A@Example.com", "", false, "", "test"))
	must(g.Set(ctx, "f", "", "m2", true, "", "test"))
	if g.On(ctx, "f", "a@example.com", "m2") {
		t.Fatal("the person's row must beat the machine's")
	}
	must(g.Set(ctx, "f", "a@example.com", "m2", true, "", "test"))
	if !g.On(ctx, "f", "a@example.com", "m2") {
		t.Fatal("the pair's row must win")
	}
	if g.On(ctx, "f", "a@example.com", "m1") {
		t.Fatal("the person's off row must hold on another machine")
	}
	if !g.On(ctx, "f", "b@example.com", "m1") {
		t.Fatal("another person keeps the * row")
	}
	must(g.Remove(ctx, "f", "a@example.com", ""))
	if !g.On(ctx, "f", "a@example.com", "m1") {
		t.Fatal("without the person's row the * row decides again")
	}
}

func TestByPrefixAndCache(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1000, 0)
	db := open(t)
	g := New(db, func() time.Time { return now })
	for _, r := range []struct {
		f, p string
		on   bool
	}{{"x-b", "", true}, {"x-a", "", true}, {"x-c", "", true}, {"x-c", "a@example.com", false}, {"y-d", "", true}} {
		if err := g.Set(ctx, r.f, r.p, "", r.on, "", "test"); err != nil {
			t.Fatal(err)
		}
	}
	if got := g.ByPrefix(ctx, "x-", "a@example.com", "m"); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("a: %v", got)
	}
	if got := g.ByPrefix(ctx, "x-", "b@example.com", "m"); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatalf("b: %v", got)
	}
	g.On(ctx, "x-a", "b@example.com", "m")
	// Another replica's change is seen after the TTL, not before.
	if err := db.S().SetSwitch(ctx, store.Switch{Feature: "x-a", Enabled: false, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if !g.On(ctx, "x-a", "b@example.com", "m") {
		t.Fatal("the cached answer must hold within the TTL")
	}
	now = now.Add(CacheTTL + time.Second)
	if g.On(ctx, "x-a", "b@example.com", "m") {
		t.Fatal("after the TTL the table is read again")
	}
	rows, err := g.List(ctx, "y-")
	if err != nil || len(rows) != 1 || rows[0].Feature != "y-d" || rows[0].Person != "*" {
		t.Fatalf("list: %v %v", rows, err)
	}
}

func TestDefaultOnUntilARowSaysOff(t *testing.T) {
	ctx := context.Background()
	g := New(open(t), func() time.Time { return time.Unix(1000, 0) })
	if !g.On(ctx, "automation-triggers", "a@example.com", "") {
		t.Fatal("the schedule of the automations is on with no row")
	}
	if !g.On(ctx, "hub-design-home", "a@example.com", "m1") {
		t.Fatal("Sinopia's home in one answer is on with no row")
	}
	for _, f := range []string{"connections-shared", "providers-shared", "mcp-shared"} {
		if !g.On(ctx, f, "a@example.com", "m1") {
			t.Fatalf("%s: the person's lists follow them with no row", f)
		}
	}
	for _, f := range []string{"hub-search", "hub-apps-catalog", "hub-notices", "hub-stats", "hub-projects", "hub-eval", "client-api", "prompt-launch", "tbot-join", "preview-slot-host", "hub-board-events"} {
		if g.On(ctx, f, "a@example.com", "m1") {
			t.Fatalf("%s is not in DefaultOn: it stays off with no row", f)
		}
	}
	if err := g.Set(ctx, "automation-triggers", "a@example.com", "", false, "", "test"); err != nil {
		t.Fatal(err)
	}
	if g.On(ctx, "automation-triggers", "a@example.com", "") {
		t.Fatal("the person's off row must beat the default")
	}
	if !g.On(ctx, "automation-triggers", "b@example.com", "") {
		t.Fatal("another person keeps the default")
	}
	if err := g.Set(ctx, "automation-triggers", "", "", false, "", "test"); err != nil {
		t.Fatal(err)
	}
	if g.On(ctx, "automation-triggers", "b@example.com", "") {
		t.Fatal("the * off row must turn the default off for everyone")
	}
}

// The installation document answers only when no row speaks.
func TestDefaultsOfTheInstallation(t *testing.T) {
	ctx := context.Background()
	db := open(t)
	g := New(db, nil).WithDefaults(map[string]bool{"shared": true, "hub-design-home": false, "family-a": true, "family-b": false})
	if !g.On(ctx, "shared", "a@example.com", "m1") || g.On(ctx, "hub-design-home", "a@example.com", "m1") || !g.On(ctx, "automation-triggers", "", "") || g.On(ctx, "other", "", "") {
		t.Fatal("the document is over the built-in answer and leaves the rest alone")
	}
	if got := g.ByPrefix(ctx, "family-", "a@example.com", "m1"); !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("by prefix: %v", got)
	}
	for _, w := range []struct{ person, machine string }{{"", ""}, {"a@example.com", ""}} {
		if err := g.Set(ctx, "shared", w.person, w.machine, false, "", "test"); err != nil {
			t.Fatal(err)
		}
		if g.On(ctx, "shared", "a@example.com", "m1") {
			t.Fatalf("the row %+v must win", w)
		}
		if err := g.Remove(ctx, "shared", w.person, w.machine); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.Set(ctx, "family-a", "", "", false, "", "test"); err != nil {
		t.Fatal(err)
	}
	if got := g.ByPrefix(ctx, "family-", "a@example.com", "m1"); len(got) != 0 {
		t.Fatalf("a row turns a default off by prefix too: %v", got)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if g.On(gone, "shared", "z@example.com", "m9") {
		t.Fatal("a table that cannot be read means off, whatever the document says")
	}
}
