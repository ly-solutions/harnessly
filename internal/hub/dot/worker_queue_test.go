package dot

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestDotWorkerQueuePrioritizesRepliesAndSkipsOldDeltas(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	kinds := []string{TriggerDelta, TriggerScout, triggerRoutine, triggerWatchMatch, TriggerUserReply}
	for _, kind := range kinds {
		if _, err := s.QueueRun(ctx, "u1", kind, SourceExternal, kind, "", "{}"); err != nil {
			t.Fatal(err)
		}
	}
	stalePayload, err := json.Marshal(BusDeltaContext{EventID: "stale", At: now.Add(-StaleDeltaAge - time.Hour).Format(time.RFC3339)})
	if err != nil {
		t.Fatal(err)
	}
	stale, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "stale", "", string(stalePayload))
	if err != nil {
		t.Fatal(err)
	}
	runs, err := s.queuedWorkers(ctx)
	if err != nil || len(runs) != len(kinds) {
		t.Fatalf("queue: %d, %v", len(runs), err)
	}
	for i, run := range runs {
		if run.TriggerKind != kinds[len(kinds)-1-i] {
			t.Fatalf("position %d: %s", i, run.TriggerKind)
		}
	}
	var status, reason string
	if err := s.d.DB.QueryRow(ctx, "SELECT status,skip_reason FROM dot_worker_runs WHERE id=?", stale.ID).Scan(&status, &reason); err != nil || status != RunSkipped || reason != "stale_delta" {
		t.Fatalf("stale run: %s %s %v", status, reason, err)
	}
}

func TestDotWorkerBatchesOnlyDeltasOfTheSameConnectionAndTrust(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	enqueue := func(id, conn, trust string) WorkerRun {
		t.Helper()
		payload, err := json.Marshal(BusDeltaContext{EventID: id, Source: "mcp:crm", Connection: conn})
		if err != nil {
			t.Fatal(err)
		}
		run, err := s.QueueRun(ctx, "u1", TriggerDelta, trust, id, "", string(payload))
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	primary := enqueue("one", "crm-1", SourceExternal)
	same := enqueue("two", "crm-1", SourceExternal)
	other := enqueue("three", "crm-2", SourceExternal)
	trusted := enqueue("four", "crm-1", SourceOwn)
	run, err := s.batchQueuedDelta(ctx, primary, []WorkerRun{same, other, trusted})
	var combined BusDeltaContext
	if err != nil || json.Unmarshal([]byte(run.PromptContext), &combined) != nil || len(combined.Batch) != 1 || combined.Batch[0].EventID != "two" {
		t.Fatalf("batch: %s %v", run.PromptContext, err)
	}
	for id, want := range map[string]string{same.ID: RunSkipped, other.ID: RunQueued, trusted.ID: RunQueued} {
		var status string
		if err := s.d.DB.QueryRow(ctx, "SELECT status FROM dot_worker_runs WHERE id=?", id).Scan(&status); err != nil || status != want {
			t.Fatalf("run %s: %s (wanted %s) %v", id, status, want, err)
		}
	}
}
