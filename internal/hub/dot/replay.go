package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/buildinfo"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

const (
	replayMaxEvents  = 2000
	replayMaxWorkers = 32
	replayBudgetUSD  = 1.0
	// A replay of a model (haiku or sonnet: the comparison of the sorting's models) sorts a sample of 100+
	// events, so the two models are compared on the same real window.
	replayModelWorkers   = 150
	replayModelBudgetUSD = 6.0
	replayWorkerPrefix   = hubproto.DotReplayRunPrefix
	replayDataset        = "synthetic:day-v1"
)

type ReplayInput struct {
	From    string   `json:"from"`
	To      string   `json:"to"`
	Ref     string   `json:"ref,omitempty"`
	Set     string   `json:"set,omitempty"`
	Sources []string `json:"sources,omitempty"`
	// Model runs the replay's sorting on haiku or sonnet instead of the usual choice: an eval compares them on the
	// same window of real events.
	Model string `json:"model,omitempty"`
}

type ReplayInfo struct {
	BudgetUSD float64 `json:"budgetUsd"`
	ID        string  `json:"id"`
	From      int64   `json:"from"`
	To        int64   `json:"to"`
	CreatedAt int64   `json:"createdAt"`
	Version   string  `json:"version"`
	Dataset   string  `json:"dataset,omitempty"`
	Model     string  `json:"model,omitempty"`
	Status    string  `json:"status"`
	URL       string  `json:"url"`
}

type ReplayEvent struct {
	AlertGroup    string   `json:"alertGroup,omitempty"`
	AlertPriority string   `json:"alertPriority,omitempty"`
	AlertUpdate   string   `json:"alertUpdate,omitempty"`
	Importance    int      `json:"importance,omitempty"`
	ImportanceWhy string   `json:"importanceWhy,omitempty"`
	CostUSD       *float64 `json:"costUsd,omitempty"`
	TraceMachine  string   `json:"traceMachine,omitempty"`
	TraceChat     string   `json:"traceChat,omitempty"`
	Tools         []string `json:"tools,omitempty"`
	Simulated     []string `json:"simulated,omitempty"`

	Reads      string             `json:"reads,omitempty"`
	CaseRefs   []string           `json:"caseRefs,omitempty"`
	ParentRefs []string           `json:"parentRefs,omitempty"`
	ThreadOf   string             `json:"threadOf,omitempty"`
	Question   string             `json:"question,omitempty"`
	Event      eventbus.Event     `json:"event"`
	Filter     string             `json:"filter"`
	Status     string             `json:"status"`
	Context    string             `json:"context,omitempty"`
	Note       string             `json:"note,omitempty"`
	StepNote   string             `json:"stepNote,omitempty"`
	DurationMs int64              `json:"durationMs,omitempty"`
	Message    *Message           `json:"message,omitempty"`
	Expected   *ReplayExpectation `json:"expected,omitempty"`
}

type ReplayExpectation struct {
	Filter string `json:"filter"`
	Show   bool   `json:"show"`
	Case   string `json:"case,omitempty"`
	Parent string `json:"parent,omitempty"`
	Widget string `json:"widget,omitempty"`
	Text   string `json:"text,omitempty"`
	// MinImportance is the least importance the run must give the event.
	MinImportance int `json:"minImportance,omitempty"`
}

type Replay struct {
	ReplayInfo
	Events []ReplayEvent `json:"events"`
	Cases  []WatchItem   `json:"cases,omitempty"`
}

type replayRow struct {
	raw string
	Replay
	owner, activeRun, machine, tokenHash string
	deadline                             int64
}

func (s *Service) mountReplay(mux *http.ServeMux) {
	mux.Handle("POST /api/dot/replays", s.d.Require(s.withGate(s.handleStartReplay)))
	mux.Handle("GET /api/dot/replays", s.d.Require(s.withGate(s.handleListReplays)))
	mux.Handle("GET /api/dot/replays/{id}", s.d.Require(s.withGate(s.handleGetReplay)))
	mux.Handle("GET /api/dot/replays/{id}/compare", s.d.Require(s.withGate(s.handleCompareReplay)))
	mux.Handle("POST /api/dot/replays/{id}/reply", s.d.Require(s.withGate(s.handleReplayReply)))
	mux.Handle("POST /api/dot/replays/{id}/action", s.d.Require(s.withGate(s.handleReplayAction)))
}

func (s *Service) handleStartReplay(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var input ReplayInput
	if err := readJSON(r, &input); err != nil {
		return err
	}
	result, err := s.StartReplay(r.Context(), p.User.ID, input)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusAccepted, result)
	return nil
}

func (s *Service) handleListReplays(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	rows, err := s.d.DB.Query(r.Context(), `SELECT id,from_at,to_at,started_at,version,dataset,status
		FROM dot_replays WHERE user_id=? ORDER BY started_at DESC,id DESC LIMIT 25`, p.User.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	items := []ReplayInfo{}
	for rows.Next() {
		var item ReplayInfo
		if err := rows.Scan(&item.ID, &item.From, &item.To, &item.CreatedAt, &item.Version, &item.Dataset, &item.Status); err != nil {
			return err
		}
		item.URL = "/dot?replay=" + item.ID
		item.BudgetUSD = replayBudgetUSD
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, items)
	return nil
}

func (s *Service) handleGetReplay(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	result, err := s.GetReplay(r.Context(), p.User.ID, r.PathValue("id"))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, result)
	return nil
}

func (s *Service) StartReplay(ctx context.Context, owner string, in ReplayInput) (ReplayInfo, error) {
	if !s.isEnabledForUser(ctx, owner) {
		return ReplayInfo{}, httpx.New(http.StatusNotFound, "not_found", "Прогоны Метиса недоступны")
	}
	from, errFrom := time.Parse(time.RFC3339, in.From)
	to, errTo := time.Parse(time.RFC3339, in.To)
	if in.Model != "" && in.Model != "haiku" && in.Model != "sonnet" && in.Model != "hydrogen" && in.Model != "neon" && in.Model != "terra" {
		return ReplayInfo{}, httpx.Invalid("model", "Модель прогона — hydrogen, neon, terra, haiku или sonnet")
	}
	if errFrom != nil || errTo != nil || !to.After(from) || to.Sub(from) > 48*time.Hour {
		return ReplayInfo{}, httpx.Invalid("interval", "Укажите промежуток до 48 часов в RFC3339")
	}
	if !buildinfo.CurrentRef(in.Ref) {
		return ReplayInfo{}, httpx.Invalid("ref", "Этот хаб может запустить только свою версию: "+buildinfo.Version)
	}
	if len(in.Sources) > 24 {
		return ReplayInfo{}, httpx.Invalid("sources", "Слишком много источников")
	}
	var queued int
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_replays WHERE user_id=? AND status IN (?,?)`, owner, RunQueued, RunRunning).Scan(&queued); err != nil {
		return ReplayInfo{}, err
	}
	if queued > 0 {
		return ReplayInfo{}, replayBusy()
	}
	var events []eventbus.Event
	expected := map[string]ReplayExpectation{}
	switch in.Set {
	case replayDataset:
		events, expected = syntheticDay(owner, from, to)
	case realDataset:
		events, expected = realWeek(owner, from, to)
	case "":
		if s.d.Bus == nil {
			return ReplayInfo{}, httpx.New(http.StatusServiceUnavailable, "no_events", "Журнал событий недоступен")
		}
		var err error
		events, err = s.d.Bus.OwnerWindow(ctx, owner, from, to, in.Sources, replayMaxEvents+1)
		if err != nil {
			return ReplayInfo{}, err
		}
		if len(events) > replayMaxEvents {
			return ReplayInfo{}, httpx.Invalid("interval", "Больше 2000 событий. Сузьте период или список источников")
		}
	default:
		return ReplayInfo{}, httpx.Invalid("set", "Неизвестный синтетический набор")
	}
	id := newID("replay")
	result := Replay{ReplayInfo: ReplayInfo{ID: id, From: store.Ms(from), To: store.Ms(to), CreatedAt: store.Ms(s.d.Now()), Version: buildinfo.Version, BudgetUSD: replayBudget(in.Model), Dataset: in.Set, Model: in.Model, Status: RunDone, URL: "/dot?replay=" + id}, Events: []ReplayEvent{}}
	last := map[string]time.Time{}
	for _, event := range events {
		if len(in.Sources) > 0 && !slices.Contains(in.Sources, event.Source) {
			continue
		}
		allow, _, key, reason := ShouldIngestBusEvent(event)
		record := ReplayEvent{Event: event, Filter: reason, Status: RunSkipped}
		if want, ok := expected[event.ID]; ok {
			record.Expected = &want
		}
		if allow {
			if prev, ok := last[key]; ok && event.At.Sub(prev) < TwinWindow {
				record.Filter = "skipped_duplicate"
			} else {
				last[key] = event.At
				record.Filter = "passed"
			}
		}
		result.Events = append(result.Events, record)
	}
	result.planWorkers()
	data, err := json.Marshal(result)
	if err != nil {
		return ReplayInfo{}, err
	}
	saved, err := s.d.DB.Exec(ctx, `INSERT INTO dot_replays (id,user_id,started_at,from_at,to_at,version,dataset,status,data_json)
		VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`, id, owner, result.CreatedAt, result.From, result.To, result.Version, result.Dataset, result.Status, string(data))
	if err != nil {
		return ReplayInfo{}, err
	}
	n, err := saved.RowsAffected()
	if err == nil && n == 0 {
		err = replayBusy()
	}
	return result.ReplayInfo, err
}

const replaySelect = `user_id, status, active_run, machine_id, token_hash, deadline, data_json`

func scanReplay(row *sql.Row) (replayRow, error) {
	var r replayRow
	var status string
	if err := row.Scan(&r.owner, &status, &r.activeRun, &r.machine, &r.tokenHash, &r.deadline, &r.raw); err != nil {
		return r, err
	}
	err := json.Unmarshal([]byte(r.raw), &r.Replay)
	r.Status = status
	return r, err
}

func (s *Service) GetReplay(ctx context.Context, owner, id string) (Replay, error) {
	if !s.isEnabledForUser(ctx, owner) {
		return Replay{}, httpx.New(http.StatusNotFound, "not_found", "Прогон не найден")
	}
	r, err := scanReplay(s.d.DB.QueryRow(ctx, `SELECT `+replaySelect+` FROM dot_replays WHERE id=? AND user_id=?`, id, owner))
	if errors.Is(err, sql.ErrNoRows) {
		err = httpx.New(http.StatusNotFound, "not_found", "Прогон не найден")
	}
	if err == nil {
		for i := range r.Events {
			record := &r.Events[i]
			record.Tools = s.readReplayTools(ctx, owner, record.TraceMachine, record.TraceChat)
			record.TraceMachine, record.TraceChat = "", ""
		}
	}
	return r.Replay, err
}

func (s *Service) readReplayTools(ctx context.Context, owner, machine, chat string) []string {
	if machine == "" || chat == "" {
		return nil
	}
	rows, err := s.d.DB.Query(ctx, `SELECT e.body FROM history_entries e JOIN history_conversations c
		ON c.machine_id=e.machine_id AND c.conv_id=e.conv_id WHERE e.machine_id=? AND e.conv_id=? AND c.owner_id=?
		AND e.kind='tool' ORDER BY e.at_ms,e.ord LIMIT 80`, machine, chat, owner)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var raw string
		var entry struct {
			Tool string `json:"tool"`
		}
		if rows.Scan(&raw) != nil {
			break
		}
		if json.Unmarshal([]byte(raw), &entry) == nil && entry.Tool != "" && !slices.Contains(out, entry.Tool) {
			out = append(out, clip(entry.Tool, 80))
		}
	}
	return out
}

func (s *Service) handleReplayAction(w http.ResponseWriter, req *http.Request, p *auth.Principal) error {
	var input struct {
		EventID string `json:"eventId"`
		Label   string `json:"label"`
	}
	if err := readJSON(req, &input); err != nil {
		return err
	}
	label := clip(strings.TrimSpace(input.Label), 240)
	if label == "" {
		return httpx.Invalid("label", "Не указано действие")
	}
	ctx, owner := req.Context(), p.User.ID
	row, err := scanReplay(s.d.DB.QueryRow(ctx, `SELECT `+replaySelect+` FROM dot_replays WHERE id=? AND user_id=?`, req.PathValue("id"), owner))
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.New(http.StatusNotFound, "not_found", "Прогон не найден")
	}
	if err != nil {
		return err
	}
	if row.Status != RunDone {
		return replayBusy()
	}
	for i := range row.Events {
		event := &row.Events[i]
		if event.Event.ID != input.EventID || event.Message == nil {
			continue
		}
		if !slices.Contains(event.Simulated, label) {
			if len(event.Simulated) >= 16 {
				return httpx.Invalid("label", "Достигнут лимит симуляций в сообщении")
			}
			event.Simulated = append(event.Simulated, label)
			data, err := json.Marshal(row.Replay)
			if err != nil {
				return err
			}
			saved, err := s.d.DB.Exec(ctx, `UPDATE dot_replays SET data_json=? WHERE id=? AND user_id=? AND status=? AND data_json=?`, string(data), row.ID, owner, RunDone, row.raw)
			if err != nil {
				return err
			}
			n, err := saved.RowsAffected()
			if err != nil {
				return err
			}
			if n == 0 {
				return replayBusy()
			}
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"simulated": event.Simulated})
		return nil
	}
	return httpx.Invalid("eventId", "Сообщение прогона не найдено")
}

func replayBusy() error {
	return httpx.New(http.StatusConflict, "replay_in_progress", "Дождитесь окончания текущего прогона")
}

func (s *Service) handleReplayReply(w http.ResponseWriter, req *http.Request, p *auth.Principal) error {
	var input struct {
		EventID string `json:"eventId"`
		Body    string `json:"body"`
	}
	if err := readJSON(req, &input); err != nil {
		return err
	}
	body := clip(strings.TrimSpace(input.Body), 4000)
	if body == "" {
		return httpx.Invalid("body", "Введите ответ в треде прогона")
	}
	ctx, owner := req.Context(), p.User.ID
	row, err := scanReplay(s.d.DB.QueryRow(ctx, `SELECT `+replaySelect+` FROM dot_replays WHERE id=? AND user_id=?`, req.PathValue("id"), owner))
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.New(http.StatusNotFound, "not_found", "Прогон не найден")
	}
	if err != nil {
		return err
	}
	if row.Status != RunDone {
		return replayBusy()
	}
	count := 0
	var root *ReplayEvent
	for i := range row.Events {
		event := &row.Events[i]
		if event.Event.ID == input.EventID && event.Message != nil && event.ThreadOf == "" {
			root = event
		}
		if (event.Status == RunDone || event.Status == RunFailed) && event.Filter != "replay_alarm" {
			count++
		}
	}
	if root == nil {
		return httpx.Invalid("eventId", "Сообщение прогона не найдено")
	}
	if count >= replayWorkers(row.Model) || row.Spend() >= replayBudget(row.Model) {
		return httpx.Invalid("replay", "Исчерпан лимит вызовов модели")
	}
	var active int
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_replays WHERE user_id=? AND status IN (?,?)`, owner, RunQueued, RunRunning).Scan(&active); err != nil {
		return err
	}
	if active != 0 {
		return replayBusy()
	}
	rootID := newID("reply")
	event := eventbus.Event{ID: rootID, Owner: owner, At: root.Event.At, Type: "replay.reply", Source: "replay"}
	row.Events = append(row.Events, ReplayEvent{Event: event, Question: body, ThreadOf: root.Event.ID, Filter: "replay_reply", Status: RunQueued})
	row.Status = RunQueued
	data, err := json.Marshal(row.Replay)
	if err != nil {
		return err
	}
	result, err := s.d.DB.Exec(ctx, `UPDATE dot_replays SET status=?,data_json=? WHERE id=? AND user_id=? AND status=? AND data_json=?`, RunQueued, string(data), row.ID, owner, RunDone, row.raw)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return replayBusy()
	}
	out, err := s.GetReplay(ctx, owner, row.ID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusAccepted, out)
	return nil
}

func (s *Service) handleCompareReplay(w http.ResponseWriter, req *http.Request, p *auth.Principal) error {
	out, err := s.CompareReplay(req.Context(), p.User.ID, req.PathValue("id"), req.URL.Query().Get("against"))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (s *Service) CompareReplay(ctx context.Context, owner, id, against string) (map[string]any, error) {
	replay, err := s.GetReplay(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if against != "" && against != "live" {
		other, err := s.GetReplay(ctx, owner, against)
		if err != nil {
			return nil, err
		}
		return compareReplayEvents(replay, other), nil
	}
	rows, err := s.d.DB.Query(ctx, `SELECT body FROM dot_messages WHERE user_id=? AND COALESCE(thread_id,'')='' AND role=? AND created_at>=? AND created_at<? ORDER BY created_at,id LIMIT ?`, owner, RoleDot, replay.From, replay.To, replayMaxEvents)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var baseline []string
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		baseline = append(baseline, body)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	added, removed := []string{}, []string{}
	current := replayBodies(replay)
	for _, body := range current {
		if !slices.Contains(baseline, body) && !slices.Contains(added, body) {
			added = append(added, body)
		}
	}
	for _, body := range baseline {
		if !slices.Contains(current, body) && !slices.Contains(removed, body) {
			removed = append(removed, body)
		}
	}
	return map[string]any{"added": added, "removed": removed, "changed": []map[string]string{}}, nil
}

func compareReplayEvents(current, baseline Replay) map[string]any {
	keyOf := func(e ReplayEvent) string {
		if e.Filter == "replay_alarm" {
			return e.Event.At.Format(time.RFC3339) + ":" + e.Message.Body
		}
		return e.Event.ID
	}
	messages := func(r Replay) map[string]*Message {
		out := map[string]*Message{}
		for _, e := range r.Events {
			if e.Message != nil && e.ThreadOf == "" {
				out[keyOf(e)] = e.Message
			}
		}
		return out
	}
	old, now := messages(baseline), messages(current)
	added, removed := []string{}, []string{}
	changes := []map[string]string{}
	for _, e := range current.Events {
		if e.Message == nil || e.ThreadOf != "" {
			continue
		}
		prev := old[keyOf(e)]
		if prev == nil {
			added = append(added, e.Message.Body)
			continue
		}
		oldResult, _ := json.Marshal(prev.Result)
		newResult, _ := json.Marshal(e.Message.Result)
		if prev.Body != e.Message.Body || string(oldResult) != string(newResult) || prev.Importance != e.Message.Importance {
			changes = append(changes, map[string]string{"event": e.Event.ID, "before": prev.Body, "after": e.Message.Body})
		}
	}
	for _, e := range baseline.Events {
		if e.Message != nil && e.ThreadOf == "" && now[keyOf(e)] == nil {
			removed = append(removed, e.Message.Body)
		}
	}
	return map[string]any{"added": added, "removed": removed, "changed": changes}
}

func (r Replay) Spend() float64 {
	var spent float64
	for _, entry := range r.Events {
		if entry.CostUSD != nil {
			spent += *entry.CostUSD
		}
	}
	return spent
}

func (r Replay) Stats() map[string]int {
	stats := map[string]int{"events": len(r.Events), "messages": len(replayBodies(r)), "cases": len(r.Cases), "workerLimit": replayWorkers(r.Model)}
	for _, entry := range r.Events {
		stats[entry.Status]++
		if entry.AlertUpdate == "escalated" {
			stats["alertEscalations"]++
		}
		if entry.AlertUpdate == "repeat" {
			stats["alertRepeats"]++
		}
		if entry.Filter == "passed" && entry.Status == RunDone && entry.CostUSD == nil {
			stats["unpriced"]++
		}
		if entry.Filter == "passed" {
			stats["admitted"]++
			switch entry.Status {
			case RunDone, RunRunning, RunFailed:
				stats["attempted"]++
			case RunSkipped:
				stats["notStarted"]++
			}
			if entry.Status == RunDone {
				stats["completed"]++
			}
		}
		expected := entry.Expected
		if expected == nil {
			if entry.Filter == "passed" && entry.Status != RunDone {
				stats["unverified"]++
			}
			continue
		}
		stats["labelled"]++
		if entry.Filter != expected.Filter {
			stats["filterMismatches"]++
		}
		if expected.Filter != "passed" {
			continue
		}
		if expected.Show {
			stats["expectedVisible"]++
		} else {
			stats["expectedQuiet"]++
		}
		if entry.Status != RunDone {
			stats["unverified"]++
			if expected.Show {
				stats["unverifiedVisible"]++
			} else {
				stats["unverifiedQuiet"]++
			}
			continue
		}
		if (entry.Message != nil) != expected.Show {
			stats["visibilityMismatches"]++
			if expected.Show {
				stats["missedVisible"]++
			} else {
				stats["extraVisible"]++
			}
		} else if expected.Show {
			stats["correctVisible"]++
		} else {
			stats["correctQuiet"]++
		}
		if entry.Importance < expected.MinImportance {
			stats["importanceMismatches"]++
		}
		if expected.Widget != "" && (entry.Message == nil || entry.Message.Result == nil || entry.Message.Result.Kind != expected.Widget) {
			stats["widgetMismatches"]++
		}
		if expected.Text != "" && (entry.Message == nil || !strings.Contains(strings.ToLower(entry.Message.Body), strings.ToLower(expected.Text))) {
			stats["textMismatches"]++
		}
		if expected.Case != "" && !slices.Contains(entry.CaseRefs, expected.Case) {
			stats["caseMismatches"]++
		}
		if expected.Parent != "" && !slices.Contains(entry.ParentRefs, expected.Parent) {
			stats["parentMismatches"]++
		}
	}
	for _, field := range []string{"filterMismatches", "visibilityMismatches", "importanceMismatches", "widgetMismatches", "textMismatches", "caseMismatches", "parentMismatches"} {
		stats["regressions"] += stats[field]
	}
	if stats["completed"] == 0 {
		stats["noData"] = 1
	}
	if stats["labelled"] > 0 && stats["completed"] > 0 && stats["unverified"] == 0 && stats["regressions"] == 0 {
		stats["verified"] = 1
	}
	return stats
}

// ReplayOutcome is how one event of a replay ended: what the person would have seen, or why nothing.
type ReplayOutcome struct {
	At         int64    `json:"at"`
	Source     string   `json:"source"`
	Status     string   `json:"status"`
	Importance int      `json:"importance,omitempty"`
	CostUSD    *float64 `json:"costUsd,omitempty"`
	Note       string   `json:"note,omitempty"`
	Message    string   `json:"message,omitempty"`
}

// Outcomes lists the events a worker took: without it a finished replay is only counters.
func (r Replay) Outcomes() []ReplayOutcome {
	out := []ReplayOutcome{}
	for _, e := range r.Events {
		if e.Status != RunDone && e.Status != RunFailed {
			continue
		}
		o := ReplayOutcome{At: store.Ms(e.Event.At), Source: e.Event.Source, Status: e.Status, Importance: e.Importance, CostUSD: e.CostUSD, Note: e.Note}
		if e.Message != nil {
			o.Message = clip(e.Message.Body, 600)
		}
		out = append(out, o)
	}
	return out
}

func replayBodies(r Replay) []string {
	var out []string
	for _, record := range r.Events {
		if record.Message != nil && record.ThreadOf == "" {
			out = append(out, record.Message.Body)
		}
	}
	return out
}

func (s *Service) replayPrompt(run WorkerRun, event ReplayEvent, items []WatchItem, synthetic bool) (string, string) {
	ev, _ := caseEventOf(run)
	contextBlock := formatCaseHits(matchCases(ev, items), items, event.Event.At, ev.mine)
	prompt := s.SortingPrompt(run, event.Event.At.UTC(), contextBlock)
	mode := "Используй только событие и уже полученные к этому времени данные прогона. Не обращайся к живым инструментам или сегодняшнему состоянию источников. Недостающее оставь неизвестным."
	if synthetic {
		mode = "Это синтетический набор. Используй данные события как материалы источника. Реальные подключения для синтетических событий не вызывай."
	}
	return beforeRules(prompt, fmt.Sprintf("\nРежим прогона: сейчас %s. Никаких внешних изменений. Предложенные действия и дела запиши только через dot report, хаб их симулирует. %s", event.Event.At.Format(time.RFC3339), strings.TrimSpace(mode))), contextBlock
}

// replayWorkers and replayBudget are the limits of a replay: larger for a comparison of models.
func replayWorkers(model string) int {
	if model != "" {
		return replayModelWorkers
	}
	return replayMaxWorkers
}

func replayBudget(model string) float64 {
	if model != "" {
		return replayModelBudgetUSD
	}
	return replayBudgetUSD
}
