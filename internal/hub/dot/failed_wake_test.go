package dot

import (
	"context"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/dotreport"
)

// A reminder whose worker never reported still reaches the person, once, unless it was closed meanwhile.
func TestFailedAlarmStillReminds(t *testing.T) {
	for _, c := range []struct {
		name, kind, status string
		said               bool
		messages, rings    int
	}{
		{"a reminder rings", KindReminder, StatusFired, false, 1, 1},
		{"a case only writes in the feed", KindCase, StatusFired, false, 1, 0},
		{"a closed one is silent", KindReminder, StatusDone, false, 0, 0},
		{"one put off is silent", KindReminder, StatusActive, false, 0, 0},
		{"the run had already spoken", KindReminder, StatusFired, true, 1, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _, now, rings := setupDot(t)
			ctx := context.Background()
			it, err := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: c.kind, Title: "Забрать билеты", Notes: "касса до 20:00"})
			if err != nil {
				t.Fatal(err)
			}
			queued, err := s.QueueRun(ctx, "u1", TriggerWake, "", "wake:"+it.ID, it.ID, "{}")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.d.DB.Exec(ctx, `UPDATE dot_watch_items SET status=? WHERE id=?`, c.status, it.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status=?, result_token_hash='h', created_at=? WHERE id=?`, RunRunning, now.UnixMilli(), queued.ID); err != nil {
				t.Fatal(err)
			}
			if c.said {
				if _, err := s.AppendMessage(ctx, Message{UserID: "u1", Role: RoleDot, WatchItemID: it.ID, Body: "Билеты у тебя"}); err != nil {
					t.Fatal(err)
				}
			}
			// The reaper knows only a part of the run.
			run := WorkerRun{ID: queued.ID, UserID: "u1", TriggerKind: TriggerWake}
			for range 2 {
				if err := s.failWorker(ctx, run, RunRunning, "h", dotreport.Exhausted); err != nil {
					t.Fatal(err)
				}
			}
			msgs, err := s.ListMessages(ctx, "u1", 10)
			if err != nil || len(msgs) != c.messages || *rings != c.rings {
				t.Fatalf("messages %+v, rings %d, err %v", msgs, *rings, err)
			}
			if c.messages > 0 && !c.said && !strings.Contains(msgs[0].Body, "Забрать билеты") {
				t.Fatalf("body %q", msgs[0].Body)
			}
		})
	}
}
