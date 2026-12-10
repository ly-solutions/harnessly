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

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hubproto"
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
	if p == "/api/cli/dot/graph" && r.Method == http.MethodPost {
		return hubproto.RoutinesCall{Op: "dot_graph"}, true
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

func routinesRoutes(d deps) []gate.Route {
	return []gate.Route{{
		Match: func(r *http.Request) bool { _, ok := routinesCall(r); return ok },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !(d.SessionOK != nil && d.SessionOK(r)) && !(d.CLI != nil && d.CLI.OK(r)) {
				peerJSON(w, http.StatusForbidden, map[string]string{"error": "Forbidden"})
				return
			}
			call, _ := routinesCall(r)
			if call.Op == "create" || call.Op == "update" || call.Op == "fire" || call.Op == "watch_add" || call.Op == "watchers" || call.Op == "dot_replay" || call.Op == "dot_replay_result" || call.Op == "dot_filter_report" || call.Op == "dot_cost" || call.Op == "dot_case" || call.Op == "dot_sources" || call.Op == "dot_graph" || call.Op == "dot_feedback" || call.Op == "dot_questions" {
				raw, err := io.ReadAll(io.LimitReader(r.Body, 200<<10))
				if err != nil || !json.Valid(raw) {
					peerJSON(w, http.StatusBadRequest, map[string]string{"error": "Тело задачи — JSON"})
					return
				}
				call.Body = raw
			}
			status, raw, err := agent.CallLocal(nil, d.DataDir, os.Getenv("RUNTIME_AGENT_TOKEN_HEADER"), agent.RoutinesRoute, call, routinesTimeout)
			if err != nil {
				peerJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Регулярные задачи живут в хабе, а эта машина не подключена к нему: " + err.Error()})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(status)
			_, _ = w.Write(raw)
		}),
	}}
}
