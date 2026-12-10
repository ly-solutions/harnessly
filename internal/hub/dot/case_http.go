package dot

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
)

// mountCases mounts the cases' API: the case, its marks, knowledge, people, keys, history and undo, the
// focus «Сейчас важно», the questions of the cases, the person's gestures (уже ответил, неактуально, это то же дело).
func (s *Service) mountCases(mux *http.ServeMux) {
	mux.Handle("GET /api/dot/cases", s.d.Require(s.withGate(s.handleListCases)))
	mux.Handle("GET /api/dot/cases/focus", s.d.Require(s.withGate(s.handleCaseFocus)))
	mux.Handle("GET /api/dot/rail", s.d.Require(s.withGate(s.handleRail)))
	mux.Handle("GET /api/dot/cases/questions", s.d.Require(s.withGate(s.handleCaseQuestions)))
	mux.Handle("GET /api/dot/cases/missed", s.d.Require(s.withGate(s.handleMissedCases)))
	mux.Handle("GET /api/dot/cases/slot-check", s.d.Require(s.withGate(s.handleSlotCheck)))
	mux.Handle("GET /api/dot/cases/{id}", s.d.Require(s.withGate(s.handleGetCase)))
	mux.Handle("POST /api/dot/cases/{id}/marks", s.d.Require(s.withGate(s.handleUpsertMark)))
	mux.Handle("POST /api/dot/cases/{id}/marks/{mark}/move", s.d.Require(s.withGate(s.handleMoveMark)))
	mux.Handle("PATCH /api/dot/cases/{id}/marks/{mark}", s.d.Require(s.withGate(s.handleMarkStatus)))
	mux.Handle("POST /api/dot/cases/{id}/facts", s.d.Require(s.withGate(s.handleAddFact)))
	mux.Handle("POST /api/dot/cases/{id}/keys", s.d.Require(s.withGate(s.handleAddKeys)))
	mux.Handle("POST /api/dot/cases/{id}/members", s.d.Require(s.withGate(s.handleAddMember)))
	mux.Handle("POST /api/dot/cases/{id}/phase", s.d.Require(s.withGate(s.handleCasePhase)))
	mux.Handle("POST /api/dot/cases/{id}/lifecycle", s.d.Require(s.withGate(s.handleCaseLifecycle)))
	mux.Handle("POST /api/dot/cases/{id}/attention", s.d.Require(s.withGate(s.handleCaseAttention)))
	mux.Handle("POST /api/dot/cases/{id}/merge", s.d.Require(s.withGate(s.handleMergeCase)))
	mux.Handle("POST /api/dot/cases/{id}/log/{entry}/undo", s.d.Require(s.withGate(s.handleUndoCaseLog)))
	mux.Handle("POST /api/dot/cases/{id}/events/{event}/unlink", s.d.Require(s.withGate(s.handleUnlinkEvent)))
	mux.Handle("POST /api/dot/cases/{id}/questions/answer", s.d.Require(s.withGate(s.handleAnswerQuestion)))
}

func caseErr(err error) error {
	if errors.Is(err, ErrCaseChanged) {
		return httpx.New(http.StatusConflict, "case_changed", "Дело изменилось: перечитай его и повтори правку")
	}
	var he *httpx.Error
	if err != nil && !errors.As(err, &he) {
		return httpx.New(http.StatusBadRequest, "bad_case_edit", err.Error())
	}
	return err
}

func (s *Service) handleListCases(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	cs, err := s.ListCases(r.Context(), p.User.ID, r.URL.Query().Get("all") == "1")
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"cases": cs})
	return nil
}

func (s *Service) handleCaseFocus(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	f, err := s.CaseFocus(r.Context(), p.User.ID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, f)
	return nil
}

func (s *Service) handleRail(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	dateStr := strings.TrimSpace(r.URL.Query().Get("date"))
	tzStr := strings.TrimSpace(r.URL.Query().Get("tz"))
	rail, err := s.CaseRailForDate(r.Context(), p.User.ID, dateStr, tzStr)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, rail)
	return nil
}

func (s *Service) handleSlotCheck(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	q := r.URL.Query()
	startMs, _ := strconv.ParseInt(q.Get("startAt"), 10, 64)
	endMs, _ := strconv.ParseInt(q.Get("endAt"), 10, 64)
	if startMs == 0 && q.Get("start") != "" {
		if t, err := time.Parse(time.RFC3339, q.Get("start")); err == nil {
			startMs = t.UnixMilli()
		}
	}
	if endMs == 0 && q.Get("end") != "" {
		if t, err := time.Parse(time.RFC3339, q.Get("end")); err == nil {
			endMs = t.UnixMilli()
		}
	}
	if startMs <= 0 {
		return httpx.Invalid("startAt", "Нужно время начала слота (startAt в unix ms или start в RFC3339)")
	}
	partialCal, missingCal := s.calendarCoverage(r.Context(), p.User.ID)
	if q.Get("calendarPartial") == "1" {
		partialCal = true
	}
	out, err := s.checkUTCSlotOverlapsWithCoverage(r.Context(), p.User.ID, startMs, endMs, q.Get("excludeMarkId"), partialCal, missingCal)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (s *Service) handleCaseQuestions(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	qs, err := s.CaseQuestions(r.Context(), p.User.ID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"questions": qs})
	return nil
}

func (s *Service) handleMissedCases(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	since := s.d.Now().Add(-24 * time.Hour)
	if v, err := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64); err == nil && v > 0 {
		since = time.UnixMilli(v)
	}
	items, err := s.MissedCases(r.Context(), p.User.ID, since)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Service) handleGetCase(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	c, err := s.GetCase(r.Context(), p.User.ID, r.PathValue("id"))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, c)
	return nil
}

// markInput is a mark as a chat or a plugin writes it: the time as said («завтра 20:00», next_week, 2027-01-09) or
// RFC3339; the hub computes the moment and its precision.
type markInput struct {
	CaseMark
	When     string `json:"when,omitempty"`
	EndWhen  string `json:"endWhen,omitempty"`
	Wait     string `json:"wait,omitempty"`
	Duration string `json:"duration,omitempty"`
	Offset   string `json:"offset,omitempty"`
	Why      string `json:"why,omitempty"`
}

func (s *Service) handleUpsertMark(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in markInput
	if err := readJSON(r, &in); err != nil {
		return err
	}
	m, err := s.markOfInput(in)
	if err != nil {
		return caseErr(err)
	}
	out, moved, err := s.UpsertMark(r.Context(), p.User.ID, r.PathValue("id"), m, in.Why, "")
	if err != nil {
		return caseErr(err)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"mark": out, "moved": moved})
	return nil
}

func (s *Service) handleMoveMark(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		markInput
		CascadeReview bool `json:"cascadeReview,omitempty"`
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	m, err := s.markOfInput(in.markInput)
	if err != nil {
		return caseErr(err)
	}
	out, err := s.MoveMark(r.Context(), p.User.ID, r.PathValue("mark"), m, in.Why, "", in.CascadeReview)
	if err != nil {
		return caseErr(err)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"mark": out})
	return nil
}

func (s *Service) handleCaseLifecycle(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		Lifecycle string `json:"lifecycle"`
		Why       string `json:"why"`
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if err := s.SetCaseLifecycle(r.Context(), p.User.ID, r.PathValue("id"), in.Lifecycle, in.Why, "person"); err != nil {
		return caseErr(err)
	}
	return s.handleGetCase(w, r, p)
}

func (s *Service) handleMarkStatus(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct{ Status, Why string }
	if err := readJSON(r, &in); err != nil {
		return err
	}
	c, err := s.GetCase(r.Context(), p.User.ID, r.PathValue("id"))
	if err != nil {
		return err
	}
	markID := r.PathValue("mark")
	found := false
	for _, m := range c.Marks {
		found = found || m.ID == markID
	}
	if !found {
		return httpx.New(http.StatusNotFound, "mark_not_found", "Отметка не найдена")
	}
	m, err := s.SetMarkStatus(r.Context(), p.User.ID, markID, in.Status, in.Why, "person")
	if err != nil {
		return caseErr(err)
	}
	httpx.WriteJSON(w, http.StatusOK, m)
	return nil
}

func (s *Service) handleAddFact(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var f CaseFact
	if err := readJSON(r, &f); err != nil {
		return err
	}
	if f.SourceKind == "" {
		f.SourceKind = "person"
	}
	if f.CreatedBy == "" {
		f.CreatedBy = "person"
	}
	id, err := s.AddCaseFact(r.Context(), p.User.ID, r.PathValue("id"), f, "")
	if err != nil {
		return caseErr(err)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"id": id})
	return nil
}

func (s *Service) handleAddKeys(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		Keys []CaseKey `json:"keys"`
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	n, err := s.AddCaseKeys(r.Context(), p.User.ID, r.PathValue("id"), in.Keys)
	if err != nil {
		return caseErr(err)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"added": n})
	return nil
}

func (s *Service) handleAddMember(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var m CaseMember
	if err := readJSON(r, &m); err != nil {
		return err
	}
	if err := s.UpsertCaseMember(r.Context(), p.User.ID, r.PathValue("id"), m); err != nil {
		return caseErr(err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Service) handleCasePhase(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		Phase      string `json:"phase"`
		Resolution string `json:"resolution"`
		Why        string `json:"why"`
		IfMatch    int64  `json:"ifMatch"` // the version the edit was made against; 0: any
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if err := s.SetCasePhase(r.Context(), p.User.ID, r.PathValue("id"), in.Phase, in.Resolution, in.Why, "person", in.IfMatch); err != nil {
		return caseErr(err)
	}
	return s.handleGetCase(w, r, p)
}

// handleCaseAttention is the person's gesture on a focus/alert line: «уже ответил» (answered), «неактуально»
// (irrelevant), «не важно» (not_alert), or «напомнить через» (snooze with until unix ms).
func (s *Service) handleCaseAttention(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		Action string `json:"action"`
		Until  int64  `json:"until,omitempty"`
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if in.Action == "snooze" {
		if err := s.SnoozeAttention(r.Context(), p.User.ID, r.PathValue("id"), in.Until); err != nil {
			return caseErr(err)
		}
		return s.handleCaseFocus(w, r, p)
	}
	if err := s.DismissAttention(r.Context(), p.User.ID, r.PathValue("id"), in.Action); err != nil {
		return caseErr(err)
	}
	return s.handleCaseFocus(w, r, p)
}

// handleMergeCase is «это то же дело»: the person's gesture merges at once, and the merge can be undone.
func (s *Service) handleMergeCase(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		Into string `json:"into"`
		Why  string `json:"why"`
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if err := s.MergeCases(r.Context(), p.User.ID, r.PathValue("id"), in.Into, firstNonEmpty(in.Why, "ты сказал: это то же дело"), "person"); err != nil {
		return caseErr(err)
	}
	c, err := s.GetCase(r.Context(), p.User.ID, in.Into)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, c)
	return nil
}

func (s *Service) handleUndoCaseLog(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	if err := s.UndoCaseLog(r.Context(), p.User.ID, r.PathValue("entry"), "person"); err != nil {
		return caseErr(err)
	}
	return s.handleGetCase(w, r, p)
}

// handleUnlinkEvent takes a wrong event off a case; what its run changed in the case rolls back.
func (s *Service) handleUnlinkEvent(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		Why string `json:"why"`
	}
	_ = readJSON(r, &in)
	n, err := s.UnlinkCaseEvent(r.Context(), p.User.ID, r.PathValue("id"), r.PathValue("event"), firstNonEmpty(in.Why, "ты сказал: не про это дело"))
	if err != nil {
		return caseErr(err)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"undone": n})
	return nil
}

func (s *Service) handleAnswerQuestion(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		Keep string `json:"keep"` // the fact that is right
		Text string `json:"text"` // or the right answer in words
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if err := s.AnswerCaseQuestion(r.Context(), p.User.ID, r.PathValue("id"), in.Keep, in.Text); err != nil {
		return caseErr(err)
	}
	return s.handleGetCase(w, r, p)
}

// CaseCall is one call of the cases from a machine (`harnessly dot case …`, the MCP tools, a plugin): the same
// operations as the HTTP API, as the person whose machine calls.
type CaseCall struct {
	Action  string      `json:"action"` // list, get, focus, questions, missed, mark, mark-status, fact, keys, member, phase, attention, merge, undo, unlink, answer
	ID      string      `json:"id,omitempty"`
	All     bool        `json:"all,omitempty"`
	Mark    *markInput  `json:"mark,omitempty"`
	MarkID  string      `json:"markId,omitempty"`
	Status  string      `json:"status,omitempty"`
	Fact    *CaseFact   `json:"fact,omitempty"`
	Keys    []CaseKey   `json:"keys,omitempty"`
	Member  *CaseMember `json:"member,omitempty"`
	Phase   string      `json:"phase,omitempty"`
	Text    string      `json:"text,omitempty"` // resolution, attention action, answer in words
	Why     string      `json:"why,omitempty"`
	IfMatch int64       `json:"ifMatch,omitempty"`
	Into    string      `json:"into,omitempty"`
	Entry   string      `json:"entry,omitempty"` // a history line to undo
	Event   string      `json:"event,omitempty"`
	Keep    string      `json:"keep,omitempty"`
}

// HandleCaseCall runs a CaseCall for the person.
func (s *Service) HandleCaseCall(ctx context.Context, userID string, c CaseCall) (any, error) {
	get := func() (any, error) { return s.GetCase(ctx, userID, c.ID) }
	switch c.Action {
	case "list":
		cs, err := s.ListCases(ctx, userID, c.All)
		return map[string]any{"cases": cs}, err
	case "get":
		return get()
	case "focus":
		return s.CaseFocus(ctx, userID)
	case "questions":
		qs, err := s.CaseQuestions(ctx, userID)
		return map[string]any{"questions": qs}, err
	case "missed":
		items, err := s.MissedCases(ctx, userID, s.d.Now().Add(-24*time.Hour))
		return map[string]any{"items": items}, err
	case "mark":
		if c.Mark == nil {
			return nil, httpx.Invalid("mark", "Нужна отметка")
		}
		m, err := s.markOfInput(*c.Mark)
		if err != nil {
			return nil, caseErr(err)
		}
		out, moved, err := s.UpsertMark(ctx, userID, c.ID, m, firstNonEmpty(c.Mark.Why, c.Why), "")
		return map[string]any{"mark": out, "moved": moved}, caseErr(err)
	case "mark-status":
		cs, err := s.GetCase(ctx, userID, c.ID)
		if err != nil {
			return nil, err
		}
		for _, m := range cs.Marks {
			if m.ID == c.MarkID {
				out, err := s.SetMarkStatus(ctx, userID, c.MarkID, c.Status, c.Why, "person")
				return out, caseErr(err)
			}
		}
		return nil, httpx.New(http.StatusNotFound, "mark_not_found", "Отметка не найдена")
	case "move-mark":
		if c.Mark == nil || c.MarkID == "" {
			return nil, httpx.Invalid("mark", "Нужны markId и новая отметка")
		}
		m, err := s.markOfInput(*c.Mark)
		if err != nil {
			return nil, caseErr(err)
		}
		out, err := s.MoveMark(ctx, userID, c.MarkID, m, firstNonEmpty(c.Mark.Why, c.Why), "", false)
		return map[string]any{"mark": out}, caseErr(err)
	case "lifecycle":
		if err := s.SetCaseLifecycle(ctx, userID, c.ID, c.Text, c.Why, "person"); err != nil {
			return nil, caseErr(err)
		}
		return get()
	case "fact":
		if c.Fact == nil {
			return nil, httpx.Invalid("fact", "Нужен пункт")
		}
		f := *c.Fact
		f.SourceKind, f.CreatedBy = firstNonEmpty(f.SourceKind, "person"), firstNonEmpty(f.CreatedBy, "person")
		id, err := s.AddCaseFact(ctx, userID, c.ID, f, "")
		return map[string]any{"id": id}, caseErr(err)
	case "keys":
		n, err := s.AddCaseKeys(ctx, userID, c.ID, c.Keys)
		return map[string]any{"added": n}, caseErr(err)
	case "member":
		if c.Member == nil {
			return nil, httpx.Invalid("member", "Нужен человек")
		}
		if err := s.UpsertCaseMember(ctx, userID, c.ID, *c.Member); err != nil {
			return nil, caseErr(err)
		}
		return get()
	case "phase":
		if err := s.SetCasePhase(ctx, userID, c.ID, c.Phase, c.Text, c.Why, "person", c.IfMatch); err != nil {
			return nil, caseErr(err)
		}
		return get()
	case "attention":
		if err := s.DismissAttention(ctx, userID, c.ID, c.Text); err != nil {
			return nil, caseErr(err)
		}
		return s.CaseFocus(ctx, userID)
	case "merge":
		if err := s.MergeCases(ctx, userID, c.ID, c.Into, firstNonEmpty(c.Why, "ты сказал: это то же дело"), "person"); err != nil {
			return nil, caseErr(err)
		}
		return s.GetCase(ctx, userID, c.Into)
	case "undo":
		if err := s.UndoCaseLog(ctx, userID, c.Entry, "person"); err != nil {
			return nil, caseErr(err)
		}
		return get()
	case "unlink":
		n, err := s.UnlinkCaseEvent(ctx, userID, c.ID, c.Event, firstNonEmpty(c.Why, "ты сказал: не про это дело"))
		return map[string]any{"undone": n}, caseErr(err)
	case "answer":
		if err := s.AnswerCaseQuestion(ctx, userID, c.ID, c.Keep, c.Text); err != nil {
			return nil, caseErr(err)
		}
		return get()
	}
	return nil, httpx.Invalid("action", "Неизвестное действие с делом: "+c.Action)
}

// markOfInput turns a mark as said into a mark: the hub computes the moment from the words and now.
func (s *Service) markOfInput(in markInput) (CaseMark, error) {
	m := in.CaseMark
	now := s.d.Now()
	if in.When != "" {
		wh, err := ResolveWhen(in.When, now, m.TZ)
		if err != nil {
			return m, err
		}
		m.At, m.Precision = wh.At, wh.Precision
		if wh.Fuzzy && (m.Kind == MarkDeadline || m.Kind == "") {
			m.Kind, m.EndAt, m.SoftEdges = MarkWindow, wh.End, true
		} else if wh.End > 0 && m.EndAt == 0 {
			m.EndAt = wh.End
		}
	}
	if in.EndWhen != "" {
		wh, err := ResolveWhen(in.EndWhen, now, m.TZ)
		if err != nil {
			return m, err
		}
		m.EndAt = wh.At
	}
	for _, d := range []struct {
		raw string
		dst *int64
	}{{in.Wait, &m.WaitMs}, {in.Duration, &m.DurationMs}, {in.Offset, &m.OffsetMs}} {
		if strings.TrimSpace(d.raw) == "" {
			continue
		}
		v, err := ParseDuration(d.raw)
		if err != nil {
			return m, err
		}
		*d.dst = v
	}
	m.CreatedBy = firstNonEmpty(m.CreatedBy, "person")
	return m, nil
}
