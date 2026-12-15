package automations

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/automationdef"
	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/scriptbox"
)

func testWorkflow() *automationdef.Workflow {
	return &automationdef.Workflow{Version: 1, Description: "Проверка **статуса**", Steps: []automationdef.Step{{Title: "Проверить", Detail: "Сравнить статус."}}}
}

func TestWorkflowEventScriptAndHistory(t *testing.T) {
	if !scriptbox.Available() {
		t.Skip("requires Node and Landlock")
	}
	s, c, _ := routineSvc(t)
	ctx := context.Background()
	s.bus = eventbus.New(s.db, nil, s.now)
	d := dot.New(dot.Deps{DB: s.db, Now: s.now, Bus: s.bus, Gate: offGate{}, ExplicitAutomations: s.ExplicitEnabled})
	s.UseDot(d)
	if err := d.SetPaused(ctx, "u1", true); err != nil {
		t.Fatal(err)
	}
	event := func(ext string) eventbus.Event {
		e, _, err := s.bus.Append(ctx, eventbus.Event{Owner: "u1", Type: "chat.message", Source: "telegram-account", Connection: "local", Thread: "tg:7", Ext: ext, Via: []string{eventbus.ViaConnector}, Facts: map[string]string{"ticket": "7"}})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	_ = event("known")
	w := testWorkflow()
	w.Execution = "script"
	w.Listen = &automationdef.Listen{Types: []string{"chat.message"}, Connection: "local", Threads: []string{"tg:7"}}
	body, _ := json.Marshal(map[string]any{"name": "Test", "promptTemplate": "check", "trigger": Trigger{Source: "signal"}, "routine": Routine{Workflow: w, GateJS: `({event}) => ({decision: event.facts.ticket === "7" ? "match":"skip", reason:"Проверено"})`}})
	created, err := s.MachineCall(ctx, "u1", "u1@example.com", "m1", hubproto.RoutinesCall{Op: "create", Body: body})
	if err != nil {
		t.Fatal(err)
	}
	r := created.(map[string]any)["routine"].(Rule)
	c.at = c.at.Add(time.Second)
	if err := s.SubscribeWorkflows(ctx); err != nil {
		t.Fatal(err)
	}
	e := event("received")
	other := e
	other.Thread = "tg:other"
	if err := s.QueueEvent(ctx, other); err != nil {
		t.Fatal(err)
	}
	mine := e
	mine.Mine = true
	if err := s.QueueEvent(ctx, mine); err != nil {
		t.Fatal(err)
	}
	if records, err := s.routineHistory(ctx, "u1", r.ID, 10); err != nil || len(records) > 0 {
		t.Fatalf("unmatched: %v %v", records, err)
	}
	// A crash can happen after the application has claimed the event but
	// before the bus advances the cursor. Replay on another bus instance.
	s.bus = eventbus.New(s.db, nil, s.now)
	if err := s.SubscribeWorkflows(ctx); err != nil {
		t.Fatal(err)
	}
	s.bus.Pass(ctx)
	if records, err := s.routineHistory(ctx, "u1", r.ID, 10); err != nil || len(records) != 1 || records[0].Fingerprint != "event:"+e.ID {
		t.Fatalf("restart missed input: %+v %v", records, err)
	}
	subs, err := s.bus.Subscriptions(ctx, "")
	if err != nil || len(subs) != 1 || subs[0].Cursor != e.Seq {
		t.Fatalf("cursor: %+v %v", subs, err)
	}
	if err := s.bus.Rewind(ctx, "", subs[0].ID, e.Seq-1); err != nil {
		t.Fatal(err)
	}
	s.bus = eventbus.New(s.db, nil, s.now)
	if err := s.SubscribeWorkflows(ctx); err != nil {
		t.Fatal(err)
	}
	s.bus.Pass(ctx)
	s.Dispatch(ctx)
	records, err := s.routineHistory(ctx, "u1", r.ID, 10)
	if err != nil || len(records) != 1 {
		t.Fatalf("history %d, %v", len(records), err)
	}
	got := records[0]
	if got.Outcome != OutcomeOK || got.ConversationID != "" || got.WorkerStatus != "" || got.Summary != "Проверено" || !strings.Contains(string(got.Result), "Отчёт проверки") {
		t.Fatalf("report: %+v", got)
	}
	if _, err := s.queueManual(ctx, r, "user"); err == nil {
		t.Fatal("manual input bypassed selector")
	}
}

func TestWorkflowNoOverlapOrStaleUpdate(t *testing.T) {
	s, clock, _ := routineSvc(t)
	ctx := context.Background()
	d := dot.New(dot.Deps{DB: s.db, Now: s.now, Gate: offGate{}, ExplicitAutomations: s.ExplicitEnabled})
	s.UseDot(d)
	r := addRoutine(t, s, "owner", Routine{Workflow: testWorkflow()})
	first, err := s.queueManual(ctx, r, "manual")
	if err != nil || !s.Dispatch(ctx) {
		t.Fatal("explicit run needs no proactive rollout", err)
	}
	clock.at = clock.at.Add(time.Second)
	second, err := s.queueManual(ctx, r, "manual")
	if err != nil || s.Dispatch(ctx) {
		t.Fatal("overlap", err)
	}
	if err := d.SetPaused(ctx, "u1", true); err != nil {
		t.Fatal(err)
	}
	s.sweepRoutines(ctx)
	got, _ := s.runByID(ctx, first.RunID)
	other, _ := s.runByID(ctx, second.RunID)
	if got.Status != "running" || other.Status != "queued" {
		t.Fatalf("pause: %s %s", got.Status, other.Status)
	}
	updates, _ := json.Marshal(map[string]any{"expectedUpdatedAt": r.UpdatedAt, "modelChain": []any{}})
	patch := hubproto.RoutinesCall{Op: "update", ID: r.ID, Body: updates}
	if _, err := s.MachineCall(ctx, "u1", "", "", patch); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MachineCall(ctx, "u1", "", "", patch); err == nil {
		t.Fatal("stale revision accepted")
	}
	if records, err := s.routineHistory(ctx, "another", r.ID, 10); err != nil || len(records) != 0 {
		t.Fatal("history crossed owners", err)
	}
}

func TestWorkflowFilterFailsClosedWhenExecutorMissing(t *testing.T) {
	s, links, _ := dispatcher(t)
	links.online["m1"] = true
	ctx := context.Background()
	s.UseDot(dot.New(dot.Deps{DB: s.db, Now: s.now}))
	r := addRoutine(t, s, "js", Routine{GateJS: `()=>({decision:"skip",reason:"not yet"})`})
	s.UseDot(nil)
	if _, err := s.queueManual(ctx, r, "manual"); err != nil {
		t.Fatal(err)
	}
	if s.Dispatch(ctx) || len(links.ops) != 0 {
		t.Fatal("started without filter")
	}
}

func TestWorkflowRejectsUnscopedEventWrites(t *testing.T) {
	s, _, _ := routineSvc(t)
	ctx := context.Background()
	s.UseDot(dot.New(dot.Deps{DB: s.db, Now: s.now}))
	w := testWorkflow()
	w.Grants = []automationdef.Grant{{Connection: "docs", Tools: []string{"read"}, Resources: []string{"1"}}}
	r := Rule{OwnerID: "u1", Name: "new", PromptTemplate: "do", Trigger: Trigger{Source: "signal"}}
	if err := s.apply(ctx, &r, ruleBody{Routine: &Routine{Workflow: w, Autonomy: "act"}}); err == nil {
		t.Fatal("act with restricted grant")
	}
}

func TestWorkflowInvalidReportDoesNotAdvanceState(t *testing.T) {
	s, _, _ := routineSvc(t)
	r := addRoutine(t, s, "invalid", Routine{Checks: []Check{{Kind: "contains", Value: "required"}}})
	run, token := started(t, s, r, "failure")
	state := "do not commit"
	got := report(t, s, run, token, Report{Outcome: "ok", Summary: "incomplete", State: &state})
	r, _ = s.ruleByID(context.Background(), r.ID)
	if got.Outcome != OutcomeFailed || r.State != "" {
		t.Fatalf("outcome=%s state=%q", got.Outcome, r.State)
	}
}

func TestWorkflowAccessUsesSavedScope(t *testing.T) {
	s, _, _ := routineSvc(t)
	ctx := context.Background()
	s.bus = eventbus.New(s.db, nil, s.now)
	s.UseDot(dot.New(dot.Deps{DB: s.db, Now: s.now, Bus: s.bus}))
	r := addRoutine(t, s, "scope", Routine{Workflow: testWorkflow()})
	// Simulate a previously accepted plan whose data source has since gone away.
	plan := r.Routine.Workflow
	plan.Listen = &automationdef.Listen{Connection: "group", Threads: []string{"tg:-7"}, Types: []string{"chat.message"}}
	plan.Grants = []automationdef.Grant{{Connection: "removed", Tools: []string{"read_doc"}, Resources: []string{"id=A"}}}
	if _, err := s.db.Exec(ctx, "UPDATE automation_rules SET routine=? WHERE id=?", routineJSON(r.Routine), r.ID); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/access?connection=other", nil)
	req.SetPathValue("id", r.ID)
	p := &auth.Principal{User: store.User{ID: "other"}}
	if err := s.workflowAccess(httptest.NewRecorder(), req, p); err == nil {
		t.Fatal("cross-owner access")
	}
	p.User.ID = "u1"
	for i, typ := range []string{"chat.edited", "chat.message"} {
		_, _, err := s.bus.Append(ctx, eventbus.Event{Owner: "u1", Source: "telegram-bot", Connection: "group", Thread: "tg:-7", Type: typ, Ext: typ, Via: []string{eventbus.ViaConnector}})
		if err != nil {
			t.Fatal(err)
		}
		res := httptest.NewRecorder()
		if err := s.workflowAccess(res, req, p); err != nil {
			t.Fatal(err)
		}
		var data struct {
			UpdatedAt string
			Checks    []bool
			Matched   bool
			Grants    []automationdef.Grant
		}
		if json.Unmarshal(res.Body.Bytes(), &data) != nil || data.UpdatedAt != r.UpdatedAt || len(data.Checks) != 1 || data.Checks[0] || data.Matched != (i == 1) || len(data.Grants) != 1 || data.Grants[0].Connection != "removed" {
			t.Fatalf("invalid preflight %s", res.Body)
		}
	}
}

func TestWorkflowBadRuleDoesNotStopOtherOwners(t *testing.T) {
	ctx := context.Background()
	s, clock, _ := routineSvc(t)
	if _, err := s.db.Exec(ctx, "INSERT INTO users (id,email,name,created_at) VALUES ('u2','second@example.com','Second',0)"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(ctx, `INSERT INTO automation_rules(id,owner_id,name,trigger,prompt_template,routine,enabled,created_at,updated_at) VALUES
  ('bad','u2','broken','{}','do not run','{"listen":',1,0,0),
  ('future','u2','newer client','{}','do not run','{"workflow":{"version":99}}',1,0,0)`); err != nil {
		t.Fatal(err)
	}
	clock.at = clock.at.Add(-time.Minute)
	r := addRoutine(t, s, "healthy", Routine{})
	clock.at = clock.at.Add(time.Minute)
	s.Fire(ctx)
	s.Fire(ctx)
	runs, err := s.runs(ctx, "u1", r.ID, 10)
	if err != nil || len(runs) != 1 || runs[0].Status != StatusQueued {
		t.Fatalf("healthy schedule: %v %v", runs, err)
	}
	views, err := s.routineViews(ctx, "u2")
	if err != nil || len(views) != 2 {
		t.Fatal("could not inspect quarantined rules", err)
	}
	for _, v := range views {
		if v.Enabled || v.PausedReason == "" || len(v.Last) > 0 {
			t.Fatal("unsafe or invisible invalid rule", v.ID)
		}
		if _, err := s.ruleOf(ctx, v.ID, "u2"); err == nil {
			t.Fatal("a damaged rule can be run")
		}
	}
	var count int
	if err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM automation_rules WHERE owner_id='u2' AND enabled=1 AND updated_at=0`).Scan(&count); err != nil || count != 2 {
		t.Fatal("historical data was rewritten", count, err)
	}
}

func TestWorkflowLegacyMirrorDoesNotMoveExecution(t *testing.T) {
	ctx := context.Background()
	s, _, _ := gateSvc(t)
	s.UseDot(dot.New(dot.Deps{DB: s.db, Now: s.now, Gate: offGate{}, ExplicitAutomations: s.ExplicitEnabled}))
	r := gatedRoutine(t, s, Trigger{Source: "mail"})
	if s.dotRoutine(ctx, r) {
		t.Fatal("legacy gate moved to an incompatible executor")
	}
	cursor := "next"
	s.countGate(ctx, r, gateDecision{State: &cursor})
	var got string
	if err := s.db.QueryRow(ctx, `SELECT routine_state FROM dot_watch_items WHERE id=? AND user_id='u1'`, "dw_routine_"+r.ID).Scan(&got); err != nil || got != cursor {
		t.Fatal("missing retained gate cursor", got, err)
	}
	if err := s.updateRoutineProgress(ctx, r, "enabled=0, paused_reason=?", "paused"); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(ctx, "SELECT status FROM dot_watch_items WHERE id=?", "dw_routine_"+r.ID).Scan(&got); err != nil || got != "done" {
		t.Fatal("pause did not propagate", got, err)
	}
}

func TestWorkflowHistorySurfacesLegacyFailures(t *testing.T) {
	ctx := context.Background()
	s, clock, _ := routineSvc(t)
	r := addRoutine(t, s, "doc", Routine{Checks: []Check{{Kind: "artifact", Value: "doc"}}})
	first, token := started(t, s, r, "first")
	report(t, s, first, token, Report{Outcome: "ok", Summary: "ready"})
	clock.at = clock.at.Add(time.Second)
	second, token := started(t, s, r, "second")
	report(t, s, second, token, Report{Outcome: "failed", Error: "effect_unconfirmed"})
	history, err := s.routineHistory(ctx, "u1", r.ID, 10)
	if err != nil || len(history) != 2 || history[0].ErrorCode != "effect_unconfirmed" || history[1].ErrorCode != "check_failed" || !strings.Contains(history[1].ErrorHint, "документ") {
		t.Fatal("missing failure diagnostics", err, history)
	}
	views, err := s.routineViews(ctx, "u1")
	if err != nil || len(views) != 1 || len(views[0].Last) != 2 || views[0].Last[0].ErrorCode != "effect_unconfirmed" {
		t.Fatal("unconfirmed action missing from overview", err)
	}
}
