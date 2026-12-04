package dot

import (
	"context"
	"encoding/json"
	"testing"
)

func TestDotWatchControlsPauseAndResume(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	item, err := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: KindCase, Title: "Example watch"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.d.DB.Exec(ctx, "INSERT INTO dot_expectations (item_id,request,plan) VALUES (?, ?, ?)", item.ID, "wait", "{}"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO automation_rules (id,owner_id,name,trigger,prompt_template,enabled,created_at,updated_at)
		VALUES ('r1','u1','Test routine','{}','Run test',1,0,0)`); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncRoutine(ctx, s.d.DB.S().Q(), RoutineSpec{
		ID: "r1", Owner: "u1", Name: "Test routine", Enabled: true, Source: json.RawMessage(`{}`), Settings: json.RawMessage(`{}`),
	}); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{item.ID, routineItemID("r1")} {
		for _, paused := range []bool{true, false} {
			updated, err := s.setWatchPaused(ctx, "u1", id, paused)
			if err != nil || updated.Status != StatusActive || updated.Paused != paused {
				t.Fatalf("pause %s=%v returned %+v (%v)", id, paused, updated, err)
			}
			items, err := s.ListWatchItems(ctx, "u1")
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, entry := range items {
				found = found || entry.ID == id && entry.Paused == paused
			}
			if !found {
				t.Fatalf("watch lost its visible switch: %+v", items)
			}
		}
		if _, err := s.setWatchPaused(ctx, "other", id, true); err == nil {
			t.Fatal("foreign owner accepted")
		}
	}
}
