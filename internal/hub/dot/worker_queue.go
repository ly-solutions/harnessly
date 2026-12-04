package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

const maxDeltaBatch = 12

// queuedWorkers closes expired deltas and prioritizes interactive replies and
// triggered expectations ahead of background scans and ordinary changes.
func (s *Service) queuedWorkers(ctx context.Context) ([]WorkerRun, error) {
	now := s.d.Now()
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status=?, skip_reason='stale_delta', finished_at=?
		WHERE status=? AND trigger_kind=? AND created_at<?`,
		RunSkipped, store.Ms(now), RunQueued, TriggerDelta, store.Ms(now.Add(-StaleDeltaAge))); err != nil {
		return nil, err
	}
	rows, err := s.d.DB.Query(ctx, `SELECT id,user_id,trigger_kind,source_kind,safety_mode,dedupe_key,prompt_context,watch_item_id,created_at
		FROM dot_worker_runs WHERE status=?
		ORDER BY CASE
			WHEN trigger_kind=? THEN 0
			WHEN trigger_kind IN (?,?,?,?) OR (trigger_kind=? AND prompt_context LIKE '%"urgent":true%') THEN 1
			WHEN trigger_kind=? THEN 2
			WHEN trigger_kind=? THEN 3
			ELSE 4 END, created_at, id
		LIMIT 60`, RunQueued, TriggerUserReply, TriggerWake, triggerPlanWatch, triggerWatchMatch, triggerWatchRepair,
		TriggerDelta, triggerRoutine, TriggerScout)
	if err != nil {
		return nil, err
	}
	var queued []WorkerRun
	for rows.Next() {
		var r WorkerRun
		if err := rows.Scan(&r.ID, &r.UserID, &r.TriggerKind, &r.SourceKind, &r.SafetyMode, &r.DedupeKey, &r.PromptContext, &r.WatchItemID, &r.CreatedAt); err != nil {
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
func (s *Service) batchQueuedDelta(ctx context.Context, primary WorkerRun, following []WorkerRun) (WorkerRun, error) {
	var event BusDeltaContext
	if json.Unmarshal([]byte(primary.PromptContext), &event) != nil || event.EventID == "" || event.Connection == "" || event.Source == "" || len(event.Batch) >= maxDeltaBatch-1 {
		return primary, nil
	}
	type sibling struct {
		id    string
		event BusDeltaContext
	}
	var matches []sibling
	for _, r := range following {
		if r.TriggerKind != TriggerDelta || r.UserID != primary.UserID || r.SourceKind != primary.SourceKind ||
			r.SafetyMode != primary.SafetyMode || r.WatchItemID != primary.WatchItemID {
			continue
		}
		var other BusDeltaContext
		if json.Unmarshal([]byte(r.PromptContext), &other) != nil || other.EventID == "" || other.Source != event.Source ||
			other.Connection != event.Connection || len(other.Batch) != 0 {
			continue
		}
		matches = append(matches, sibling{r.ID, other})
		if len(event.Batch)+len(matches) >= maxDeltaBatch-1 {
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
	err := s.d.DB.TxRetry(ctx, func(st store.Store) error {
		q := st.Q()
		batch := append([]BusDeltaContext(nil), event.Batch...)
		for _, other := range matches {
			res, err := q.Exec(ctx, `UPDATE dot_worker_runs SET status=?,skip_reason=?,finished_at=? WHERE id=? AND status=?`,
				RunSkipped, "batched:"+primary.ID, store.Ms(s.d.Now()), other.id, RunQueued)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 1 {
				batch = append(batch, other.event)
			}
		}
		if len(batch) == len(event.Batch) {
			return nil
		}
		composite := event
		composite.Batch = batch
		composite.BatchSummary = fmt.Sprintf("Новые события %s · %d", label, len(batch)+1)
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
		primary.PromptContext = string(payload)
		return nil
	})
	return primary, err
}
