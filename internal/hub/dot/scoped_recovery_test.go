package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/link"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/watchspec"
)

func TestScopedLeaseRecovery(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name, kind, key, safety, chat, code, want, checkpoint string
		preflight                                             bool
	}{
		{"reported quota", triggerRoutine, "", SafetyFull, "", "quota", "attention", "effect_unconfirmed", false},
		{"missing start response", TriggerWake, "watcher:w:x", SafetyFull, "", "machine_timeout", "attention", "effect_unconfirmed", false},
		{"contradictory ack", triggerRoutine, "", SafetyFull, "chat", "no_login", "attention", "effect_unconfirmed", true},
		{"definite negative ack", triggerRoutine, "", SafetyFull, "", "no_login", "retry_wait", "not_dispatched", true},
		{"read watcher", TriggerWake, "watcher:w:x", SafetyReadOnlyDraft, "chat", "timeout_15m", "retry_wait", "read_interrupted", false},
		{"ordinary alarm", TriggerWake, "alarm:w", SafetyFull, "chat", "quota", RunQueued, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := WorkerRun{ID: newID("dr"), TriggerKind: tc.kind, DedupeKey: tc.key, UserID: "u1", SafetyMode: tc.safety}
			_, err := s.d.DB.Exec(ctx, `INSERT INTO dot_worker_runs (id,user_id,trigger_kind,dedupe_key,status,safety_mode,conversation_id,result_token_hash,created_at,prompt_context) VALUES (?,'u1',?,?,'running',?,?,'live',0,'private transcript')`, run.ID, tc.kind, tc.key, tc.safety, tc.chat)
			if err != nil {
				t.Fatal(err)
			}
			// Reaper does not load dedupe key or safety mode. Neither an obsolete token nor an incomplete worker struct can change the decision.
			partial := WorkerRun{ID: run.ID, UserID: run.UserID, TriggerKind: run.TriggerKind}
			if err = s.retryWorker(ctx, partial, "obsolete", tc.code); err != nil {
				t.Fatal(err)
			}
			if tc.preflight {
				var handled bool
				handled, err = s.retryScopedPreflight(ctx, run, "live", tc.code)
				if !handled {
					t.Fatal("ack ignored")
				}
			} else {
				err = s.retryWorkerAfter(ctx, partial, "live", tc.code, 5*time.Minute)
			}
			if err != nil {
				t.Fatal(err)
			}
			var state, step, safety string
			var n int
			var due int64
			if err = s.d.DB.QueryRow(ctx, `SELECT status,COALESCE(recovery_checkpoint,''),safety_mode,retry_count,COALESCE(recover_at,0) FROM dot_worker_runs WHERE id=?`, run.ID).Scan(&state, &step, &safety, &n, &due); err != nil {
				t.Fatal(err)
			}
			if state != tc.want || step != tc.checkpoint || safety != tc.safety || n != 1 {
				t.Fatalf("state=%s step=%s safety=%s failures=%d", state, step, safety, n)
			}
			if state == "retry_wait" {
				if tc.preflight && due != now.UnixMilli() || !tc.preflight && due < now.Add(5*time.Minute).UnixMilli() {
					t.Fatalf("wrong deadline %d", due)
				}
				run.RecoverAt = due
				msg, e := s.scopedHandoff(ctx, run)
				if e != nil || msg == "" || strings.Contains(msg, "private transcript") {
					t.Fatalf("unsafe handoff %q: %v", msg, e)
				}
			}
		})
	}
}

func TestScopedWatcherAmbiguousDelivery(t *testing.T) {
	r := newWatcherRig(t)
	calls := 0
	r.s.d.DeliverToChat = func(context.Context, string, string, string, string) error { calls++; return context.DeadlineExceeded }
	w := watcherRow{id: "w", owner: "u1", origin: WatcherOrigin{Machine: "m1", Chat: "chat"}}
	action := watchspec.Action{Kind: watchspec.ActionAgent, To: "chat", Text: "inspect"}
	event := eventbus.Event{ID: "same"}
	send := func() error { return r.s.runWatcherAction(r.ctx, w, action, watchspec.Result{}, &event, "") }
	if send() == nil {
		t.Fatal("missing delivery error")
	}
	if err := send(); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || r.count(`SELECT COUNT(*) FROM dot_worker_runs`) != 0 || r.count(`SELECT COUNT(*) FROM dot_watcher_effects WHERE delivery_state='delivery_unconfirmed'`) != 1 {
		t.Fatal("ambiguous action replayed or uncertainty lost")
	}
}

func TestScopedAttentionClosesOnlyExactSlot(t *testing.T) {
	r := newWatcherRig(t)
	for _, q := range []string{`INSERT INTO automation_rules(id,owner_id,name,trigger,prompt_template,created_at,updated_at) VALUES ('rule','u1','r','{}','',0,0)`, `INSERT INTO automation_runs(id,rule_id,fingerprint,status,event_payload,created_at,dot_worker_id) VALUES ('slot','rule','f','running','{}',0,'d'), ('other','rule','other','running','{}',0,'other')`, `INSERT INTO dot_worker_runs(id,user_id,trigger_kind,safety_mode,status,result_token_hash,created_at) VALUES ('d','u1','watch_routine','full','running','live',0)`} {
		if _, err := r.s.d.DB.Exec(r.ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	run := WorkerRun{ID: "d", UserID: "u1", TriggerKind: triggerRoutine}
	if err := r.s.retryWorker(r.ctx, run, "stale", "quota"); err != nil {
		t.Fatal(err)
	}
	if r.count(`SELECT COUNT(*) FROM automation_runs WHERE status='running'`) != 2 {
		t.Fatal("stale report closed slot")
	}
	if err := r.s.retryWorker(r.ctx, run, "live", "quota"); err != nil {
		t.Fatal(err)
	}
	if r.count(`SELECT COUNT(*) FROM automation_runs WHERE id='slot' AND status='failed' AND error='effect_unconfirmed'`) != 1 || r.count(`SELECT COUNT(*) FROM automation_runs WHERE id='other' AND status='running'`) != 1 {
		t.Fatal("incorrect slot close")
	}
}

func TestScopedLearningDoesNotCrossWatchers(t *testing.T) {
	r := newWatcherRig(t)
	for _, q := range []string{`INSERT INTO dot_worker_runs(id,user_id,trigger_kind,dedupe_key,watch_item_id,safety_mode,status,recover_at,recovery_checkpoint,created_at,finished_at,machine_id,conversation_id,report_outcome) VALUES ('old','u1','wake','watcher:w1:event','parent','full','done',1,'not_dispatched',10,20,'m1','chat','card:verified')`, `INSERT INTO dot_messages(id,user_id,role,body,watch_item_id,worker_machine_id,worker_chat_id,created_at) VALUES ('verified','u1','dot','DO NOT COPY THIS','parent','m1','chat',20)`} {
		if _, err := r.s.d.DB.Exec(r.ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		owner, key, item string
		created          int64
		want             bool
	}{{"u1", "watcher:w1:new", "parent", 30, true}, {"u1", "watcher:w2:new", "parent", 30, false}, {"u2", "watcher:w1:new", "parent", 30, false}, {"u1", "watcher:w1:new", "other", 30, false}, {"u1", "watcher:w1:new", "parent", 15, false}} {
		run := WorkerRun{ID: "new", UserID: tc.owner, DedupeKey: tc.key, WatchItemID: tc.item, CreatedAt: tc.created, TriggerKind: TriggerWake, SafetyMode: SafetyFull}
		h, e := r.s.scopedHandoff(r.ctx, run)
		if e != nil || (h != "") != tc.want || strings.Contains(h, "DO NOT COPY") || strings.Contains(h, "card:verified") {
			t.Fatalf("%+v: %q, %v", tc, h, e)
		}
	}
}

func TestScopedAttentionSignalOnce(t *testing.T) {
	r := newWatcherRig(t)
	if _, err := r.s.d.DB.Exec(r.ctx, `INSERT INTO dot_worker_runs(id,user_id,trigger_kind,dedupe_key,safety_mode,status,result_token_hash,created_at) VALUES ('d','u1','wake','watcher:w:e','full','running','live',0)`); err != nil {
		t.Fatal(err)
	}
	run := WorkerRun{ID: "d", UserID: "u1", TriggerKind: TriggerWake}
	for _, token := range []string{"obsolete", "live", "live"} {
		if err := r.s.retryWorker(r.ctx, run, token, "quota"); err != nil {
			t.Fatal(err)
		}
	}
	if r.count(`SELECT COUNT(*) FROM dot_messages WHERE user_id='u1' AND importance>=2 AND telegram_sent_at=0 AND body LIKE '%без повтора%'`) != 1 {
		t.Fatal("attention was invisible, repeated, or urgent")
	}
}

type mappedErrorLink struct {
	machines map[string]bool
	startErr error
	started  []string
}

func (l *mappedErrorLink) Get(id string) *link.Link {
	if !l.machines[id] {
		return nil
	}
	return &link.Link{MachineID: id}
}

func (l *mappedErrorLink) Do(_ context.Context, machineID, op string, _ any, _ time.Duration) (json.RawMessage, error) {
	if op == hubproto.OpAgentsStatus {
		return json.RawMessage(`{"backgroundRouteV1":true,"backgroundGPT":true,"agents":[{"provider":"claude","installed":true,"login":"logged_in"}]}`), nil
	}
	l.started = append(l.started, machineID)
	if l.startErr != nil {
		return nil, l.startErr
	}
	return json.RawMessage(`{"conversationId":"tab-ok"}`), nil
}

func TestStartNegativeAckRetriesScopedFullRun(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		wantState string
		wantStep  string
		wantCode  string
	}{
		{"mapped no_login", link.MapError(hubproto.Errf(hubproto.CodeNoLogin, "sign in"), opConversationsStart), "retry_wait", "not_dispatched", "no_login"},
		{"mapped busy", link.MapError(hubproto.Errf(hubproto.CodeBusy, "busy"), opConversationsStart), "retry_wait", "not_dispatched", "busy"},
		{"mapped provider_off", link.MapError(hubproto.Errf(hubproto.CodeUnsupported, "off"), opConversationsStart), "retry_wait", "not_dispatched", "provider_off"},
		{"mapped model_unavailable", link.MapError(hubproto.Errf(hubproto.CodeFailed, "model_unavailable: bad model"), opConversationsStart), "retry_wait", "not_dispatched", "model_unavailable"},
		{"mapped quota", link.MapError(hubproto.Errf(hubproto.CodeFailed, "quota: limit hit"), opConversationsStart), "retry_wait", "not_dispatched", "quota"},
		{"httpx no_login direct", httpx.New(http.StatusConflict, "no_login", "need login"), "retry_wait", "not_dispatched", "no_login"},
		{"machine_timeout keeps lease", httpx.ErrMachineTimeout, RunRunning, "slot_claimed", "machine_timeout"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _, _ := setupDot(t)
			ctx := context.Background()
			if _, err := s.d.DB.Exec(ctx, `INSERT INTO automation_rules(id,owner_id,name,trigger,prompt_template,enabled,created_at,updated_at) VALUES ('rule1','u1','basket','{}','send poll',1,0,0)`); err != nil {
				t.Fatal(err)
			}
			if _, err := s.d.DB.Exec(ctx, `INSERT INTO automation_runs(id,rule_id,fingerprint,status,event_payload,created_at,dot_worker_id) VALUES ('slot1','rule1','fp1','running','{}',0,'dr1')`); err != nil {
				t.Fatal(err)
			}
			l := &mappedErrorLink{machines: map[string]bool{"m1": true}, startErr: tc.err}
			s.d.Links = l
			pc, _ := json.Marshal(RoutineStart{RunID: "slot1", RuleID: "rule1", Name: "basket", Prompt: "send poll", Autonomy: "act"})
			if _, err := s.d.DB.Exec(ctx, `INSERT INTO dot_worker_runs(id,user_id,trigger_kind,source_kind,safety_mode,status,prompt_context,recovery_checkpoint,created_at) VALUES ('dr1','u1',?,'own',?,'queued',?,'slot_claimed',0)`, triggerRoutine, SafetyFull, string(pc)); err != nil {
				t.Fatal(err)
			}
			if err := s.DispatchQueued(ctx); err != nil {
				t.Fatal(err)
			}
			var state, step, errCode string
			if err := s.d.DB.QueryRow(ctx, `SELECT status,COALESCE(recovery_checkpoint,''),COALESCE(error,'') FROM dot_worker_runs WHERE id='dr1'`).Scan(&state, &step, &errCode); err != nil {
				t.Fatal(err)
			}
			if state != tc.wantState || step != tc.wantStep || errCode != tc.wantCode {
				t.Fatalf("got status=%q step=%q err=%q; want %q %q %q", state, step, errCode, tc.wantState, tc.wantStep, tc.wantCode)
			}
		})
	}
}

func TestPinnedRoutineMachineNotCrossed(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO automation_rules(id,owner_id,name,trigger,prompt_template,enabled,created_at,updated_at) VALUES ('rule1','u1','basket','{}','send poll',1,0,0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO automation_runs(id,rule_id,fingerprint,status,event_payload,created_at,dot_worker_id) VALUES ('slot1','rule1','fp1','running','{}',0,'dr-pin')`); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"m-tg", "m-other"} {
		if err := s.d.DB.S().CreateMachine(ctx, &store.Machine{ID: id, Name: id, KeyPub: "k-" + id, CreatedBy: "u1"}); err != nil {
			t.Fatal(err)
		}
	}
	// Only m-other is connected; m-tg is offline.
	l := &mappedErrorLink{machines: map[string]bool{"m-other": true}}
	s.d.Links = l
	pc, _ := json.Marshal(RoutineStart{
		RunID: "slot1", RuleID: "rule1", Name: "basket", Prompt: "harnessly connector act cxffe44a738023 poll",
		Autonomy: "act", MachineID: "m-tg", PinMachine: true,
	})
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO dot_worker_runs(id,user_id,trigger_kind,source_kind,safety_mode,status,prompt_context,recovery_checkpoint,created_at) VALUES ('dr-pin','u1',?,'own',?,'queued',?,'slot_claimed',0)`, triggerRoutine, SafetyFull, string(pc)); err != nil {
		t.Fatal(err)
	}
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	if len(l.started) != 0 {
		t.Fatalf("pinned routine must not start on another machine, started on %v", l.started)
	}
	var status, errCode string
	if err := s.d.DB.QueryRow(ctx, `SELECT status,COALESCE(error,'') FROM dot_worker_runs WHERE id='dr-pin'`).Scan(&status, &errCode); err != nil {
		t.Fatal(err)
	}
	if status != "wait_route" || errCode != "no_ready_machine" {
		t.Fatalf("expected wait_route/no_ready_machine, got %s/%s", status, errCode)
	}
	// Now m-tg comes online and recovery window elapses.
	l.machines["m-tg"] = true
	*now = now.Add(10 * time.Minute)
	if err := s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	if len(l.started) != 1 || l.started[0] != "m-tg" {
		t.Fatalf("expected dispatch on m-tg once online, got %v", l.started)
	}
}

func TestScopedExperienceRequiresVerifiedReceipt(t *testing.T) {
	r := newWatcherRig(t)
	ctx := r.ctx
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := r.s.d.DB.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	run := WorkerRun{ID: "d", UserID: "u1", SafetyMode: SafetyReadOnlyDraft, TriggerKind: triggerRoutine, RecoverAt: 1, PromptContext: `{"RuleID":"rule","RunID":"slot"}`}
	exec(`INSERT INTO dot_worker_runs(id,user_id,trigger_kind,safety_mode,status,recover_at,recovery_checkpoint,created_at) VALUES ('d','u1',?,?,'done',1,'read_interrupted',0)`, run.TriggerKind, run.SafetyMode)
	exec(`INSERT INTO automation_rules(id,owner_id,name,trigger,prompt_template,created_at,updated_at) VALUES ('rule','u1','r','{}','',0,0)`)
	exec(`INSERT INTO automation_runs(id,rule_id,fingerprint,status,event_payload,created_at,dot_worker_id,outcome) VALUES ('slot','rule','f','done','{}',0,'d','ok')`)
	for i, raw := range []string{`{"summary":"verified"}`, `{"checks":[{"ok":false}]}`, `{"checks":[{"ok":true}]}`} {
		exec(`UPDATE automation_runs SET result=? WHERE id='slot'`, raw)
		if err := r.s.recordScopedEvidence(ctx, run, nil); err != nil {
			t.Fatal(err)
		}
		c, err := r.s.ScopedRecoveryCandidate(ctx, "u1", "d")
		if err != nil || (c != nil) != (i == 2) || c != nil && c.Evidence != "routine:slot" {
			t.Fatalf("case %d: candidate=%+v err=%v", i, c, err)
		}
		c, err = r.s.ScopedRecoveryCandidate(ctx, "another-owner", "d")
		if err != nil || c != nil {
			t.Fatal("wrong owner")
		}

		exec(`UPDATE dot_worker_runs SET watch_item_id='item' WHERE id='d'`)
		hint, e := r.s.scopedHandoff(ctx, WorkerRun{ID: "next", UserID: "u1", TriggerKind: triggerRoutine, WatchItemID: "item", CreatedAt: 100})
		if e != nil || (hint != "") != (i == 2) {
			t.Fatalf("ordinary routine launch: hint=%q err=%v", hint, e)
		}

	}
	if r.count(`SELECT COUNT(*) FROM dot_worker_runs WHERE status='done' AND safety_mode='read_only_draft'`) != 1 {
		t.Fatal("preparing evidence changed execution rights or queued work")
	}
}

func (s *Service) ScopedRecoveryCandidate(ctx context.Context, owner, runID string) (*RecoveryCandidate, error) {
	var c RecoveryCandidate
	err := s.d.DB.QueryRow(ctx, `SELECT r.trigger_kind,r.recovery_checkpoint,r.report_outcome FROM dot_worker_runs r
WHERE r.user_id=? AND r.id=? AND `+verifiedScopedResult, owner, runID).Scan(&c.Kind, &c.Checkpoint, &c.Evidence)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

type backgroundDenied struct{ *fakeLinks }

func (l backgroundDenied) Do(ctx context.Context, machine, op string, args any, timeout time.Duration) (json.RawMessage, error) {
	if op == hubproto.OpAgentsStatus {
		return json.RawMessage(`{"backgroundRouteV1":true,"backgroundClaude":false,"agents":[{"provider":"claude","installed":true,"login":"logged_in"}]}`), nil
	}
	return l.fakeLinks.Do(ctx, machine, op, args, timeout)
}
func TestWatcherRunnerStartFailure(t *testing.T) {
	s, links, now, _ := setupDot(t)
	ctx := context.Background()
	links.online["m1"] = true
	s.d.Links = backgroundDenied{links}
	if s.workerProviderState(ctx, "m1").ready {
		t.Fatal("interactive login overrides runtime denial")
	}
	bad := &mappedErrorLink{machines: links.online, startErr: errors.New("runtime unavailable")}
	s.d.Links = bad
	run, err := s.QueueRun(ctx, "u1", TriggerWake, SourceExternal, "watcher:w:test", "w", `{"event":{"eventId":"test"}}`)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DispatchQueued(ctx); err != nil {
		t.Fatal(err)
	}
	var status, reason string
	if err = s.d.DB.QueryRow(ctx, `SELECT status,error FROM dot_worker_runs WHERE id=?`, run.ID).Scan(&status, &reason); err != nil || status != "retry_wait" || reason != "start_failed" {
		t.Fatalf("status %s %s %v", status, reason, err)
	}
	*now = now.Add(2 * time.Minute)
	s.d.Links = links
	links.agyExec = map[string]bool{"m1": true}
	if err = s.DispatchQueued(ctx); err != nil || len(links.calls) != 1 {
		t.Fatalf("fallback starts %d %v", len(links.calls), err)
	}
	p := links.calls[0]
	if p["runId"] != run.ID || p["safetyMode"] != SafetyReadOnlyDraft || p["provider"] != "antigravity" {
		t.Fatal("retry changed identity or authority")
	}
}
