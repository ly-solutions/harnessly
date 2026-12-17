package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/panel"
)

// The person's routines — recurring agent tasks the hub schedules and runs (docs/hub/routines.md). The
// runtime only carries the calls: the page (a session) and the `harnessly routine` command and tools (the CLI token)
// ask here, the machine's agent signs the call and the hub acts for the machine's owner.
//
//	GET    <p>/routines              the routines with their last runs and next starts
//	GET    <p>/routines?chat=<conv>  the routine whose run the chat is, the run and the routine's last runs
//	POST   <p>/routines              make one {name, promptTemplate, trigger, routine, model, …}
//	GET    <p>/routines/{id}         one routine
//	PATCH  <p>/routines/{id}         change it (enabled, routine, state: "" clears the memory, …)
//	DELETE <p>/routines/{id}
//	POST   <p>/routines/{id}/run     run it now
//	POST   <p>/routines/{id}/fire    run it now with a text {text}
//	POST   <p>/routines/{id}/fire-key  a new key to fire it from outside, shown once
//	GET    <p>/routines/{id}/runs    its runs, newest first (?limit=)

const routinesTimeout = 25 * time.Second

var routinesPathRe = regexp.MustCompile(`^/api/[^/]+/routines(?:/([^/]+))?(?:/(run|runs|fire|fire-key))?$`)

func routinesCall(r *http.Request) (hubproto.RoutinesCall, bool) {
	p := strings.TrimPrefix(r.URL.Path, "/agents")
	if p == "/api/cli/dot/replay" && r.Method == http.MethodPost {
		return hubproto.RoutinesCall{Op: "dot_replay"}, true
	}
	if p == "/api/cli/dot/replay-result" && r.Method == http.MethodPost {
		return hubproto.RoutinesCall{Op: "dot_replay_result"}, true
	}
	if p == "/api/cli/dot/filter-report" && r.Method == http.MethodPost {
		return hubproto.RoutinesCall{Op: "dot_filter_report"}, true
	}
	if p == "/api/cli/dot/questions" && r.Method == http.MethodPost {
		return hubproto.RoutinesCall{Op: "dot_questions"}, true
	}
	if p == "/api/cli/dot/feedback" && r.Method == http.MethodPost {
		return hubproto.RoutinesCall{Op: "dot_feedback"}, true
	}
	if p == "/api/cli/dot/cost" && r.Method == http.MethodPost {
		return hubproto.RoutinesCall{Op: "dot_cost"}, true
	}
	if p == "/api/cli/dot/case" && r.Method == http.MethodPost {
		return hubproto.RoutinesCall{Op: "dot_case"}, true
	}
	if p == "/api/cli/dot/sources" && r.Method == http.MethodPost {
		return hubproto.RoutinesCall{Op: "dot_sources"}, true
	}
	if p == "/api/cli/dot/memory" && r.Method == http.MethodPost {
		return hubproto.RoutinesCall{Op: "dot_memory"}, true
	}
	if p == "/api/cli/dot/graph" && r.Method == http.MethodPost {
		return hubproto.RoutinesCall{Op: "dot_graph"}, true
	}
	if p == "/api/cli/chat/search" && r.Method == http.MethodPost {
		return hubproto.RoutinesCall{Op: "chat_search"}, true
	}
	if p == "/api/cli/dot/watch" && r.Method == http.MethodPost {
		return hubproto.RoutinesCall{Op: "watch_add"}, true
	}
	if p == "/api/cli/dot/watchers" && r.Method == http.MethodPost {
		return hubproto.RoutinesCall{Op: "watchers"}, true
	}
	if !strings.HasPrefix(p, platformAPI+"/routines") && !strings.HasPrefix(p, "/api/cli/routines") {
		return hubproto.RoutinesCall{}, false
	}
	m := routinesPathRe.FindStringSubmatch(p)
	if m == nil {
		return hubproto.RoutinesCall{}, false
	}
	id, tail := m[1], m[2]
	c := hubproto.RoutinesCall{ID: id}
	switch {
	case id == "" && r.Method == http.MethodGet && r.URL.Query().Get("chat") != "":
		c.Op, c.ID = "chat", r.URL.Query().Get("chat")
		c.Limit, _ = strconv.Atoi(r.URL.Query().Get("limit"))
	case id == "" && r.Method == http.MethodGet:
		c.Op = "list"
	case id == "" && r.Method == http.MethodPost:
		c.Op = "create"
	case tail == "" && r.Method == http.MethodGet:
		c.Op = "get"
	case tail == "" && r.Method == http.MethodPatch:
		c.Op = "update"
	case tail == "" && r.Method == http.MethodDelete:
		c.Op = "delete"
	case tail == "run" && r.Method == http.MethodPost:
		c.Op = "run"
	case tail == "fire" && r.Method == http.MethodPost:
		c.Op = "fire"
	case tail == "fire-key" && r.Method == http.MethodPost:
		c.Op = "firekey"
	case tail == "runs" && r.Method == http.MethodGet:
		c.Op = "runs"
		c.Limit, _ = strconv.Atoi(r.URL.Query().Get("limit"))
	default:
		return hubproto.RoutinesCall{}, false
	}
	return c, true
}

// The CLI finds its layout tab by tmux session. In v2 that tab can be replaced
// on resume. Resolve it to the durable conversation ID before the hub saves it.
func (v *v2Live) routineChat(tab string) string {
	if v == nil || v.rt == nil || v.c == nil || v.c.cfg.Tmux == nil || v.rt.Has(tab) {
		return tab
	}
	id, _ := v.rt.FindSession(func(session string) bool {
		_, _, t, ok := v.c.cfg.Tmux.ParseSessionName(session)
		return ok && t == tab
	})
	return id
}

func routineChatBody(raw json.RawMessage, resolve func(string) string) json.RawMessage {
	var body, spec map[string]json.RawMessage
	var tab string
	if json.Unmarshal(raw, &body) != nil || json.Unmarshal(body["routine"], &spec) != nil ||
		json.Unmarshal(spec["chatId"], &tab) != nil || tab == "" {
		return raw
	}
	id := resolve(tab)
	if id == "" || id == tab {
		return raw
	}
	spec["chatId"], _ = json.Marshal(id)
	next, err := json.Marshal(spec)
	if err != nil {
		return raw
	}
	body["routine"] = next
	result, err := json.Marshal(body)
	if err != nil {
		return raw
	}
	return result
}

// A successful save, not a tool name in the transcript, invalidates the creating chat's
// routines view. The persisted pane reload carries no rule ID, title or contents.
// The page reads its own list, including on first visit when no intent is left.
func routineCreated(d deps, call hubproto.RoutinesCall, caller string, status int, raw []byte) {
	if call.Op != "create" || status < 200 || status >= 300 || d.ChatWork == nil {
		return
	}
	var saved struct {
		Routine struct {
			ID      string
			Routine struct{ ChatID string }
		}
	}
	if json.Unmarshal(raw, &saved) != nil || saved.Routine.ID == "" {
		return
	}
	chat := saved.Routine.Routine.ChatID
	if chat == "" || (caller != "" && caller != chat) {
		return
	}
	if caller == "" {
		// The CLI attaches its current chat in the request; never route an unrelated response.
		var request struct{ Routine struct{ ChatID string } }
		if json.Unmarshal(call.Body, &request) != nil || request.Routine.ChatID != chat {
			return
		}
	}
	if live, ok := d.ChatWork().(interface{ routineChanged(string) }); ok {
		live.routineChanged(chat)
	}
}

func (v *v2Live) routineChanged(chat string) {
	if v == nil || v.c == nil || v.c.intents == nil {
		return
	}
	if tab := v.c.chatTab(chat); tab != "" {
		v.c.intents.Add(tab, panel.Command{Kind: "open", Tab: "app", Target: "harnessly.routines", Auto: true, Reload: true}.JSON())
	}
}

func routinesRoutes(d deps) []gate.Route {
	return []gate.Route{{
		Match: func(r *http.Request) bool { _, ok := routinesCall(r); return ok },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !(d.SessionOK != nil && d.SessionOK(r)) && !(d.CLI != nil && d.CLI.OK(r)) {
				peerJSON(w, http.StatusForbidden, map[string]string{"error": "Forbidden"})
				return
			}
			call, _ := routinesCall(r)
			if call.Op == "create" || call.Op == "update" || call.Op == "fire" || call.Op == "watch_add" || call.Op == "watchers" || call.Op == "dot_replay" || call.Op == "dot_replay_result" || call.Op == "dot_filter_report" || call.Op == "dot_cost" || call.Op == "dot_case" || call.Op == "dot_sources" || call.Op == "dot_graph" || call.Op == "dot_memory" || call.Op == "chat_search" || call.Op == "dot_feedback" || call.Op == "dot_questions" {
				raw, err := io.ReadAll(io.LimitReader(r.Body, 200<<10))
				if err != nil || !json.Valid(raw) {
					peerJSON(w, http.StatusBadRequest, map[string]string{"error": "Тело задачи — JSON"})
					return
				}
				call.Body = raw
			}
			if call.Op == "create" && d.ChatWork != nil && strings.TrimPrefix(r.URL.Path, "/agents") == "/api/cli/routines" {
				if live, ok := d.ChatWork().(*v2Live); ok {
					call.Body = routineChatBody(call.Body, live.routineChat)
				}
			}
			status, raw, err := relayRoutine(r.Context(), d.DataDir, os.Getenv("RUNTIME_AGENT_TOKEN_HEADER"), call)
			if err != nil {
				peerJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Регулярные задачи живут в хабе, а эта машина не подключена к нему: " + err.Error()})
				return
			}
			routineCreated(d, call, "", status, raw)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(status)
			_, _ = w.Write(raw)
		}),
	}}
}
