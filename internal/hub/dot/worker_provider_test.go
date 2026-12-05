package dot

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func TestWorkerPlacementAndRetryWithLoggedOutRunner(t *testing.T) {
	s, links, now, rings := setupDot(t)
	ctx := context.Background()
	for _, id := range []string{"runner-2", "backup"} {
		if err := s.d.DB.S().CreateMachine(ctx, &store.Machine{ID: id, Name: id, KeyPub: "pk-" + id, CreatedBy: "u1"}); err != nil {
			t.Fatal(err)
		}
	}
	links.online = map[string]bool{"runner-2": true, "m1": true, "backup": true}
	links.loggedOut = map[string]bool{"runner-2": true}
	run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "placement", "", "{\"machineId\":\"runner-2\"}")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if err := s.DispatchQueued(ctx); err != nil {
			t.Fatal(err)
		}
		var machine, status string
		var retries int
		if err := s.d.DB.QueryRow(ctx, `SELECT machine_id,status,COALESCE(retry_count,0) FROM dot_worker_runs WHERE id=?`, run.ID).Scan(&machine, &status, &retries); err != nil {
			t.Fatal(err)
		}
		if status != RunRunning || machine == "runner-2" || retries != i || len(links.calls) != i+1 {
			t.Fatalf("attempt %d: %s %s, retries=%d starts=%d", i, machine, status, retries, len(links.calls))
		}
		token := links.calls[i]["resultToken"].(string)
		if _, err := s.HandleReport(ctx, WorkerReport{RunID: run.ID, ResultToken: token, Error: "rate_limit: test"}); err != nil {
			t.Fatal(err)
		}
		*now = now.Add(time.Second)
		if i < 2 {
			var queuedMachine string
			if err := s.d.DB.QueryRow(ctx, `SELECT machine_id FROM dot_worker_runs WHERE id=? AND status=?`, run.ID, RunQueued).Scan(&queuedMachine); err != nil || queuedMachine != machine {
				t.Fatalf("attempt %d did not queue: %s %v", i, queuedMachine, err)
			}
		}
	}
	var status string
	if err := s.d.DB.QueryRow(ctx, `SELECT status FROM dot_worker_runs WHERE id=?`, run.ID).Scan(&status); err != nil || status != RunFailed {
		t.Fatalf("final: %s %v", status, err)
	}
	messages, err := s.ListMessages(ctx, "u1", 10)
	if err != nil || len(messages) != 1 || *rings != 0 {
		t.Fatalf("terminal messages=%d notices=%d: %v", len(messages), *rings, err)
	}
}

func TestWorkerProviderLimitFreshness(t *testing.T) {
	now := time.Now().UTC()
	for i, tc := range []struct {
		age, reset time.Duration
		exhausted  bool
	}{
		{time.Minute, time.Hour, true},
		{time.Hour, time.Hour, false},
		{time.Minute, -time.Minute, false},
		{-time.Hour, time.Hour, false},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			win := store.ProviderWindow{Provider: "claude", UsedPct: 100, SampledAt: now.Add(-tc.age).UnixMilli(), ResetsAt: now.Add(tc.reset).Unix()}
			if got := workerProviderRemaining([]store.ProviderWindow{win}, "claude", now) == 0; got != tc.exhausted {
				t.Fatalf("exhausted=%v, want %v", got, tc.exhausted)
			}
		})
	}
}

func TestWorkerPlacementRunnerWithoutLoginReplaysFifteenRuns(t *testing.T) {
	s, links, now, _ := setupDot(t)
	ctx := context.Background()
	if err := s.d.DB.S().CreateMachine(ctx, &store.Machine{ID: "runner-2", Name: "runner-2", KeyPub: "pk-runner", CreatedBy: "u1"}); err != nil {
		t.Fatal(err)
	}
	links.online["m1"], links.online["runner-2"] = true, true
	links.loggedOut = map[string]bool{"runner-2": true}
	for i := range 15 {
		*now = now.Add(time.Second)
		run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, fmt.Sprint(i), "", `{"machineId":"runner-2"}`)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.DispatchQueued(ctx); err != nil {
			t.Fatal(err)
		}
		if len(links.calls) != i+1 {
			t.Fatalf("started %d, want %d", len(links.calls), i+1)
		}
		var machine string
		if err = s.d.DB.QueryRow(ctx, `SELECT machine_id FROM dot_worker_runs WHERE id=?`, run.ID).Scan(&machine); err != nil || machine != "m1" {
			t.Fatalf("run %d: machine %s, error %v", i, machine, err)
		}
		if _, err = s.HandleReport(ctx, WorkerReport{RunID: run.ID, ResultToken: links.calls[i]["resultToken"].(string), Quiet: true}); err != nil {
			t.Fatal(err)
		}
	}
	var done, timedOut int
	if err := s.d.DB.QueryRow(ctx, `SELECT SUM(CASE WHEN status='done' THEN 1 ELSE 0 END),
		SUM(CASE WHEN error='timeout_15m' THEN 1 ELSE 0 END) FROM dot_worker_runs WHERE user_id='u1'`).Scan(&done, &timedOut); err != nil || done != 15 || timedOut != 0 {
		t.Fatalf("done=%d timed out=%d: %v", done, timedOut, err)
	}
}

func TestWorkerPlacementPrefersLargestFreshBalance(t *testing.T) {
	s, links, now, _ := setupDot(t)
	ctx := context.Background()
	if err := s.d.DB.S().CreateMachine(ctx, &store.Machine{ID: "fresh", KeyPub: "pk-fresh", CreatedBy: "u1"}); err != nil {
		t.Fatal(err)
	}
	links.online["m1"], links.online["fresh"] = true, true
	for id, used := range map[string]float64{"m1": 95, "fresh": 20} {
		if err := s.d.DB.S().PutProviderWindow(ctx, store.ProviderWindow{MachineID: id, Provider: "claude", Window: "five_hour", UsedPct: used, SampledAt: now.UnixMilli(), ResetsAt: now.Add(time.Hour).Unix()}); err != nil {
			t.Fatal(err)
		}
	}
	run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "balance", "", `{"machineId":"m1"}`)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	var machine string
	if err = s.d.DB.QueryRow(ctx, `SELECT machine_id FROM dot_worker_runs WHERE id=?`, run.ID).Scan(&machine); err != nil || machine != "fresh" {
		t.Fatalf("machine=%s: %v", machine, err)
	}
}
