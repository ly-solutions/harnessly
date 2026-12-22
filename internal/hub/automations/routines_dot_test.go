package automations

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/designkit/kitadd"
	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/link"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/scriptbox"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == kitadd.SandboxHelperArg {
		if err := kitadd.RunSandboxHelper(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return
	}
	os.Exit(m.Run())
}

type dotRoutineLink struct {
	calls []map[string]any
}

func (l *dotRoutineLink) Get(id string) *link.Link {
	return &link.Link{MachineID: id}
}

func (l *dotRoutineLink) Do(_ context.Context, _, op string, params any, _ time.Duration) (json.RawMessage, error) {
	if op == hubproto.OpAgentsStatus {
		return json.RawMessage(`{"agents":[{"provider":"claude","installed":true,"login":"logged_in"}]}`), nil
	}
	l.calls = append(l.calls, params.(map[string]any))
	return json.RawMessage(`{"conversationId":"tab-test"}`), nil
}

func TestDotRoutineManualRunsKeepStateAndDisplayDocument(t *testing.T) {
	s, clock, bells := routineSvc(t)
	ctx := context.Background()
	deps := dot.Deps{DB: s.db, Now: s.now, RoutineResult: s.FinishDotRoutine}
	s.UseDot(dot.New(deps))
	r := addRoutine(t, s, "digest", Routine{
		Autonomy: "draft", Long: true, BudgetUSD: 15, Checks: []Check{{Kind: "artifact", Value: "doc"}},
	})
	itemID := "dw_routine_" + r.ID
	if err := s.db.S().CreateMachine(ctx, &store.Machine{ID: "m1", Name: "worker", KeyPub: "key", CreatedBy: "u1"}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		clock.at = clock.at.Add(time.Second)
		queued, err := s.queueManual(ctx, r, "m1")
		if err != nil || !queued.Queued || !s.Dispatch(ctx) {
			t.Fatalf("run %d: %+v %v", i, queued, err)
		}
		l := &dotRoutineLink{}
		deps.Links = l
		worker := dot.New(deps)
		if err := worker.DispatchQueued(ctx); err != nil || len(l.calls) != 1 {
			t.Fatalf("dispatch %d: %+v %v", i, l.calls, err)
		}
		p := l.calls[0]
		if p["from"].(map[string]any)["hidden"] != true || p["timeoutSec"] != 2700 {
			t.Fatalf("worker is not hidden or long: %v", p)
		}
		if i == 2 && !strings.Contains(p["prompt"].(string), "checkpoint-1") {
			t.Fatal("second run did not get the first run's state")
		}
		// Simulate an in-flight run launched before checked reports were deployed.
		if _, err := s.db.Exec(ctx, "UPDATE dot_worker_runs SET report_policy = NULL WHERE id = ?", p["runId"]); err != nil {
			t.Fatal(err)
		}
		state := fmt.Sprintf("checkpoint-%d", i)
		msg, err := worker.HandleReport(ctx, dot.WorkerReport{
			RunID: p["runId"].(string), ResultToken: p["resultToken"].(string), Body: "Главное за неделю",
			Quiet: true, Importance: 1, RoutineState: &state, Result: &dot.Result{Kind: "doc", URL: "https://docs.example.com/digest"},
		})
		if err != nil {
			t.Fatal(err)
		}
		want := OutcomeOK
		if i == 1 {
			if msg == nil || msg.WatchItemID != itemID || msg.Importance != 2 || msg.Attachment == nil ||
				msg.Attachment.Meta["url"] != "https://docs.example.com/digest" {
				t.Fatalf("first report should keep its document visible after importance 1: %+v", msg)
			}
		} else {
			want = OutcomeQuiet
			if msg != nil {
				t.Fatalf("quiet repeat should stay silent: %+v", msg)
			}
		}
		var stored string
		if err := s.db.QueryRow(ctx, "SELECT routine_state FROM dot_watch_items WHERE id = ?", itemID).Scan(&stored); err != nil || stored != state {
			t.Fatalf("state=%q err=%v", stored, err)
		}
		if run, err := s.runByID(ctx, queued.RunID); err != nil || run.Outcome != want {
			t.Fatalf("legacy history %d: %+v %v", i, run, err)
		}
	}
	if len(*bells) != 0 {
		t.Fatalf("Dot results also emitted legacy notices: %+v", *bells)
	}
}

func TestDotRoutineSkipStartsNoWorker(t *testing.T) {
	if !scriptbox.Available() {
		t.Skip("requires Node and Landlock")
	}
	s, _, _ := routineSvc(t)
	ctx := context.Background()
	s.UseDot(dot.New(dot.Deps{DB: s.db, Now: s.now}))
	r := addRoutine(t, s, "no work", Routine{GateJS: `() => ({decision: "skip", reason: "empty"})`})
	q, err := s.queueRun(ctx, r, "clock:1", json.RawMessage(`{}`))
	if err != nil || !q.Queued || s.Dispatch(ctx) {
		t.Fatalf("gate run: %+v %v", q, err)
	}
	if run, err := s.runByID(ctx, q.RunID); err != nil || run.Status != StatusSkipped {
		t.Fatalf("gate result: %+v %v", run, err)
	}
	var n int
	if err := s.db.QueryRow(ctx, "SELECT COUNT(*) FROM dot_worker_runs").Scan(&n); err != nil || n != 0 {
		t.Fatalf("model work queued: %d %v", n, err)
	}
}

func TestDotRoutinePinsMachineForLocalConnector(t *testing.T) {
	s, _, _ := routineSvc(t)
	ctx := context.Background()
	s.UseDot(dot.New(dot.Deps{DB: s.db, Now: s.now}))
	for _, id := range []string{"m-tg", "m-other"} {
		if err := s.db.S().CreateMachine(ctx, &store.Machine{ID: id, Name: id, KeyPub: "k-" + id, CreatedBy: "u1"}); err != nil {
			t.Fatal(err)
		}
	}
	r, ok, err := s.addRule(ctx, Rule{
		OwnerID:        "u1",
		Name:           "basket poll",
		Trigger:        Trigger{Source: SourceSchedule, Schedule: &Schedule{Cron: "0 19 * * 6"}},
		PromptTemplate: "Отправь опрос через harnessly connector act cxffe44a738023 poll chat=-5061420995",
		Enabled:        true,
		Routine:        &Routine{Autonomy: "act", Machine: "m-tg"},
	})
	if err != nil || !ok {
		t.Fatalf("addRule: ok=%v err=%v", ok, err)
	}
	queued, err := s.queueManual(ctx, r, "m-tg")
	if err != nil || !queued.Queued || !s.Dispatch(ctx) {
		t.Fatalf("dispatch: %+v %v", queued, err)
	}
	var pc string
	if err := s.db.QueryRow(ctx, `SELECT prompt_context FROM dot_worker_runs LIMIT 1`).Scan(&pc); err != nil {
		t.Fatal(err)
	}
	var start dot.RoutineStart
	if err := json.Unmarshal([]byte(pc), &start); err != nil {
		t.Fatal(err)
	}
	if start.MachineID != "m-tg" || !start.PinMachine {
		t.Fatalf("expected pinned m-tg, got MachineID=%q PinMachine=%v", start.MachineID, start.PinMachine)
	}
}
