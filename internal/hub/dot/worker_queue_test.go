package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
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

// A shared thread or alert key is routing context, not a result receipt.
func TestRecoveryKeepsEachMemberOfSameStream(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	for i := range 5 {
		id := fmt.Sprint(i)
		pc, _ := json.Marshal(BusDeltaContext{EventID: id, At: now.Format(time.RFC3339), Source: "monitor", Ext: "same", Thread: "stream"})
		r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, id, "", string(pc))
		if err != nil {
			t.Fatal(err)
		}
		if !s.saveFilterVerdict(ctx, r.ID, FilterVerdict{Passed: true}) {
			t.Fatal("not accepted")
		}
	}
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_worker_runs WHERE status='wait_route' AND accepted_as='passed'`).Scan(&n); err != nil || n != 5 {
		t.Fatal(n, err)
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

type queueDuringProbe struct {
	*fakeLinks
	onProbe func() error
	started chan string
}

func (l *queueDuringProbe) Do(ctx context.Context, machine, op string, params any, timeout time.Duration) (json.RawMessage, error) {
	if op == hubproto.OpAgentsStatus && l.onProbe != nil {
		enqueue := l.onProbe
		l.onProbe = nil
		if err := enqueue(); err != nil {
			return nil, err
		}
	}
	raw, err := l.fakeLinks.Do(ctx, machine, op, params, timeout)
	if op == hubproto.OpConversationsStartReadOnly || op == opConversationsStart {
		if m, ok := params.(map[string]any); ok {
			l.started <- fmt.Sprint(m["runId"])
		}
	}
	return raw, err
}

func TestDispatchWakesForEnqueueAfterSnapshot(t *testing.T) {
	s, links, _, _ := setupDot(t)
	ctx := context.Background()
	links.online["m1"] = true
	delayed := &queueDuringProbe{fakeLinks: links, started: make(chan string, 4)}
	s.d.Links = delayed
	first, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "first", "", "{}")
	if err != nil {
		t.Fatal(err)
	}
	var second WorkerRun
	delayed.onProbe = func() error {
		var err error
		second, err = s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "second", "", "{}")
		if err != nil {
			return err
		}
		for range 3 {
			if err := s.DispatchQueued(ctx); err != nil {
				return err
			}
		}
		return nil
	}
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{first.ID, second.ID} {
		select {
		case got := <-delayed.started:
			if got != id {
				t.Fatalf("started %q, want %q", got, id)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("lost enqueue after snapshot: %s", id)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for s.dispatching.Load() != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s.dispatching.Load() != 0 || len(delayed.started) != 0 {
		t.Fatal("overlapping or duplicate pass")
	}
}
