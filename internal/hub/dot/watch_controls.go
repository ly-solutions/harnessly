package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

const watchPausedExpr = `(
	EXISTS (SELECT 1 FROM dot_expectations w WHERE w.item_id = dot_watch_items.id AND w.paused = 1)
	OR EXISTS (SELECT 1 FROM dot_routines d JOIN automation_rules a ON a.id = d.rule_id
		WHERE d.item_id = dot_watch_items.id AND a.owner_id = dot_watch_items.user_id AND a.enabled = 0)
)`

func (s *Service) setWatchPaused(ctx context.Context, owner, id string, paused bool) (WatchItem, error) {
	on, off := 1, 0
	if paused {
		on, off = 0, 1
	}
	now := store.Ms(s.d.Now())
	if err := s.d.DB.Tx(ctx, func(tx store.Store) error {
		q := tx.Q()
		var kind string
		err := q.QueryRow(ctx, `SELECT kind FROM dot_watch_items WHERE id = ? AND user_id = ? AND status = 'active'
			AND (expires_at = 0 OR expires_at > ?)`, id, owner, now).Scan(&kind)
		if errors.Is(err, sql.ErrNoRows) {
			return httpx.New(404, "not_found", "Ожидание больше недоступно")
		}
		if err != nil {
			return err
		}
		var result sql.Result
		if kind == "routine" {
			reason := ""
			if paused {
				reason = "Поставлена на паузу в Повестке"
			}
			result, err = q.Exec(ctx, `UPDATE automation_rules SET enabled = ?, paused_reason = ?
				WHERE owner_id = ? AND id = (SELECT rule_id FROM dot_routines WHERE item_id = ?)`, on, reason, owner, id)
		} else {
			result, err = q.Exec(ctx, "UPDATE dot_expectations SET paused = ? WHERE item_id = ?", off, id)
		}
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return httpx.New(404, "not_found", "Ожидание больше недоступно")
		}
		return nil
	}); err != nil {
		return WatchItem{}, err
	}
	if !paused {
		s.dispatchAsync()
	}
	return s.GetWatchItem(ctx, owner, id)
}

func (s *Service) activity(ctx context.Context, owner string, active int) string {
	if active == 0 {
		return ""
	}
	var kind, payload string
	if err := s.d.DB.QueryRow(ctx, `SELECT trigger_kind,prompt_context FROM dot_worker_runs
		WHERE user_id = ? AND status = ? ORDER BY started_at DESC LIMIT 1`, owner, RunRunning).Scan(&kind, &payload); err != nil {
		return ""
	}
	switch kind {
	case TriggerScout:
		return "Проверяю подключения…"
	case triggerRoutine:
		return "Выполняю регулярную задачу…"
	case triggerPlanWatch, triggerWatchRepair:
		return "Проверяю фильтр ожидания…"
	case TriggerDelta:
		var event BusDeltaContext
		if json.Unmarshal([]byte(payload), &event) == nil {
			switch event.Source {
			case "youtrack", "mcp:youtrack":
				return "Смотрю YouTrack…"
			case "gitlab", "mcp:gitlab":
				return "Смотрю GitLab…"
			case "posthog", "mcp:posthog":
				return "Смотрю PostHog…"
			case "telegram-account", "telegram-bot":
				return "Смотрю Telegram…"
			}
		}
	}
	return "Проверяю контекст…"
}
