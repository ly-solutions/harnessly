package main

import (
	"context"
	"net/http"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/sameorigin"
)

// What follows the person, in one place: Settings → Machines. The person's page: a page session, same origin.
//
//	GET  <platform>/sync                {accounts?, connections?, mcp?, memory?, settings?: syncView} — one that this machine
//	                                    has nothing to follow with is left out
//	PUT  <platform>/sync/memory {on}    the switch of the memory -> {sync: syncView}
//	POST <platform>/sync/memory         one round of it now -> {sync: syncView}
//	PUT, POST <platform>/sync/mcp       the same of the MCP services (mcp_sync.go)
//	PUT, POST <platform>/sync/settings  the same for the settings of harnessly itself (settings_follow.go)
//
// The accounts and the connections have their switches on their own pages (routes_extproviders.go, connections_sync.go).

type personSync struct {
	Accounts    *syncView `json:"accounts,omitempty"`
	Connections *syncView `json:"connections,omitempty"`
	MCP         *syncView `json:"mcp,omitempty"`
	Memory      *syncView `json:"memory,omitempty"`
	Settings    *syncView `json:"settings,omitempty"`
}

func personSyncOf(d deps) personSync {
	var out personSync
	if a := accountSyncFor(d); a.hub() {
		v := a.view()
		out.Accounts = &v
	}
	out.Connections = connSyncView(d, connectionsFor(d))
	out.MCP = mcpSyncView(d, mcpFor(d))
	if m := memoryFor(d); m.served() {
		out.Memory = m.view()
	}
	out.Settings = settingsFollowFor(d).view()
	return out
}

func personSyncRoutes(d deps) []gate.Route {
	route := func(path string, h http.HandlerFunc) gate.Route {
		return gate.Route{Match: func(r *http.Request) bool { return pathIs(r, platformAPI+path) }, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if d.SessionOK == nil || !d.SessionOK(r) {
				secretJSON(w, http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
				return
			}
			if r.Method != http.MethodGet && sameorigin.Refuse(w, r) {
				return
			}
			h(w, r)
		})}
	}
	return []gate.Route{
		route("/sync", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				secretJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
				return
			}
			secretJSON(w, http.StatusOK, personSyncOf(d))
		}),
		route("/sync/mcp", func(w http.ResponseWriter, r *http.Request) { mcpSyncRoute(d, w, r) }),
		route("/sync/settings", func(w http.ResponseWriter, r *http.Request) {
			f := settingsFollowFor(d)
			switch {
			case r.Method != http.MethodPut && r.Method != http.MethodPost:
				secretJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
				return
			case !f.served():
				noHubList(w)
				return
			case r.Method == http.MethodPost:
				_ = f.sync.Round(r.Context())
			default:
				on, ok := readSwitch(w, r)
				if !ok {
					return
				}
				if err := f.turn(on); err != nil {
					refusePinned(w, err)
					return
				}
				agent.Log("info", "settings: the sync was switched", agent.F{K: "on", V: on})
			}
			secretJSON(w, http.StatusOK, map[string]any{"sync": f.view()})
		}),
		route("/sync/memory", func(w http.ResponseWriter, r *http.Request) {
			m := memoryFor(d)
			switch {
			case r.Method != http.MethodPut && r.Method != http.MethodPost:
				secretJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
				return
			case !m.served():
				noHubList(w)
				return
			case r.Method == http.MethodPost:
				ctx, cancel := context.WithTimeout(r.Context(), memoryCall)
				defer cancel()
				_ = m.round(ctx)
			default:
				on, ok := readSwitch(w, r)
				if !ok {
					return
				}
				if err := m.turn(on); err != nil {
					refusePinned(w, err)
					return
				}
				agent.Log("info", "memory: the sync was switched", agent.F{K: "on", V: on})
			}
			secretJSON(w, http.StatusOK, map[string]any{"sync": m.view()})
		}),
	}
}
