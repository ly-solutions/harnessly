package dot

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
)

// mountCases mounts the cases' API: the case, its marks, knowledge, people, keys, history and undo, the
// focus «Сейчас важно», the questions of the cases, the person's gestures (уже ответил, неактуально, это то же дело).
func (s *Service) mountCases(mux *http.ServeMux) {
	mux.Handle("GET /api/dot/cases/focus", s.d.Require(s.withGate(s.handleCaseFocus)))
	mux.Handle("GET /api/dot/rail", s.d.Require(s.withGate(s.handleRail)))
	mux.Handle("POST /api/dot/cases/{id}/attention", s.d.Require(s.withGate(s.handleCaseAttention)))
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
