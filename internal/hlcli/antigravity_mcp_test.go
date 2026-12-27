package hlcli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAntigravityMCPScopedTransport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cli-token")
	if err := os.WriteFile(path, []byte("fixture-launch-token"), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/api/cli/preview/mcp" || r.Header.Get("x-cli-token") != "fixture-launch-token" {
			t.Errorf("wrong MCP route/credential")
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if _, ok := req["id"]; !ok {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": map[string]any{"ok": true}})
	}))
	defer srv.Close()
	env := map[string]string{"HARNESSLY_ANTIGRAVITY_CONVERSATION": "tab-probe", "HARNESSLY_ANTIGRAVITY_GENERATION": "generation-probe", "HARNESSLY_CLI_TOKEN_FILE": path, "HARNESSLY_CLI_TOKEN": "fixture-owner-token-must-not-be-used", "HARNESSLY_URL": srv.URL}
	var out, stderr bytes.Buffer
	rc := Run([]string{"antigravity-mcp"}, Env{Getenv: func(k string) string { return env[k] }, Session: func() string { return "probe" }, Client: srv.Client(), Stdin: strings.NewReader("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\"}\n{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\"}\n{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/list\"}\n"), Stdout: &out, Stderr: &stderr})
	if rc != 0 || calls != 3 || strings.Count(strings.TrimSpace(out.String()), "\n") != 1 {
		t.Fatalf("rc=%d calls=%d stdout=%s stderr=%s", rc, calls, out.String(), stderr.String())
	}
	if strings.Contains(out.String(), "fixture-") || strings.Contains(stderr.String(), "fixture-") {
		t.Fatal("credential in protocol/log")
	}
}

func TestAntigravityMCPReadsRuntimeToken(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cli-token"), []byte("fixture-runtime-token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/api/cli/preview/mcp" || r.Header.Get("x-cli-token") != "fixture-runtime-token" {
			t.Errorf("wrong MCP route/credential: path=%s token=%q", r.URL.Path, r.Header.Get("x-cli-token"))
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if _, ok := req["id"]; !ok {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": map[string]any{"ok": true}})
	}))
	defer srv.Close()
	env := map[string]string{
		"HARNESSLY_ANTIGRAVITY_CONVERSATION": "tab-probe",
		"HARNESSLY_ANTIGRAVITY_GENERATION":   "generation-probe",
		"HARNESSLY_DATA_DIR":                 dir,
		"HARNESSLY_CLI_TOKEN_FILE":           "",
		"HARNESSLY_CLI_TOKEN":                "fixture-env-token-must-not-be-used",
		"HARNESSLY_URL":                      srv.URL,
	}
	var out, stderr bytes.Buffer
	rc := Run([]string{"antigravity-mcp"}, Env{Getenv: func(k string) string { return env[k] }, Session: func() string { return "probe" }, Client: srv.Client(), Stdin: strings.NewReader("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\"}\n{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\"}\n{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/list\"}\n"), Stdout: &out, Stderr: &stderr})
	if rc != 0 || calls != 3 || strings.Count(strings.TrimSpace(out.String()), "\n") != 1 {
		t.Fatalf("rc=%d calls=%d stdout=%s stderr=%s", rc, calls, out.String(), stderr.String())
	}
	if strings.Contains(out.String(), "fixture-") || strings.Contains(stderr.String(), "fixture-") {
		t.Fatal("credential in protocol/log")
	}
}

func TestAntigravityMCPRefusesUnbound(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "cli-token"), []byte("tok\n"), 0600)
	for _, env := range []map[string]string{
		{},
		{"HARNESSLY_DATA_DIR": dir},
		{"HARNESSLY_ANTIGRAVITY_CONVERSATION": "tab-x", "HARNESSLY_DATA_DIR": dir},
		{"HARNESSLY_ANTIGRAVITY_GENERATION": "g", "HARNESSLY_DATA_DIR": dir},
	} {
		var out, stderr bytes.Buffer
		if rc := Run([]string{"antigravity-mcp"}, Env{Getenv: func(k string) string { return env[k] }, Session: func() string { return "probe" }, Stdout: &out, Stderr: &stderr}); rc == 0 || out.Len() != 0 {
			t.Fatalf("unbound bridge accepted: env=%v rc=%d out=%s", env, rc, out.String())
		}
	}
}

func TestAntigravityMCPCustomPathAndValidation(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cli-token"), []byte("fixture-token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var gotPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"ok": true}})
	}))
	defer srv.Close()
	env := map[string]string{
		"HARNESSLY_ANTIGRAVITY_CONVERSATION": "tab-probe",
		"HARNESSLY_ANTIGRAVITY_GENERATION":   "generation-probe",
		"HARNESSLY_DATA_DIR":                 dir,
		"HARNESSLY_URL":                      srv.URL,
	}
	for _, want := range []string{"/api/cli/mcp-hub", "/api/cli/mcp-hub-ro", "/api/cli/mcp-proxy/m19936ab20ce1"} {
		var out, stderr bytes.Buffer
		rc := Run([]string{"antigravity-mcp", "--path", want}, Env{
			Getenv: func(k string) string { return env[k] }, Session: func() string { return "probe" },
			Client: srv.Client(), Stdin: strings.NewReader("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/list\"}\n"),
			Stdout: &out, Stderr: &stderr,
		})
		if rc != 0 {
			t.Fatalf("path %s failed: rc=%d stderr=%s", want, rc, stderr.String())
		}
	}
	if strings.Join(gotPaths, ",") != "/api/cli/mcp-hub,/api/cli/mcp-hub-ro,/api/cli/mcp-proxy/m19936ab20ce1" {
		t.Fatalf("unexpected paths: %v", gotPaths)
	}
	for _, bad := range []string{"/api/cli/tabs", "/api/cli/mcp-proxy/..", "/api/cli/mcp-proxy/a/b", "/api/cli/mcp-proxy/", "/etc/passwd"} {
		var out, stderr bytes.Buffer
		if rc := Run([]string{"antigravity-mcp", "--path", bad}, Env{
			Getenv: func(k string) string { return env[k] }, Session: func() string { return "probe" },
			Stdout: &out, Stderr: &stderr,
		}); rc == 0 {
			t.Fatalf("bad path %q was accepted", bad)
		}
	}
}

func TestAntigravityMCPStreamableSSEAndSessionID(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cli-token"), []byte("fixture-token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var gotSessions []string
	var gotAccept string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAccept = r.Header.Get("Accept")
		gotSessions = append(gotSessions, r.Header.Get("Mcp-Session-Id"))
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "sess-42")
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2024-11-05\"}}\n\n"))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[]}}\n\n"))
		}
	}))
	defer srv.Close()
	env := map[string]string{
		"HARNESSLY_ANTIGRAVITY_CONVERSATION": "tab-probe",
		"HARNESSLY_ANTIGRAVITY_GENERATION":   "generation-probe",
		"HARNESSLY_DATA_DIR":                 dir,
		"HARNESSLY_URL":                      srv.URL,
	}
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	}, "\n") + "\n"
	var out, stderr bytes.Buffer
	rc := Run([]string{"antigravity-mcp", "--path", "/api/cli/mcp-proxy/m1"}, Env{
		Getenv: func(k string) string { return env[k] }, Session: func() string { return "probe" },
		Client: srv.Client(), Stdin: strings.NewReader(input),
		Stdout: &out, Stderr: &stderr,
	})
	if rc != 0 {
		t.Fatalf("SSE bridge failed: rc=%d stderr=%s", rc, stderr.String())
	}
	if !strings.Contains(gotAccept, "text/event-stream") {
		t.Fatalf("missing SSE Accept header: %q", gotAccept)
	}
	if strings.Join(gotSessions, ",") != ",sess-42,sess-42" {
		t.Fatalf("Mcp-Session-Id not propagated: %v", gotSessions)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"2024-11-05"`) || !strings.Contains(lines[1], `"tools":[]`) {
		t.Fatalf("unexpected stdout lines: %q", out.String())
	}
}

func TestAntigravityMCPLostSession(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cli-token"), []byte("fixture-token"), 0600); err != nil {
		t.Fatal(err)
	}
	var sessions []string
	var starts, calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg bridgeMessage
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			t.Error(err)
			return
		}
		id := r.Header.Get("Mcp-Session-Id")
		sessions = append(sessions, msg.Method+"@"+id)
		if msg.Method != "initialize" && r.Header.Get("Mcp-Protocol-Version") != "2025-06-18" {
			t.Error("negotiated protocol missing")
		}
		w.Header().Set("Content-Type", "application/json")
		switch msg.Method {
		case "initialize":
			if id != "" || r.Header.Get("Mcp-Protocol-Version") != "" || string(msg.ID) != `"init"` {
				t.Error("old state in initialize")
			}
			starts++
			if starts > 3 {
				w.WriteHeader(500)
				return
			}
			w.Header().Set("Mcp-Session-Id", []string{"a", "b", "c"}[starts-1])
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"init","result":{"protocolVersion":"2025-06-18"}}`))
		case "notifications/initialized":
			w.WriteHeader(202)
		case "tools/list":
			if id == "a" {
				http.Error(w, "private-upstream-body", 404)
				return
			}
			if id == "b" {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\ndata: \"result\":{\"tools\":[]}}\n\n"))
				w.(http.Flusher).Flush()
				<-r.Context().Done()
				return
			}
			_, _ = w.Write([]byte(`{
				"jsonrpc":"2.0","id":4,"result":{"tools":[]}
			}`))
		case "tools/call":
			calls++
			http.Error(w, "private-upstream-body", 404)
		default:
			t.Errorf("unexpected method %s", msg.Method)
		}
	}))
	defer srv.Close()
	env := map[string]string{"HARNESSLY_ANTIGRAVITY_CONVERSATION": "tab-probe", "HARNESSLY_ANTIGRAVITY_GENERATION": "generation-probe", "HARNESSLY_DATA_DIR": dir, "HARNESSLY_URL": srv.URL}
	input := `{"jsonrpc":"2.0","id":"init","method":"initialize","params":{"protocolVersion":"2025-06-18"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"write"}}
{"jsonrpc":"2.0","id":4,"method":"tools/list"}
`
	var out, stderr bytes.Buffer
	client := srv.Client()
	client.Timeout = 3 * time.Second
	rc := Run([]string{"antigravity-mcp", "--path", "/api/cli/mcp-proxy/m1"}, Env{Getenv: func(k string) string { return env[k] }, Session: func() string { return "probe" }, Client: client, Stdin: strings.NewReader(input), Stdout: &out, Stderr: &stderr})
	want := "initialize@,notifications/initialized@a,tools/list@a,initialize@,notifications/initialized@b,tools/list@b,tools/call@b,initialize@,notifications/initialized@c,tools/list@c"
	if rc != 0 || strings.Join(sessions, ",") != want || calls != 1 {
		t.Fatalf("rc=%d requests=%v calls=%d", rc, sessions, calls)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 || !strings.Contains(lines[1], `"tools":[]`) || !strings.Contains(lines[2], "Check the outcome") || !strings.Contains(lines[3], `"id":4`) || strings.Contains(out.String()+stderr.String(), "private-upstream-body") {
		t.Fatal("wrong stdio framing or unsafe error")
	}
	for _, line := range lines {
		if !json.Valid([]byte(line)) {
			t.Fatal("invalid stdio JSON")
		}
	}
}

// Cross the real stdio loop and a stateful HTTP fixture. A call lost on the
// old session must not be replayed, even if a stale page follows it.
func TestBridgeRecoveryEscapedIDAndStaleCursor(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cli-token"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	var trace []string
	var starts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			ID     string
			Method string
			Params struct{ Cursor string }
		}
		if json.NewDecoder(r.Body).Decode(&m) != nil {
			t.Error("bad request")
			w.WriteHeader(400)
			return
		}
		sid := r.Header.Get("Mcp-Session-Id")
		trace = append(trace, m.Method+"@"+sid)
		var result any = map[string]any{}
		switch m.Method {
		case "initialize":
			if sid != "" || m.ID != "start&<1>" || r.Header.Get("Mcp-Protocol-Version") != "" {
				t.Error("stale handshake")
			}
			starts++
			if starts == 1 {
				w.Header().Set("Mcp-Session-Id", "before")
			} else {
				w.Header().Set("Mcp-Session-Id", "after")
			}
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]bool{"listChanged": true}}}
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/call":
			http.Error(w, "private-upstream-body", 404)
			return
		case "tools/list":
			if m.Params.Cursor != "" || sid != "after" {
				t.Error("forwarded stale cursor or session")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(`data: {"jsonrpc":"2.0","id":9,"result":{"tools":[]}}

data: {"jsonrpc":"2.0","id":"list\u0026\u003c9\u003e","result":{"tools":[{"name":"new_tool"}]}}

`))
			return
		case "ping":
		default:
			t.Error("unexpected method")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result})
	}))
	defer srv.Close()
	input := `{"jsonrpc":"2.0","id":"start&<1>","method":"initialize","params":{"protocolVersion":"2025-06-18"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":"write&<2>","method":"tools/call","params":{"name":"commit"}}
{"jsonrpc":"2.0","id":"page","method":"tools/list","params":{"cursor":"stale"}}
{"jsonrpc":"2.0","id":"alive","method":"ping"}
{"jsonrpc":"2.0","id":"next","method":"tools/list","params":{"cursor":"stale"}}
{"jsonrpc":"2.0","id":"list&<9>","method":"tools/list"}
`
	env := map[string]string{"HARNESSLY_ANTIGRAVITY_CONVERSATION": "tab-probe", "HARNESSLY_ANTIGRAVITY_GENERATION": "generation-probe", "HARNESSLY_DATA_DIR": dir, "HARNESSLY_URL": srv.URL}
	var out, stderr bytes.Buffer
	client := srv.Client()
	client.Timeout = 3 * time.Second
	rc := Run([]string{"antigravity-mcp", "--path", "/api/cli/mcp-proxy/example"}, Env{Getenv: func(k string) string { return env[k] }, Session: func() string { return "probe" }, Client: client, Stdin: strings.NewReader(input), Stdout: &out, Stderr: &stderr})
	want := "initialize@,notifications/initialized@before,tools/call@before,initialize@,notifications/initialized@after,ping@after,tools/list@after"
	if rc != 0 || strings.Join(trace, ",") != want {
		t.Fatalf("rc=%d requests=%v", rc, trace)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	ids := []string{"start&<1>", "write&<2>", "", "page", "alive", "next", "list&<9>"}
	if len(lines) != len(ids) || strings.Contains(out.String()+stderr.String(), "private-upstream-body") {
		t.Fatalf("unexpected output (%d messages)", len(lines))
	}
	for i, line := range lines {
		var m struct {
			ID, Method    string
			Error, Result json.RawMessage
		}
		if json.Unmarshal([]byte(line), &m) != nil || m.ID != ids[i] {
			t.Fatalf("wrong id at line %d", i)
		}
		if i == 2 && m.Method != "notifications/tools/list_changed" {
			t.Error("no list invalidation")
		}
		if (i == 1 || i == 3 || i == 5) != (m.Error != nil) {
			t.Fatalf("incorrect success at line %d", i)
		}
		if i == 6 && !strings.Contains(string(m.Result), "new_tool") {
			t.Error("fresh tools missing")
		}
	}
}
