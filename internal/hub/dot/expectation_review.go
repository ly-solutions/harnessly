package dot

import (
	"context"
	"encoding/json"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

type watchReview struct {
	Seq     int64  `json:"seq"`
	Count   int64  `json:"count"`
	Request string `json:"request"`
}

func (s *Service) reviewSkippedWatches(ctx context.Context) error {
	if s.d.Bus == nil {
		return nil
	}
	now := s.d.Now().UTC()
	day := now.Format("2006-01-02")
	rows, err := s.d.DB.Query(ctx, `SELECT i.id, i.user_id, w.request, w.skipped_seq, w.skipped_count FROM dot_expectations w
		JOIN dot_watch_items i ON i.id = w.item_id WHERE i.status = ? AND w.skipped_count > 0
		AND w.review_day <> ? AND w.paused = 0 AND w.pending_run = '' ORDER BY w.review_day, i.id LIMIT 40`, StatusActive, day)
	if err != nil {
		return err
	}
	type due struct {
		id, owner string
		watchReview
	}
	var pending []due
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.id, &d.owner, &d.Request, &d.Seq, &d.Count); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, d := range pending {
		if !s.isEnabledForUser(ctx, d.owner) {
			continue
		}
		paused, err := s.IsPaused(ctx, d.owner)
		if err != nil {
			return err
		}
		if paused {
			continue
		}
		ref, _ := json.Marshal(d.watchReview)
		if err := s.d.DB.Tx(ctx, func(tx store.Store) error {
			q := tx.Q()
			r, err := q.Exec(ctx, `UPDATE dot_expectations SET skipped_count = 0, review_day = ?
				WHERE item_id = ? AND review_day <> ? AND skipped_seq = ? AND paused = 0 AND pending_run = ''`,
				day, d.id, day, d.Seq)
			if err != nil {
				return err
			}
			n, err := r.RowsAffected()
			if err != nil || n == 0 {
				return err
			}
			_, err = q.Exec(ctx, `INSERT INTO dot_worker_runs
				(id, user_id, trigger_kind, source_kind, safety_mode, status, prompt_context, watch_item_id, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, newID("dr"), d.owner, triggerWatchReview, SourceExternal,
				SafetyReadOnlyDraft, RunQueued, string(ref), d.id, store.Ms(now))
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}
