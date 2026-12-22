package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ly-solutions/harnessly/internal/gate"
)

func TestAgentTokenIsConfinedToItsList(t *testing.T) {
	cli := &gate.CLIToken{DataDir: t.TempDir(), Headers: []string{"x-cli-token"}}
	token, err := cli.IssueAgent("abcdef0123456789", 1e12)
	if err != nil {
		t.Fatal(err)
	}
	h := confineAgentToken(cli, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	cases := []struct {
		method, path string
		passes       bool
	}{
		{"POST", "/api/status/hook", true},
		{"POST", "/api/budget/hook", true},
		{"GET", "/api/budget/hook", false},
		{"POST", "/api/budget/set", false},
		{"POST", "/agents/api/status/hook", true},
		{"POST", "/api/cli/preview/mcp", true},
		{"POST", "/api/cli/asks", true},
		{"POST", "/api/cli/deliver", true},
		{"POST", "/api/cli/docs/publish", true},
		{"GET", "/api/cli/apps", true},
		{"POST", "/api/cli/secrets/use", true},
		{"GET", "/api/cli/tabs", true},
		{"GET", "/api/cli/tabs/t1", true},
		{"GET", "/api/cli/workspaces", true},
		// The person's trackers and wikis, read through the runtime: the agent never holds their tokens.
		{"GET", "/api/cli/connections", true},
		{"GET", "/api/cli/connections/env-tracker/issue", true},
		{"GET", "/api/cli/connections/c1/mrs", true},
		{"POST", "/api/cli/connections/c1/issues", true},
		{"PATCH", "/api/cli/connections/c1/issue", true},
		{"POST", "/api/cli/connections/c1/issue/comments", true},
		{"POST", "/api/cli/connections/c1/pages", true},
		{"PATCH", "/api/cli/connections/c1/page", true},
		{"POST", "/api/cli/connections/c1/mrs", false},
		{"POST", "/api/cli/connections/env-tracker/issue", false},
		{"DELETE", "/api/cli/connections/env-tracker", false},
		// The person's connectors (mail, calendars): listed and read through the runtime; an act waits for their yes.
		{"GET", "/api/cli/connectors", true},
		{"POST", "/api/cli/connectors/read", true},
		{"POST", "/api/cli/connectors/act", true},
		// harnessly settings: the list is read, a set is a proposal that waits for the person's yes.
		{"GET", "/api/cli/settings", true},
		{"POST", "/api/cli/settings/set", true},
		{"POST", "/api/cli/settings", false},
		{"GET", "/api/cli/push/devices", true},
		{"POST", "/api/cli/push/send", true},
		{"POST", "/api/cli/push/ask", true},
		{"POST", "/api/push/act", false},
		{"POST", "/api/cli/connectors", false},
		// The hub of the person's MCP connections and their servers through the proxy: any tool of any connection,
		// a send too, without a card — not for an agent that reads an app's content.
		{"POST", "/api/cli/mcp-hub", false},
		{"POST", "/agents/api/cli/mcp-hub", false},
		{"POST", "/api/cli/mcp-proxy/m123", false},
		{"POST", "/api/cli/connectors/c1/approve", false},
		// What runs or reads outside the wall.
		{"POST", "/api/cli/tabs", false},
		{"POST", "/api/cli/tabs/t1/send", false},
		{"DELETE", "/api/cli/tabs/t1", false},
		{"GET", "/api/cli/tabs/t1/result", false},
		{"POST", "/api/cli/tabs/t1/browser/eval", false},
		{"POST", "/api/tmux/send-input", false},
		{"GET", "/api/tmux/capture", false},
		{"POST", "/api/layout/pane/p/tabs", false},
		{"POST", "/api/workspace", false},
		{"POST", "/api/cli/peers/send", false},
		{"POST", "/api/cli/vault", false},
		{"GET", "/api/terminal", false},
		{"GET", "/anything/new", false},
		// A path the router may read otherwise.
		{"POST", "/api/cli/preview/../tmux/send-input", false},
		{"POST", "/api/cli/asks//x", false},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Method, r.URL.Path = c.method, c.path
		r.Header.Set("x-cli-token", token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if got := w.Code == http.StatusTeapot; got != c.passes {
			t.Errorf("%s %s: passed %v, want %v", c.method, c.path, got, c.passes)
		}
	}
	// Anyone else is the routes' own business: the person's token, the page's session, nobody.
	r := httptest.NewRequest(http.MethodPost, "/api/tmux/send-input", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusTeapot {
		t.Errorf("a request with no agent token was stopped: %d", w.Code)
	}
}

// TestHubOutsideTheWall: without an agent token (the person's own chats) the hub and the proxy pass the wall's check.
func TestHubOutsideTheWall(t *testing.T) {
	cli := &gate.CLIToken{DataDir: t.TempDir(), Headers: []string{"x-cli-token"}}
	h := confineAgentToken(cli, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	for _, p := range []string{"/api/cli/mcp-hub", "/api/cli/mcp-proxy/m123"} {
		r := httptest.NewRequest(http.MethodPost, p, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusTeapot {
			t.Fatalf("%s: %d", p, w.Code)
		}
	}
}
