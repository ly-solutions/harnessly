package dot

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestReplayRunsReadOnlyWithAnIsolatedReportAndVirtualTime(t *testing.T) {
	s, links, now, rings := setupDot(t)
	links.online["m1"] = true
	s.d.Bus = eventbus.New(s.d.DB, s.d.Log, s.d.Now)
	ctx := context.Background()
	from := now.Add(-24 * time.Hour)
	replay, err := s.StartReplay(ctx, "u1", ReplayInput{From: from.Format(time.RFC3339), To: now.Format(time.RFC3339), Set: replayDataset})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetReplay(ctx, "unrelated-owner", replay.ID); err == nil {
		t.Fatal("foreign owner read a replay")
	}
	if _, err := s.StartReplay(ctx, "u1", ReplayInput{From: from.Format(time.RFC3339), To: now.Format(time.RFC3339), Set: replayDataset}); err == nil {
		t.Fatal("accepted a second active replay")
	}
	live, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceOwn, "live-test", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.tickReplay(ctx); err != nil || len(links.calls) != 0 {
		t.Fatalf("replay jumped the live queue: %v, %d starts", err, len(links.calls))
	}
	if _, err := s.d.DB.Exec(ctx, "UPDATE dot_worker_runs SET status=? WHERE id=?", RunDone, live.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.tickReplay(ctx); err != nil {
		t.Fatal(err)
	}
	if len(links.calls) != 1 || links.ops[len(links.ops)-1] != hubproto.OpConversationsStartReadOnly {
		t.Fatalf("replay worker was not restricted: %v", links.ops)
	}
	running, err := s.GetReplay(ctx, "u1", replay.ID)
	if err != nil || len(running.Events) != 240 {
		t.Fatalf("replay assembly: %d %v", len(running.Events), err)
	}
	var record ReplayEvent
	for _, event := range running.Events {
		if event.Status == RunRunning {
			record = event
			break
		}
	}
	params := links.calls[0]
	if !strings.Contains(fmt.Sprint(params["prompt"]), "Сейчас: "+record.Event.At.UTC().Format(time.RFC3339)) {
		t.Fatal("worker didn't see event time")
	}
	cost := 1.01
	e := machineReport{CostUSD: &cost, RunID: fmt.Sprint(params["runId"]), ResultToken: fmt.Sprint(params["resultToken"]), Summary: "Есть обновление для тестового проекта", Outcome: OutcomeUrgent,
		Artifacts: []map[string]any{{"kind": "watch_upsert", "title": "Проверка синтетического дела", "watchKind": "case", "externalRef": "PL-211"}}}
	if err := s.takeReplayReport(ctx, "foreign-machine", e); err == nil {
		t.Fatal("foreign machine submitted report")
	}
	if err := s.takeReplayReport(ctx, "m1", e); err != nil {
		t.Fatal(err)
	}
	if err := s.takeReplayReport(ctx, "m1", e); err == nil {
		t.Fatal("worker token was reused")
	}
	after, err := s.GetReplay(ctx, "u1", replay.ID)
	if err != nil || len(after.Cases) != 1 || after.Stats()["messages"] != 1 || after.Stats()["filterMismatches"] != 0 {
		t.Fatalf("unexpected replay result: cases=%d stats=%v err=%v", len(after.Cases), after.Stats(), err)
	}
	if after.Status != RunDone || after.Spend() != cost || after.Stats()[RunQueued] != 0 {
		t.Fatalf("replay did not stop at measured budget: %s %f %v", after.Status, after.Spend(), after.Stats())
	}
	liveMessages, err := s.ListMessages(ctx, "u1", 10)
	if err != nil || len(liveMessages) != 0 || *rings != 0 {
		t.Fatalf("replay leaked message or push: %d %d %v", len(liveMessages), *rings, err)
	}
	items, err := s.ListWatchItems(ctx, "u1")
	if err != nil || len(items) != 0 {
		t.Fatalf("replay leaked cases: %d %v", len(items), err)
	}
}

func TestReplayStartsBesideAQueueThatNeverEmpties(t *testing.T) {
	s, links, now, _ := setupDot(t)
	links.online["m1"] = true
	s.d.Bus = eventbus.New(s.d.DB, s.d.Log, s.d.Now)
	ctx := context.Background()
	if _, err := s.StartReplay(ctx, "u1", ReplayInput{From: now.Add(-24 * time.Hour).Format(time.RFC3339), To: now.Format(time.RFC3339), Set: replayDataset}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceOwn, "live-test", "", ""); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(replayPatience - time.Minute)
	if err := s.tickReplay(ctx); err != nil || len(links.calls) != 0 {
		t.Fatalf("replay jumped the live queue: %v, %d starts", err, len(links.calls))
	}
	*now = now.Add(time.Minute)
	for range 2 {
		if err := s.tickReplay(ctx); err != nil || len(links.calls) != 1 {
			t.Fatalf("replay did not take exactly one worker: %v, %d starts", err, len(links.calls))
		}
	}
}

func TestReplayUsesVirtualAlarmTime(t *testing.T) {
	now := time.Date(2026, 1, 1, 14, 0, 0, 0, time.UTC)
	due := store.Ms(now.Add(time.Minute))
	row := replayRow{Replay: Replay{
		Cases: []WatchItem{{ID: "virtual", Kind: KindReminder, Title: "Проверка", WakeAt: due, Status: StatusActive}},
	}}
	row.fireReplayAlarms(store.Ms(now))
	if len(row.Events) != 0 {
		t.Fatal("alarm fired early")
	}
	row.fireReplayAlarms(due)
	row.fireReplayAlarms(due + 1)
	if len(row.Events) != 1 || row.Events[0].Message == nil || row.Events[0].Message.CreatedAt != due {
		t.Fatalf("virtual alarm: %+v", row.Events)
	}
}

func TestReplayJournalReadsOnlyOwnerAndKeepsJournalOrderForEqualTimes(t *testing.T) {
	s, _, now, _ := setupDot(t)
	s.d.Bus = eventbus.New(s.d.DB, s.d.Log, s.d.Now)
	ctx := context.Background()
	if err := s.d.DB.S().CreateUser(ctx, &store.User{ID: "u2", Email: "other@example.com"}); err != nil {
		t.Fatal(err)
	}
	from := now.Add(-time.Hour)
	for _, input := range []struct {
		owner, id string
		at        time.Time
	}{
		{"u1", "first-arrival", from.Add(3 * time.Minute)},
		{"u2", "foreign", from.Add(2 * time.Minute)},
		{"u1", "earlier-event", from.Add(time.Minute)},
		{"u1", "same-timestamp", from.Add(3 * time.Minute)},
		{"u1", "range-end", *now},
	} {
		_, _, err := s.d.Bus.Append(ctx, eventbus.Event{Owner: input.owner, Type: "feed.item", Source: "example",
			Ext: input.id, At: input.at, Via: []string{eventbus.ViaSDK}, Facts: map[string]string{"summary": input.id}})
		if err != nil {
			t.Fatal(err)
		}
	}
	info, err := s.StartReplay(ctx, "u1", ReplayInput{From: from.Format(time.RFC3339), To: now.Format(time.RFC3339)})
	if err != nil {
		t.Fatal(err)
	}
	replay, err := s.GetReplay(ctx, "u1", info.ID)
	if err != nil || len(replay.Events) != 3 || replay.Events[0].Event.Ext != "earlier-event" ||
		replay.Events[1].Event.Ext != "first-arrival" || replay.Events[2].Event.Ext != "same-timestamp" {
		t.Fatalf("replayed window: %+v, %v", replay.Events, err)
	}
}

// Every case of the real week reaches the model, so its score is the model's and not the filter's.
func TestRealWeekReachesTheModel(t *testing.T) {
	t.Parallel()
	to := mskAt(2026, 12, 10, 12, 0)
	events, expected := realWeek("u1", to.Add(-24*time.Hour), to)
	keys := map[string]bool{}
	for _, e := range events {
		allow, _, key, reason := ShouldIngestBusEvent(e)
		if !allow || keys[key] {
			t.Errorf("%s: allowed %v (%s), repeated %v", e.ID, allow, reason, keys[key])
		}
		keys[key] = true
		if _, ok := expected[e.ID]; !ok {
			t.Errorf("%s has no expectation", e.ID)
		}
	}
	if len(events) > replayWorkers("") {
		t.Errorf("%d events do not fit a replay", len(events))
	}
}
