package automations

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func TestChatResultsScope(t *testing.T) {
	s, _, _ := routineSvc(t)
	ctx := context.Background()
	if err := s.db.S().CreateMachine(ctx, &store.Machine{ID: "m1", Name: "m", KeyPub: "pk", CreatedBy: "u1"}); err != nil {
		t.Fatal(err)
	}
	r, _, err := s.addRule(ctx, Rule{OwnerID: "u1", Name: "Request", Enabled: true, Routine: &Routine{Workflow: testWorkflow(), ChatID: "tab-a", Machine: "m1"}})
	if err != nil {
		t.Fatal(err)
	}
	run, _ := started(t, s, r, "synthetic")
	if _, err = s.db.Exec(ctx, `UPDATE automation_runs SET status='failed',error='effect_unconfirmed',event_payload='{"body":"untrusted"}' WHERE id=?`, run.ID); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][3]string{{"u1", "m2", "tab-a"}, {"u2", "m1", "tab-a"}, {"u1", "m1", "tab-b"}} {
		if got, err := s.sourceResults(ctx, args[0], args[1], args[2]); err != nil || len(got) != 0 {
			t.Fatalf("scope %v %v", got, err)
		}
	}
	for range 2 {
		got, err := s.sourceResults(ctx, "u1", "m1", "tab-a")
		raw, _ := json.Marshal(got)
		if err != nil || len(got) != 1 || got[0].Code != "effect_unconfirmed" || strings.Contains(string(raw), "untrusted") {
			t.Fatalf("results %s %v", raw, err)
		}
	}
}

func TestChatResultsWatcherFireAndQuota(t *testing.T) {
	s, _, _ := routineSvc(t)
	ctx := context.Background()
	if err := s.db.S().CreateMachine(ctx, &store.Machine{ID: "m1", Name: "m", KeyPub: "pk", CreatedBy: "u1"}); err != nil {
		t.Fatal(err)
	}
	bus := eventbus.New(s.db, nil, s.now)
	e, _, err := bus.Append(ctx, eventbus.Event{Owner: "u1", Source: "telegram-account", Connection: "local", Thread: "tg:7", Type: "chat.message", Ext: "1", Via: []string{eventbus.ViaConnector}})
	if err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`INSERT INTO dot_watch_items(id,user_id,kind,title,created_at,updated_at) VALUES ('w','u1','watcher','Requests',1,1)`,
		`INSERT INTO dot_watchers(item_id,spec,origin_machine,origin_chat,created_at,updated_at) VALUES ('w','{}','m1','tab-a',1,1)`,
	} {
		if _, err = s.db.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = s.db.Exec(ctx, `INSERT INTO dot_watcher_firings(id,item_id,key,seq,kind,outcome,created_at) VALUES('f','w','k',?,'event','fire',1)`, e.Seq); err != nil {
		t.Fatal(err)
	}
	check := func(status string) {
		t.Helper()
		got, err := s.sourceResults(ctx, "u1", "m1", "tab-a")
		if err != nil || len(got) != 1 || got[0].Status != status || got[0].Seq != e.Seq {
			t.Fatalf("%v %v", got, err)
		}
	}
	check("fire_only")
	if _, err = s.db.Exec(ctx, `INSERT INTO dot_worker_runs(id,user_id,trigger_kind,dedupe_key,watch_item_id,safety_mode,status,prompt_context,created_at) VALUES('r','u1','wake','watcher:w:abc','w','read_only_draft','quota_wait',?,1)`, `{"event":{"eventId":"`+e.ID+`"}}`); err != nil {
		t.Fatal(err)
	}
	check("quota_wait")
	if _, err = s.db.Exec(ctx, `UPDATE dot_worker_runs SET status='done',report_outcome='quiet' WHERE id='r'`); err != nil {
		t.Fatal(err)
	}
	check("done")
}
