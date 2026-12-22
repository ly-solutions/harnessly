package main

import (
	"net/http"
	"os"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/resetnews"
)

// The news of Codex resets (internal/resetnews) for a page this runtime serves itself:
//
//	GET /api/v2/codex-resets   a page session. {on, announced?, last?, forecast?, source?, checkedAt?, failed?}
//
// RUNTIME_CODEX_RESETS_URL names the sources, separated by commas in the order they are asked, or turns them off. A page
// of a hub asks the hub, which has the same answer for all its people (HUB_CODEX_RESETS_URL).

func newResetNews() *resetnews.Checker {
	urls, err := resetnews.ParseURLs(os.Getenv("RUNTIME_CODEX_RESETS_URL"))
	if err != nil {
		agent.Log("warn", "RUNTIME_CODEX_RESETS_URL is not understood: no news of Codex resets", agent.F{K: "error", V: err.Error()})
	}
	return &resetnews.Checker{URLs: urls,
		Log: func(msg string, err error) { agent.Log("info", msg, agent.F{K: "error", V: err.Error()}) }}
}

func codexResetsRoute(d deps, c *resetnews.Checker) gate.Route {
	return gate.Route{
		Match: func(r *http.Request) bool { return pathIs(r, "/api/v2/codex-resets") },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", "GET")
				peerJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
				return
			}
			if !d.SessionOK(r) {
				peerJSON(w, http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
				return
			}
			peerJSON(w, http.StatusOK, c.News(r.Context()))
		}),
	}
}
