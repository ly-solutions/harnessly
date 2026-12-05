package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

const (
	maxDeltaBatch    = 12
	maxStartupDeltas = 1024
)

// queuedWorkers closes expired deltas and prioritizes interactive replies and
// triggered expectations ahead of background scans and ordinary changes.
func (s *Service) queuedWorkers(ctx context.Context) ([]WorkerRun, error) {
	now := s.d.Now()
	if err := s.expireQueuedDeltas(ctx, now); err != nil {
		return nil, err
	}
	rows, err := s.d.DB.Query(ctx, `SELECT id,user_id,trigger_kind,source_kind,safety_mode,dedupe_key,prompt_context,watch_item_id,created_at,machine_id
		FROM dot_worker_runs WHERE status=?
		ORDER BY CASE
			WHEN trigger_kind IN (?,?) THEN 0
			WHEN trigger_kind IN (?,?,?,?) OR (trigger_kind=? AND prompt_context LIKE '%"urgent":true%') THEN 1
			WHEN trigger_kind=? AND prompt_context LIKE '%"type":"chat.message"%' THEN 2
			WHEN trigger_kind=? AND (prompt_context LIKE '%"ext":"issue.%' OR prompt_context LIKE '%"trigger":"issue.assigned"%') THEN 3
			WHEN trigger_kind=? THEN 4
			WHEN trigger_kind=? THEN 5
			ELSE 6 END, created_at, id
		LIMIT 60`, RunQueued, TriggerUserReply, triggerDraftRewrite, TriggerWake, triggerPlanWatch, triggerWatchMatch, triggerWatchRepair,
		TriggerDelta, TriggerDelta, TriggerDelta, triggerRoutine, TriggerScout)
	if err != nil {
		return nil, err
	}
	var queued []WorkerRun
	for rows.Next() {
		var r WorkerRun
		if err := rows.Scan(&r.ID, &r.UserID, &r.TriggerKind, &r.SourceKind, &r.SafetyMode, &r.DedupeKey, &r.PromptContext, &r.WatchItemID, &r.CreatedAt, &r.MachineID); err != nil {
			rows.Close()
			return nil, err
		}
		queued = append(queued, r)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	return s.freshQueuedWorkers(ctx, queued, now)
}

func (s *Service) expireQueuedDeltas(ctx context.Context, now time.Time) error {
	_, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status=?, skip_reason='stale_delta', finished_at=?
        WHERE status=? AND trigger_kind=? AND created_at<?`,
		RunSkipped, store.Ms(now), RunQueued, TriggerDelta, store.Ms(now.Add(-StaleDeltaAge)))
	return err
}

func (s *Service) freshQueuedWorkers(ctx context.Context, queued []WorkerRun, now time.Time) ([]WorkerRun, error) {
	fresh := queued[:0]
	for _, run := range queued {
		if run.TriggerKind == TriggerDelta && deltaAt(run.PromptContext).Before(now.Add(-StaleDeltaAge)) {
			if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status=?, skip_reason='stale_delta', finished_at=?
			    WHERE id=? AND status=?`, RunSkipped, store.Ms(now), run.ID, RunQueued); err != nil {
				return nil, err
			}
			continue
		}
		fresh = append(fresh, run)
	}
	return fresh, nil
}

func deltaAt(raw string) time.Time {
	var v struct {
		At        string `json:"at"`
		UpdatedAt int64  `json:"updatedAt"`
	}
	if json.Unmarshal([]byte(raw), &v) == nil {
		if at, err := time.Parse(time.RFC3339, v.At); err == nil {
			return at
		}
		if v.UpdatedAt > 0 {
			return time.UnixMilli(v.UpdatedAt)
		}
	}
	// A delta without a provider timestamp is bounded by the queue timestamp.
	return time.Unix(1<<40, 0)
}

// batchQueuedDelta retains the original event rows for audit while folding their
// payloads into the oldest queued run for this owner, connection and trust mode.

type deltaGroupKey struct {
	owner, source, connection, trust, safety, watch string
}

func deltaGroup(run WorkerRun, event BusDeltaContext) (deltaGroupKey, bool) {
	return deltaGroupKey{run.UserID, event.Source, event.Connection, run.SourceKind, run.SafetyMode, run.WatchItemID},
		event.EventID != "" && event.Source != "" && event.Connection != "" && event.Facts["trigger"] != "issue.assigned"
}

// compactQueuedDeltas reduces the accumulated queue once when a leader starts.
// Individual rows stay in the journal and point to the surviving run.
func (s *Service) compactQueuedDeltas(ctx context.Context) error {
	now := s.d.Now()
	if err := s.expireQueuedDeltas(ctx, now); err != nil {
		return err
	}
	rows, err := s.d.DB.Query(ctx, `SELECT id,user_id,source_kind,safety_mode,prompt_context,watch_item_id,created_at
        FROM dot_worker_runs WHERE status=? AND trigger_kind=?
        ORDER BY created_at,id LIMIT ?`, RunQueued, TriggerDelta, maxStartupDeltas)
	if err != nil {
		return err
	}
	var queued []WorkerRun
	for rows.Next() {
		run := WorkerRun{TriggerKind: TriggerDelta}
		if err := rows.Scan(&run.ID, &run.UserID, &run.SourceKind, &run.SafetyMode, &run.PromptContext, &run.WatchItemID, &run.CreatedAt); err != nil {
			rows.Close()
			return err
		}
		queued = append(queued, run)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	queued, err = s.freshQueuedWorkers(ctx, queued, now)
	if err != nil {
		return err
	}
	groups := make(map[deltaGroupKey][]WorkerRun)
	for _, run := range queued {
		var event BusDeltaContext
		if json.Unmarshal([]byte(run.PromptContext), &event) != nil {
			continue
		}
		key, ok := deltaGroup(run, event)
		if ok {
			groups[key] = append(groups[key], run)
		}
	}
	for _, runs := range groups {
		if len(runs) > 1 {
			if _, err := s.foldQueuedDeltas(ctx, runs[0], runs[1:], true); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) batchQueuedDelta(ctx context.Context, primary WorkerRun, following []WorkerRun) (WorkerRun, error) {
	return s.foldQueuedDeltas(ctx, primary, following, false)
}

func (s *Service) foldQueuedDeltas(ctx context.Context, primary WorkerRun, following []WorkerRun, compact bool) (WorkerRun, error) {
	var event BusDeltaContext
	if json.Unmarshal([]byte(primary.PromptContext), &event) != nil || !compact && len(event.Batch) >= maxDeltaBatch-1 {
		return primary, nil
	}
	key, ok := deltaGroup(primary, event)
	if !ok {
		return primary, nil
	}
	type sibling struct {
		id    string
		event BusDeltaContext
	}
	var matches []sibling
	for _, r := range following {
		if r.TriggerKind != TriggerDelta || r.UserID != primary.UserID {
			continue
		}
		var other BusDeltaContext
		if json.Unmarshal([]byte(r.PromptContext), &other) != nil || len(other.Batch) != 0 {
			continue
		}
		if otherKey, valid := deltaGroup(r, other); !valid || otherKey != key {
			continue
		}
		matches = append(matches, sibling{r.ID, other})
		if !compact && len(event.Batch)+len(matches) >= maxDeltaBatch-1 {
			break
		}
	}
	if len(matches) == 0 {
		return primary, nil
	}
	label := "в одном подключении"
	if s.d.Sources != nil {
		if conn, err := s.d.Sources.Connection(ctx, event.Connection); err == nil && conn.Owner == primary.UserID {
			label = "в «" + plainScoutLine(conn.Name) + "»"
		}
	}
	var updated string
	err := s.d.DB.TxRetry(ctx, func(st store.Store) error {
		updated = ""
		q := st.Q()
		batch := append([]BusDeltaContext(nil), event.Batch...)
		added := 0
		for _, other := range matches {
			res, err := q.Exec(ctx, `UPDATE dot_worker_runs SET status=?,skip_reason=?,finished_at=? WHERE id=? AND status=?`,
				RunSkipped, "batched:"+primary.ID, store.Ms(s.d.Now()), other.id, RunQueued)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 1 {
				added++
				if len(batch) == maxDeltaBatch-1 {
					batch = batch[1:]
				}
				batch = append(batch, other.event)
			}
		}
		if added == 0 {
			return nil
		}
		composite := event
		composite.Batch = batch
		composite.BatchTotal = max(event.BatchTotal, len(event.Batch)+1) + added
		composite.BatchSummary = fmt.Sprintf("Новые события %s · %d", label, composite.BatchTotal)
		payload, err := json.Marshal(composite)
		if err != nil {
			return err
		}
		res, err := q.Exec(ctx, `UPDATE dot_worker_runs SET prompt_context=? WHERE id=? AND status=? AND prompt_context=?`,
			string(payload), primary.ID, RunQueued, primary.PromptContext)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return store.ErrConflict
		}
		updated = string(payload)
		return nil
	})
	if err == nil && updated != "" {
		primary.PromptContext = updated
	}
	return primary, err
}
