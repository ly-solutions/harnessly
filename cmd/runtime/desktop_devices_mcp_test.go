//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/desktoptools"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/mcpserver"
	"github.com/ly-solutions/harnessly/internal/tmux"
)

func TestDesktopMCPFromRuntimeConversation(t *testing.T) {
	for _, binary := range []string{"tmux", "curl"} {
		if _, err := exec.LookPath(binary); err != nil {
			t.Skipf("requires %s", binary)
		}
	}
	t.Setenv("RUNTIME_AGENT_TOKEN_HEADER", "")
	data := t.TempDir()
	calls := make(chan hubproto.DevicesCall, 4)
	var computerRequested atomic.Bool
	link := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Agent-Local-Token") != "fixture-agent-token" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case agent.DevicesListRoute:
			_, _ = fmt.Fprint(w, `{"devices":[{"id":"dv_fixture","os":"macos","online":true,"tools":["chrome_open","computer_list_apps"]}]}`)
		case agent.DevicesCallRoute:
			var call hubproto.DevicesCall
			if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			calls <- call
			if call.Tool == "computer_list_apps" && !computerRequested.Swap(true) {
				w.WriteHeader(http.StatusForbidden)
				_, _ = fmt.Fprint(w, `{"error":"needs_permission","message":"Approve access","details":{"permissionRequest":{"requestId":"req_fixture","kind":"computerUse"}}}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"result":{"content":[{"type":"text","text":"fixture device result"}]}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(link.Close)
	port := link.Listener.Addr().(*net.TCPAddr).Port
	const cliToken = "fixture-" + "cli-token"
	for file, value := range map[string]string{
		"agent.json": fmt.Sprintf(`{"port":%d,"token":"fixture-agent-token"}`, port),
		"cli-token":  cliToken,
	} {
		if err := os.WriteFile(filepath.Join(data, file), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	const session = "hs-desktop"
	const conversation = "chat-fixture"
	socket := fmt.Sprintf("hs-test-desktop-%d", os.Getpid())
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	callers := callerCache{
		panes: tmux.New(tmux.Names{Socket: socket, Prefix: "hs-"}),
		convOf: func(actual string) string {
			if actual == session {
				return conversation
			}
			return ""
		},
	}
	d := deps{DataDir: data, CLI: &gate.CLIToken{DataDir: data, Headers: []string{"X-CLI-Token"}}}
	preview := previewOf(d)
	tools := func(r *http.Request) mcpserver.Toolset {
		id, _ := callers.of(r)
		return desktoptools.Tools{Conversation: id, Devices: desktopDeviceInventory(data), CallDevice: desktopDevice(data, true)}
	}
	preview.agentTools.Store(&tools)
	replies := make(chan string, 4)
	runtime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status, body, _ := preview.serveMCP(d, r)
		raw, err := json.Marshal(body)
		if err != nil {
			t.Error(err)
		}
		replies <- string(raw)
		w.WriteHeader(status)
		_, _ = w.Write(raw)
	}))
	t.Cleanup(runtime.Close)
	// The requests travel from a process in a real chat pane. The requested Mac and
	// agent identity are determined by the runtime, with the hub response simulated above.
	command := fmt.Sprintf(`request() { curl -fsS -m 5 -H 'X-CLI-Token: %s' -H 'Content-Type: application/json' --data "$1" %s; }
request '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
request '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"mac_browser_open","arguments":{"url":"https://example.com/"}}}'
request '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"computer_list_apps","arguments":{}}}'
request '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"computer_list_apps","arguments":{}}}'`, cliToken, runtime.URL)
	if out, err := exec.Command("tmux", "-f", "/dev/null", "-L", socket, "new-session", "-d", "-s", session, command).CombinedOutput(); err != nil {
		t.Fatalf("new-session: %v %s", err, out)
	}
	for _, want := range [][]string{
		{`"name":"mac_browser_open"`, `"name":"computer_list_apps"`, `"name":"files_read"`},
		{"fixture device result"},
		{`"code":"needs_permission"`, `"requestId":"req_fixture"`},
		{"fixture device result"},
	} {
		select {
		case got := <-replies:
			for _, substring := range want {
				if !strings.Contains(got, substring) {
					t.Fatalf("MCP reply lacks %q: %.1000s", substring, got)
				}
			}
		case <-time.After(10 * time.Second):
			t.Fatal("MCP request from the chat did not arrive")
		}
	}
	keys := make(map[string]bool)
	for _, want := range []string{"chrome_open", "computer_list_apps", "computer_list_apps"} {
		select {
		case call := <-calls:
			if call.Tool != want || call.Device != "dv_fixture" || call.Conversation != conversation ||
				call.DeadlineUnixMS == 0 || call.IdempotencyKey == "" || keys[call.IdempotencyKey] {
				t.Fatalf("unexpected device call: %+v", call)
			}
			keys[call.IdempotencyKey] = true
		default:
			t.Fatalf("missing device call: %s", want)
		}
	}
}
