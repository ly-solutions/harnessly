package dot

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/sources"
)

func TestWatchQuestionSelectionsPersistAndQueueIndependently(t *testing.T) {
	s, _, _, _ := setupDot(t)
	s.d.Links = nil
	s.d.Sources = sources.New(sources.Deps{DB: s.d.DB})
	ctx := context.Background()
	conn, err := s.d.Sources.CreateConnection(ctx, sources.Connection{Owner: "u1", Name: "Example Lakehouse", Kind: "mcp", Managed: true})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := s.AppendMessage(ctx, Message{UserID: "u1", Role: RoleDot, Body: "Что отслеживать?", Result: &Result{Kind: "watch",
		Ask: []WatchQuestion{{Name: "Лейкхаус", Question: "Что отслеживать?", Options: []string{"Продажи", "Новые клиенты"}, Connection: conn.ID, Version: conn.Version}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	toggle := func(label string, on, custom, remove bool) []WatchSelection {
		t.Helper()
		got, err := s.setWatchSelection(ctx, "u1", msg.ID, watchSelectionInput{Label: label, Enabled: on, Custom: custom, Remove: remove})
		if err != nil {
			t.Fatal(err)
		}
		return got.Result.Ask[0].Selections
	}
	toggle("Продажи", true, false, false)
	toggle("Новые клиенты", true, false, false)
	picks := toggle("Показатель за неделю", true, true, false)
	if len(picks) != 3 || !picks[0].Enabled || !picks[1].Enabled || !picks[2].Custom ||
		!picks[2].Enabled || picks[0].RunID == "" || picks[0].RunID == picks[1].RunID {
		t.Fatalf("choices: %+v", picks)
	}
	toggle("Продажи", false, false, false)
	picks = toggle("Показатель за неделю", false, false, true)
	if picks[0].Enabled || !picks[1].Enabled || !picks[2].Removed || picks[2].Enabled {
		t.Fatalf("independent state: %+v", picks)
	}
	picks = toggle("Показатель за неделю", true, true, false)
	if picks[2].Removed || !picks[2].Enabled {
		t.Fatalf("custom restored: %+v", picks[2])
	}
	var raw string
	if err := s.d.DB.QueryRow(ctx, "SELECT prompt_context FROM dot_worker_runs WHERE id=?", picks[2].RunID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var target scoutTarget
	if json.Unmarshal([]byte(raw), &target) != nil || target.Selection == nil || target.Connection != conn.ID || target.Selection.ID != picks[2].ID {
		t.Fatalf("worker lost its binding: %s", raw)
	}
	if _, err := s.setWatchSelection(ctx, "another-owner", msg.ID, watchSelectionInput{Label: "Продажи", Enabled: true}); err == nil {
		t.Fatal("foreign owner modified the watch question")
	}
}
