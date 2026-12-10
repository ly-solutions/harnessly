package sources

import (
	"context"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/connectors/mcprecipe"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hub/store/storetest"
)

// the copies of one MCP server that three machines of a person made before HRN-1985 are removed and
// their polls go to the first; the first, the person's other servers and another person's same-named one stay.
func TestRetireScoutTwins(t *testing.T) {
	ctx := context.Background()
	db := storetest.Open(t)
	for _, id := range []string{"twins-a", "twins-b"} {
		u := store.User{ID: id, Email: id + "@example.com"}
		if err := db.S().CreateUser(ctx, &u); err != nil {
			t.Fatal(err)
		}
	}
	svc := New(Deps{DB: db})
	scout := func() map[string]string { return map[string]string{configScoutOnly: "yes"} }
	make := func(owner, name, origin string, cfg map[string]string) Connection {
		c, err := svc.CreateConnection(ctx, Connection{Owner: owner, Kind: "mcp", Name: name, Managed: true, Origin: origin, Config: cfg})
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Millisecond)
		return c
	}
	first := make("twins-a", "radar-msk", "m1", scout())
	second := make("twins-a", "radar-msk", "m2", scout())
	third := make("twins-a", "radar-msk", "m3", scout())
	other := make("twins-a", "grafana", "m2", scout())
	plain := make("twins-a", "radar-msk", "m3", nil)
	foreign := make("twins-b", "radar-msk", "m2", scout())
	poll := mcprecipe.Recipe{Tool: "search_issues", Trigger: "issue.assigned", ID: "id"}
	// The first has this poll too, turned off; the third alone has the other.
	offAtFirst, err := svc.saveScoutSource(ctx, first, poll.Tool, poll, false)
	if err != nil || svc.SetSourceEnabled(ctx, offAtFirst, false) != nil {
		t.Fatalf("poll of the first: %q, %v", offAtFirst, err)
	}
	events := mcprecipe.Recipe{Tool: "get_events", Trigger: "item.new", ID: "id"}
	moved, err := svc.saveScoutSource(ctx, third, events.Tool, events, false)
	if err != nil || moved == "" {
		t.Fatalf("poll of the third: %q, %v", moved, err)
	}
	pollOf, err := svc.saveScoutSource(ctx, second, poll.Tool, poll, false)
	if err != nil || pollOf == "" {
		t.Fatalf("poll of the twin: %q, %v", pollOf, err)
	}

	gone, err := svc.RetireScoutTwins(ctx)
	if err != nil || len(gone) != 2 {
		t.Fatalf("retired %v, %v; want the second and the third", gone, err)
	}
	for _, c := range []Connection{second, third} {
		if _, err := svc.Connection(ctx, c.ID); err == nil {
			t.Fatalf("%s of %s is still there", c.ID, c.Origin)
		}
	}
	for _, c := range []Connection{first, other, plain, foreign} {
		if _, err := svc.Connection(ctx, c.ID); err != nil {
			t.Fatalf("%s of %s was removed: %v", c.ID, c.Origin, err)
		}
	}
	var n int
	if err := db.QueryRow(ctx, "SELECT COUNT(*) FROM sources WHERE id = ?", pollOf).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the twin's poll is left: %d, %v", n, err)
	}
	polls, err := svc.ScoutPolls(ctx, "twins-a")
	if err != nil || len(polls) != 2 {
		t.Fatalf("polls that run: %+v, %v; want the first's own and the moved one", polls, err)
	}
	for _, p := range polls {
		if p.Connection != first.ID || p.ID != offAtFirst && p.ID != moved {
			t.Fatalf("poll %+v, want %s and %s of %s", p, offAtFirst, moved, first.ID)
		}
	}
	if again, err := svc.RetireScoutTwins(ctx); err != nil || len(again) != 0 {
		t.Fatalf("second pass retired %v, %v", again, err)
	}
}
