package automations

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/metrics"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// Trigger says what starts a rule: an outside event of a source and, optionally, with fields of exactly these values;
// or, instead (triggers.go), a schedule (source "schedule") or a wait for an event that did not come (source "wait").
type Trigger struct {
	Source   string         `json:"source"`
	Filter   map[string]any `json:"filter,omitempty"`
	Schedule *Schedule      `json:"schedule,omitempty"`
	Wait     *Wait          `json:"wait,omitempty"`
}

// Limits keep a rule from running away. Quiet hours are in Moscow time (a fixed UTC+3) as in the platform it came from.
type Limits struct {
	MaxRunsPerDay      *int `json:"maxRunsPerDay,omitempty"`
	QuietHoursStartMsk *int `json:"quietHoursStartMsk,omitempty"`
	QuietHoursEndMsk   *int `json:"quietHoursEndMsk,omitempty"`
}

const (
	defMaxRunsPerDay = 3
	defQuietStart    = 0
	defQuietEnd      = 8
)

func (l Limits) maxRuns() int {
	if l.MaxRunsPerDay != nil {
		return *l.MaxRunsPerDay
	}
	return defMaxRunsPerDay
}

// Rule is one automation.
type Rule struct {
	ID             string  `json:"id"`
	OwnerID        string  `json:"ownerId"`
	Name           string  `json:"name"`
	Trigger        Trigger `json:"trigger"`
	PromptTemplate string  `json:"promptTemplate"`
	Model          string  `json:"model"`
	Limits         Limits  `json:"limits"`
	// MachineID is the machine that runs it; empty: any connected machine the owner registered.
	MachineID string `json:"machineId,omitempty"`
	Enabled   bool   `json:"enabled"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
	// Routine makes the rule a recurring task (routines.go): set, its runs report an outcome and need no approval.
	Routine *Routine `json:"routine,omitempty"`
	// State is the memory a routine's agent left for its next run; FailStreak counts failed runs in a row.
	State        string `json:"state,omitempty"`
	FailStreak   int    `json:"failStreak,omitempty"`
	PausedReason string `json:"pausedReason,omitempty"`
	// Gate counts the checks of the routine's precondition and how many of them woke the agent (gate.go).
	Gate *GateCounts `json:"gateCounts,omitempty"`
	// FireKey says the rule has a key to be fired with from outside (POST <p>/fire/{id}); the key itself is never shown again.
	FireKey bool `json:"fireKey,omitempty"`
}

// Run states.
const (
	StatusQueued           = "queued"
	StatusRunning          = "running"
	StatusAwaitingApproval = "awaiting_approval"
	StatusApproved         = "approved"
	StatusRejected         = "rejected"
	StatusFailed           = "failed"
	// StatusDone is a routine's run that reported: its outcome says how it went.
	StatusDone = "done"
	// StatusSkipped is a run the routine's gate let sleep: no conversation was started. It stays a few days so that the
	// schedule does not take its slot again. The activity strip includes them; the daily cap excludes them.
	StatusSkipped = "skipped"
)

// Run is one event a rule took and what came of it.
type Run struct {
	SessionID      string          `json:"sessionId,omitempty"`
	DeliveryStatus string          `json:"deliveryStatus,omitempty"`
	WorkerStatus   string          `json:"workerStatus,omitempty"`
	RetryAt        string          `json:"retryAt,omitempty"`
	Attempts       int             `json:"attempts,omitempty"`
	ID             string          `json:"id"`
	RuleID         string          `json:"ruleId"`
	Fingerprint    string          `json:"fingerprint"`
	Status         string          `json:"status"`
	EventPayload   json.RawMessage `json:"eventPayload"`
	ConversationID string          `json:"conversationId,omitempty"`
	MachineID      string          `json:"machineId,omitempty"`
	BugIssueID     string          `json:"bugIssueId,omitempty"`
	MRURL          string          `json:"mrUrl,omitempty"`
	Summary        string          `json:"summary,omitempty"`
	Error          string          `json:"error,omitempty"`
	CreatedAt      string          `json:"createdAt"`
	DispatchedAt   string          `json:"dispatchedAt,omitempty"`
	FinishedAt     string          `json:"finishedAt,omitempty"`
	// Outcome and Result are a routine's: ok, quiet or failed, and what its agent reported (RoutineResult).
	Outcome        string          `json:"outcome,omitempty"`
	Result         json.RawMessage `json:"result,omitempty"`
	ActualProvider string          `json:"actualProvider,omitempty"`
	ActualModel    string          `json:"actualModel,omitempty"`
	FallbackTrail  json.RawMessage `json:"fallbackTrail,omitempty"`
	ErrorCode      string          `json:"errorCode,omitempty"`
	ErrorHint      string          `json:"errorHint,omitempty"`
	CostMicros     int64           `json:"costMicros,omitempty"`
}

func iso(ms int64) string { return time.UnixMilli(ms).UTC().Format(time.RFC3339) }

func isoNull(ms *int64) string {
	if ms == nil {
		return ""
	}
	return iso(*ms)
}

type rowScanner interface{ Scan(...any) error }

const ruleCols = `id, owner_id, name, trigger, prompt_template, model, limits, machine_id, enabled, created_at, updated_at, routine, state, fail_streak, paused_reason`

// ruleReadCols are ruleCols and what the hub alone writes: the gate's counts and the fire key (gate.go).
const ruleReadCols = ruleCols + `, gate_checks, gate_wakes, gate_at, fire_key_hash`

// An invalid historical definition must never run with zero-value settings.
// Keep single-rule operations strict. A list can still show the owner which
// record needs attention without taking every other owner's scheduler down.
var errStoredRule = errors.New("invalid stored automation definition")

func scanRule(sc rowScanner) (Rule, error) {
	r, err := readStoredRule(sc)
	if err != nil {
		return Rule{}, err
	}
	return r, nil
}

func readStoredRule(sc rowScanner) (Rule, error) {
	var r Rule
	var trig, lim string
	var machine *string
	var enabled int
	var created, updated int64
	var routine, state, paused *string
	var streak, checks, wakes *int
	var gateAt *int64
	var fireKey *string
	if err := sc.Scan(&r.ID, &r.OwnerID, &r.Name, &trig, &r.PromptTemplate, &r.Model, &lim, &machine, &enabled, &created, &updated,
		&routine, &state, &streak, &paused, &checks, &wakes, &gateAt, &fireKey); err != nil {
		return Rule{}, err
	}
	if checks != nil && *checks > 0 {
		r.Gate = &GateCounts{Checks: *checks, LastAt: isoNull(gateAt)}
		if wakes != nil {
			r.Gate.Wakes = *wakes
		}
	}
	r.FireKey = fireKey != nil && *fireKey != ""
	if state != nil {
		r.State = *state
	}
	if streak != nil {
		r.FailStreak = *streak
	}
	if paused != nil {
		r.PausedReason = *paused
	}
	if machine != nil {
		r.MachineID = *machine
	}
	r.Enabled, r.CreatedAt, r.UpdatedAt = enabled == 1, iso(created), revisionTime(updated)
	invalid := func(field string) (Rule, error) {
		r.Enabled = false
		r.Trigger = Trigger{}
		r.PausedReason = "Не удалось прочитать настройки задачи (" + field + "). Запуск заблокирован."
		if routine != nil {
			r.Routine = &Routine{}
		}
		return r, errStoredRule
	}
	if routine != nil {
		var rt *Routine
		if json.Unmarshal([]byte(*routine), &rt) != nil || rt == nil {
			return invalid("routine")
		}
		if rt.Workflow != nil && rt.Workflow.Version != 1 {
			return invalid("workflow.version")
		}
		r.Routine = rt
	}
	if json.Unmarshal([]byte(trig), &r.Trigger) != nil {
		return invalid("trigger")
	}
	if json.Unmarshal([]byte(lim), &r.Limits) != nil {
		return invalid("limits")
	}
	return r, nil
}

const runCols = `id, rule_id, fingerprint, status, event_payload, conversation_id, machine_id, bug_issue_id, mr_url, summary, error, created_at, dispatched_at, finished_at, outcome, result, actual_provider, actual_model, fallback_trail_json, error_code, error_hint, cost_micros`

func scanRun(sc rowScanner) (Run, error) {
	var r Run
	var payload string
	var conv, machine, bug, mr, sum, errText, outcome, result, actualProv, actualModel, fallbackTrail, errCode, errHint *string
	var created int64
	var disp, fin, costMicros *int64
	if err := sc.Scan(&r.ID, &r.RuleID, &r.Fingerprint, &r.Status, &payload, &conv, &machine, &bug, &mr, &sum, &errText, &created, &disp, &fin, &outcome, &result, &actualProv, &actualModel, &fallbackTrail, &errCode, &errHint, &costMicros); err != nil {
		return Run{}, err
	}
	if outcome != nil {
		r.Outcome = *outcome
	}
	if result != nil && *result != "" {
		r.Result = json.RawMessage(*result)
	}
	if fallbackTrail != nil && *fallbackTrail != "" {
		r.FallbackTrail = json.RawMessage(*fallbackTrail)
	}
	if costMicros != nil {
		r.CostMicros = *costMicros
	}
	r.EventPayload = json.RawMessage(payload)
	for _, p := range []struct {
		to   *string
		from *string
	}{{&r.ConversationID, conv}, {&r.MachineID, machine}, {&r.BugIssueID, bug}, {&r.MRURL, mr}, {&r.Summary, sum}, {&r.Error, errText}, {&r.ActualProvider, actualProv}, {&r.ActualModel, actualModel}, {&r.ErrorCode, errCode}, {&r.ErrorHint, errHint}} {
		if p.from != nil {
			*p.to = *p.from
		}
	}
	r.CreatedAt, r.DispatchedAt, r.FinishedAt = iso(created), isoNull(disp), isoNull(fin)
	return r, nil
}

// routineJSON is the routine column: NULL for an ordinary rule.
func routineJSON(r *Routine) any {
	if r == nil {
		return nil
	}
	b, _ := json.Marshal(r)
	return string(b)
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// A personal rule has a catalog entry even when a legacy gate or chat
// continuation still needs its machine. This does not select its executor.
func (s *Service) mirrorRoutine(ctx context.Context, r Rule) bool {
	return r.Routine != nil && s.dot != nil && (!strings.HasPrefix(r.ID, digestRulePrefix) || s.dot.RoutinesEnabled(ctx, r.OwnerID))
}

// AddRule keeps a new rule; false when the owner has a rule of that name.
func (s *Service) addRule(ctx context.Context, r Rule) (Rule, bool, error) {
	now := s.now()
	if r.ID == "" {
		r.ID = store.NewID()
	}
	r.CreatedAt, r.UpdatedAt = iso(store.Ms(now)), revisionTime(store.Ms(now))
	trig, _ := json.Marshal(r.Trigger)
	lim, _ := json.Marshal(r.Limits)
	syncDot := s.mirrorRoutine(ctx, r)
	var ok bool
	err := s.db.Tx(ctx, func(tx store.Store) error {
		q := tx.Q()
		res, err := q.Exec(ctx, `INSERT INTO automation_rules (`+ruleCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT DO NOTHING`,
			r.ID, r.OwnerID, r.Name, string(trig), r.PromptTemplate, r.Model, string(lim), nullable(r.MachineID), b2i(r.Enabled), store.Ms(now), store.Ms(now),
			routineJSON(r.Routine), nullable(r.State), r.FailStreak, nullable(r.PausedReason))
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		ok = n > 0
		if ok && syncDot {
			return s.dot.SyncRoutine(ctx, q, dotRoutineSpec(r))
		}
		return nil
	})
	return r, ok && err == nil, err
}

func (s *Service) ruleOf(ctx context.Context, id, owner string) (Rule, error) {
	return scanRule(s.db.QueryRow(ctx, `SELECT `+ruleReadCols+` FROM automation_rules WHERE id = ? AND owner_id = ?`, id, owner))
}

// ruleOfRun is the rule a run belongs to.
func (s *Service) ruleOfRun(ctx context.Context, runID string) (Rule, error) {
	return scanRule(s.db.QueryRow(ctx, `SELECT `+prefixCols("ar.", ruleReadCols)+` FROM automation_rules ar JOIN automation_runs r ON r.rule_id = ar.id WHERE r.id = ?`, runID))
}

func (s *Service) ruleByID(ctx context.Context, id string) (Rule, error) {
	return scanRule(s.db.QueryRow(ctx, `SELECT `+ruleReadCols+` FROM automation_rules WHERE id = ?`, id))
}

func (s *Service) rules(ctx context.Context, owner string, enabledOnly bool) ([]Rule, error) {
	q, args := `SELECT `+ruleReadCols+` FROM automation_rules`, []any{}
	var where []string
	if owner != "" {
		where = append(where, `owner_id = ?`)
		args = append(args, owner)
	}
	if enabledOnly {
		where = append(where, `enabled = 1`)
	}
	for i, w := range where {
		if i == 0 {
			q += ` WHERE ` + w
		} else {
			q += ` AND ` + w
		}
	}
	rows, err := s.db.Query(ctx, q+` ORDER BY created_at, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		r, err := readStoredRule(rows)
		if errors.Is(err, errStoredRule) {
			if !enabledOnly {
				out = append(out, r)
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Service) saveRule(ctx context.Context, r Rule) error {
	return s.saveRevision(ctx, r, nil)
}

func (s *Service) saveRevision(ctx context.Context, r Rule, expected *string) error {
	trig, _ := json.Marshal(r.Trigger)
	lim, _ := json.Marshal(r.Limits)
	syncDot := s.mirrorRoutine(ctx, r)
	return s.db.Tx(ctx, func(tx store.Store) error {
		q := tx.Q()
		stamp := store.Ms(s.now())
		if last, err := time.Parse(time.RFC3339Nano, r.UpdatedAt); err == nil {
			stamp = max(stamp, store.Ms(last)+1)
		}
		var suffix string
		var args []any
		if expected != nil {
			when, err := time.Parse(time.RFC3339Nano, *expected)
			if err != nil {
				return errRevision
			}
			suffix = " AND updated_at = ?"
			args = append(args, store.Ms(when))
			stamp = max(stamp, store.Ms(when)+1)
		}
		query := `UPDATE automation_rules SET name = ?, trigger = ?, prompt_template = ?, model = ?, limits = ?, machine_id = ?, enabled = ?, updated_at = ?,
		routine = ?, state = ?, fail_streak = ?, paused_reason = ?
		WHERE id = ? AND owner_id = ?` + suffix
		values := []any{r.Name, string(trig), r.PromptTemplate, r.Model, string(lim), nullable(r.MachineID), b2i(r.Enabled), stamp,
			routineJSON(r.Routine), nullable(r.State), r.FailStreak, nullable(r.PausedReason), r.ID, r.OwnerID}
		result, err := q.Exec(ctx, query, append(values, args...)...)
		if err == nil && expected != nil {
			if n, e := result.RowsAffected(); e != nil {
				return e
			} else if n != 1 {
				return errRevision
			}
		}
		if err == nil {
			_, err = q.Exec(ctx, `DELETE FROM automation_reply_consents WHERE rule_id=? AND owner_id=?`, r.ID, r.OwnerID)
		}
		if err == nil && syncDot {
			return s.dot.SyncRoutine(ctx, q, dotRoutineSpec(r))
		}
		return err
	})
}

func (s *Service) deleteRule(ctx context.Context, id, owner string) (bool, error) {
	var gone bool
	err := s.db.Tx(ctx, func(t store.Store) error {
		res, err := t.Q().Exec(ctx, `DELETE FROM automation_rules WHERE id = ? AND owner_id = ?`, id, owner)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if gone = n > 0; gone {
			if _, err := t.Q().Exec(ctx, "DELETE FROM dot_watch_items WHERE id = ? AND user_id = ? AND kind = 'routine'", "dw_routine_"+id, owner); err != nil {
				return err
			}
			if _, err = t.Q().Exec(ctx, `DELETE FROM automation_runs WHERE rule_id = ?`, id); err == nil {
				_, err = t.Q().Exec(ctx, `DELETE FROM automation_timers WHERE rule_id = ?`, id)
			}
		}
		return err
	})
	return gone, err
}

// QueueOutcome is what queueing an event came to.
type QueueOutcome struct {
	Queued bool   `json:"queued"`
	RunID  string `json:"runId,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// queueRun adds a queued run for a matched event unless the rule saw this fingerprint already (duplicate) or ran its
// daily cap (rate_limited); the check and the insert are one transaction.
func (s *Service) queueRun(ctx context.Context, rule Rule, fingerprint string, event json.RawMessage) (QueueOutcome, error) {
	var out QueueOutcome
	err := s.db.Tx(ctx, func(t store.Store) error {
		now := s.now()
		var n int
		if err := t.Q().QueryRow(ctx, `SELECT COUNT(*) FROM automation_runs WHERE rule_id = ? AND created_at > ? AND status NOT IN ('rejected', 'skipped')`,
			rule.ID, store.Ms(now.Add(-24*time.Hour))).Scan(&n); err != nil {
			return err
		}
		if n >= rule.Limits.maxRuns() {
			out = QueueOutcome{Reason: "rate_limited"}
			return nil
		}
		id := store.NewID()
		res, err := t.Q().Exec(ctx, `INSERT INTO automation_runs (id, rule_id, fingerprint, status, event_payload, created_at) VALUES (?, ?, ?, 'queued', ?, ?)
			ON CONFLICT (rule_id, fingerprint) DO NOTHING`, id, rule.ID, fingerprint, string(event), store.Ms(now))
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c == 0 {
			out = QueueOutcome{Reason: "duplicate"}
			return nil
		}
		out = QueueOutcome{Queued: true, RunID: id}
		return nil
	})
	if err == nil && out.Queued {
		s.wakeDispatcher()
	}
	return out, err
}

func (s *Service) runs(ctx context.Context, owner, rule string, limit int) ([]Run, error) {
	q := `SELECT ` + prefixCols("r.", runCols) + ` FROM automation_runs r JOIN automation_rules ar ON ar.id = r.rule_id WHERE ar.owner_id = ? AND r.status <> 'skipped'`
	args := []any{owner}
	if rule != "" {
		q += ` AND r.rule_id = ?`
		args = append(args, rule)
	}
	rows, err := s.db.Query(ctx, q+` ORDER BY r.created_at DESC, r.id LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func prefixCols(prefix, cols string) string {
	out := ""
	for i, c := range splitCols(cols) {
		if i > 0 {
			out += ", "
		}
		out += prefix + c
	}
	return out
}

func splitCols(cols string) []string {
	var out []string
	cur := ""
	for _, ch := range cols {
		switch ch {
		case ',':
			out = append(out, cur)
			cur = ""
		case ' ':
		default:
			cur += string(ch)
		}
	}
	return append(out, cur)
}

func (s *Service) runByID(ctx context.Context, id string) (Run, error) {
	return scanRun(s.db.QueryRow(ctx, `SELECT `+runCols+` FROM automation_runs WHERE id = ?`, id))
}

// decide moves a run that awaits approval to approved or rejected; false when it does not await it (any more).
// An empty owner is a decision that does not come from a person of the hub (the bot behind the notice, which checked
// who pressed its button).
func (s *Service) decide(ctx context.Context, id, owner, status string) (Run, bool, error) {
	q, args := `UPDATE automation_runs SET status = ? WHERE id = ? AND status = ?`, []any{status, id, StatusAwaitingApproval}
	if owner != "" {
		q += ` AND rule_id IN (SELECT id FROM automation_rules WHERE owner_id = ?)`
		args = append(args, owner)
	}
	res, err := s.db.Exec(ctx, q, args...)
	if err != nil {
		return Run{}, false, err
	}
	n, _ := res.RowsAffected()
	run, err := s.runByID(ctx, id)
	return run, n > 0, err
}

func tokenHash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// claim takes the oldest queued run of an enabled rule that is not in its quiet hours and has a machine to run on
// (pick), and marks it running under a lease, with the hash of a fresh result token (returned once). A run whose
// machine is not connected stays queued and does not hold up the ones behind it. Two replicas cannot take one run: the
// update only matches while queued.
func (s *Service) claim(ctx context.Context, pick func(context.Context, Rule) (string, error)) (Run, Rule, string, string, error) {
	rows, err := s.db.Query(ctx, `SELECT `+prefixCols("r.", runCols)+` FROM automation_runs r JOIN automation_rules ar ON ar.id = r.rule_id
		WHERE r.status = 'queued' AND ar.enabled = 1 AND (ar.routine IS NULL OR NOT EXISTS (
   SELECT 1 FROM automation_runs prev WHERE prev.rule_id=r.rule_id AND prev.status='running'
  )) ORDER BY r.created_at, r.id LIMIT 200`)
	if err != nil {
		return Run{}, Rule{}, "", "", err
	}
	var queued []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			rows.Close()
			return Run{}, Rule{}, "", "", err
		}
		queued = append(queued, r)
	}
	rows.Close()
	rules := map[string]*Rule{}
	machines := map[string]string{} // rule → its machine, "" when it has none now
	for _, run := range queued {
		rule, seen := rules[run.RuleID]
		if !seen {
			if r, err := s.ruleByID(ctx, run.RuleID); err == nil {
				rule = &r
			}
			rules[run.RuleID] = rule
		}
		if rule == nil || quietNow(*rule, s.now()) {
			continue
		}
		machine, looked := machines[rule.ID]
		if !looked {
			m, err := pick(ctx, *rule)
			if err != nil && !errors.Is(err, errNoMachine) {
				return Run{}, Rule{}, "", "", err
			}
			machine = m
			machines[rule.ID] = machine
		}
		if machine == "" {
			continue
		}
		token := newToken()
		now := s.now()
		res, err := s.db.Exec(ctx, `UPDATE automation_runs SET status = 'running', dispatched_at = ?, result_token_hash = ?, lease_until = ?, attempts = COALESCE(attempts, 0) + 1
			WHERE id = ? AND status = 'queued' AND EXISTS (SELECT 1 FROM automation_rules ar WHERE ar.id=? AND ar.enabled=1)
    AND (?=0 OR NOT EXISTS (SELECT 1 FROM automation_runs x WHERE x.rule_id=? AND x.status='running'))`, store.Ms(now), tokenHash(token), store.Ms(now.Add(startLease)), run.ID, rule.ID, b2i(rule.Routine != nil), rule.ID)
		if err != nil {
			return Run{}, Rule{}, "", "", err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		run.Status = StatusRunning
		return run, *rule, token, machine, nil
	}
	return Run{}, Rule{}, "", "", store.ErrNotFound
}

// release ends a start that failed: the run goes back to the queue for another try, or is failed with the reason once
// it was taken maxAttempts times. It touches only a run still being started.
func (s *Service) release(ctx context.Context, id, reason string) {
	now := store.Ms(s.now())
	res, err := s.db.Exec(ctx, `UPDATE automation_runs SET status = 'queued', lease_until = NULL, result_token_hash = NULL, dispatched_at = NULL, error = ?
		WHERE id = ? AND status = 'running' AND lease_until IS NOT NULL AND COALESCE(attempts, 0) < ?`, reason, id, maxAttempts)
	if err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			metrics.AutomationsRequeued.Inc()
			return
		}
		_, err = s.db.Exec(ctx, `UPDATE automation_runs SET status = 'failed', lease_until = NULL, error = ?, finished_at = ?
			WHERE id = ? AND status = 'running' AND lease_until IS NOT NULL`, reason, now, id)
	}
	if err != nil {
		s.log.Warn("automation run not released", "run", id, "error", err)
	}
}

// failStart fails a run whose start may have reached the machine without an answer.
func (s *Service) failStart(ctx context.Context, id, reason string) {
	if _, err := s.db.Exec(ctx, `UPDATE automation_runs SET status = 'failed', lease_until = NULL, error = ?, finished_at = ? WHERE id = ? AND status = 'running'`,
		reason, store.Ms(s.now()), id); err != nil {
		s.log.Warn("automation run not marked failed", "run", id, "error", err)
	}
}

// reap puts back the runs whose start was abandoned (their lease ran out: the hub that took them stopped before the
// conversation was started), fails those taken too many times, and gives up the runs that waited too long for a
// machine. A run whose conversation was started holds no lease and is never touched here.
func (s *Service) reap(ctx context.Context) {
	now := s.now()
	res, err := s.db.Exec(ctx, `UPDATE automation_runs SET status = 'queued', lease_until = NULL, result_token_hash = NULL, dispatched_at = NULL
		WHERE status = 'running' AND lease_until IS NOT NULL AND lease_until < ? AND COALESCE(attempts, 0) < ?`, store.Ms(now), maxAttempts)
	if err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			metrics.AutomationsRequeued.Add(n)
			s.log.Warn("automation runs put back in the queue: their start was abandoned", "runs", n)
		}
		_, err = s.db.Exec(ctx, `UPDATE automation_runs SET status = 'failed', lease_until = NULL, error = ?, finished_at = ?
			WHERE status = 'running' AND lease_until IS NOT NULL AND lease_until < ?`, "the run did not start in "+strconv.Itoa(maxAttempts)+" attempts", store.Ms(now), store.Ms(now))
	}
	if err == nil {
		_, err = s.db.Exec(ctx, `UPDATE automation_runs SET status = 'failed', error = ?, finished_at = ?
			WHERE status = 'queued' AND created_at < ?`, "no machine to run on for a day", store.Ms(now), store.Ms(now.Add(-queuedFor)))
	}
	if err != nil && ctx.Err() == nil {
		s.log.Warn("automation runs not swept", "error", err)
	}
	s.pruneSkipped(ctx)
}

// quietNow says whether the rule may not start a run at this moment. Moscow is a fixed UTC+3.
func quietNow(r Rule, at time.Time) bool {
	start, end := defQuietStart, defQuietEnd
	if r.Limits.QuietHoursStartMsk != nil {
		start = *r.Limits.QuietHoursStartMsk
	}
	if r.Limits.QuietHoursEndMsk != nil {
		end = *r.Limits.QuietHoursEndMsk
	}
	if start == end {
		return false
	}
	h := (at.UTC().Hour() + 3) % 24
	if start < end {
		return h >= start && h < end
	}
	return h >= start || h < end
}

func (s *Service) markDispatched(ctx context.Context, id, conversation, machine string) error {
	// The conversation exists: the lease of the start is over, and the run is the conversation's from here.
	_, err := s.db.Exec(ctx, `UPDATE automation_runs SET conversation_id = ?, machine_id = ?, lease_until = NULL WHERE id = ?`, nullable(conversation), machine, id)
	return err
}

var errBadToken = errors.New("result token does not match")

// recordResult keeps what a run's conversation reported and moves the run to awaiting_approval. The token must match the
// hash stored when the run was claimed, and the run must still be running.
func (s *Service) recordResult(ctx context.Context, runID, token, summary, bug, mr string) error {
	var hash *string
	var status string
	if err := s.db.QueryRow(ctx, `SELECT result_token_hash, status FROM automation_runs WHERE id = ?`, runID).Scan(&hash, &status); err != nil {
		return err
	}
	if hash == nil || subtle.ConstantTimeCompare([]byte(tokenHash(token)), []byte(*hash)) != 1 {
		return errBadToken
	}
	if status != StatusRunning {
		return errors.New("run is " + status + ", not running")
	}
	_, err := s.db.Exec(ctx, `UPDATE automation_runs SET status = 'awaiting_approval', summary = ?, bug_issue_id = ?, mr_url = ?, finished_at = ?
		WHERE id = ? AND status = 'running'`, summary, nullable(bug), nullable(mr), store.Ms(s.now()), runID)
	return err
}

// Keep the catalog in step with machine-run and script tasks as well as model
// workers. The original rule is authoritative; never write progress into a
// newer revision. Progress does not move the scheduler's updated_at boundary.
func (s *Service) updateRoutineProgress(ctx context.Context, r Rule, set string, args ...any) error {
	rev, err := time.Parse(time.RFC3339Nano, r.UpdatedAt)
	if err != nil {
		return err
	}
	return s.db.TxRetry(ctx, func(tx store.Store) error {
		q := tx.Q()
		res, err := q.Exec(ctx, "UPDATE automation_rules SET "+set+" WHERE id=? AND owner_id=? AND updated_at=?", append(args, r.ID, r.OwnerID, store.Ms(rev))...)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return errRevision
		}
		return syncProgress(ctx, q, r)
	})
}

func syncProgress(ctx context.Context, q store.Q, r Rule) error {
	_, err := q.Exec(ctx, `UPDATE dot_watch_items SET
   routine_state=COALESCE((SELECT state FROM automation_rules WHERE id=? AND owner_id=?),''),
   status=CASE WHEN EXISTS (SELECT 1 FROM automation_rules WHERE id=? AND owner_id=? AND enabled=1) THEN 'active' ELSE 'done' END
   WHERE user_id=? AND kind='routine' AND id=(SELECT item_id FROM dot_routines WHERE rule_id=?)`, r.ID, r.OwnerID, r.ID, r.OwnerID, r.OwnerID, r.ID)
	return err
}
