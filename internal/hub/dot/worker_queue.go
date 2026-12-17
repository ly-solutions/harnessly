package dot

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// queuedWorkers closes expired deltas and prioritizes interactive replies and
// triggered expectations ahead of background scans and ordinary changes.
func (s *Service) queuedWorkers(ctx context.Context) ([]WorkerRun, error) {
	now := s.d.Now()
	if err := s.expireQueuedDeltas(ctx, now); err != nil {
		return nil, err
	}
	rows, err := s.d.DB.Query(ctx, `SELECT id,user_id,trigger_kind,source_kind,safety_mode,dedupe_key,prompt_context,watch_item_id,created_at,machine_id,COALESCE(error,''),COALESCE(recover_at,0)
		FROM dot_worker_runs r WHERE status=? AND (`+explicitSQL("r.")+` OR NOT EXISTS(SELECT 1 FROM dot_settings p WHERE p.user_id=r.user_id AND p.paused<>0)) AND COALESCE(filter_verdict,'') NOT LIKE '{"parked":%' AND COALESCE(filter_verdict,'') NOT LIKE '{"orbatch":%'
		ORDER BY CASE
			WHEN trigger_kind IN (?,?) THEN 0
			WHEN recover_at>0 THEN 1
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
		if err := rows.Scan(&r.ID, &r.UserID, &r.TriggerKind, &r.SourceKind, &r.SafetyMode, &r.DedupeKey, &r.PromptContext, &r.WatchItemID, &r.CreatedAt, &r.MachineID, &r.Error, &r.RecoverAt); err != nil {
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
        WHERE status=? AND trigger_kind=? AND COALESCE(accepted_as,'')='' AND created_at<?`,
		RunSkipped, store.Ms(now), RunQueued, TriggerDelta, store.Ms(now.Add(-StaleDeltaAge)))
	return err
}

func (s *Service) freshQueuedWorkers(ctx context.Context, queued []WorkerRun, now time.Time) ([]WorkerRun, error) {
	fresh := queued[:0]
	for _, run := range queued {
		if run.TriggerKind == TriggerDelta && deltaAt(run.PromptContext).Before(now.Add(-StaleDeltaAge)) {
			if res, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status=?, skip_reason='stale_delta', finished_at=?
			    WHERE id=? AND status=? AND COALESCE(accepted_as,'')=''`, RunSkipped, store.Ms(now), run.ID, RunQueued); err != nil {
				return nil, err
			} else if n, _ := res.RowsAffected(); n > 0 {
				continue
			}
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

// joinKey is what events share to be looked at together: the chat or thread of a message, else the item an
// event is about (its ext). Never a window of time: two events of one connection about different things stay apart.
func joinKey(e BusDeltaContext) string {
	key := localSubjectKey(e)
	if key == "" || e.Type != "chat.message" {
		return key
	}
	// Equal room numbers in different accounts do not share context.
	// Encode a tuple so a delimiter in an opaque id cannot change its scope.
	raw, _ := json.Marshal([4]string{e.Source, e.Connection, e.MachineID, key})
	return string(raw)
}

func localSubjectKey(e BusDeltaContext) string {
	if t := strings.TrimSpace(e.Thread); t != "" {
		return "thread:" + t
	}
	if x := strings.TrimSpace(e.Ext); x != "" {
		return "ext:" + x
	}
	return ""
}
