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
