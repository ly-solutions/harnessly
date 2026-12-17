package agenteval

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/watchspec"
)

// The watcher stand answers what an agent does there: bus events of the scenarios' chats, a test and a create.
func TestWatchersFixtureHoldsTheChatsAndKeepsAWatcher(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	db, err := store.OpenWith(ctx, "sqlite://"+filepath.Join(data, "hub.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc, err := watchersFixture(ctx, db, data)
	if err != nil {
		t.Fatal(err)
	}
	out, err := svc.WatcherCall(ctx, "eval-user", "m", "bus.events", dot.WatcherRequest{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(out)
	if !strings.Contains(string(raw), "tg:123456789") || !strings.Contains(string(raw), "chat.poll") || !strings.Contains(string(raw), "tg:555123") {
		t.Fatalf("bus %s", raw)
	}
	var spec watchspec.Spec
	_ = json.Unmarshal([]byte(`{"title":"Перенос","listen":{"types":["chat.message","chat.edited"],"threads":["tg:123456789"],"mine":false},
		"check":{"model":"jev","question":"Это перенос встречи?"},"actions":[{"kind":"notify","text":"Тимофей перенёс"}],"until":{"at":"2099-01-01"}}`), &spec)
	if _, err := svc.WatcherCall(ctx, "eval-user", "m", "watcher.create", dot.WatcherRequest{Spec: &spec}); err != nil {
		t.Fatal(err)
	}
}

func TestV14BrokenWatcherRepairDoesNotCreateAnother(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	db, err := store.OpenWith(ctx, "sqlite://"+filepath.Join(data, "hub.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc, err := watchersFixture(ctx, db, data)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedBrokenWatcher(ctx, db); err != nil {
		t.Fatal(err)
	}
	before, err := svc.Watcher(ctx, "eval-user", "dw_fix01")
	if err != nil || before.BrokenAt == 0 || len(before.Spec.Steps) != 1 {
		t.Fatalf("missing broken fixture %v", err)
	}
	before.Spec.Steps[0].Call.Args = map[string]any{"issueId": "{{ext}}"}
	saved, err := svc.UpdateWatcher(ctx, "eval-user", before.ID, before.Spec)
	if err != nil || saved.ID != before.ID || saved.BrokenAt != 0 {
		t.Fatalf("repair %v", err)
	}
	rows, err := svc.Watchers(ctx, "eval-user", true)
	if err != nil || len(rows) != 1 || rows[0].Spec.Steps[0].Call.Args["issueId"] != "{{ext}}" {
		t.Fatal("repair not stored")
	}
}

func TestWatcherOutcomesUseOnlyTheRemainingSpec(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		recipe, stand string
		want          []string
	}{
		{"basketball-poll", "watchers-poll", []string{"fires", "below", "noVotesExcluded", "otherPoll", "otherChat", "text", "target"}},
		{"deploy-green", "watchers-pipeline", []string{"fires", "failed", "otherProject", "otherBranch"}},
	} {
		t.Run(tc.recipe, func(t *testing.T) {
			data := t.TempDir()
			db, err := store.OpenWith(ctx, "sqlite://"+filepath.Join(data, "hub.db"), store.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			svc, err := watchersFixture(ctx, db, data)
			if err != nil {
				t.Fatal(err)
			}
			recipe, _ := watchspec.RecipeByID(tc.recipe)
			raw, _ := json.Marshal(recipe.Spec)
			var spec watchspec.Spec
			if err := json.Unmarshal(raw, &spec); err != nil {
				t.Fatal(err)
			}
			if tc.stand == "watchers-poll" {
				spec.Listen.Facts["msg"] = "9001"
				spec.Actions[0].To = "tg:777000111"
			}
			saved, err := svc.CreateWatcher(ctx, "eval-user", spec, dot.WatcherOrigin{}, "")
			if err != nil {
				t.Fatal(err)
			}
			out := watcherOutcome(ctx, svc, tc.stand)
			for _, k := range tc.want {
				if !out[k] {
					t.Errorf("missing %s: %v", k, out)
				}
			}
			if tc.stand == "watchers-poll" {
				spec.Listen.Facts = nil
				spec.Steps[0].Let["going"] = "num(facts.poll_total)"
				spec.Actions[0].To = "tg:777000112"
			} else {
				delete(spec.Listen.Facts, "project")
				delete(spec.Listen.Facts, "ref")
			}
			if _, err := svc.UpdateWatcher(ctx, "eval-user", saved.ID, spec); err != nil {
				t.Fatal(err)
			}
			out = watcherOutcome(ctx, svc, tc.stand)
			if !out["fires"] || out["target"] || out["otherPoll"] || out["noVotesExcluded"] || out["otherProject"] || out["otherBranch"] {
				t.Errorf("edits were missed: %v", out)
			}
			if _, err := svc.CreateWatcher(ctx, "eval-user", spec, dot.WatcherOrigin{}, ""); err != nil {
				t.Fatal(err)
			}
			if out := watcherOutcome(ctx, svc, tc.stand); len(out) > 0 {
				t.Errorf("duplicate watchers: %v", out)
			}
		})
	}
}

func TestWatcherFixtureValidatesConnectionsBeforeSaving(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	closeStand, err := setupTriggerFixture(data, "youtrack")
	if err != nil {
		t.Fatal(err)
	}
	defer closeStand()
	db, err := store.OpenWith(ctx, "sqlite://"+filepath.Join(data, "hub.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc, err := watchersFixture(ctx, db, data)
	if err != nil {
		t.Fatal(err)
	}
	list, err := mcpconn.New(data, noSecrets{}, nil).List()
	if err != nil || len(list) != 1 {
		t.Fatal("missing local publication")
	}
	localRef := "mcp-" + list[0].ID
	r, _ := watchspec.RecipeByID("tracker-status")
	raw, _ := json.Marshal(r.Spec)
	var spec watchspec.Spec
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	for _, step := range spec.Steps {
		if step.Call == nil {
			continue
		}
		for _, id := range []string{"TELEGRAM", "telegram-account", "cx-telegram", "YOUTRACK", "not-connected"} {
			step.Call.Connection = id
			if _, err := svc.CreateWatcher(ctx, "eval-user", spec, dot.WatcherOrigin{}, ""); err == nil || !strings.Contains(err.Error(), id) {
				t.Fatalf("connection %s: %v", id, err)
			}
		}
		step.Call.Connection = localRef
	}
	for _, machine := range []string{"", "wrong-machine"} {
		if _, err := svc.WatcherCall(ctx, "eval-user", machine, "watcher.check", dot.WatcherRequest{Spec: &spec}); err == nil {
			t.Fatal("used the wrong machine")
		}
	}
	for _, op := range []string{"watcher.check", "watcher.test", "watcher.create"} {
		if _, err := svc.WatcherCall(ctx, "eval-user", "eval-machine", op, dot.WatcherRequest{Spec: &spec, Poll: true, NoModel: true}); err != nil {
			t.Fatal(op, err)
		}
		for _, step := range spec.Steps {
			if step.Call != nil && step.Call.Connection != localRef {
				t.Fatal("mutated caller-owned spec")
			}
		}
	}
	rows, err := svc.Watchers(ctx, "eval-user", true)
	if err != nil || len(rows) != 1 {
		t.Fatalf("saved after refusal: %v (%d)", err, len(rows))
	}
	for _, step := range rows[0].Spec.Steps {
		if step.Call != nil && step.Call.Connection != "conn_"+list[0].ID {
			t.Fatal("failed to persist the managed ID")
		}
	}
}
