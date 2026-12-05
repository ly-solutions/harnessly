package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// A person's routines from their machine (docs/hub/routines.md): the machine proves itself with its key,
// and the routines are those of the person who registered it, while they are still a member of its space.

const routinesPerMinute = 120

var errRoutinesNoOwner = httpx.New(http.StatusForbidden, "routines_no_owner", "У машины нет владельца, чьи регулярные задачи можно менять")

// agentRoutines is POST /agent/routines.
func (h *Hub) agentRoutines(w http.ResponseWriter, r *http.Request) error {
	m, err := h.Dialer.AdmitRoutines(r)
	if err != nil {
		return err
	}
	if ok, _ := h.limiter.Allow("routines:"+m.ID, routinesPerMinute, time.Minute); !ok {
		return httpx.New(http.StatusTooManyRequests, "rate_limited", "Слишком много запросов")
	}
	if m.CreatedBy == "" || m.SpaceID == "" {
		return errRoutinesNoOwner
	}
	if role, err := h.db.S().Role(r.Context(), m.SpaceID, m.CreatedBy); err != nil || role == "" {
		return errRoutinesNoOwner
	}
	u, err := h.db.S().UserByID(r.Context(), m.CreatedBy)
	if err != nil {
		return err
	}
	var call hubproto.RoutinesCall
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&call); err != nil {
		return httpx.Invalid("body", "Некорректный запрос")
	}
	switch call.Op {
	case "dot_replay":
		var input dot.ReplayInput
		if err := json.Unmarshal(call.Body, &input); err != nil {
			return httpx.Invalid("body", "Некорректный запрос прогона")
		}
		info, err := h.Dot.StartReplay(r.Context(), u.ID, input)
		if err != nil {
			return err
		}
		info.URL = strings.TrimRight(h.cfg.PublicURL, "/") + info.URL
		httpx.WriteJSON(w, http.StatusAccepted, info)
		return nil
	case "dot_replay_result":
		var input struct {
			ID      string `json:"id"`
			Against string `json:"against"`
		}
		if err := json.Unmarshal(call.Body, &input); err != nil {
			return httpx.Invalid("body", "Некорректный запрос прогона")
		}
		result, err := h.Dot.GetReplay(r.Context(), u.ID, input.ID)
		if err != nil {
			return err
		}
		result.URL = strings.TrimRight(h.cfg.PublicURL, "/") + result.URL
		out := map[string]any{"replay": result.ReplayInfo, "stats": result.Stats(), "costUsd": result.Spend()}
		if input.Against != "" {
			diff, err := h.Dot.CompareReplay(r.Context(), u.ID, input.ID, input.Against)
			if err != nil {
				return err
			}
			out["compare"] = diff
		}
		httpx.WriteJSON(w, http.StatusOK, out)
		return nil
	}
	if call.Op == "watch_add" {
		var in struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(call.Body, &in); err != nil {
			return httpx.Invalid("text", "Опишите ожидание фразой")
		}
		run, err := h.Dot.RequestWatch(r.Context(), u.ID, in.Text)
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusAccepted, map[string]string{"runId": run.ID, "status": run.Status})
		return nil
	}
	out, err := h.Automations.MachineCall(r.Context(), u.ID, u.Email, m.ID, call)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}
