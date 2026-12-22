package main

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/memsync"
)

// The routes of the person's Claude Code memory (memory_follow.go, docs/hub/memory-sync.md) for the harnessly CLI. The
// page has it in routes_sync.go.
//
//	GET  /api/cli/memory                  {enabled, last, state, waiting} (harnessly memory status)
//	POST /api/cli/memory/sync {cwd}       sync again: the project in cwd, or every project synced before

type memoryStatus struct {
	Enabled bool            `json:"enabled"`
	Last    *memsync.Report `json:"last"`
	// State is what is true of the sync now, Waiting the projects the hub has notes of and this machine no folder.
	State   *syncView                `json:"state,omitempty"`
	Waiting []hubproto.MemoryProject `json:"waiting,omitempty"`
}

func memoryRoutes(d deps) []gate.Route {
	m := memoryFor(d)
	if m != nil {
		memorySync.Store(m)
	}
	route := func(p string, h http.HandlerFunc) gate.Route {
		return gate.Route{Match: func(r *http.Request) bool { return pathIs(r, p) }, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if d.CLI == nil || !d.CLI.OK(r) {
				peerJSON(w, http.StatusForbidden, map[string]string{"error": "Forbidden"})
				return
			}
			h(w, r)
		})}
	}
	return []gate.Route{
		route("/api/cli/memory", func(w http.ResponseWriter, r *http.Request) {
			st := memoryStatus{Enabled: m.served()}
			if m.served() {
				st.Last, st.State, st.Waiting = m.last(), m.view(), m.missing()
			}
			peerJSON(w, http.StatusOK, st)
		}),
		route("/api/cli/memory/sync", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				peerJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST {cwd}"})
				return
			}
			if !m.served() {
				peerJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "memory sync is off on this machine (RUNTIME_MEMORY_SYNC_URL is not set)"})
				return
			}
			var b struct {
				Cwd string `json:"cwd"`
			}
			_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&b)
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
			defer cancel()
			peerJSON(w, http.StatusOK, m.byHand(ctx, b.Cwd))
		}),
	}
}
