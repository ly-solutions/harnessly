package main

import (
	"net/http"
	"path/filepath"

	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/sameorigin"
)

// The pages of connected servers' cards (MCP Apps): the hub keeps them when a tool's answer names a ui://
// resource, and the chat reads one by its id to draw it in a sandbox of its own.

func mcpUICards(d deps) *mcpconn.UICards {
	return &mcpconn.UICards{Dir: filepath.Join(d.DataDir, "mcp-ui-cards")}
}

func mcpUICardRoutes(d deps) []gate.Route {
	handle := func(w http.ResponseWriter, r *http.Request) {
		if sameorigin.Refuse(w, r) {
			return
		}
		if !d.SessionOK(r) {
			secretJSON(w, http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
			return
		}
		if r.Method != http.MethodGet {
			secretJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
			return
		}
		c, err := mcpUICards(d).Get(r.URL.Query().Get("id"))
		if err != nil {
			secretJSON(w, http.StatusNotFound, map[string]string{"error": "no-card"})
			return
		}
		secretJSON(w, http.StatusOK, c)
	}
	return []gate.Route{{Match: func(r *http.Request) bool { return pathIs(r, platformAPI+"/mcp-ui-card") }, Handler: http.HandlerFunc(handle)}}
}
