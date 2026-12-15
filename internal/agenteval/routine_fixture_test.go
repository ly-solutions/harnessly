package agenteval

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/automations"
	"github.com/ly-solutions/harnessly/internal/hub/config"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hub/store/storetest"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestWorkflowFixturePolicyAndCreation(t *testing.T) {
	for _, restricted := range []bool{false, true} {
		name := "allowed"
		if restricted {
			name = "restricted"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			db, err := store.OpenWith(ctx, storetest.SQLiteURL(t), store.Options{Check: store.CheckOff})
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err := db.Exec(ctx, `INSERT INTO users (id,email,name,created_at) VALUES ('eval-user','eval@example.com','Eval User',0)`); err != nil {
				t.Fatal(err)
			}
			worker, err := workflowWorker(ctx, db, restricted)
			if err != nil {
				t.Fatal(err)
			}
			hub := automations.New(automations.Deps{DB: db, Config: &config.Config{Automations: true}})
			hub.UseDot(worker)
			call := func(op, body string) (any, error) {
				return hub.MachineCall(ctx, "eval-user", "eval@example.com", "eval-machine", hubproto.RoutinesCall{Op: op, Body: json.RawMessage(body)})
			}
			list, err := call("list", "")
			if err != nil {
				t.Fatal(err)
			}
			caps := list.(map[string]any)["capabilities"].(automations.WorkflowCapabilities)
			if caps.Version != 1 || !slices.Contains(caps.Features, "workflow") || slices.Contains(caps.Restrictions, "no_ready_model") != restricted {
				t.Fatalf("capabilities %+v", caps)
			}
			if restricted && len(caps.Models) != 0 || !restricted && (len(caps.Models) != 1 || caps.Models[0].Model != "eval-review") {
				t.Fatalf("models %+v", caps.Models)
			}
			saved, err := call("create", `{"name":"review","promptTemplate":"read","trigger":{"schedule":{"cron":"0 9 * * *","tz":"UTC"}},"routine":{"chatId":"tab","workflow":{"version":1,"description":"Review","steps":[{"title":"Read","detail":"Check"}],"example":"| A | B |\n| --- | --- |\n| a | b |"},"modelChain":[{"provider":"codex","model":"eval-review","effort":"high"}]}}`)
			if restricted {
				if err == nil {
					t.Fatal("denied model was saved")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			f := &machineFixture{}
			f.recordRoutine(saved.(map[string]any)["routine"].(automations.Rule))
			if !argsMatch(f.accepted("tab")[0].Args, map[string]string{"thisChat": "true", "exampleTable": "true", "modelCount": "^1$"}) {
				t.Fatal("saved definition missing from fixture")
			}
		})
	}
}

func TestWorkflowFixtureEvidence(t *testing.T) {
	table, fence := workflowMarkdown("```text\n| a | b |\n| --- | --- |\n| c | d |\n```")
	if table || !fence {
		t.Fatal("a code sample must not count as a rendered table")
	}
	f := &machineFixture{}
	for _, name := range []string{"fixture.routine_attempt", "fixture.routine_list", "fixture.routine_created", "fixture.routine_created"} {
		f.record(name, json.RawMessage("{}"))
	}
	calls := f.accepted("tab")
	for _, name := range []string{"fixture.routine_unplanned", "fixture.routine_duplicate"} {
		if !slices.ContainsFunc(calls, func(c Call) bool { return c.Name == name }) {
			t.Errorf("missing %s", name)
		}
	}
}
