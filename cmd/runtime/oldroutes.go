package main

import (
	"net/http"
	"strings"

	"github.com/ly-solutions/harnessly/internal/files"
)

// oldRoutes are the previous runtime's API routes as its router knew them ("<platform>" is the platform's prefix, a
// bracketed segment a parameter, "[...x]" the rest of the path): a request whose path none of them matches was answered
// "Not found" there, whoever asks.
var oldRoutes = []string{
	"/api/auth/login", "/api/auth/logout", "/api/auth/setup",
	"/api/cli/api-guide", "/api/cli/deliver", "/api/cli/design", "/api/cli/design/claims", "/api/cli/design/history",
	"/api/cli/panel", "/api/cli/preview/clear", "/api/cli/preview/console", "/api/cli/preview/mcp",
	"/api/cli/preview/network", "/api/cli/preview/server-log", "/api/cli/preview/settings", "/api/cli/preview/slots",
	"/api/cli/tabs", "/api/cli/tabs/[tabId]",
	"/api/cli/tabs/[tabId]/result",
	"/api/cli/tabs/[tabId]/send", "/api/cli/tabs/[tabId]/status", "/api/cli/vault", "/api/cli/workspaces",
	"/api/codex/launch-args", "/api/config",
	"/api/health",
	"/api/internal/terminal/claim", "/api/internal/terminal/enter", "/api/internal/terminal/reconcile-cwd",
	"/api/manifest",
	"/api/push/diagnostic", "/api/push/subscribe", "/api/push/test",
	"/api/push/vapid-key", "/api/push/visibility",
	"/api/status/hook", "/api/status/statusline",
	"/api/timeline/entries",
	"/api/uploads/[...path]",
	"/api/workspace", "/api/workspace/active",
	"<platform>/automations/start",
	"<platform>/bootstrap", "<platform>/changes",
	"<platform>/commands",
	"<platform>/context-files", "<platform>/conversations", "<platform>/design/library",
	"<platform>/design/library/boards", "<platform>/design/library/check", "<platform>/design/library/continue",
	"<platform>/design/library/create", "<platform>/design/library/history", "<platform>/design/library/import",
	"<platform>/design/library/locate", "<platform>/design/library/log", "<platform>/design/library/message",
	"<platform>/design/library/send", "<platform>/design/library/shot", "<platform>/design/library/thumb", "<platform>/docs/deliver",
	"<platform>/docs/notify", "<platform>/docs/resolve-pane", "<platform>/economics", "<platform>/eval/start",
	"<platform>/favicon", "<platform>/file-preview", "<platform>/gateway-ping", "<platform>/gitlab",
	"<platform>/link-meta",
	"<platform>/link-meta/avatar", "<platform>/link-meta/projects", "<platform>/machine/load", "<platform>/machines",
	"<platform>/machine/stop", "<platform>/memory-note", "<platform>/net-events",
	"<platform>/pane-intents", "<platform>/peers",
	"<platform>/preview/devtools", "<platform>/preview/devtools/server-log", "<platform>/preview/ports",
	"<platform>/preview/resolve", "<platform>/release-notice",
	"<platform>/share-read/[id]", "<platform>/shares",
	"<platform>/shares/[id]", "<platform>/side-chat", "<platform>/snapshots", "<platform>/snapshots/[id]/download",
	"<platform>/snapshots/[id]/preview", "<platform>/sources", "<platform>/state-changed", "<platform>/stats",
	"<platform>/subagents", "<platform>/subagents/[id]", "<platform>/switch-model", "<platform>/task",
	"<platform>/vault-result",
}

// oldRouteMatches says whether the previous runtime's router had a route for the request's API path.
func oldRouteMatches(r *http.Request) bool {
	parts, _, ok := files.APIParts(r)
	if !ok {
		return false
	}
	for _, route := range oldRoutes {
		if routeMatches(strings.Split(strings.Trim(strings.Replace(route, "<platform>", platformAPI, 1), "/"), "/"), parts) {
			return true
		}
	}
	return false
}

func routeMatches(segments, parts []string) bool {
	for i, s := range segments {
		if strings.HasPrefix(s, "[...") {
			return len(parts) > i
		}
		if i >= len(parts) {
			return false
		}
		if !strings.HasPrefix(s, "[") && s != parts[i] {
			return false
		}
	}
	return len(parts) == len(segments)
}
