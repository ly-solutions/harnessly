package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func acceptedAs(v FilterVerdict) string {
	if !v.Passed {
		return ""
	}
	if v.Error != "" || v.unjudgedReason() != "" {
		return "fail_open"
	}
	return "passed"
}

// A provider may attach the standard header to its typed error. Never infer a
// reset from arbitrary timestamps in report text.
func retryAfter(raw string, now time.Time) time.Duration {
	i := strings.Index(strings.ToLower(raw), "retry-after:")
	if i < 0 {
		return 0
	}
	v, _, _ := strings.Cut(strings.TrimSpace(raw[i+len("retry-after:"):]), "\n")
	v = strings.TrimSpace(v)
	if n, err := strconv.ParseUint(v, 10, 32); err == nil {
		return time.Duration(n) * time.Second
	}
	if at, err := http.ParseTime(v); err == nil {
		return max(0, at.Sub(now))
	}
	return 0
}

// Only a read-only event, or one batch of them, without an accepted report may be retried.
// A timeout from start is not proof the machine did not receive the request.
// The hub itself links an event to its case before the worker starts (linkCaseEvent: a dot_case_events row not yet
// applied, and a history line of the kind "event"); that is not something the worker did, and counting it as such left
// every failed run about a known case in attention without a second try.
func (s *Service) deferAccepted(ctx context.Context, r WorkerRun, hash, code string, minimum time.Duration) (bool, error) {
	handled := false
	err := s.d.DB.TxRetry(ctx, func(tx store.Store) error {
		q := tx.Q()
		var accepted, pc, safety string
		var retries, effects int
		if err := q.QueryRow(ctx, `SELECT COALESCE(accepted_as,''),prompt_context,safety_mode,COALESCE(retry_count,0),CASE WHEN report_outcome<>'' OR EXISTS (SELECT 1 FROM dot_case_events c WHERE c.user_id=r.user_id AND c.run_id=r.id AND c.applied_at<>0) OR EXISTS(SELECT 1 FROM dot_case_log l WHERE l.user_id=r.user_id AND l.run_id=r.id AND l.kind<>'event') OR EXISTS (SELECT 1 FROM dot_messages m WHERE m.user_id=r.user_id AND (m.id='dm_'||r.id OR (r.conversation_id<>'' AND m.worker_chat_id=r.conversation_id AND m.worker_machine_id=r.machine_id))) THEN 1 ELSE 0 END FROM dot_worker_runs r WHERE id=?`, r.ID).Scan(&accepted, &pc, &safety, &retries, &effects); err != nil {
			return err
		}
		handled = accepted != ""
		if !handled {
			return nil
		}
		var e BusDeltaContext
		state := "attention"
		var due int64
		now := s.d.Now()
		if json.Unmarshal([]byte(pc), &e) == nil && e.EventID != "" && safety == SafetyReadOnlyDraft && e.Joined == "" && retries < 2 && effects == 0 {
			state = "retry_wait"
			delay := time.Minute << retries
			if code == "timeout" || code == "machine_timeout" {
				delay = WorkerTimeout
			}
			due = now.Add(max(minimum, delay+time.Duration(rand.Int64N(int64(delay/4))))).UnixMilli()
		}
		res, err := q.Exec(ctx, `UPDATE dot_worker_runs SET status=?,error=?,recover_at=?,retry_count=?,finished_at=?,result_token_hash='' WHERE id=? AND status='running' AND result_token_hash=?`, state, code, due, retries+1, now.UnixMilli(), r.ID, hash)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		return recordWorkerTimeout(ctx, q, r.ID, hash, code, now.UnixMilli())
	})
	return handled, err
}

// A wake is also used for ordinary alarms. Only watcher-created agent jobs and
// claimed routine slots are eligible, never an arbitrary wake or delta.
func scopedRun(r WorkerRun) bool {
	return r.TriggerKind == triggerRoutine || r.TriggerKind == TriggerWake && strings.HasPrefix(r.DedupeKey, "watcher:")
}

func isScopedPreflightCode(code string) bool {
	switch code {
	case "no_login", "model_unavailable", "quota", "rate_limit", "busy", "provider_off", "source_unavailable":
		return true
	}
	return false
}

// Called exclusively by the start RPC's typed negative acknowledgement (or a
// pre-dispatch failure before Links.Do), never by HandleReport. An absent
// conversation ID on its own proves nothing.
func (s *Service) retryScopedPreflight(ctx context.Context, r WorkerRun, hash, code string) (bool, error) {
	if !scopedRun(r) || !isScopedPreflightCode(code) {
		return false, nil
	}
	return s.transitionScoped(ctx, r, RunRunning, hash, code, 0, true, true, nil)
}

// The reaper holds only a partial WorkerRun. Decide using the persisted safety
// envelope and claim the exact lease in the same transaction. A provider error
// (including no_login) is not evidence that a full-access worker did nothing.
func (s *Service) scopedFailure(ctx context.Context, r WorkerRun, status, hash, code string, minimum time.Duration, retry bool) (bool, error) {
	return s.transitionScoped(ctx, r, status, hash, code, minimum, retry, false, nil)
}

func (s *Service) transitionScoped(ctx context.Context, r WorkerRun, status, hash, code string, minimum time.Duration, retry, negativeStartAck bool, digest *RoutineStart) (bool, error) {
	if r.TriggerKind != triggerRoutine && r.TriggerKind != TriggerWake {
		return false, nil
	}
	var handled bool
	err := s.d.DB.TxRetry(ctx, func(tx store.Store) error {
		q := tx.Q()
		var dbRun WorkerRun
		var retries int
		if err := q.QueryRow(ctx, `SELECT trigger_kind,dedupe_key,safety_mode,conversation_id,COALESCE(retry_count,0) FROM dot_worker_runs WHERE id=? AND user_id=?`, r.ID, r.UserID).Scan(&dbRun.TriggerKind, &dbRun.DedupeKey, &dbRun.SafetyMode, &dbRun.ConversationID, &retries); err != nil {
			return err
		}
		handled = scopedRun(dbRun)
		if !handled {
			return nil
		}
		state, step, reason := "attention", "effect_unconfirmed", "effect_unconfirmed"
		now := s.d.Now()
		var due int64
		beforeStart := status == RunQueued || negativeStartAck && dbRun.ConversationID == ""
		if beforeStart || dbRun.SafetyMode == SafetyReadOnlyDraft {
			step = "read_interrupted"
			if beforeStart {
				step = "not_dispatched"
			} else if code == "report_rejected" {
				step = "report_rejected"
			}
			reason = "worker_failed"
			if workerRetryCode(code) == code && code != "" || code == "report_rejected" || code == "no_ready_machine" || code == "busy" || code == "provider_off" || code == "start_failed" {
				reason = code
			}
			if (retry || status == RunQueued && code == "no_ready_machine") && retries < 2 {
				state = "retry_wait"
				due = now.Add(max(minimum, time.Minute<<retries)).UnixMilli()
				if beforeStart && negativeStartAck && (isRouteError(code) || code == "provider_off") {
					due = now.UnixMilli()
				}
			}
		}
		res, err := q.Exec(ctx, `UPDATE dot_worker_runs SET status=?,error=?,recovery_checkpoint=?,retry_count=?,recover_at=?,finished_at=?,result_token_hash='' WHERE id=? AND user_id=? AND status=? AND result_token_hash=? AND conversation_id=?`, state, reason, step, retries+1, due, now.UnixMilli(), r.ID, r.UserID, status, hash, dbRun.ConversationID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		if digest != nil && step == "report_rejected" && dbRun.TriggerKind == triggerRoutine {
			// The lease above must match before changing either the next brief
			// or the terminal reason. A late report cannot amend another attempt.
			if state == "retry_wait" {
				raw, err := json.Marshal(digest)
				if err != nil {
					return err
				}
				if _, err = q.Exec(ctx, "UPDATE dot_worker_runs SET prompt_context=? WHERE id=? AND user_id=?", string(raw), r.ID, r.UserID); err != nil {
					return err
				}
			} else if state == "attention" {
				if _, err = q.Exec(ctx, "UPDATE automation_runs SET error_code=?,error_hint=? WHERE id=? AND dot_worker_id=? AND status='running' AND rule_id IN (SELECT id FROM automation_rules WHERE owner_id=?)", reason, strings.TrimPrefix(digest.DigestFeedback, "Исправь ошибки предыдущей сводки. "), digest.RunID, r.ID, r.UserID); err != nil {
					return err
				}
			}
		}
		if state == "attention" && dbRun.TriggerKind == triggerRoutine {
			// Close only this slot; never submit an invented result, state or artifact.
			if _, err = q.Exec(ctx, `UPDATE automation_runs SET status='failed',error=?,finished_at=? WHERE dot_worker_id=? AND status='running' AND rule_id IN (SELECT id FROM automation_rules WHERE owner_id=?)`, reason, now.UnixMilli(), r.ID, r.UserID); err != nil {
				return err
			}
		}
		if step == "effect_unconfirmed" { // Only the transaction that closed the lease posts the signal.
			if _, err := s.appendMessage(ctx, q, Message{ID: "dm_attention_" + r.ID, UserID: r.UserID, Role: RoleDot, WatchItemID: r.WatchItemID, Importance: 3, Body: "Не могу подтвердить, выполнилось ли внешнее действие. Запуск остановлен без повтора. Проверьте результат у получателя."}); err != nil {
				return err
			}
		}
		return recordWorkerTimeout(ctx, q, r.ID, hash, code, now.UnixMilli())
	})
	return handled, err
}

// Render only fixed hub observations, not the failed chat, its tools, or error text.
func (s *Service) scopedHandoff(ctx context.Context, r WorkerRun) (string, error) {
	if !scopedRun(r) {
		return "", nil
	}
	if r.RecoverAt == 0 {
		return s.previousScopedHint(ctx, r)
	}
	var step string
	if err := s.d.DB.QueryRow(ctx, `SELECT COALESCE(recovery_checkpoint,'') FROM dot_worker_runs WHERE id=? AND user_id=?`, r.ID, r.UserID).Scan(&step); err != nil {
		return "", err
	}
	prefix := "\nХаб сохранил тот же запуск: "
	if r.TriggerKind == triggerRoutine {
		prefix += "слот регулярной задачи уже занят. "
	} else {
		prefix += "условие наблюдателя уже сработало. "
	}
	switch step {
	case "slot_claimed", "watcher_fired", "not_dispatched":
		return prefix + "Продолжи исходное поручение с прежними ограничениями.", nil
	case "read_interrupted", "report_rejected":
		if r.SafetyMode != SafetyReadOnlyDraft {
			return "", errors.New("scoped recovery requires read-only mode")
		}
		if step == "report_rejected" {
			prefix += "Хаб уже проверил предыдущий отчёт и отклонил его формат. "
		}
		return prefix + "Подтверждённого отчёта нет. Перепроверь источник и подготовь отчёт только для чтения; не повторяй внешних действий.", nil
	default:
		return "", errors.New("unrecognized recovery checkpoint")
	}
}

// Called only after the validated report has been successfully applied. This
// receipt is inert; the review query independently joins it to durable evidence.
func (s *Service) recordScopedEvidence(ctx context.Context, r WorkerRun, m *Message) error {
	if !scopedRun(r) || r.RecoverAt == 0 {
		return nil
	}
	var evidence string
	if r.TriggerKind == triggerRoutine {
		var start RoutineStart
		if json.Unmarshal([]byte(r.PromptContext), &start) != nil || start.RunID == "" {
			return nil
		}
		// An agent saying "ok" is not a verification. Require the hub's
		// persisted, passing routine checks; their labels/output never travel.
		var raw string
		err := s.d.DB.QueryRow(ctx, `SELECT COALESCE(a.result,'') FROM automation_runs a JOIN automation_rules ar ON ar.id=a.rule_id WHERE a.id=? AND ar.id=? AND a.dot_worker_id=? AND ar.owner_id=? AND a.status='done' AND a.outcome='ok'`, start.RunID, start.RuleID, r.ID, r.UserID).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var proof struct {
			Checks []struct {
				OK bool `json:"ok"`
			} `json:"checks"`
		}
		if json.Unmarshal([]byte(raw), &proof) != nil || len(proof.Checks) == 0 {
			return nil
		}
		for _, check := range proof.Checks {
			if !check.OK {
				return nil
			}
		}
		evidence = "routine:" + start.RunID
	} else if m != nil && m.UserID == r.UserID && m.WatchItemID == r.WatchItemID && m.ID != "" {
		evidence = "card:" + m.ID
	} else {
		return nil
	}
	_, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET report_outcome=? WHERE id=? AND user_id=? AND status='done' AND COALESCE(report_outcome,'')='' AND (recovery_checkpoint='not_dispatched' OR (safety_mode='read_only_draft' AND recovery_checkpoint IN ('read_interrupted','report_rejected')))`, evidence, r.ID, r.UserID)
	return err
}

// ScopedRecoveryCandidate returns review material for one owner's exact run.
// This has no execution or policy side effects and exposes no worker text.
type RecoveryCandidate struct{ Kind, Checkpoint, Evidence string }

const verifiedScopedResult = `r.status='done' AND r.recover_at>0 AND (r.recovery_checkpoint='not_dispatched' OR (r.safety_mode='read_only_draft' AND r.recovery_checkpoint IN ('read_interrupted','report_rejected'))) AND (
 (r.trigger_kind='watch_routine' AND EXISTS (SELECT 1 FROM automation_runs a JOIN automation_rules ar ON ar.id=a.rule_id
 WHERE a.dot_worker_id=r.id AND ar.owner_id=r.user_id AND a.status='done' AND a.outcome='ok' AND r.report_outcome='routine:'||a.id)) OR
 (r.trigger_kind='wake' AND r.dedupe_key LIKE 'watcher:%' AND EXISTS (SELECT 1 FROM dot_messages m
 WHERE m.user_id=r.user_id AND r.report_outcome='card:'||m.id AND m.watch_item_id=r.watch_item_id AND r.conversation_id<>''
 AND m.worker_chat_id=r.conversation_id AND m.worker_machine_id=r.machine_id)))`

// Look back only at this owner's prior completed runs of the exact item. A
// case may own several watchers: match the watcher identity as well, literally
// (not LIKE). No receipt, prompt, report or rule text is put in the new chat.
func (s *Service) previousScopedHint(ctx context.Context, r WorkerRun) (string, error) {
	if r.WatchItemID == "" || r.CreatedAt <= 0 {
		return "", nil
	}
	prefix := ""
	if r.TriggerKind == TriggerWake {
		id, _, ok := strings.Cut(strings.TrimPrefix(r.DedupeKey, "watcher:"), ":")
		if !ok || id == "" {
			return "", nil
		}
		prefix = "watcher:" + id + ":"
	}
	var step string
	err := s.d.DB.QueryRow(ctx, `SELECT r.recovery_checkpoint FROM (
 SELECT id,user_id,trigger_kind,dedupe_key,watch_item_id,recovery_checkpoint,report_outcome,status,recover_at,safety_mode,conversation_id,machine_id,finished_at FROM dot_worker_runs
 WHERE user_id=? AND trigger_kind=? AND watch_item_id=? AND id<>? AND finished_at<=? AND report_outcome IS NOT NULL AND substr(dedupe_key,1,length(?))=? ORDER BY finished_at DESC,id DESC LIMIT 8
 ) r WHERE `+verifiedScopedResult+` ORDER BY r.finished_at DESC,r.id DESC LIMIT 1`, r.UserID, r.TriggerKind, r.WatchItemID, r.ID, r.CreatedAt, prefix, prefix).Scan(&step)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var lesson string
	switch step {
	case "not_dispatched":
		lesson = "после подтверждённого отказа до старта удалось завершить тот же запуск"
	case "report_rejected":
		lesson = "после отклонения отчёта удалось подготовить проверенный отчёт без повтора внешнего действия"
	case "read_interrupted":
		lesson = "после прерванного чтения удалось перепроверить источник и завершить отчёт"
	default:
		return "", nil
	}
	return "\nОпыт предыдущего запуска этой же задачи: " + lesson + ". Это не подтверждение текущего результата и не разрешение на действие.", nil
}

// The feed mutation and its receipt (and any assigned next stage) cannot be
// separated by a crash. Losing the response after commit requires no replay.
func (s *Service) commitRecoveryCard(ctx context.Context, r WorkerRun, m Message, rewrite bool) (*Message, error) {
	floor := s.WorkStepFloorForUser(ctx, r.UserID)
	err := s.d.DB.TxRetry(ctx, func(tx store.Store) error {
		q := tx.Q()
		if rewrite {
			if err := rewriteSorted(ctx, q, m); err != nil {
				return err
			}
		} else {
			var err error
			m, err = s.appendMessage(ctx, q, m)
			if err != nil {
				return err
			}
		}
		if err := s.queueWorkStep(ctx, r, q, m, floor); err != nil {
			return err
		}
		return s.finishCardReceipt(ctx, q, r, "card:"+m.ID)
	})
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (s *Service) finishCardReceipt(ctx context.Context, q store.Q, r WorkerRun, outcome string) error {
	res, err := q.Exec(ctx, `UPDATE dot_worker_runs SET status='done',report_outcome=?,finished_at=? WHERE id=? AND status='applying'`, outcome, s.d.Now().UnixMilli(), r.ID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("report lease closed")
	}
	return nil
}

func (s *Service) wakeRecovery(ctx context.Context) error {
	now := s.d.Now().UnixMilli()
	// Never repeat partially applied reports. The normal card, its work obligation
	// and acknowledgement commit together; other interrupted effects need review.
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status='attention',error='report_effect_unconfirmed' WHERE status='applying' AND timeout_at<=?`, now); err != nil {
		return err
	}
	// One due item per dispatch, and at most one recovery in flight per owner.
	_, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status='queued', started_at=0,timeout_at=0,finished_at=0,conversation_id='' WHERE status IN ('wait_route','retry_wait') AND id=(SELECT w.id FROM dot_worker_runs w WHERE w.status IN ('wait_route','retry_wait') AND w.recover_at<=? AND (`+explicitSQL("w.")+` OR NOT EXISTS(SELECT 1 FROM dot_settings p WHERE p.user_id=w.user_id AND p.paused<>0)) AND NOT EXISTS (SELECT 1 FROM dot_worker_runs active WHERE active.user_id=w.user_id AND active.status IN ('queued','running','applying') AND active.recover_at>0) ORDER BY w.recover_at,w.created_at,w.id LIMIT 1)`, now)
	return err
}

// ReconcileRecovery is read-only unless one exact, eligible run ID is named.
// The interval selects obligations, not evidence: later reports are included.
type RecoveryItem struct {
	Run, Event, Stage, Accepted, State, Reason, Machine string
	Created, Finished, Next                             int64
	Eligible                                            bool
}
type RecoveryBalance struct {
	Items                                   []RecoveryItem
	Unverified                              []RecoveryItem
	Completed, Pending, Attention           int
	OldestPending, LastReport, NextRecovery int64
}

func ReconcileRecovery(ctx context.Context, db *store.DB, owner string, from, until time.Time, apply string) (RecoveryBalance, error) {
	var out RecoveryBalance
	if owner == "" || !from.Before(until) {
		return out, errors.New("owner and a non-empty interval required")
	}
	type row struct {
		RecoveryItem
		e struct {
			EventID               string `json:"eventId"`
			Stage, Sorted, Joined string
			BatchTotal            int `json:"batchTotal"`
			Batch                 []struct {
				EventID string `json:"eventId"`
			}
		}
		key, safe, skip, chat, watch, outcome string
		effects, attempts, card               int
		started                               int64
	}
	err := db.TxRetry(ctx, func(tx store.Store) error {
		out = RecoveryBalance{}
		q := tx.Q()
		// A pre-deploy dry run must not migrate the database. Only the new
		// receipts are absent on the previous schema; unknown stays unknown.
		var migrated int
		if err := q.QueryRow(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version=141`).Scan(&migrated); err != nil {
			return err
		}
		receipt, due := "COALESCE(r.accepted_as,''),COALESCE(r.report_outcome,'')", "COALESCE(r.recover_at,0)"
		if migrated == 0 {
			if apply != "" {
				return errors.New("apply requires the recovery migration")
			}
			receipt, due = "'',''", "0"
		}
		rows, err := q.Query(ctx, `WITH chats AS (
          SELECT conversation_id,COUNT(*) AS n FROM dot_worker_runs WHERE user_id=? AND conversation_id<>'' GROUP BY conversation_id
        ), cards AS (
          SELECT DISTINCT worker_machine_id,worker_chat_id FROM dot_messages WHERE user_id=? AND worker_chat_id<>''
        ), effects AS (
          SELECT run_id FROM dot_case_events WHERE user_id=? UNION SELECT run_id FROM dot_case_log WHERE user_id=?
        ) SELECT r.id,r.dedupe_key,r.prompt_context,r.safety_mode,r.skip_reason,r.conversation_id,r.watch_item_id,`+receipt+`,r.status,r.error,r.created_at,r.started_at,r.finished_at,`+due+`,r.machine_id,COALESCE(r.retry_count,0),COALESCE(r.filter_verdict,''),
          CASE WHEN e.run_id IS NOT NULL OR c.worker_chat_id IS NOT NULL OR m.id IS NOT NULL THEN 1 ELSE 0 END,
          CASE WHEN h.n=1 AND c.worker_chat_id IS NOT NULL THEN 1 ELSE 0 END
          FROM dot_worker_runs r LEFT JOIN effects e ON e.run_id=r.id LEFT JOIN chats h ON h.conversation_id=r.conversation_id
          LEFT JOIN cards c ON c.worker_chat_id=r.conversation_id AND c.worker_machine_id=r.machine_id
          LEFT JOIN dot_messages m ON m.id='dm_'||r.id AND m.user_id=r.user_id
          WHERE r.user_id=? AND r.trigger_kind=? ORDER BY r.created_at,r.id`, owner, owner, owner, owner, owner, TriggerDelta)
		if err != nil {
			return err
		}
		defer rows.Close()
		var all []row
		byEvent := map[string][]int{}
		byKey := map[string][]int{}
		batches := map[string]bool{}
		for rows.Next() {
			var r row
			var pc, v string
			if err := rows.Scan(&r.Run, &r.key, &pc, &r.safe, &r.skip, &r.chat, &r.watch, &r.Accepted, &r.outcome, &r.State, &r.Reason, &r.Created, &r.started, &r.Finished, &r.Next, &r.Machine, &r.attempts, &v, &r.effects, &r.card); err != nil {
				return err
			}
			_ = json.Unmarshal([]byte(pc), &r.e)
			r.Stage = r.e.Stage
			if r.Stage == "" {
				r.Stage = "sort"
			}
			r.Event = r.e.EventID
			if r.Accepted == "" {
				var fv FilterVerdict
				if json.Unmarshal([]byte(v), &fv) == nil {
					r.Accepted = acceptedAs(fv)
				}
				if r.Stage == "work" && r.e.Sorted != "" {
					r.Accepted = "work"
				}
			}
			if r.State == RunDone && r.outcome == "" && r.card == 1 && r.e.Joined == "" {
				r.outcome = "card_observed"
			}
			idx := len(all)
			k := r.Stage + "\x00" + r.Event
			byEvent[k] = append(byEvent[k], idx)
			byKey[r.key] = append(byKey[r.key], idx)
			for _, b := range r.e.Batch {
				batches[r.Stage+"\x00"+b.EventID] = true
			}
			if strings.HasPrefix(r.skip, "batched:") {
				batches[k] = true
			}
			all = append(all, r)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		seen := map[string]bool{}
		applied := false
		for _, r := range all {
			if r.Accepted == "" && r.Created >= from.UnixMilli() && r.Created < until.UnixMilli() && r.skip != filterSkipReason && (r.State == RunFailed || r.State == RunDone || strings.HasPrefix(r.skip, "batched:")) {
				r.Reason = "no_proof_of_filter_pass"
				out.Unverified = append(out.Unverified, r.RecoveryItem)
			}
			if r.Accepted == "" || r.Created < from.UnixMilli() || r.Created >= until.UnixMilli() {
				continue
			}
			k := r.Stage + "\x00" + r.Event
			if r.Event == "" {
				k = r.Run
			}
			if seen[k] {
				continue
			}
			seen[k] = true
			multiple := len(byEvent[k]) > 1 || len(byKey[r.key]) > 1
			batch := batches[k] || len(r.e.Batch) > 0 || r.e.BatchTotal > 0
			// An explicit successful single-event report settles earlier attempts at the same stage.
			for _, i := range byEvent[k] {
				v := all[i]
				if v.State == RunDone && v.outcome != "" && len(v.e.Batch) == 0 && v.e.BatchTotal == 0 {
					r = v
					batch = false
					break
				}
			}
			switch {
			case r.State == RunDone && r.outcome != "" && !batch:
				r.State = "completed"
				r.Reason = r.outcome
				out.LastReport = max(out.LastReport, r.Finished)
			case r.Event == "" || batch || multiple || r.e.Joined != "" && r.State != RunRunning:
				r.State = "attention"
				r.Reason = "ambiguous_identity_or_batch"
			case r.State == RunSkipped && strings.HasPrefix(r.skip, "case_") && r.effects > 0:
				r.State = "completed"
				r.Reason = r.skip
			case r.State == RunQueued || r.State == RunRunning || r.State == "retry_wait" || r.State == "wait_route" || r.State == "applying":
			default:
				r.Eligible = ((r.State == RunFailed && r.Reason == "no_ready_machine") || (r.State == RunSkipped && r.skip == "stale_delta")) && r.safe == SafetyReadOnlyDraft && r.Stage == "sort" && r.started == 0 && r.chat == "" && r.Machine == "" && r.watch == "" && r.effects == 0 && r.attempts == 0 && r.key != ""
				if r.Eligible {
					var evidence int
					if err := q.QueryRow(ctx, `SELECT COUNT(*) FROM dot_case_events WHERE user_id=? AND event_ref=?`, owner, r.Event).Scan(&evidence); err != nil {
						return err
					}
					r.Eligible = evidence == 0
				}
				if r.Reason == "" && r.skip != "" {
					r.Reason = r.skip
				}
				if r.Reason == "" {
					r.Reason = "no_proven_outcome"
				}
				r.State = "attention"
			}
			if r.Run == apply && r.Eligible {
				res, err := q.Exec(ctx, `UPDATE dot_worker_runs SET accepted_as=?,status='retry_wait',recover_at=?,error='operator_recovery' WHERE id=? AND user_id=? AND ((status='failed' AND error='no_ready_machine') OR (status='skipped' AND skip_reason='stale_delta')) AND started_at=0 AND result_token_hash='' AND COALESCE(retry_count,0)=0`, r.Accepted, time.Now().UnixMilli(), r.Run, owner)
				if err != nil {
					return err
				}
				n, err := res.RowsAffected()
				if err != nil {
					return err
				}
				applied = n == 1
				if applied {
					r.Next = time.Now().UnixMilli()
					r.State = "retry_wait"
					r.Eligible = false
					r.Reason = "operator_recovery"
				}
			}
			switch r.State {
			case "completed":
				out.Completed++
			case "attention":
				out.Attention++
			default:
				out.Pending++
				if out.OldestPending == 0 || r.Created < out.OldestPending {
					out.OldestPending = r.Created
				}
				if (r.State == "wait_route" || r.State == "retry_wait") && (out.NextRecovery == 0 || r.Next < out.NextRecovery) {
					out.NextRecovery = r.Next
				}
			}
			out.Items = append(out.Items, r.RecoveryItem)
		}
		if apply != "" && !applied {
			return fmt.Errorf("run not eligible for recovery")
		}
		return nil
	})
	return out, err
}

// Record one warning on growth without progress, not one warning per event or
// server tick. The latch survives leadership changes and resets on progress.
func (s *Service) observeRecovery(ctx context.Context) error {
	now := s.d.Now().UnixMilli()
	last := s.recoverySweep.Load()
	if last != 0 && now-last < time.Minute.Milliseconds() || !s.recoverySweep.CompareAndSwap(last, now) {
		return nil
	}
	// Query only pending/attention rows via partial index instead of seq-scanning the whole table,
	// then fetch each active user's latest reported timestamp with a single index lookup.
	rows, err := s.d.DB.Query(ctx, `SELECT user_id, COUNT(*) FROM dot_worker_runs
		WHERE accepted_as<>'' AND status NOT IN ('done','skipped') GROUP BY user_id`)
	if err != nil {
		return err
	}
	type sample struct {
		user      string
		n, report int64
	}
	byUser := map[string]*sample{}
	for rows.Next() {
		var u string
		var n int64
		if err := rows.Scan(&u, &n); err != nil {
			rows.Close()
			return err
		}
		byUser[u] = &sample{user: u, n: n}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	// Also clear users whose backlog just drained to zero.
	srows, err := s.d.DB.Query(ctx, `SELECT user_id FROM dot_settings WHERE COALESCE(recovery_count,0)>0 OR COALESCE(recovery_alert,0)>0`)
	if err == nil {
		for srows.Next() {
			var u string
			if srows.Scan(&u) == nil {
				if _, ok := byUser[u]; !ok {
					byUser[u] = &sample{user: u, n: 0}
				}
			}
		}
		_ = srows.Close()
	}
	samples := make([]sample, 0, len(byUser))
	for _, v := range byUser {
		_ = s.d.DB.QueryRow(ctx, `SELECT COALESCE(finished_at, 0) FROM dot_worker_runs
			WHERE user_id=? AND status='done' AND accepted_as<>'' AND report_outcome<>''
			ORDER BY finished_at DESC LIMIT 1`, v.user).Scan(&v.report)
		samples = append(samples, *v)
	}
	for _, v := range samples {
		signal := false
		err := s.d.DB.TxRetry(ctx, func(tx store.Store) error {
			q := tx.Q()
			signal = false
			_, err := q.Exec(ctx, `INSERT INTO dot_settings(user_id,updated_at) VALUES(?,?) ON CONFLICT DO NOTHING`, v.user, now)
			if err != nil {
				return err
			}
			var prev, success, latch int64
			if err := q.QueryRow(ctx, `SELECT COALESCE(recovery_count,0),COALESCE(recovery_last_report,0),COALESCE(recovery_alert,0) FROM dot_settings WHERE user_id=?`, v.user).Scan(&prev, &success, &latch); err != nil {
				return err
			}
			next := latch
			if v.n == 0 || v.report != success {
				next = 0
			} else if prev > 0 && v.n > prev {
				next = 1
			}
			if next == latch && prev == v.n && success == v.report {
				return nil
			}
			res, err := q.Exec(ctx, `UPDATE dot_settings SET recovery_count=?,recovery_last_report=?,recovery_alert=? WHERE user_id=? AND COALESCE(recovery_count,0)=? AND COALESCE(recovery_last_report,0)=? AND COALESCE(recovery_alert,0)=?`, v.n, v.report, next, v.user, prev, success, latch)
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			signal = n == 1 && next == 1 && latch == 0
			return nil
		})
		if err != nil {
			return err
		}
		if signal {
			s.d.Log.Warn("dot postfilter backlog growing without reports", "user", v.user, "backlog", v.n, "last_report", v.report)
		}
	}
	return nil
}
