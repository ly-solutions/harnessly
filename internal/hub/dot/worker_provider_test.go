package dot

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestWorkerPlacementAndRetryWithLoggedOutRunner(t *testing.T) {
	s, links, now, rings := setupDot(t)
	ctx := context.Background()
	for _, id := range []string{"runner-2", "backup", "third"} {
		if err := s.d.DB.S().CreateMachine(ctx, &store.Machine{ID: id, Name: id, KeyPub: "pk-" + id, CreatedBy: "u1"}); err != nil {
			t.Fatal(err)
		}
	}
	links.online = map[string]bool{"runner-2": true, "m1": true, "backup": true, "third": true}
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
	if err != nil || len(messages) != 0 || *rings != 0 {
		t.Fatalf("background delta failure must not spam feed: messages=%d notices=%d: %v", len(messages), *rings, err)
	}
}

func TestFailWorkerDoesNotPublishEvenForDirectUserRequests(t *testing.T) {
	s, links, _, _ := setupDot(t)
	ctx := context.Background()
	links.online["m1"] = true
	links.loggedOut = map[string]bool{"m1": true}

	if _, err := s.QueueRun(ctx, "u1", TriggerUserReply, SourceOwn, "reply-1", "", "что нового?"); err != nil {
		t.Fatal(err)
	}
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	messages, err := s.ListMessages(ctx, "u1", 10)
	if err != nil || len(messages) != 0 {
		t.Fatalf("direct user_reply failure cannot publish: messages=%d err=%v", len(messages), err)
	}
}

func TestWorkerProviderLimitFreshness(t *testing.T) {
	now := time.Now().UTC()
	for i, tc := range []struct {
		age, reset time.Duration
		exhausted  bool
	}{
		{time.Minute, time.Hour, true},
		{time.Hour, time.Hour, true},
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

// a profile account's login shell is nologin, so the machine's login probe answers «unknown, not
// installed». A fresh Claude limit sample still proves Claude works there: the run goes to that machine.
func TestWorkerPlacementTrustsFreshLimitWhenProbeCannotTell(t *testing.T) {
	s, links, now, _ := setupDot(t)
	ctx := context.Background()
	links.online["m1"] = true
	links.unprobed = map[string]bool{"m1": true}
	if err := s.d.DB.S().PutProviderWindow(ctx, store.ProviderWindow{MachineID: "m1", Provider: "claude", Window: "seven_day", UsedPct: 57, SampledAt: now.UnixMilli(), ResetsAt: now.Add(48 * time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "probe", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	var machine, status string
	if err = s.d.DB.QueryRow(ctx, `SELECT machine_id, status FROM dot_worker_runs WHERE id=?`, run.ID).Scan(&machine, &status); err != nil || machine != "m1" {
		t.Fatalf("machine=%s status=%s: %v", machine, status, err)
	}
}

func TestWorkerPlacementSkipsUnprobedMachineWithoutFreshLimit(t *testing.T) {
	s, links, _, _ := setupDot(t)
	ctx := context.Background()
	links.online["m1"] = true
	links.unprobed = map[string]bool{"m1": true}
	if state := s.workerProviderState(ctx, "m1"); state.ready {
		t.Fatalf("ready without a login or a fresh limit: %+v", state)
	}
}

// a run that found no ready machine is retried once one is back, at most every 10 minutes, three times.
func TestStrandedRunIsRequeued(t *testing.T) {
	s, links, now, _ := setupDot(t)
	ctx := context.Background()
	run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "stranded", "", "")
	if err != nil {
		t.Fatal(err)
	}
	old := now.Add(-time.Hour).UnixMilli()
	if _, err = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status=?, error='no_ready_machine', machine_id='gone', created_at=?, finished_at=? WHERE id=?`,
		RunFailed, old, old, run.ID); err != nil {
		t.Fatal(err)
	}
	links.online["m1"] = true
	if err = s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	var status, machine string
	var retries int
	if err = s.d.DB.QueryRow(ctx, `SELECT status, machine_id, COALESCE(retry_count,0) FROM dot_worker_runs WHERE id=?`, run.ID).Scan(&status, &machine, &retries); err != nil {
		t.Fatal(err)
	}
	if status != RunRunning || machine != "m1" || retries != 1 {
		t.Fatalf("status=%s machine=%s retries=%d", status, machine, retries)
	}
}

func TestInvalidFeedReportWithNoMetadataRetriesAndNeverPublishes(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "bad-feed", "", "{}")
	if err != nil {
		t.Fatal(err)
	}
	for i := range dotreport.MaxAttempts {
		token, hash := newToken()
		_, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status=?, result_token_hash=?, report_policy='{}' WHERE id=?`, RunRunning, hash, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		msg, err := s.HandleReport(ctx, WorkerReport{RunID: run.ID, ResultToken: token, Body: "PVC почти полон"})
		if err != nil || msg != nil {
			t.Fatalf("invalid report produced %+v, %v", msg, err)
		}
		var status, feedback string
		if err := s.d.DB.QueryRow(ctx, "SELECT status, error FROM dot_worker_runs WHERE id=?", run.ID).Scan(&status, &feedback); err != nil {
			t.Fatal(err)
		}
		if i < dotreport.MaxAttempts-1 && (status != RunQueued || !strings.Contains(feedback, "PVC")) {
			t.Fatalf("attempt %d did not return feedback: %s %q", i+1, status, feedback)
		}
		if i < dotreport.MaxAttempts-1 {
			queued, err := s.queuedWorkers(ctx)
			if err != nil || len(queued) != 1 || queued[0].Error != feedback {
				t.Fatalf("correction was not handed to dispatch: %+v %v", queued, err)
			}
		}
		if i == dotreport.MaxAttempts-1 && status != RunFailed {
			t.Fatalf("attempt limit did not close the run: %s", status)
		}
	}
	messages, err := s.ListMessages(ctx, "u1", 10)
	if err != nil || len(messages) != 0 {
		t.Fatalf("invalid report leaked into the feed: %+v %v", messages, err)
	}
}

func TestWorkerPlacementPenalizesConsecutiveTimeouts(t *testing.T) {
	s, links, now, rings := setupDot(t)
	ctx := context.Background()
	const runner = "runner-2"
	if err := s.d.DB.S().CreateMachine(ctx, &store.Machine{ID: runner, KeyPub: "pk-runner", CreatedBy: "u1"}); err != nil {
		t.Fatal(err)
	}
	links.online["m1"], links.online[runner] = true, true

	start := func(key string, runnerSampleAge, elapsed time.Duration, wantMachine string) WorkerRun {
		t.Helper()
		*now = now.Add(elapsed)
		for id, used := range map[string]float64{"m1": 68, runner: 10} {
			at := *now
			if id == runner {
				at = at.Add(-runnerSampleAge)
			}
			window := store.ProviderWindow{MachineID: id, Provider: "claude", Window: "five_hour",
				UsedPct: used, SampledAt: at.UnixMilli(), ResetsAt: at.Add(48 * time.Hour).Unix()}
			if err := s.d.DB.S().PutProviderWindow(ctx, window); err != nil {
				t.Fatal(err)
			}
		}
		run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, key, "", `{"machineId":"runner-2"}`)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.DispatchQueued(ctx); err != nil {
			t.Fatal(err)
		}
		var status, machine string
		if err := s.d.DB.QueryRow(ctx, "SELECT status,machine_id FROM dot_worker_runs WHERE id=?", run.ID).Scan(&status, &machine); err != nil {
			t.Fatal(err)
		}
		if status != RunRunning || machine != wantMachine {
			t.Fatalf("%s: status=%q machine=%q, want running on %q", key, status, machine, wantMachine)
		}
		return run
	}
	finish := func(run WorkerRun, failure string) {
		t.Helper()
		token := links.calls[len(links.calls)-1]["resultToken"].(string)
		if _, err := s.HandleReport(ctx, WorkerReport{RunID: run.ID, ResultToken: token, Quiet: true, Error: failure}); err != nil {
			t.Fatal(err)
		}
	}
	finish(start("stale login", 24*time.Hour, 0, "m1"), "")
	// Keep the timed out attempts queued to exercise the history before they finish on other machines.
	for _, key := range []string{"first timeout", "second timeout"} {
		run := start(key, 0, time.Minute, runner)
		if _, err := s.d.DB.Exec(ctx, "UPDATE dot_worker_runs SET timeout_at=? WHERE id=?", now.UnixMilli(), run.ID); err != nil {
			t.Fatal(err)
		}
		if err := s.ReapTimeouts(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := s.d.DB.Exec(ctx, "UPDATE dot_worker_runs SET status=? WHERE id=?", RunSkipped, run.ID); err != nil {
			t.Fatal(err)
		}
	}
	finish(start("during cooldown", 0, 30*time.Minute, "m1"), "")
	finish(start("after cooldown", 0, 31*time.Minute, runner), "")
	messages, err := s.ListMessages(ctx, "u1", 10)
	if err != nil || len(messages) != 0 || *rings != 0 {
		t.Fatalf("unexpected failure notification: messages=%+v rings=%d err=%v", messages, *rings, err)
	}
}

func TestWorkerPenaltyNeverStrandsRunAndClearsAfterSuccess(t *testing.T) {
	s, links, now, _ := setupDot(t)
	ctx := context.Background()
	const runner = "runner-2"
	if err := s.d.DB.S().CreateMachine(ctx, &store.Machine{ID: runner, KeyPub: "pk-runner", CreatedBy: "u1"}); err != nil {
		t.Fatal(err)
	}
	put := func() {
		t.Helper()
		for id, used := range map[string]float64{"m1": 68, runner: 10} {
			if err := s.d.DB.S().PutProviderWindow(ctx, store.ProviderWindow{MachineID: id, Provider: "claude", Window: "five_hour",
				UsedPct: used, SampledAt: now.UnixMilli(), ResetsAt: now.Add(48 * time.Hour).Unix()}); err != nil {
				t.Fatal(err)
			}
		}
	}
	place := func(key string) string {
		t.Helper()
		put()
		run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, key, "", `{}`)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.DispatchQueued(ctx); err != nil {
			t.Fatal(err)
		}
		var status, machine string
		if err := s.d.DB.QueryRow(ctx, "SELECT status,machine_id FROM dot_worker_runs WHERE id=?", run.ID).Scan(&status, &machine); err != nil {
			t.Fatal(err)
		}
		if status != RunRunning {
			t.Fatalf("%s: status=%q machine=%q, want running", key, status, machine)
		}
		token := links.calls[len(links.calls)-1]["resultToken"].(string)
		if _, err := s.HandleReport(ctx, WorkerReport{RunID: run.ID, ResultToken: token, Quiet: true}); err != nil {
			t.Fatal(err)
		}
		return machine
	}
	for _, id := range []string{"a1", "a2"} {
		if _, err := s.d.DB.Exec(ctx, `INSERT INTO dot_worker_timeouts (attempt_id,user_id,machine_id,finished_at) VALUES (?,?,?,?)`,
			id, "u1", runner, now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	links.online[runner], links.online["m1"] = true, true
	if got := place("cooling"); got != "m1" {
		t.Fatalf("cooling machine kept the run: placed on %q", got)
	}
	// The cooling machine is the only one online: it still takes the run, and finishing it lifts the penalty.
	links.online["m1"] = false
	if got := place("alone"); got != runner {
		t.Fatalf("lone cooling machine: placed on %q", got)
	}
	links.online["m1"] = true
	if got := place("cleared"); got != runner {
		t.Fatalf("penalty not cleared after a done run: placed on %q", got)
	}
}

// with no Claude login that can answer anywhere and no profile that reads, a read-only run goes to Codex in
// its own read-only sandbox; a machine without it leaves the run queued.
func TestReadOnlyRunFallsBackToCodexExec(t *testing.T) {
	s, links, _, _ := setupDot(t)
	ctx := context.Background()
	links.online["m1"] = true
	links.loggedOut = map[string]bool{"m1": true}
	run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "k-codex", "", `{"source":"mcp:radar"}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	if len(links.calls) != 0 {
		t.Fatalf("a machine without Codex took the run: %+v", links.calls)
	}
	links.codexExec = map[string]bool{"m1": true}
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	if len(links.calls) != 1 || links.ops[0] != hubproto.OpConversationsStartReadOnly {
		t.Fatalf("calls=%+v ops=%v", links.calls, links.ops)
	}
	call := links.calls[0]
	if call["provider"] != hubproto.ProviderCodex || call["model"] == "" || call["tier"] != nil ||
		!strings.HasPrefix(call["prompt"].(string), codexRunPrompt) || call["safetyMode"] != SafetyReadOnlyDraft {
		t.Fatalf("codex start: %+v", call)
	}
	var status string
	if err := s.d.DB.QueryRow(ctx, "SELECT status FROM dot_worker_runs WHERE id=?", run.ID).Scan(&status); err != nil || status != RunRunning {
		t.Fatalf("status=%q err=%v", status, err)
	}
}

func TestProviderErrorClassification(t *testing.T) {
	for msg, want := range map[string]string{
		"You've hit your weekly limit · resets Dec 9, 5am (UTC)": "quota",
		"There's an issue with the selected model (gpt-6-luna).": "model_unavailable",
		"a person wrote: you've hit your weekly limit":           "",
	} {
		if got := workerRetryCode(msg); got != want {
			t.Errorf("%q: %q, want %q", msg, got, want)
		}
	}
}

func TestBackgroundReserveRoutesSameRun(t *testing.T) {
	for _, window := range []string{"five_hour", "seven_day"} {
		for _, tc := range []struct {
			used  float64
			route string
		}{{70, "claude"}, {71, "gpt"}} {
			t.Run(fmt.Sprintf("%s_%g", window, tc.used), func(t *testing.T) {
				s, l, now, _ := setupDot(t)
				ctx := context.Background()
				l.online["m1"] = true
				l.readOnlyTierFallback = map[string]bool{"m1": true}
				if err := s.d.DB.S().PutProviderWindow(ctx, store.ProviderWindow{MachineID: "m1", Provider: "claude", Window: window, UsedPct: tc.used, SampledAt: now.UnixMilli(), ResetsAt: now.Add(time.Hour).Unix()}); err != nil {
					t.Fatal(err)
				}
				r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "reserve", "", `{"source":"mcp:radar"}`)
				if err != nil {
					t.Fatal(err)
				}
				if err = s.DispatchQueued(ctx); err != nil {
					t.Fatal(err)
				}
				if len(l.calls) != 1 || l.calls[0]["runId"] != r.ID || l.calls[0]["backgroundRoute"] != tc.route {
					t.Fatalf("unexpected dispatch: %+v", l.calls)
				}
			})
		}
	}
}

func TestAcceptedRunRotatesSubscriptionsDuringProviderHold(t *testing.T) {
	s, l, now, _ := setupDot(t)
	ctx := context.Background()
	l.online["m1"] = true
	l.readOnlyTierFallback = map[string]bool{"m1": true}
	l.backgroundQwen = map[string]bool{"m1": true}
	r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "rotate", "", `{"source":"mcp:radar","eventId":"rotate"}`)
	if err != nil || !s.saveFilterVerdict(ctx, r.ID, FilterVerdict{Passed: true}) {
		t.Fatal(err)
	}
	for i, route := range []string{"claude", "gpt", "qwen"} {
		if err = s.DispatchQueued(ctx); err != nil {
			t.Fatal(err)
		}
		if len(l.calls) != i+1 || l.calls[i]["backgroundRoute"] != route || l.calls[i]["runId"] != r.ID || l.calls[i]["safetyMode"] != SafetyReadOnlyDraft {
			t.Fatalf("attempt %d expected %s", i, route)
		}
		if route != "qwen" {
			_, err = s.HandleReport(ctx, WorkerReport{RunID: r.ID, ResultToken: l.calls[i]["resultToken"].(string), Error: "quota: Retry-After: 7200"})
			if err != nil {
				t.Fatal(err)
			}
			*now = now.Add(3 * time.Minute)
		}
	}
}

func TestReadOnlyRunFailsOverFromCodexExecToAntigravity(t *testing.T) {
	s, l, now, _ := setupDot(t)
	ctx := context.Background()
	l.online["m1"] = true
	l.codexExec = map[string]bool{"m1": true}
	l.agyExec = map[string]bool{"m1": true}
	if err := s.d.DB.S().PutProviderWindow(ctx, store.ProviderWindow{
		MachineID: "m1", Provider: hubproto.ProviderClaude, Window: "seven_day",
		UsedPct: 100, SampledAt: now.UnixMilli(), ResetsAt: now.Add(24 * time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "k-failover", "", `{"source":"mcp:radar","eventId":"failover"}`)
	if err != nil {
		t.Fatal(err)
	}
	// First dispatch picks Antigravity/Gemini (gemini-4-hydrogen-medium) ahead of Codex.
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	if len(l.calls) != 1 || l.calls[0]["provider"] != hubproto.ProviderAntigravity ||
		l.calls[0]["model"] != "gemini-4-hydrogen-medium" ||
		!strings.HasPrefix(l.calls[0]["prompt"].(string), sandboxReportPrompt) {
		t.Fatalf("first dispatch = %+v, want antigravity gemini-4-hydrogen-medium", l.calls)
	}
	// Antigravity fails with agy_failed -> hub holds antigravity on m1 and defers retry.
	if _, err := s.HandleReport(ctx, WorkerReport{RunID: r.ID, ResultToken: l.calls[0]["resultToken"].(string), Error: "agy_failed"}); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(3 * time.Minute)
	// Second dispatch automatically fails over to Codex on the same machine.
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	if len(l.calls) != 2 || l.calls[1]["provider"] != hubproto.ProviderCodex ||
		l.calls[1]["model"] != "gpt-6.1-terra" {
		t.Fatalf("second dispatch = %+v, want codex gpt-6.1-terra", l.calls)
	}
}

func TestWorkerRoutesGeminiRoutinePrefersAntigravity(t *testing.T) {
	got := workerRoutes(WorkerRun{TriggerKind: triggerRoutine, PromptContext: `{"model":"gemini-4-neon-medium"}`})
	if len(got) == 0 || got[0] != "antigravity" {
		t.Fatalf("gemini routine routes = %v, want antigravity first", got)
	}
	tier, _ := workerTierAndModel(WorkerRun{TriggerKind: triggerRoutine, PromptContext: `{"model":"gemini-4-carbon-low"}`})
	if tier != "fast" {
		t.Fatalf("gemini carbon tier = %q, want fast", tier)
	}
	tier, _ = workerTierAndModel(WorkerRun{TriggerKind: triggerRoutine, PromptContext: `{"model":"gemini-4-neon-high"}`})
	if tier != "strong" {
		t.Fatalf("gemini neon high tier = %q, want strong", tier)
	}
}

func TestWorkerRoutesSortAnywhereAndWorkOnClaude(t *testing.T) {
	for _, typ := range []string{"chat.message", "feed.item"} {
		r := WorkerRun{TriggerKind: TriggerDelta, PromptContext: `{"eventId":"e1","type":"` + typ + `"}`}
		if got := workerRoutes(r); got[0] != "antigravity" {
			t.Fatalf("%s sort routes = %v", typ, got)
		}
		r.PromptContext = `{"eventId":"e1","stage":"work","type":"` + typ + `"}`
		if got := workerRoutes(r); got[0] != "claude" {
			t.Fatalf("%s work routes = %v", typ, got)
		}
	}
}

func TestDigitsOfIdentifierAreNotNumbers(t *testing.T) {
	ok := dotreport.Item{Text: "Заказ ace47e02, пишет Astro", Quote: "верните деньги"}
	if why := uncheckedItem(ok, "верните деньги"); why != "" {
		t.Fatal(why)
	}
	bad := dotreport.Item{Text: "Требует 1500 рублей", Quote: "верните деньги"}
	if uncheckedItem(bad, "верните деньги") == "" {
		t.Fatal("an unsourced number passed")
	}
}
