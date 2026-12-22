package wire

import (
	"net/http"
	"strings"

	"github.com/ly-solutions/harnessly/internal/sameorigin"
)

// crossSite: see sameorigin.CrossSite. It guards what a person's session must not do for any page that asks.
func crossSite(r *http.Request) bool { return sameorigin.CrossSite(r) }

// guarded: the requests that must not come from another origin.
func guarded(p string, r *http.Request) bool {
	switch {
	case p == "socket", p == "replica", p == "terminal", p == "voice", p == "designly/create", p == "designly/pin", p == "designly/chat", p == "designly/demo", p == "designly/from-html":
		return true
	case p == "machine/processes/stop", p == "search", p == "file-bytes", p == "pane-selection", strings.HasPrefix(p, "move/"):
		return true
	case p == "uploads", strings.HasPrefix(p, "uploads/"):
		return r.Method != http.MethodGet && r.Method != http.MethodHead
	case p == "me/settings", p == "me/looks", p == "runtime-settings", strings.HasPrefix(p, "agent-settings/"), p == "providers", strings.HasPrefix(p, "providers/"), strings.HasPrefix(p, "agents/"):
		return r.Method != http.MethodGet && r.Method != http.MethodHead
	case strings.HasPrefix(p, "conversations/") && strings.HasSuffix(p, "/side-chat"):
		return true
	case strings.HasPrefix(p, "conversations/") && strings.HasSuffix(p, "/computer/plan"):
		return true
	case strings.HasPrefix(p, "conversations/") && strings.Contains(p, "/computer/live"):
		return r.Method != http.MethodGet && r.Method != http.MethodHead
	case strings.HasPrefix(p, "conversations/") && strings.HasSuffix(p, "/handoff-draft"):
		return true
	case strings.HasPrefix(p, "conversations/") && strings.HasSuffix(p, "/digest"):
		return true
	case strings.HasPrefix(p, "conversations/") && strings.HasSuffix(p, "/shot"):
		return true
	case strings.HasPrefix(p, "conversations/") && strings.HasSuffix(p, "/download"):
		return true
	case strings.HasPrefix(p, "conversations/") && (strings.HasSuffix(p, "/file-op") || strings.HasSuffix(p, "/find")):
		return true
	case strings.HasPrefix(p, "conversations/") && strings.HasSuffix(p, "/notebook"):
		return true
	case strings.HasPrefix(p, "conversations/") && strings.HasSuffix(p, "/file"):
		return r.Method != http.MethodGet && r.Method != http.MethodHead
	case strings.HasPrefix(p, "conversations/") && strings.Contains(p, "/terminals"):
		return r.Method != http.MethodGet && r.Method != http.MethodHead
	}
	return false
}
