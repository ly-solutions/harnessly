package sources

import (
	"context"
	"testing"

	"github.com/ly-solutions/harnessly/internal/connectors/mcprecipe"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hub/store/storetest"
)

func TestScoutKeepsDistinctTriggersForTheSameTool(t *testing.T) {
	ctx := context.Background()
	db := storetest.Open(t)
	person := store.User{ID: "scout-owner", Email: "scout-owner@example.com"}
	if err := db.S().CreateUser(ctx, &person); err != nil {
		t.Fatal(err)
	}
	svc := New(Deps{DB: db})
	conn, err := svc.CreateConnection(ctx, Connection{Owner: person.ID, Kind: "mcp", Name: "Issues", Managed: true})
	if err != nil {
		t.Fatal(err)
	}
	assigned := mcprecipe.Recipe{Tool: "search_issues", Trigger: "issue.assigned", ID: "id"}
	first, err := svc.saveScoutSource(ctx, conn, assigned.Tool, assigned, false)
	if err != nil || first == "" {
		t.Fatalf("assigned source: %q, %v", first, err)
	}
	if _, err := db.Exec(ctx, "UPDATE dot_scout_sources SET tool_key = ? WHERE source_id = ?", assigned.Tool, first); err != nil {
		t.Fatal(err)
	}
	mentions := assigned
	mentions.Trigger = "issue.mention"
	second, err := svc.saveScoutSource(ctx, conn, mentions.Tool, mentions, false)
	if err != nil || second == "" || second == first {
		t.Fatalf("mentions source: %q (assigned %q), %v", second, first, err)
	}
	again, err := svc.saveScoutSource(ctx, conn, assigned.Tool, assigned, false)
	if err != nil || again != first {
		t.Fatalf("legacy assigned source: %q (expected %q), %v", again, first, err)
	}
	if err := svc.ScoutAction(ctx, person.ID, first, "scout_off"); err != nil {
		t.Fatal(err)
	}
	again, err = svc.saveScoutSource(ctx, conn, assigned.Tool, assigned, false)
	if err != nil || again != "" {
		t.Fatalf("disabled legacy source: %q, %v", again, err)
	}
}
