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
	if call.Op == "dot_case" {
		// The cases from a machine: `harnessly dot case …`, the MCP tools, plugins.
		var in dot.CaseCall
		if err := json.Unmarshal(call.Body, &in); err != nil {
			return httpx.Invalid("body", "Некорректный запрос дела")
		}
		out, err := h.Dot.HandleCaseCall(r.Context(), u.ID, in)
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, out)
		return nil
	}
	if call.Op == "dot_filter_report" {
		var in struct {
			Days      int     `json:"days"`
			Threshold float64 `json:"threshold"`
			ChatModel string  `json:"chatModel"`
		}
		_ = json.Unmarshal(call.Body, &in)
		cfg := h.Dot.FilterConfigForUser(r.Context(), u.ID)
		if in.Threshold != 0 || in.ChatModel != "" {
			if in.Threshold != 0 {
				cfg.Threshold = in.Threshold
			}
			if in.ChatModel != "" {
				cfg.ChatModel = in.ChatModel
			}
			if cfg, err = h.Dot.SetFilterConfig(r.Context(), u.ID, cfg); err != nil {
				return err
			}
		}
		if in.Days <= 0 || in.Days > 90 {
			in.Days = 7
		}
		report, err := h.Dot.FilterReport(r.Context(), u.ID, time.Now().Add(-time.Duration(in.Days)*24*time.Hour))
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"config": cfg, "days": in.Days, "arms": report})
		return nil
	}
	if call.Op == "dot_questions" {
		var in struct {
			Action, ID, Text string
			All              bool
		}
		_ = json.Unmarshal(call.Body, &in)
		if in.Action == "answer" {
			q, err := h.Dot.AnswerQuestion(r.Context(), u.ID, in.ID, in.Text, "cli")
			if err != nil {
				return err
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"question": q})
			return nil
		}
		qs, err := h.Dot.ListQuestions(r.Context(), u.ID, in.All)
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"questions": qs})
		return nil
	}
	if call.Op == "dot_feedback" {
		var in struct {
			Days    int    `json:"days"`
			Message string `json:"message"`
			Reason  string `json:"reason"`
			Note    string `json:"note"`
		}
		_ = json.Unmarshal(call.Body, &in)
		if in.Message != "" {
			fb, err := h.Dot.SetFeedback(r.Context(), u.ID, in.Message, in.Reason, in.Note)
			if err != nil {
				return err
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"feedback": fb})
			return nil
		}
		if in.Days <= 0 || in.Days > 90 {
			in.Days = 30
		}
		report, err := h.Dot.FeedbackReport(r.Context(), u.ID, time.Now().Add(-time.Duration(in.Days)*24*time.Hour))
		if err != nil {
			return err
		}
		report.Days = in.Days
		httpx.WriteJSON(w, http.StatusOK, report)
		return nil
	}
	if call.Op == "dot_cost" {
		var in struct {
			Days int    `json:"days"`
			From string `json:"from"`
			To   string `json:"to"`
			Zone string `json:"zone"`
		}
		_ = json.Unmarshal(call.Body, &in)
		from, to, err := dot.CostRange(time.Now(), in.Days, in.From, in.To)
		if err != nil {
			return httpx.Invalid("from", err.Error())
		}
		report, err := h.Dot.CostReport(r.Context(), u.ID, from, to, in.Zone)
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, report)
		return nil
	}
	if call.Op == "watchers" {
		// Watchers on the bus: {op, ...dot.WatcherRequest}; the call's machine is where the chat lives.
		var in struct {
			Op string `json:"op"`
			dot.WatcherRequest
		}
		if err := json.Unmarshal(call.Body, &in); err != nil {
			return httpx.Invalid("body", "Некорректный запрос наблюдателя")
		}
		out, err := h.Dot.WatcherCall(r.Context(), u.ID, m.ID, in.Op, in.WatcherRequest)
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"result": out})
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
