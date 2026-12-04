package dot

import (
	"context"
	"net/http"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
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
