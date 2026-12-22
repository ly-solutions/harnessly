package dot

import (
	"context"
	"net/http"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

type SourceRow struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Label   string `json:"label"`
	Enabled bool   `json:"enabled"`
	Broken  bool   `json:"broken"`
}

func (s *Service) sourceRows(ctx context.Context, owner string) []SourceRow {
	if s.d.Sources == nil {
		return nil
	}
	polls, err := s.d.Sources.AllScoutPolls(ctx, owner)
	if err != nil {
		s.d.Log.Warn("dot source listing failed", "error", err)
		return nil
	}
	out := make([]SourceRow, 0, len(polls))
	for _, p := range polls {
		out = append(out, SourceRow{p.ID, p.Name, p.Label, p.Enabled, p.Broken})
	}
	return out
}

// watchedFor is how long a source that went silent still counts: a removed connection leaves its triggers behind.
const watchedFor = 30 * 24 * time.Hour

// watchedSources counts the connections Metis hears from: those with an enabled source, and those whose events came by
// themselves lately (a messenger, mail, a webhook of a machine) with a trigger that is on. The polls alone said «0» to
// a person with a live Telegram.
func (s *Service) watchedSources(ctx context.Context, owner string) (int, error) {
	enabled := map[string]bool{}
	rows, err := s.d.DB.Query(ctx, `SELECT connection_id, MAX(enabled) FROM sources WHERE owner_id = ? GROUP BY connection_id`, owner)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var id string
		var on int
		if err := rows.Scan(&id, &on); err != nil {
			rows.Close()
			return 0, err
		}
		enabled[id] = on != 0
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if rows, err = s.d.DB.Query(ctx, `SELECT DISTINCT source, connection FROM bus_triggers WHERE owner_id = ? AND mode <> ? AND last_at >= ? AND source NOT IN (?, ?)`,
		owner, eventbus.ModeOff, store.Ms(s.d.Now().Add(-watchedFor)), eventbus.SignalSource, "replay"); err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var source, connection string
		if err := rows.Scan(&source, &connection); err != nil {
			return 0, err
		}
		if connection == "" {
			connection = source
		}
		if _, known := enabled[connection]; !known {
			enabled[connection] = true
		}
	}
	n := 0
	for _, on := range enabled {
		if on {
			n++
		}
	}
	return n, rows.Err()
}

func (s *Service) handleSourceAction(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		Action string `json:"action"`
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if s.d.Sources == nil {
		return httpx.New(http.StatusNotFound, "not_found", "Опрос недоступен")
	}
	switch in.Action {
	case "scout_on", "scout_off", "scout_faster", "scout_slower":
		if err := s.d.Sources.ScoutAction(r.Context(), p.User.ID, r.PathValue("id"), in.Action); err != nil {
			return httpx.New(http.StatusBadRequest, "source_action_failed", "Не удалось изменить опрос")
		}
	default:
		return httpx.Invalid("action", "Неизвестное действие")
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"sources": s.sourceRows(r.Context(), p.User.ID)})
	return nil
}
