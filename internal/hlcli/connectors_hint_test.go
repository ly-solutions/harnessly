package hlcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A connection id of another machine of the person is refused with this machine's connections listed, so the agent
// reads again with the id here instead of giving up.
func TestConnectorReadUnknownIDListsLocalConnections(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/cli/connectors/read":
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "not-found"})
		case "/api/cli/connectors":
			_ = json.NewEncoder(w).Encode(map[string]any{"connections": []map[string]string{
				{"id": "cxlocal1", "connector": "telegram-account", "account": "@someone", "state": "connected"},
			}})
		default:
			w.WriteHeader(http.StatusTeapot)
		}
	}))
	t.Cleanup(srv.Close)
	env := map[string]string{"HARNESSLY_URL": srv.URL, "HARNESSLY_CLI_TOKEN": "tok", "HARNESSLY_SESSION": "tab-1"}
	var out, errOut bytes.Buffer
	code := Run([]string{"connector", "read", "cxother", "history", "chat=1"}, Env{Getenv: func(k string) string { return env[k] },
		Home: t.TempDir(), Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut})
	if code == 0 {
		t.Fatalf("an unknown id read: %q", out.String())
	}
	got := errOut.String()
	for _, want := range []string{"cxother", "cxlocal1 (telegram-account, @someone)"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
}

func TestConnectorsListTellsConnectedFromConnectable(t *testing.T) {
	catalog := `"catalog":[{"id":"telegram-account","title":{"en":"Telegram account"}},{"id":"rss","title":{"en":"RSS"}},
		{"id":"mcp-recipe","title":{"en":"MCP recipe"}},
		{"id":"webhook","title":{"en":"Webhook"},"unavailable":{"en":"This machine is not linked to a hub"}}]`
	out, _, _ := runAnswers(t, map[string]string{"/api/cli/connectors": `{` + catalog + `,"connections":[]}`}, "connectors")
	wantWords(t, out, "nothing is connected", "Telegram account (telegram-account)", "cannot be connected here: Webhook (webhook) — This machine is not linked")
	if strings.Contains(out, "MCP recipe") {
		t.Errorf("a recipe is not the person's to connect: %q", out)
	}
	out, _, _ = runAnswers(t, map[string]string{"/api/cli/connectors": `{` + catalog + `,"connections":[
		{"id":"cx1","connector":"telegram-account","name":"Telegram","state":"ok","next":{"text":{"en":"Not signed in yet"}}}]}`}, "connectors")
	wantWords(t, out, "cx1\ttelegram-account", "waits for the person: Not signed in yet", "can connect in Settings → Connections: RSS (rss)\n")
}
