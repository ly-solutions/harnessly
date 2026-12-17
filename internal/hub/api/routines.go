package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/history"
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
		out := map[string]any{"replay": result.ReplayInfo, "stats": result.Stats(), "outcomes": result.Outcomes(), "costUsd": result.Spend()}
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
	if call.Op == "dot_memory" {
		var in struct {
			Mode  string `json:"mode"`
			Batch string `json:"batch"`
		}
		if json.Unmarshal(call.Body, &in) != nil {
			return httpx.Invalid("body", "Некорректный запрос")
		}
		if in.Mode == "stats" {
			stats, err := h.Dot.DecisionStats(r.Context(), u.ID)
			if err != nil {
				return err
			}
			httpx.WriteJSON(w, http.StatusOK, stats)
			return nil
		}
		res, err := h.Dot.ReviewMemory(r.Context(), u.ID, in.Mode, in.Batch)
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, res)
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
	if call.Op == "dot_sources" {
		var in struct {
			Action        string `json:"action"`
			ForFilter     bool   `json:"forFilter"`
			Kind          string `json:"kind"`
			Locator       string `json:"locator"`
			Title         string `json:"title"`
			WhatLivesHere string `json:"whatLivesHere"`
			Origin        string `json:"origin"`
		}
		if err := json.Unmarshal(call.Body, &in); err != nil {
			return httpx.Invalid("body", "Некорректный запрос источников")
		}
		switch strings.ToLower(strings.TrimSpace(in.Action)) {
		case "", "list":
			if in.ForFilter {
				out, err := h.Dot.ListSourcesForFilter(r.Context(), u.ID)
				if err != nil {
					return err
				}
				httpx.WriteJSON(w, http.StatusOK, map[string]any{"sources": out})
				return nil
			}
			out, err := h.Dot.ListSources(r.Context(), u.ID, 200)
			if err != nil {
				return err
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"sources": out})
			return nil
		case "add":
			src, err := h.Dot.UpsertSource(r.Context(), u.ID, dot.SourceInput{
				Kind: in.Kind, Locator: in.Locator, Title: in.Title, WhatLivesHere: in.WhatLivesHere, Origin: in.Origin,
			})
			if err != nil {
				return err
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "source": src})
			return nil
		default:
			return httpx.Invalid("action", "Ожидалось list или add")
		}
	}
	if call.Op == "dot_graph" {
		var in struct {
			Action      string   `json:"action"`
			Query       string   `json:"query"`
			Sphere      string   `json:"sphere"`
			Kind        string   `json:"kind"`
			ID          string   `json:"id"`
			About       string   `json:"about"`
			Scope       string   `json:"scope"`
			Need        []string `json:"need"`
			RunID       string   `json:"runId"`
			Proof       string   `json:"proof"`
			EvidenceRef string   `json:"evidenceRef"`
			Text        string   `json:"text"`
			StartAt     int64    `json:"startAt"`
			EndAt       int64    `json:"endAt"`
			FromKind    string   `json:"fromKind"`
			FromID      string   `json:"fromId"`
			Rel         string   `json:"rel"`
			ToKind      string   `json:"toKind"`
			ToID        string   `json:"toId"`
			Close       string   `json:"close"`
			Why         string   `json:"why"`
		}
		if err := json.Unmarshal(call.Body, &in); err != nil {
			return httpx.Invalid("body", "Некорректный запрос графа")
		}
		switch strings.ToLower(strings.TrimSpace(in.Action)) {
		case "recall":
			res, err := h.Dot.RecallHub(r.Context(), u.ID, in.Query, in.Sphere)
			if err != nil {
				return err
			}
			httpx.WriteJSON(w, http.StatusOK, res)
			return nil
		case "context":
			res, err := h.Dot.InspectNodeContext(r.Context(), u.ID, in.Kind, in.ID)
			if err != nil {
				return err
			}
			httpx.WriteJSON(w, http.StatusOK, res)
			return nil
		case "search":
			req := dot.SearchRequest{MachineID: m.ID, Query: in.Query, About: in.About, Scope: in.Scope, Need: in.Need}
			if in.RunID != "" || in.Proof != "" {
				if !h.Dot.VerifySearchRun(r.Context(), u.ID, m.ID, in.RunID, in.Proof, req) {
					return httpx.Invalid("runId", "Не удалось подтвердить запуск поиска")
				}
				if err := h.Dot.TakeInvestigationRead(r.Context(), u.ID, in.RunID, in.Proof); err != nil {
					return err
				}
				req.RunID = in.RunID
			}
			res, err := h.Dot.FederatedSearch(r.Context(), u.ID, req)
			if err != nil {
				return err
			}
			httpx.WriteJSON(w, http.StatusOK, res)
			return nil
		case "note":
			res, err := h.Dot.NoteWithEvidence(r.Context(), u.ID, dot.NoteRequest{
				On: in.About, Kind: in.Kind, EvidenceRef: in.EvidenceRef, Text: in.Text, Label: in.Text, At: in.StartAt, EndAt: in.EndAt,
			})
			if err != nil {
				return err
			}
			httpx.WriteJSON(w, http.StatusOK, res)
			return nil
		case "link":
			if in.Close != "" {
				if err := h.Dot.CloseEdge(r.Context(), u.ID, in.Close, in.Why); err != nil {
					return err
				}
				httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "closed": in.Close})
				return nil
			}
			if strings.TrimSpace(in.EvidenceRef) == "" {
				return httpx.New(http.StatusBadRequest, "evidence_required", "Связь только с evidenceRef")
			}
			e, err := h.Dot.LinkEdge(r.Context(), u.ID, dot.Edge{
				FromKind: in.FromKind, FromID: in.FromID, Rel: in.Rel, ToKind: in.ToKind, ToID: in.ToID, EvidenceRef: in.EvidenceRef,
			})
			if err != nil {
				return err
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "edge": e})
			return nil
		default:
			return httpx.Invalid("action", "Ожидалось recall, context, search, note или link")
		}
	}
	if call.Op == "dot_read_witness" || call.Op == "dot_read_check" {
		var in hubproto.ConnectorWitness
		if json.Unmarshal(call.Body, &in) != nil || in.Connection == "" || in.Tool == "" || !h.Dot.VerifySearchRun(r.Context(), u.ID, m.ID, in.RunID, in.Proof, dot.SearchRequest{Query: in.Connection, About: in.Tool, Scope: "connector", Need: []string{in.ArgumentsDigest}}) {
			return httpx.Invalid("runId", "Не удалось подтвердить чтение")
		}
		if call.Op == "dot_read_check" {
			if err := h.Dot.TakeInvestigationRead(r.Context(), u.ID, in.RunID, in.Proof); err != nil {
				return err
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return nil
		}
		if in.Status != "ok" {
			in.Status = "error"
			in.Result = hubproto.ReadWitness{}
		}
		payload, _ := json.Marshal(in.Result)
		ev, err := h.Dot.RecordRunEvidence(r.Context(), dot.RunEvidence{UserID: u.ID, RunID: in.RunID, ToolName: "connector." + in.Tool, SourceKind: "connector", SourceURL: in.Connection, Status: in.Status, PayloadJSON: string(payload)})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"evidence": ev.ID})
		return nil
	}
	if call.Op == "chat_search" {
		if h.History == nil {
			return httpx.ErrNotFound
		}
		var in hubproto.HistorySearch
		if err := json.Unmarshal(call.Body, &in); err != nil || strings.TrimSpace(in.Query) == "" {
			return httpx.Invalid("query", "Поисковый запрос обязателен")
		}
		if (in.RunID != "" || in.Proof != "") && !h.Dot.VerifySearchRun(r.Context(), u.ID, m.ID, in.RunID, in.Proof, dot.SearchRequest{Query: in.Query, About: "history", Scope: in.Scope, Need: []string{"chat_search"}}) {
			return httpx.Invalid("runId", "Не удалось подтвердить чтение истории")
		}
		if in.RunID != "" {
			if err := h.Dot.TakeInvestigationRead(r.Context(), u.ID, in.RunID, in.Proof); err != nil {
				return err
			}
		}
		ownMachines, err := h.historyMachines(r, u.ID)
		if err != nil {
			return err
		}
		teamMachines, err := h.historyTeamMachines(r, u.ID)
		if err != nil {
			return err
		}
		res, err := history.SearchScoped(r.Context(), h.db, u.ID, ownMachines, teamMachines, in.Query, in.Scope, in.Limit)
		if err != nil {
			return err
		}
		if in.RunID != "" {
			for i, hit := range res.Hits {
				if hit.EntryID == "" {
					continue
				}
				payload, _ := json.Marshal(hubproto.Witness(in.RunID, hit.Snippet))
				ev, err := h.Dot.RecordRunEvidence(r.Context(), dot.RunEvidence{UserID: u.ID, RunID: in.RunID, ToolName: "chat_search", SourceKind: "history", SourceURL: hit.MachineID + "/" + hit.ConvID + "/" + hit.EntryID, Status: "ok", PayloadJSON: string(payload)})
				if err == nil {
					res.Hits[i].Evidence = ev.ID
				}
			}
		}
		httpx.WriteJSON(w, http.StatusOK, res)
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
		since := time.Now().Add(-time.Duration(in.Days) * 24 * time.Hour)
		report, err := h.Dot.FilterReport(r.Context(), u.ID, since)
		if err != nil {
			return err
		}
		out := map[string]any{
			"config": cfg, "days": in.Days, "arms": report,
			"workerRules": h.Dot.CurrentWorkerRules(r.Context(), u.ID),
		}
		// Optional diagnostics must not turn a successful settings change
		// into a failure. A missing field differs from an empty window.
		if reads, paths, readErr := h.Dot.ReadCoverage(r.Context(), u.ID, since); readErr == nil {
			out["readCoverage"] = reads
			out["readPaths"] = paths
		}
		httpx.WriteJSON(w, http.StatusOK, out)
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
