package dot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hub/store/storetest"
)

// A fresh Service AND a reopened file: neither the wait nor the accepted
// report can rely on a process-local dispatch list, timer or token cache.
func TestRecoveryRestart(t *testing.T) {
	ctx := context.Background()
	url := storetest.SQLiteURL(t)
	now := time.Now().UTC()
	begin := now.Add(-time.Hour)
	links := &fakeLinks{online: map[string]bool{}}
	open := func() *Service {
		db, err := store.Open(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		return New(Deps{DB: db, Now: func() time.Time { return now }, Links: links})
	}
	s := open()
	defer func() { s.d.DB.Close() }()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	restart := func() { must(s.d.DB.Close()); s = open() }
	must(s.d.DB.S().CreateUser(ctx, &store.User{ID: "u", Email: "owner@example.com"}))
	must(s.d.DB.S().CreateMachine(ctx, &store.Machine{ID: "m", KeyPub: "pk", Name: "runner", CreatedBy: "u"}))
	_, floorErr := s.SetWorkStepFloor(ctx, "u", 5)
	must(floorErr)
	balance := func() RecoveryBalance {
		b, err := ReconcileRecovery(ctx, s.d.DB, "u", begin, now.Add(time.Hour), "")
		must(err)
		return b
	}
	for i := range 10 {
		id := fmt.Sprintf("event-%d", i)
		pc, _ := json.Marshal(BusDeltaContext{EventID: id, At: now.Format(time.RFC3339), Type: "chat.message", Source: "mail", Facts: map[string]string{"chat": "private"}})
		_, err := s.QueueRun(ctx, "u", TriggerDelta, SourceExternal, id, "", string(pc))
		must(err)
	}
	must(s.DispatchQueued(ctx))
	b := balance()
	if b.Pending != 10 || b.NextRecovery <= now.UnixMilli() {
		t.Fatalf("offline balance: %+v", b)
	}
	for i := 0; i < 5; i++ {
		must(s.DispatchQueued(ctx))
	}
	if got := balance(); got.NextRecovery != b.NextRecovery || len(links.calls) != 0 {
		t.Fatal("no-ready loop")
	}
	now = now.Add(27 * time.Hour)
	restart()
	links.online["m"] = true
	for i := range 10 {
		must(s.DispatchQueued(ctx))
		if len(links.calls) != i+1 {
			t.Fatalf("expected one recovery, got %d calls at %d", len(links.calls), i)
		}
		p := links.calls[i]
		rep := WorkerReport{RunID: p["runId"].(string), ResultToken: p["resultToken"].(string), Quiet: true}
		if i == 0 {
			rep.Quiet = false
			rep.Body = "Появилось новое сообщение."
			rep.Importance = 3
			rep.RoutineArtifacts = checkedFeedArtifacts("Открой сообщение")
		}
		_, err := s.HandleReport(ctx, rep)
		must(err)
		if i == 0 {
			restart()
			if _, err := s.HandleReport(ctx, rep); err == nil {
				t.Fatal("duplicate report accepted")
			}
		}
	}
	b = balance()
	if b.Completed != 10 || b.Attention != 0 || b.Pending != 0 || b.LastReport == 0 {
		t.Fatalf("final: %+v", b)
	}
	msgs, err := s.ListMessages(ctx, "u", 20)
	must(err)
	if len(msgs) != 1 {
		t.Fatalf("got %d cards instead of one", len(msgs))
	}
	must(s.DispatchQueued(ctx))
	if len(links.calls) != 10 {
		t.Fatal("replayed completed report")
	}
}

func TestRecoveryTimeoutBudgetAndUnconfirmedEffects(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "id", "", `{"eventId":"id"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !s.saveFilterVerdict(ctx, r.ID, FilterVerdict{Passed: true, Error: "filter offline"}) {
		t.Fatal("not accepted")
	}
	for i := range 3 {
		hash := fmt.Sprint(i)
		_, err = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status='running',result_token_hash=?,timeout_at=?,machine_id='m1' WHERE id=? AND status='queued'`, hash, now.Add(-time.Second).UnixMilli(), r.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.ReapTimeouts(ctx); err != nil {
			t.Fatal(err)
		}
		if err = s.wakeRecovery(ctx); err != nil {
			t.Fatal(err)
		}
		var st string
		var due int64
		if err = s.d.DB.QueryRow(ctx, `SELECT status,recover_at FROM dot_worker_runs WHERE id=?`, r.ID).Scan(&st, &due); err != nil {
			t.Fatal(err)
		}
		if i == 2 {
			if st != "attention" {
				t.Fatal(st)
			}
			break
		}
		if st != "retry_wait" || due <= now.UnixMilli() {
			t.Fatal(st, due)
		}
		*now = time.UnixMilli(due)
		if err = s.wakeRecovery(ctx); err != nil {
			t.Fatal(err)
		}
	}
	_, err = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status='applying',timeout_at=? WHERE id=?`, now.UnixMilli(), r.ID)
	if err != nil {
		t.Fatal(err)
	}
	s = New(s.d)
	if err = s.wakeRecovery(ctx); err != nil {
		t.Fatal(err)
	}
	b, err := ReconcileRecovery(ctx, s.d.DB, "u1", now.Add(-24*time.Hour), now.Add(time.Hour), "")
	if err != nil || b.Attention != 1 || b.Items[0].Accepted != "fail_open" || b.Items[0].Eligible || b.Items[0].Reason != "report_effect_unconfirmed" {
		t.Fatal(b, err)
	}
}

func TestRecoveryDryRunOnlyExactUnstarted(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	seed := func(id, ev, st, outcome string, delta time.Duration) {
		_, err := s.d.DB.Exec(ctx, `INSERT INTO dot_worker_runs(id,user_id,dedupe_key,trigger_kind,safety_mode,status,error,prompt_context,filter_verdict,report_outcome,created_at) VALUES(?,'u1',?,'delta',?,?, 'no_ready_machine',?,'{"passed":true}',?,?)`, id, ev, SafetyReadOnlyDraft, st, `{"eventId":"`+ev+`"}`, outcome, now.Add(delta).UnixMilli())
		if err != nil {
			t.Fatal(err)
		}
	}
	seed("canary", "a", RunFailed, "", 0)
	seed("old", "b", RunFailed, "", 0)
	seed("later", "b", RunDone, "quiet", 2*time.Hour)
	seed("legacy_done", "c", RunDone, "", 0)
	seed("legacy_timeout", "timeout", RunFailed, "", 0)
	_, timeoutErr := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET error='timeout_15m' WHERE id='legacy_timeout'`)
	if timeoutErr != nil {
		t.Fatal(timeoutErr)
	}
	seed("leader", "d", RunDone, "", 0)
	seed("member", "e", RunSkipped, "", 0)
	_, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET skip_reason='batched:leader' WHERE id='member'`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET prompt_context='{"eventId":"d","batch":[{"eventId":"e"}]}' WHERE id='leader'`)
	if err != nil {
		t.Fatal(err)
	}
	read := func(id string) (RecoveryBalance, error) {
		return ReconcileRecovery(ctx, s.d.DB, "u1", now.Add(-time.Hour), now.Add(time.Hour), id)
	}
	b, err := read("")
	if err != nil || len(b.Items) != 6 || b.Completed != 1 || b.Attention != 5 || b.Pending != 0 {
		t.Fatal(b, err)
	}
	for _, it := range b.Items {
		if it.Eligible != (it.Run == "canary") {
			t.Fatal(it)
		}
	}
	for _, id := range []string{"old", "later", "legacy_done", "legacy_timeout", "leader", "member"} {
		if _, err := read(id); err == nil {
			t.Fatal("unsafe retry", id)
		}
	}
	b, err = read("canary")
	if err != nil || b.Pending != 1 || b.Attention != 4 {
		t.Fatal(b, err)
	}
	if _, err := read("canary"); err == nil {
		t.Fatal("canary scheduled twice")
	}
}

func TestRecoveryDryRunDoesNotMigrate(t *testing.T) {
	ctx := context.Background()
	url := "sqlite://" + filepath.Join(t.TempDir(), "before.db")
	db, err := store.OpenWith(ctx, url, store.Options{Last: 140})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	b, err := ReconcileRecovery(ctx, db, "u", now.Add(-time.Hour), now, "")
	if err != nil || len(b.Items) != 0 {
		t.Fatal(b, err)
	}
	var v int
	if err := db.QueryRow(ctx, `SELECT MAX(version) FROM schema_migrations`).Scan(&v); err != nil || v != 140 {
		t.Fatal(v, err)
	}
	if _, err = ReconcileRecovery(ctx, db, "u", now.Add(-time.Hour), now, "any"); err == nil {
		t.Fatal("apply on old schema")
	}
}

func TestRecoveryBackoffAndStallSignal(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	var buf bytes.Buffer
	s.d.Log = slog.New(slog.NewTextHandler(&buf, nil))
	for i := range 3 {
		r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, fmt.Sprint(i), "", fmt.Sprintf(`{"eventId":"e%d"}`, i))
		if err != nil || !s.saveFilterVerdict(ctx, r.ID, FilterVerdict{Passed: true}) {
			t.Fatal(err)
		}
		if i == 0 {
			_, err = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status='running',result_token_hash=? WHERE id=?`, hashToken("token"), r.ID)
			if err != nil {
				t.Fatal(err)
			}
			_, err = s.HandleReport(ctx, WorkerReport{RunID: r.ID, ResultToken: "token", Error: "rate_limit: Retry-After: 7200", Quiet: true})
			if err != nil {
				t.Fatal(err)
			}
			var due int64
			var state string
			if err = s.d.DB.QueryRow(ctx, `SELECT status,recover_at FROM dot_worker_runs WHERE id=?`, r.ID).Scan(&state, &due); err != nil || state != "retry_wait" || due != now.Add(2*time.Hour).UnixMilli() {
				t.Fatal(state, due, err)
			}
		}
		if err := s.observeRecovery(ctx); err != nil {
			t.Fatal(err)
		}
		s = New(s.d)
		*now = now.Add(2 * time.Minute)
	}
	if strings.Count(buf.String(), "dot postfilter backlog growing without reports") != 1 {
		t.Fatal(buf.String())
	}
}

// A failed run of a known case, or of a batch of messages, gets its second try: what the hub itself wrote before the start
// (the event linked to its case) is not the worker's doing, what the worker wrote is.
func TestRouteFailureOfALinkedOrBatchedEventIsRetried(t *testing.T) {
	for name, tc := range map[string]struct {
		prompt string
		after  string
		want   string
	}{
		"linked":          {`{"eventId":"e1"}`, `INSERT INTO dot_case_events (id,case_id,user_id,event_ref,run_id,created_at) VALUES ('ce','c1','u1','e1',?,1)`, "retry_wait"},
		"linked, history": {`{"eventId":"e1"}`, `INSERT INTO dot_case_log (id,case_id,user_id,at,kind,run_id) VALUES ('cl','c1','u1',1,'event',?)`, "retry_wait"},
		"batch":           {`{"eventId":"e1","batch":[{"eventId":"e0"}],"batchTotal":2}`, "", "retry_wait"},
		"joined":          {`{"eventId":"e1","joined":"dr_live"}`, "", "attention"},
		"applied":         {`{"eventId":"e1"}`, `INSERT INTO dot_case_events (id,case_id,user_id,event_ref,run_id,applied_at,created_at) VALUES ('ce','c1','u1','e1',?,1,1)`, "attention"},
		"worker's change": {`{"eventId":"e1"}`, `INSERT INTO dot_case_log (id,case_id,user_id,at,kind,run_id) VALUES ('cl','c1','u1',1,'edit',?)`, "attention"},
	} {
		t.Run(name, func(t *testing.T) {
			s, _, _, _ := setupDot(t)
			ctx := t.Context()
			r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "k", "", tc.prompt)
			if err != nil || !s.saveFilterVerdict(ctx, r.ID, FilterVerdict{Passed: true}) {
				t.Fatal(err)
			}
			if _, err = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status='running',result_token_hash=?,machine_id='m1',background_provider='codex-exec' WHERE id=?`, hashToken("token"), r.ID); err != nil {
				t.Fatal(err)
			}
			if tc.after != "" {
				if _, err = s.d.DB.Exec(ctx, strings.ReplaceAll(tc.after, "'c1'", "'"+newCase(t, s, "Ремонт").ID+"'"), r.ID); err != nil {
					t.Fatal(err)
				}
			}
			if _, err = s.HandleReport(ctx, WorkerReport{RunID: r.ID, ResultToken: "token", Error: "codex_failed", Quiet: true}); err != nil {
				t.Fatal(err)
			}
			var state string
			if err = s.d.DB.QueryRow(ctx, `SELECT status FROM dot_worker_runs WHERE id=?`, r.ID).Scan(&state); err != nil || state != tc.want {
				t.Fatalf("%s, want %s (%v)", state, tc.want, err)
			}
		})
	}
}
