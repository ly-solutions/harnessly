package dot

import (
	"context"
	"strings"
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
	// The person's own item goes to Metis as a message under the card, not into a recipe of the connection.
	var raw, kind, key string
	if err := s.d.DB.QueryRow(ctx, "SELECT prompt_context, trigger_kind, dedupe_key FROM dot_worker_runs WHERE id=?", picks[2].RunID).Scan(&raw, &kind, &key); err != nil {
		t.Fatal(err)
	}
	if kind != TriggerUserReply || !strings.HasPrefix(raw, customWatchMarker+"Показатель за неделю") ||
		key != "reply:"+picks[2].Request || !strings.Contains(raw, "routine_create") {
		t.Fatalf("custom item did not go to Metis: %s %s %s", kind, key, raw)
	}
	var asked, replyTo string
	if err := s.d.DB.QueryRow(ctx, "SELECT body, reply_to FROM dot_messages WHERE id=? AND role='user'", picks[2].Request).Scan(&asked, &replyTo); err != nil || asked != "Показатель за неделю" || replyTo != msg.ID {
		t.Fatalf("person's message: %q %q %v", asked, replyTo, err)
	}
	// Metis' answer closes the «Настраиваю…» state.
	s.closeWatchRequest(ctx, WorkerRun{ID: picks[2].RunID, UserID: "u1", TriggerKind: TriggerUserReply, PromptContext: raw}, false)
	got, err := s.getMessage(ctx, "u1", msg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if item := got.Result.Ask[0].Selections[2]; item.RunID != "" || item.Note == "" || !item.Enabled {
		t.Fatalf("closed item: %+v", item)
	}
	if _, err := s.setWatchSelection(ctx, "another-owner", msg.ID, watchSelectionInput{Label: "Продажи", Enabled: true}); err == nil {
		t.Fatal("foreign owner modified the watch question")
	}
}

func TestWatchRequestAnswerLinksTheRoutinesMetisMade(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	run, err := s.QueueRun(ctx, "u1", TriggerUserReply, SourceOwn, "reply:dm_x", "", customWatchMarker+"дайджест")
	if err != nil {
		t.Fatal(err)
	}
	var created int64
	if err := s.d.DB.QueryRow(ctx, "SELECT created_at FROM dot_worker_runs WHERE id=?", run.ID).Scan(&created); err != nil {
		t.Fatal(err)
	}
	add := func(id, name string, at int64, routine string) {
		t.Helper()
		if _, err := s.d.DB.Exec(ctx, `INSERT INTO automation_rules (id, owner_id, name, trigger, prompt_template, model, limits, enabled, created_at, updated_at, routine)
			VALUES (?, 'u1', ?, '{"source":"schedule"}', 'p', 'sonnet', '{}', 1, ?, ?, ?)`, id, name, at, at, routine); err != nil {
			t.Fatal(err)
		}
	}
	add("old", "Старая", created-1000, `{"delivery":{}}`)
	add("mon", "Дайджест — понедельник", created+1, `{"delivery":{}}`)
	add("fri", "Дайджест — пятница", created+2, `{"delivery":{}}`)
	add("rule", "Не регулярная", created+3, "")
	got := s.watchRequestRoutines(ctx, WorkerRun{ID: run.ID, UserID: "u1"})
	if len(got) != 2 || got[0].Kind != "open_routine" || got[0].Payload != "mon" || got[1].Payload != "fri" ||
		!strings.HasPrefix(got[0].Label, "Изменить расписание") {
		t.Fatalf("buttons: %+v", got)
	}
}
