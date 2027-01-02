package dot

import (
	"context"
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotsignal"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func TestRunStageOfEveryTrigger(t *testing.T) {
	work, _ := json.Marshal(BusDeltaContext{EventID: "e", Stage: "work"})
	cases := []struct {
		run  WorkerRun
		want string
	}{
		{WorkerRun{TriggerKind: TriggerDelta, PromptContext: `{"eventId":"e"}`}, StageSort},
		{WorkerRun{TriggerKind: TriggerDelta, PromptContext: string(work)}, StageWork},
		{WorkerRun{TriggerKind: TriggerDelta, DedupeKey: "bus:e:work"}, StageWork},
		{WorkerRun{TriggerKind: triggerPlanWatch}, StageWatch},
		{WorkerRun{TriggerKind: triggerWatchMatch}, StageWatch},
		{WorkerRun{TriggerKind: triggerWatchRepair}, StageWatch},
		{WorkerRun{TriggerKind: triggerWatchReview}, StageWatch},
		{WorkerRun{TriggerKind: TriggerWake}, StageCase},
		{WorkerRun{TriggerKind: TriggerUserReply}, StageReply},
		{WorkerRun{TriggerKind: TriggerScout}, StageUpkeep},
		{WorkerRun{TriggerKind: triggerRoutine}, StageUpkeep},
		{WorkerRun{ID: replayWorkerPrefix + "x", TriggerKind: "other"}, StageReplay},
	}
	for _, c := range cases {
		if got := RunStage(c.run); got != c.want {
			t.Errorf("%s %q: %s, want %s", c.run.TriggerKind, c.run.DedupeKey, got, c.want)
		}
	}
}

func TestUSDMicros(t *testing.T) {
	for in, want := range map[float64]int64{0: 0, -1: 0, 0.0000004: 0, 0.0000006: 1, 0.012345: 12345, 3: 3_000_000, 1e9: 0, math.NaN(): 0} {
		if got := usdMicros(in); got != want {
			t.Errorf("%v → %d, want %d", in, got, want)
		}
	}
}

func costRows(t *testing.T, s *Service, where string, args ...any) map[string][4]int64 {
	t.Helper()
	rows, err := s.d.DB.Query(context.Background(), `SELECT id, tokens_in, tokens_out, cost_micros, at FROM dot_costs WHERE `+where, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string][4]int64{}
	for rows.Next() {
		var id string
		var r [4]int64
		if err := rows.Scan(&id, &r[0], &r[1], &r[2], &r[3]); err != nil {
			t.Fatal(err)
		}
		out[id] = r
	}
	return out
}

// The filter's call and reading an event's attachments each leave a priced row, an addressed event its attachments only.
func TestFilterAndAttachmentsAreCosted(t *testing.T) {
	s, links, _, _ := setupDot(t)
	links.online["m1"] = true
	ctx := context.Background()
	p := 0.9
	links.gateP = &p
	queue := func(key string, e BusDeltaContext) WorkerRun {
		b, _ := json.Marshal(e)
		r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, key, "", string(b))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	group := queue("g", BusDeltaContext{EventID: "e1", Type: "alert.state", Source: "mcp:conn_x", MachineID: "m1",
		Facts: map[string]string{"state": "firing", ContentCostFact: "0.002500"}})
	private := queue("p", BusDeltaContext{EventID: "e2", Type: "chat.message", Source: "telegram-account", Ext: "7:1", MachineID: "m1",
		Facts: map[string]string{"chat": "private", ContentCostFact: "0.001"}})
	noisy := queue("n", BusDeltaContext{EventID: "e3", Type: "alert.state", Source: "mcp:conn_x", MachineID: "m1",
		Facts: map[string]string{"state": "ok", ContentCostFact: "junk"}})
	if left := s.filterQueued(ctx, []WorkerRun{group, private, noisy}); len(left) != 3 {
		t.Fatalf("left %d", len(left))
	}
	got := costRows(t, s, "user_id = ?", "u1")
	if r := got[costFiltPref+group.ID]; r[0] != 800 || r[1] != 5 || r[2] != 100 {
		t.Fatalf("filter row %v (all %v)", r, got)
	}
	if r := got[costAttPref+"e1"]; r[2] != 2500 {
		t.Fatalf("attachments of the group event %v", r)
	}
	if r := got[costAttPref+"e2"]; r[2] != 1000 {
		t.Fatalf("attachments of the addressed event %v", r)
	}
	if _, ok := got[costFiltPref+private.ID]; ok {
		t.Fatal("an addressed event was charged a filter call")
	}
	if _, ok := got[costAttPref+"e3"]; ok {
		t.Fatal("a broken cost fact made a row")
	}
	if len(got) != 4 { // two filter calls (group, noisy) and two attachments
		t.Fatalf("rows %v", got)
	}
	// A second dispatch of the same runs charges nothing again.
	s.filterQueued(ctx, []WorkerRun{group, private, noisy})
	if again := costRows(t, s, "user_id = ?", "u1"); len(again) != 4 {
		t.Fatalf("rows after a second dispatch %v", again)
	}
}

func insertUsage(t *testing.T, s *Service, session, msg, model string, in, out, cacheRead, micros int64, at time.Time) {
	t.Helper()
	_, err := s.d.DB.Exec(context.Background(), `INSERT INTO usage_calls (org_key, provider, msg_key, session_key, ts, model, input, output, cache_read, list_cost_micros, received_at)
		VALUES ('org', 'claude', ?, ?, ?, ?, ?, ?, ?, ?, ?)`, msg, session, store.Ms(at), model, in, out, cacheRead, micros, store.Ms(at))
	if err != nil {
		t.Fatal(err)
	}
}

// A run's report brings the machine's count and its session; usage_calls of the session replace it, and the day's
// report then matches usage_calls within 5% (here exactly).
func TestRunCostFromTheReportThenFromUsageCalls(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	b, _ := json.Marshal(BusDeltaContext{EventID: "e1", Type: "chat.message"})
	sortRun, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "bus:e1", "", string(b))
	if err != nil {
		t.Fatal(err)
	}
	wake, err := s.QueueRun(ctx, "u1", TriggerWake, SourceOwn, "wake:x", "", "")
	if err != nil {
		t.Fatal(err)
	}
	old, err := s.QueueRun(ctx, "u1", TriggerScout, SourceOwn, "scout:x", "", "")
	if err != nil {
		t.Fatal(err)
	}
	cost := 0.0400
	s.recordRunCostWithTelemetry(ctx, sortRun.ID, &cost, "sess-sort", "", "")
	s.recordRunCostWithTelemetry(ctx, wake.ID, nil, "sess-wake", "", "")
	s.recordRunCostWithTelemetry(ctx, old.ID, nil, "", "", "") // an old machine: nothing to record
	got := costRows(t, s, "user_id = ?", "u1")
	if len(got) != 2 || got[costRunPref+sortRun.ID][2] != 40000 || got[costRunPref+wake.ID][2] != 0 {
		t.Fatalf("rows %v", got)
	}
	insertUsage(t, s, "sess-sort", "m1", "claude-haiku-5-5", 3000, 200, 10000, 25000, *now)
	insertUsage(t, s, "sess-sort", "m2", "claude-haiku-5-5", 1000, 100, 0, 17000, *now)
	insertUsage(t, s, "sess-wake", "m3", "claude-sonnet-5-5", 500, 50, 0, 9000, *now)
	insertUsage(t, s, "sess-other", "m4", "claude-sonnet-5-5", 500, 50, 0, 999999, *now)
	n, err := s.ReconcileCosts(ctx)
	if err != nil || n != 2 {
		t.Fatalf("reconciled %d %v", n, err)
	}
	if n, _ := s.ReconcileCosts(ctx); n != 0 {
		t.Fatalf("a second pass changed %d rows", n)
	}
	got = costRows(t, s, "user_id = ?", "u1")
	if r := got[costRunPref+sortRun.ID]; r[0] != 14000 || r[1] != 300 || r[2] != 42000 {
		t.Fatalf("sorting after usage %v", r)
	}
	// A late report does not overwrite what usage_calls priced.
	s.recordRunCostWithTelemetry(ctx, sortRun.ID, &cost, "sess-sort", "", "")
	if r := costRows(t, s, "id = ?", costRunPref+sortRun.ID)[costRunPref+sortRun.ID]; r[2] != 42000 {
		t.Fatalf("usage row overwritten: %v", r)
	}
	rep, err := s.CostReport(ctx, "u1", *now, *now, "")
	if err != nil || len(rep.Days) != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	d := rep.Days[0]
	if math.Abs(d.CostUSD-0.051) > 1e-9 || math.Abs(d.UsageUSD-d.CostUSD)/d.UsageUSD > 0.05 || d.Sessions != 2 {
		t.Fatalf("day %+v", d)
	}
	stages := map[string]StageCost{}
	for _, st := range d.Stages {
		stages[st.Stage] = st
	}
	if stages[StageSort].CostUSD != 0.042 || stages[StageCase].CostUSD != 0.009 || stages[StageCase].TokensOut != 50 {
		t.Fatalf("stages %+v", d.Stages)
	}
}

// Days are cut in Moscow: 21:30 UTC is already tomorrow there.
func TestCostReportCutsDaysInMoscow(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	late := time.Date(2026, 12, 4, 21, 30, 0, 0, time.UTC)
	early := time.Date(2026, 12, 4, 20, 30, 0, 0, time.UTC)
	for id, at := range map[string]time.Time{"a": late, "b": early} {
		if err := s.RecordCost(ctx, CostEntry{ID: id, UserID: "u1", Stage: StageFilter, CostUSD: 0.001, At: at}); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := s.CostReport(ctx, "u1", early, late, "Europe/Moscow")
	if err != nil || len(rep.Days) != 2 || rep.Days[0].Day != "2026-12-04" || rep.Days[1].Day != "2026-12-05" || rep.CostUSD != 0.002 {
		t.Fatalf("%+v %v", rep, err)
	}
	utc, _ := s.CostReport(ctx, "u1", early, late, "UTC")
	if len(utc.Days) != 1 || utc.Days[0].Day != "2026-12-04" {
		t.Fatalf("utc %+v", utc)
	}
}

// The funnel counts the events of a day by how far they went; each arm shows its own calls and what the events it let
// through cost in the sorting and the work step.
func TestCostFunnelAndArms(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	add := func(key, status, skip string, v *FilterVerdict) WorkerRun {
		t.Helper()
		r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, key, "", `{"eventId":"`+key+`"}`)
		if err != nil {
			t.Fatal(err)
		}
		var verdict any
		if v != nil {
			raw, _ := json.Marshal(v)
			verdict = string(raw)
		}
		if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status = ?, skip_reason = ?, filter_verdict = ? WHERE id = ?`, status, skip, verdict, r.ID); err != nil {
			t.Fatal(err)
		}
		return r
	}
	a := dotsignal.ArmA
	b := dotsignal.ArmB
	r1 := add("k1", RunDone, "", &FilterVerdict{Arm: a, Model: "haiku", Passed: true, P: 0.8, CostUSD: 0.0002, TokensIn: 900})
	add("k2", RunSkipped, filterSkipReason, &FilterVerdict{Arm: a, Model: "haiku", P: 0.1, CostUSD: 0.0002})
	r3 := add("k3", RunDone, "", &FilterVerdict{Arm: b, Model: "luna", Passed: true, P: 0.5, CostUSD: 0.0001})
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET report_outcome = 'card:m3' WHERE id = ?`, r3.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO dot_messages (id, user_id, role, body, worker_chat_id, created_at) VALUES ('m3', 'u1', 'dot', 'y', '', ?)`, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	add("k4", RunDone, "", &FilterVerdict{Rule: "addressed", Passed: true, P: 1})
	add("k5", RunSkipped, "batched", nil)
	w1 := add("k1:work", RunDone, "", nil)
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET conversation_id = 'tab-c1' WHERE id = ?`, r1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO dot_messages (id, user_id, role, body, worker_chat_id, created_at) VALUES ('m1', 'u1', 'dot', 'x', 'tab-c1', ?)`, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	for id, c := range map[string]float64{r1.ID: 0.03, r3.ID: 0.02, w1.ID: 0.2} {
		run := WorkerRun{ID: id}
		stage := StageSort
		if id == w1.ID {
			stage = StageWork
		}
		_ = run
		if err := s.RecordCost(ctx, CostEntry{ID: costRunPref + id, UserID: "u1", RunID: id, Stage: stage, CostUSD: c}); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := s.CostReport(ctx, "u1", *now, *now, "")
	if err != nil || len(rep.Days) != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	d := rep.Days[0]
	want := CostFunnel{Events: 5, Addressed: 1, Filtered: 1, Skipped: 1, Sorted: 3, Cards: 2, Work: 1}
	if d.Funnel != want {
		t.Fatalf("funnel %+v, want %+v", d.Funnel, want)
	}
	arms := map[string]ArmCost{}
	for _, x := range d.Arms {
		arms[x.Arm] = x
	}
	if x := arms[a]; x.Events != 2 || x.Passed != 1 || x.Cards != 1 || x.CostUSD != 0.0004 || x.SortUSD != 0.03 || x.WorkUSD != 0.2 || x.TokensIn != 900 {
		t.Fatalf("arm A %+v", x)
	}
	if x := arms[b]; x.Events != 1 || x.Cards != 1 || x.SortUSD != 0.02 || x.WorkUSD != 0 {
		t.Fatalf("arm B %+v", x)
	}
	if d.CostPerUseful != 0.125 || d.DislikeShare != 0 {
		t.Fatalf("per useful card %+v", d)
	}
}

func TestCostRange(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	from, to, err := CostRange(now, 7, "", "")
	if err != nil || to != now || from != now.AddDate(0, 0, -6) {
		t.Fatalf("%v %v %v", from, to, err)
	}
	if f, _, _ := CostRange(now, 0, "", ""); f != now {
		t.Fatal("days 0 is not today")
	}
	if _, _, err := CostRange(now, 0, "2026-12-07", "2026-12-01"); err == nil {
		t.Fatal("from after to")
	}
	if _, _, err := CostRange(now, 0, "вчера", ""); err == nil {
		t.Fatal("a bad date")
	}
	f, e, err := CostRange(now, 0, "2026-12-01", "2026-12-03")
	if err != nil || f.Day() != 1 || e.Day() != 3 {
		t.Fatalf("%v %v", f, e)
	}
}

// A chat batch is one call of the filter: its cost counts once in the arm, whatever the verdicts of its members carry.
func TestBatchCostCountsOnce(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	for i, key := range []string{"b1", "b2", "b3"} {
		r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, key, "", `{"eventId":"`+key+`"}`)
		if err != nil {
			t.Fatal(err)
		}
		v := FilterVerdict{Rule: "batch", Arm: dotsignal.ArmChat, BatchID: "batch-1", Segment: 1, CostUSD: 0.003, TokensIn: 2000, Passed: i == 0}
		raw, _ := json.Marshal(v)
		if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET filter_verdict = ? WHERE id = ?`, string(raw), r.ID); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := s.CostReport(ctx, "u1", *now, *now, "")
	if err != nil || len(rep.Days) != 1 || len(rep.Days[0].Arms) != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	if a := rep.Days[0].Arms[0]; a.Arm != "batch" || a.Events != 3 || a.Passed != 1 || a.CostUSD != 0.003 || a.TokensIn != 2000 {
		t.Fatalf("arm %+v", a)
	}
}
