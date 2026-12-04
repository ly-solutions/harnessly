package dot

import (
	"context"
	"encoding/json"
	"fmt"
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

func TestDotCompactsExistingBacklogBeforeTakingAWorkerSlot(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	const sources = 4
	const pending = 260
	for i := 0; i < pending; i++ {
		payload, err := json.Marshal(BusDeltaContext{
			EventID: fmt.Sprint(i), Source: "mcp:radar", Connection: fmt.Sprint(i % sources),
			At: now.Format(time.RFC3339),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "", "", string(payload)); err != nil {
			t.Fatal(err)
		}
	}
	stalePayload, err := json.Marshal(BusDeltaContext{
		EventID: "stale", Source: "mcp:radar", Connection: "0", At: now.Add(-StaleDeltaAge - time.Hour).Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "", "", string(stalePayload)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := s.compactQueuedDeltas(ctx); err != nil {
			t.Fatal(err)
		}
	}
	runs, err := s.queuedWorkers(ctx)
	if err != nil || len(runs) != sources {
		t.Fatalf("queued %d: %v", len(runs), err)
	}
	count := 0
	for _, run := range runs {
		var event BusDeltaContext
		if err := json.Unmarshal([]byte(run.PromptContext), &event); err != nil || len(event.Batch) != maxDeltaBatch-1 {
			t.Fatalf("preview: %d, %v", len(event.Batch), err)
		}
		count += event.BatchTotal
	}
	var folded, stale int
	if err := s.d.DB.QueryRow(ctx, `SELECT
		SUM(CASE WHEN skip_reason LIKE 'batched:%' THEN 1 ELSE 0 END),
		SUM(CASE WHEN skip_reason='stale_delta' THEN 1 ELSE 0 END)
		FROM dot_worker_runs WHERE user_id='u1'`).Scan(&folded, &stale); err != nil {
		t.Fatal(err)
	}
	if count != pending || folded != pending-sources || stale != 1 {
		t.Fatalf("represented %d, folded %d, expired %d", count, folded, stale)
	}
}

func TestDotWorkerQueuePrioritizesChatsAndTasksOverMcpFlood(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	ts := now.Format(time.RFC3339)

	// Enqueue background MCP flood first, then scout/routine, then an issue task, then a human Telegram DM last.
	mcpPayload, _ := json.Marshal(BusDeltaContext{EventID: "mcp-1", Type: "feed.item", Source: "mcp:radar", Connection: "c1", At: ts})
	taskPayload, _ := json.Marshal(BusDeltaContext{EventID: "yt-1", Type: "feed.item", Source: "mcp-recipe", Ext: "issue.assigned:ACME-99", At: ts})
	chatPayload, _ := json.Marshal(BusDeltaContext{EventID: "tg-1", Type: "chat.message", Source: "telegram-account", Thread: "tg:42", At: ts})

	rMCP, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "k-mcp", "", string(mcpPayload))
	if err != nil {
		t.Fatal(err)
	}
	rScout, err := s.QueueRun(ctx, "u1", TriggerScout, SourceExternal, "k-scout", "", "{}")
	if err != nil {
		t.Fatal(err)
	}
	rTask, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "k-task", "", string(taskPayload))
	if err != nil {
		t.Fatal(err)
	}
	rChat, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "k-chat", "", string(chatPayload))
	if err != nil {
		t.Fatal(err)
	}

	runs, err := s.queuedWorkers(ctx)
	if err != nil || len(runs) != 4 {
		t.Fatalf("queued: %d err=%v", len(runs), err)
	}
	want := []string{rChat.ID, rTask.ID, rScout.ID, rMCP.ID}
	for i, w := range want {
		if runs[i].ID != w {
			t.Fatalf("pos %d: got %s, want %s (order: %v)", i, runs[i].ID, w, []string{runs[0].ID, runs[1].ID, runs[2].ID, runs[3].ID})
		}
	}
}
