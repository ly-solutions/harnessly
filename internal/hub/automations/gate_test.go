package automations

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/config"
	"github.com/ly-solutions/harnessly/internal/hub/link"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hub/store/storetest"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// gateLinks is a machine that runs gates: answer says what the gate printed, and the starts are kept.
type gateLinks struct {
	answer  func(call hubproto.GateCall) (hubproto.GateAnswer, error)
	gates   []hubproto.GateCall
	prompts []string
	active  Report
}

func (g *gateLinks) Get(id string) *link.Link { return &link.Link{MachineID: id} }

func (g *gateLinks) Do(_ context.Context, _, op string, params any, _ time.Duration) (json.RawMessage, error) {
	switch op {
	case hubproto.OpRoutineGate:
		call := params.(hubproto.GateCall)
		g.gates = append(g.gates, call)
		ans, err := g.answer(call)
		if err != nil {
			return nil, err
		}
		return json.Marshal(ans)
	case startOp:
		values := params.(map[string]any)
		g.active = Report{RunID: values["runId"].(string), ResultToken: values["resultToken"].(string), Outcome: OutcomeOK, Summary: "checked"}
		g.prompts = append(g.prompts, values["prompt"].(string))
		return json.RawMessage(`{"conversationId":"c-1"}`), nil
	}
	return nil, errors.New("unexpected op " + op)
}

func gateSvc(t *testing.T) (*Service, *gateLinks, *clock) {
	t.Helper()
	db := storetest.Open(t)
	if err := db.S().CreateUser(context.Background(), &store.User{ID: "u1", Email: "u1@example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := db.S().CreateMachine(context.Background(), &store.Machine{ID: "m1", Name: "m1", KeyPub: "k-m1", CreatedBy: "u1"}); err != nil {
		t.Fatal(err)
	}
	links := &gateLinks{}
	c := &clock{at: time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)}
	s := New(Deps{Config: &config.Config{Automations: true, AutomationsTokenEnv: "HARNESS_AUTOMATION_RESULT_TOKEN", PublicURL: "https://hub.example.com"},
		DB: db, Links: links, Now: func() time.Time { return c.at }})
	return s, links, c
}

func gatedRoutine(t *testing.T, s *Service, trig Trigger) Rule {
	t.Helper()
	r := Rule{OwnerID: "u1", Name: "Новые заказы", PromptTemplate: "Разбери новые заказы", Enabled: true}
	rt := Routine{Gate: &RunGate{Command: "orders-new --json"}}
	if err := s.apply(context.Background(), &r, ruleBody{Trigger: &trig, Routine: &rt}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	r, ok, err := s.addRule(context.Background(), r)
	if err != nil || !ok {
		t.Fatalf("addRule: %v %v", ok, err)
	}
	return r
}

// The DoD of HRN-1659: a routine checked every ten minutes whose gate finds no new orders starts no chat in a whole
// day — past the daily cap of 48, which the skipped checks do not use up — and starts one as soon as an order comes,
// with what the gate found in the prompt.
func TestGateKeepsTheAgentAsleepADayAndWakesItOnANewOrder(t *testing.T) {
	s, links, c := gateSvc(t)
	ctx := context.Background()
	orders := 0
	links.answer = func(call hubproto.GateCall) (hubproto.GateAnswer, error) {
		if orders == 0 {
			return hubproto.GateAnswer{Stdout: "checking…\n{\"wake\": false, \"state\": \"last=0\"}\n"}, nil
		}
		return hubproto.GateAnswer{Stdout: `{"wake": true, "message": "1 новый заказ: #1042", "state": "last=1042"}`}, nil
	}
	rule := gatedRoutine(t, s, Trigger{Schedule: &Schedule{Cron: "*/10 * * * *"}})
	for i := 0; i < 144; i++ {
		c.at = c.at.Add(10 * time.Minute)
		s.Fire(ctx)
		s.Dispatch(ctx)
	}
	if len(links.prompts) != 0 {
		t.Fatalf("an empty day started %d chats", len(links.prompts))
	}
	if len(links.gates) != 144 {
		t.Fatalf("gate checks = %d, want 144", len(links.gates))
	}
	got, _ := s.ruleByID(ctx, rule.ID)
	if got.Gate == nil || got.Gate.Checks != 144 || got.Gate.Wakes != 0 || got.State != "last=0" {
		t.Fatalf("counts and state after the day: %+v %q", got.Gate, got.State)
	}
	if runs, _ := s.runs(ctx, "u1", rule.ID, 50); len(runs) != 0 {
		t.Fatalf("skipped checks are listed as runs: %d", len(runs))
	}
	views, err := s.routineViews(ctx, "u1")
	if err != nil || len(views) != 1 || len(views[0].Last) != 12 || views[0].Stats.Runs != 0 {
		t.Fatalf("show last checks without counting model launches: %+v %v", views, err)
	}
	for _, entry := range views[0].Last {
		if entry.Status != StatusSkipped || entry.Outcome != "" {
			t.Fatalf("invalid check: %+v", entry)
		}
	}

	orders = 1
	c.at = c.at.Add(10 * time.Minute)
	s.Fire(ctx)
	s.Dispatch(ctx)
	if len(links.prompts) != 1 {
		t.Fatalf("a new order started %d chats", len(links.prompts))
	}
	if p := links.prompts[0]; !strings.Contains(p, "1 новый заказ: #1042") || !strings.Contains(p, "last=1042") {
		t.Fatalf("the prompt lacks what the gate found or its state:\n%s", p)
	}
	if last := links.gates[len(links.gates)-1]; last.State != "last=0" || last.Command != "orders-new --json" || last.TimeoutSec != gateDefaultTimeout {
		t.Fatalf("gate call: %+v", last)
	}
	got, _ = s.ruleByID(ctx, rule.ID)
	if got.Gate.Checks != 145 || got.Gate.Wakes != 1 {
		t.Fatalf("counts after the wake: %+v", got.Gate)
	}

	// Skipped runs go once no schedule looks at their slot again.
	c.at = c.at.Add(4 * 24 * time.Hour)
	s.reap(ctx)
	var n int
	if err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM automation_runs WHERE status = 'skipped'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("skipped runs left: %d %v", n, err)
	}
}

func TestDecideGate(t *testing.T) {
	cases := []struct {
		name string
		ans  hubproto.GateAnswer
		wake bool
		msg  string
		err  bool
	}{
		{"json sleep", hubproto.GateAnswer{Stdout: `{"wake":false}`}, false, "", false},
		{"json last line wins", hubproto.GateAnswer{Stdout: "{\"wake\":false}\nlog line\n{\"wake\":true,\"message\":\"m\"}\n", ExitCode: 3}, true, "m", false},
		{"json without wake is text", hubproto.GateAnswer{Stdout: `{"count":3}`}, true, `{"count":3}`, false},
		{"exit 0 wakes with output", hubproto.GateAnswer{Stdout: "3 new\n"}, true, "3 new", false},
		{"exit 1 sleeps", hubproto.GateAnswer{ExitCode: 1}, false, "", false},
		{"exit 2 fails", hubproto.GateAnswer{ExitCode: 2, Stderr: "no such file"}, false, "", true},
		{"timeout fails", hubproto.GateAnswer{ExitCode: -1, TimedOut: true}, false, "", true},
	}
	for _, c := range cases {
		d, err := decideGate(c.ans)
		if (err != nil) != c.err || d.Wake != c.wake || d.Message != c.msg {
			t.Errorf("%s: %+v %v", c.name, d, err)
		}
	}
}

// A gate that fails fails the run, so three of them pause the routine like any failure; an older machine that does
// not know gates runs the routine as before.
func TestGateFailureAndAnOlderMachine(t *testing.T) {
	s, links, c := gateSvc(t)
	ctx := context.Background()
	rule := gatedRoutine(t, s, Trigger{Source: "mail"})
	links.answer = func(hubproto.GateCall) (hubproto.GateAnswer, error) {
		return hubproto.GateAnswer{ExitCode: 127, Stderr: "orders-new: not found"}, nil
	}
	out, _ := s.queueRun(ctx, rule, "mail:1", json.RawMessage(`{}`))
	s.Dispatch(ctx)
	if run := statusOf(t, s, out.RunID); run.Status != StatusFailed || !strings.Contains(run.Error, "not found") {
		t.Fatalf("failed gate: %+v", run)
	}
	links.answer = func(hubproto.GateCall) (hubproto.GateAnswer, error) {
		return hubproto.GateAnswer{}, &hubproto.Error{Code: hubproto.CodeUnsupported, Text: "unknown operation routines.gate"}
	}
	c.at = c.at.Add(time.Minute)
	out, _ = s.queueRun(ctx, rule, "mail:2", json.RawMessage(`{}`))
	s.Dispatch(ctx)
	run := statusOf(t, s, out.RunID)
	if len(links.prompts) != 0 || run.ConversationID != "" || run.Status != StatusFailed || !strings.Contains(run.Error, "Предусловие не проверено") {
		t.Fatalf("an older machine bypassed the prerequisite: %d starts, status %s", len(links.prompts), run.Status)
	}
}

// A signal runs the rule with its text, past the gate: by the owner, or from outside with the fire key only.
func TestFireWithTextAndKey(t *testing.T) {
	s, links, _ := gateSvc(t)
	ctx := context.Background()
	links.answer = func(hubproto.GateCall) (hubproto.GateAnswer, error) {
		return hubproto.GateAnswer{Stdout: `{"wake":false}`}, nil
	}
	rule := gatedRoutine(t, s, Trigger{Source: "signal"})
	if _, err := s.queueFire(ctx, rule, "CPU 98% на api-3", "u1@example.com"); err != nil {
		t.Fatal(err)
	}
	s.Dispatch(ctx)
	if len(links.gates) != 0 || len(links.prompts) != 1 {
		t.Fatalf("a signal went through the gate or did not start: gates %d, starts %d", len(links.gates), len(links.prompts))
	}
	if p := links.prompts[0]; !strings.Contains(p, "CPU 98% на api-3") || !strings.Contains(p, "по сигналу") {
		t.Fatalf("the prompt lacks the signal's text:\n%s", p)
	}

	mux := http.NewServeMux()
	s.Mount(mux)
	fire := func(key, body string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/platform/automations/fire/"+rule.ID, strings.NewReader(body))
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code
	}
	finish := func() {
		t.Helper()
		report(t, s, Run{ID: links.active.RunID}, links.active.ResultToken, links.active)
	}
	if code := fire("hfk_whatever", "x"); code != http.StatusForbidden {
		t.Fatalf("no key set: %d", code)
	}
	key, err := s.makeFireKey(ctx, rule)
	if err != nil || !strings.HasSuffix(key.URL, "/api/platform/automations/fire/"+rule.ID) {
		t.Fatalf("key: %+v %v", key, err)
	}
	if code := fire("hfk_wrong", "x"); code != http.StatusForbidden {
		t.Fatalf("wrong key: %d", code)
	}
	if code := fire(key.Key, `{"alerts":[{"labels":{"alertname":"DiskFull"}}]}`); code != http.StatusAccepted {
		t.Fatalf("right key: %d", code)
	}
	if s.Dispatch(ctx) || len(links.prompts) != 1 {
		t.Fatal("the queued alert overlapped the first run")
	}
	finish()
	s.Dispatch(ctx)
	if len(links.prompts) != 2 || !strings.Contains(links.prompts[1], "DiskFull") {
		t.Fatalf("the alert's body did not reach the run: %v", links.prompts)
	}
	got, _ := s.ruleByID(ctx, rule.ID)
	if !got.FireKey {
		t.Fatal("the rule does not say it has a fire key")
	}
	if code := fire(key.Key, `{"text":"второй"}`); code != http.StatusAccepted {
		t.Fatalf("text body: %d", code)
	}
	finish()
	s.Dispatch(ctx)
	if len(links.prompts) != 3 {
		t.Fatalf("got %d starts", len(links.prompts))
	}
	if !strings.Contains(links.prompts[2], "второй") || strings.Contains(links.prompts[2], `"text"`) {
		t.Fatalf("a JSON body with text gives the text: %s", links.prompts[2])
	}
}

func TestGateIsChecked(t *testing.T) {
	for _, g := range []RunGate{{Command: " "}, {Command: "x", TimeoutSec: 121}, {Command: strings.Repeat("x", 4001)}} {
		if err := checkGate(&g); err == nil {
			t.Errorf("accepted %+v", g)
		}
	}
	g := RunGate{Command: " ls "}
	if err := checkGate(&g); err != nil || g.Command != "ls" || g.TimeoutSec != gateDefaultTimeout {
		t.Fatalf("%+v %v", g, err)
	}
}
