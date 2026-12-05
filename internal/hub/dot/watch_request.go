package dot

import (
	"context"
	"database/sql"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func isWatchRequest(run WorkerRun) bool {
	return run.TriggerKind == TriggerUserReply && strings.HasPrefix(run.PromptContext, customWatchMarker)
}

// watchRequestRoutines are the routines Metis made while answering a card item: the answer gets a button for each,
// so the person changes the schedule in the routine itself instead of asking again.
func (s *Service) watchRequestRoutines(ctx context.Context, run WorkerRun) []ActionButton {
	var created int64
	if err := s.d.DB.QueryRow(ctx, "SELECT created_at FROM dot_worker_runs WHERE id=? AND user_id=?", run.ID, run.UserID).Scan(&created); err != nil {
		return nil
	}
	rows, err := s.d.DB.Query(ctx, `SELECT id, name FROM automation_rules WHERE owner_id=? AND created_at>=?
		AND routine IS NOT NULL AND routine<>'' ORDER BY created_at, id LIMIT 4`, run.UserID, created)
	if err != nil {
		return nil
	}
	defer rows.Close()
	type rule struct{ id, name string }
	var rules []rule
	for rows.Next() {
		var r rule
		if rows.Scan(&r.id, &r.name) != nil {
			return nil
		}
		rules = append(rules, r)
	}
	var out []ActionButton
	for _, r := range rules {
		label := "Изменить расписание"
		if len(rules) > 1 {
			label += " · " + clip(r.name, 40)
		}
		out = append(out, ActionButton{ID: "routine_" + r.id, Kind: "open_routine", Label: label, Payload: r.id})
	}
	return out
}

// closeWatchRequest ends the «Настраиваю…» state of the card item whose request this run carried.
func (s *Service) closeWatchRequest(ctx context.Context, run WorkerRun, failed bool) {
	if !isWatchRequest(run) {
		return
	}
	var id, raw string
	err := s.d.DB.QueryRow(ctx, "SELECT id, result_json FROM dot_messages WHERE user_id=? AND result_json LIKE ?",
		run.UserID, `%"runId":"`+run.ID+`"%`).Scan(&id, &raw)
	if err != nil {
		if err != sql.ErrNoRows {
			s.d.Log.Warn("dot watch request card lookup failed", "run", run.ID, "error", err)
		}
		return
	}
	m, err := s.getMessage(ctx, run.UserID, id)
	if err != nil || m.Result == nil {
		return
	}
	for qi, ask := range m.Result.Ask {
		for _, item := range ask.Selections {
			if item.RunID != run.ID {
				continue
			}
			_, err := s.editWatchQuestion(ctx, run.UserID, id, qi, func(_ store.Q, ask *WatchQuestion) error {
				for i := range ask.Selections {
					item := &ask.Selections[i]
					if item.RunID != run.ID {
						continue
					}
					item.RunID = ""
					if failed {
						item.Enabled, item.Error = false, "Метис не смог разобрать. Попробуй снова."
					} else {
						item.Note = "Метис ответил, смотри ниже в ленте"
					}
				}
				return nil
			})
			if err != nil {
				s.d.Log.Warn("dot watch request close failed", "run", run.ID, "error", err)
			}
			return
		}
	}
}
