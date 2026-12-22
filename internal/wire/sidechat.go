package wire

import (
	"net/http"

	"github.com/ly-solutions/harnessly/internal/jsonlog"
)

// sideChat serves POST /api/v2/conversations/{id}/side-chat {question, excerpts?, history?, model?}: a side question
// about the conversation, answered by a stream of server-sent frames the Legacy side chat has (data: {"type":"delta",
// "text"}, then {"type":"done","text","costUsd"?} or {"type":"error","code","message"}, and `: ping` comments). A
// question that cannot start is a JSON {error, code} with a status: 400 bad request, 404 no such conversation, 409
// no-session (the agent has no saved session yet) or busy (the previous question still runs), 422 unsupported (not a
// Claude conversation).
func (s *Server) sideChat(w http.ResponseWriter, r *http.Request, conv string) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.SideChat == nil {
		refuse(w, RefuseNotFound)
		return
	}
	if !ValidConvID(conv) {
		refuse(w, RefuseBadRequest)
		return
	}
	switch err := s.SideChat(w, r, conv); {
	case err == nil:
	case s.NotFound != nil && s.NotFound(err):
		refuse(w, RefuseNotFound)
	default:
		jsonlog.Log("warn", "v2: side chat failed", jsonlog.F{K: "conversation", V: conv}, jsonlog.F{K: "error", V: err.Error()})
		refuse(w, RefuseInternal)
	}
}

// computerLive serves the card of the chat's live session (Server.ComputerLive).
func (s *Server) computerLive(w http.ResponseWriter, r *http.Request, conv string, rest []string) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.ComputerLive == nil {
		refuse(w, RefuseNotFound)
		return
	}
	if !ValidConvID(conv) || len(rest) == 1 && !validLiveTask(rest[0]) {
		refuse(w, RefuseBadRequest)
		return
	}
	switch err := s.ComputerLive(w, r, conv, rest); {
	case err == nil:
	case s.NotFound != nil && s.NotFound(err):
		refuse(w, RefuseNotFound)
	default:
		jsonlog.Log("warn", "v2: computer live failed", jsonlog.F{K: "conversation", V: conv}, jsonlog.F{K: "error", V: err.Error()})
		refuse(w, RefuseInternal)
	}
}

// validLiveTask: a task id of a live session (lt_ and letters and digits).
func validLiveTask(id string) bool {
	if len(id) < 4 || len(id) > 64 || id[:3] != "lt_" {
		return false
	}
	for _, c := range id[3:] {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// computerPlan serves POST /api/v2/conversations/{id}/computer/plan {system, messages, maxTokens?}: one planning step of
// an agent on the person's computer, made by the conversation's own provider and account, as an NDJSON stream.
// A step that cannot start is a JSON {error, code} with a status: 400 bad-request, 404 no such conversation, 409 busy,
// 413 too large, 422 unsupported, 429 quota, 503 unavailable.
func (s *Server) computerPlan(w http.ResponseWriter, r *http.Request, conv string) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.ComputerPlan == nil {
		refuse(w, RefuseNotFound)
		return
	}
	if !ValidConvID(conv) {
		refuse(w, RefuseBadRequest)
		return
	}
	switch err := s.ComputerPlan(w, r, conv); {
	case err == nil:
	case s.NotFound != nil && s.NotFound(err):
		refuse(w, RefuseNotFound)
	default:
		jsonlog.Log("warn", "v2: computer plan failed", jsonlog.F{K: "conversation", V: conv}, jsonlog.F{K: "error", V: err.Error()})
		refuse(w, RefuseInternal)
	}
}
