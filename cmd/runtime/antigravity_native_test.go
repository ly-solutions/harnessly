package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/agents/antigravity"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/wire"
)

func TestAntigravityPreflightUsesLaunchBinary(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		override, missing, local bool
		version, model           string
	}{
		{"custom override", true, false, true, "2.0.0", "custom-model"},
		{"missing override", true, true, true, "", ""},
		{"official local install", false, false, true, "3.0.0", "local-model"},
		{"default PATH", false, false, false, "1.0.0", "path-model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, dir := t.TempDir(), t.TempDir()
			writeCLI := func(binary, version, model string) {
				t.Helper()
				body := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then printf 'agy " + version + "'; else printf '" + model + "\\tModel\\n'; fi\n"
				if err := os.WriteFile(binary, []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			writeCLI(filepath.Join(dir, "agy"), "1.0.0", "path-model")
			binary := ""
			if tc.local {
				local := filepath.Join(home, ".local", "bin")
				if err := os.MkdirAll(local, 0o755); err != nil {
					t.Fatal(err)
				}
				binary = filepath.Join(local, "agy")
				writeCLI(binary, "3.0.0", "local-model")
			}
			t.Setenv("RUNTIME_ANTIGRAVITY_BIN", "")
			if tc.override {
				binary = filepath.Join(t.TempDir(), "custom agy")
				if !tc.missing {
					writeCLI(binary, "2.0.0", "custom-model")
				}
				t.Setenv("RUNTIME_ANTIGRAVITY_BIN", binary)
			}
			a := newCoreAgents(coreAgentsConfig{DataDir: t.TempDir(), Home: home})
			if a.antigravity.Launcher != binary {
				t.Fatalf("launch binary: %q, want %q", a.antigravity.Launcher, binary)
			}
			a.checker.Env, a.checker.Shell = []string{"PATH=" + dir}, "/nonexistent/login-shell"
			r := a.runtime().Antigravity
			options := a.antigravityOptions()
			if tc.missing {
				if r.Installed || r.LoggedIn || len(options.Models) != 0 {
					t.Fatalf("missing override fell back: %+v / %+v", r, options)
				}
				return
			}
			if !r.Installed || !r.LoggedIn || r.Version == nil || *r.Version != tc.version || len(options.Models) != 1 || options.Models[0].ID != tc.model {
				t.Fatalf("preflight/catalog binary differs from launch: %+v / %+v", r, options)
			}
		})
	}
}

func TestAntigravityLaunchBinding(t *testing.T) {
	const first = "11111111-2222-4333-8444-555555555555"
	const other = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	var starts nativeAntigravityStarts
	generation, err := starts.begin("tab-test", "")
	if err != nil {
		t.Fatal(err)
	}
	if starts.accept("other-tab", generation, first) || starts.accept("tab-test", "old-generation", first) || !starts.accept("tab-test", generation, first) || starts.accept("tab-test", generation, other) {
		t.Fatal("native root binding did not fail closed")
	}
	next, err := starts.begin("tab-test", first)
	if err != nil || next == generation {
		t.Fatal("resume did not replace generation")
	}
	if starts.accept("tab-test", generation, first) || starts.accept("tab-test", next, other) || !starts.accept("tab-test", next, first) {
		t.Fatal("stale or mismatched resume accepted")
	}
}

func TestAntigravityLaunchScopesAndModes(t *testing.T) {
	dataDir := t.TempDir()
	a := &coreAgents{antigravity: antigravity.LaunchConfig{Launcher: "/private/agy"}, nativeDataDir: dataDir, nativeCLIHeader: "x-cli-token"}
	choice := &agents.Launch{Conversation: "tab-test", Permission: wire.PermissionAsk}
	t.Setenv("RUNTIME_ANTIGRAVITY_NATIVE", "")
	if _, err := a.antigravityLine("ws", "", choice, nil); err == nil {
		t.Fatal("native launch enabled without setup")
	}
	t.Setenv("RUNTIME_ANTIGRAVITY_NATIVE", "on")
	line, err := a.antigravityLine("ws", "", choice, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"HARNESSLY_ANTIGRAVITY_CONVERSATION=", "HARNESSLY_ANTIGRAVITY_GENERATION=", "HARNESSLY_ANTIGRAVITY_EXPECTED_UUID=''", "HARNESSLY_DATA_DIR=", "HARNESSLY_CLI_TOKEN=''", "HARNESSLY_CLI_TOKEN_FILE=''"} {
		if !strings.Contains(line, want) {
			t.Fatalf("missing native scope %q in %s", want, line)
		}
	}
	if strings.Contains(line, ".credentials.json") || strings.Contains(line, "--mode") || strings.Contains(line, "dangerously") || strings.Contains(line, "--resume") {
		t.Fatal("walled token file, foreign flags or permission bypass in native launch")
	}
	if got := defaultPermissionOf(wire.ProviderAntigravity, true, "", ""); got != wire.PermissionBypass {
		t.Fatalf("antigravity default permission = %q, want %q", got, wire.PermissionBypass)
	}
}

func TestAntigravityLaunchNotConfinedByAppsWall(t *testing.T) {
	dataDir := t.TempDir()
	cliToken := "owner-cli-token-for-antigravity"
	if err := os.WriteFile(filepath.Join(dataDir, "cli-token"), []byte(cliToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RUNTIME_ANTIGRAVITY_NATIVE", "on")
	a := &coreAgents{antigravity: antigravity.LaunchConfig{Launcher: "/private/agy"}, nativeDataDir: dataDir}
	line, err := a.antigravityLine("ws", "", &agents.Launch{Conversation: "tab-test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(line, "HARNESSLY_CLI_TOKEN_FILE=''") {
		t.Fatalf("ordinary Antigravity launch must not set a walled token file: %s", line)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "antigravity", "launch")); !os.IsNotExist(err) {
		t.Fatalf("ordinary Antigravity launch created walled launch token directory")
	}
	cli := &gate.CLIToken{DataDir: dataDir, Headers: []string{"x-cli-token"}}
	req := httptest.NewRequest(http.MethodPost, "/api/cli/tabs", nil)
	req.Header.Set("x-cli-token", cliToken)
	if _, walled := cli.AgentOf(req); walled {
		t.Fatal("owner cli-token was treated as walled agent token")
	}
	reached := false
	h := confineAgentToken(cli, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !reached || rec.Code != http.StatusOK {
		t.Fatalf("POST /api/cli/tabs blocked for owner cli-token: reached=%v code=%d body=%s", reached, rec.Code, rec.Body.String())
	}
}

func TestAntigravityBridgeLinePassesMCPAndPrompt(t *testing.T) {
	dataDir := t.TempDir()
	promptFile := filepath.Join(dataDir, "antigravity-prompt.md")
	if err := os.WriteFile(promptFile, []byte("# harnessly workspace\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	enabled := func() []mcpconn.Server {
		return []mcpconn.Server{
			{ID: "m1", Slug: "acme-chat", Transport: mcpconn.HTTP, Enabled: true, Tools: []mcpconn.Tool{{Name: "a"}}},
			{ID: "m2", Slug: "docs", Transport: mcpconn.HTTP, Enabled: true, Tools: []mcpconn.Tool{{Name: "b"}},
				Agent: &mcpconn.AgentOrigin{From: []string{"plugin acme-docs", "antigravity"}, Present: true}},
			{ID: "m3", Slug: "claude-only", Transport: mcpconn.HTTP, Enabled: true, Tools: []mcpconn.Tool{{Name: "c"}},
				Agent: &mcpconn.AgentOrigin{From: []string{"claude user"}, Present: true}},
		}
	}
	a := &coreAgents{
		antigravity:         antigravity.LaunchConfig{Launcher: "/private/agy"},
		antigravityExtraMCP: mcpAntigravityServers(enabled),
		antigravityPrompt:   func(ws string) string { return promptFile },
		agyInput:            newAgyInput(dataDir),
		nativeDataDir:       dataDir,
	}
	line, err := a.bridgeLine("/usr/bin/harnessly", "ws-1", "", &agents.Launch{Conversation: "tab-test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"--mcp harnessly",
		"--mcp 'harnessly-hub=/api/cli/mcp-hub'",
		"--mcp 'mcp-acme-chat=/api/cli/mcp-proxy/m1'",
		"--mcp 'mcp-claude-only=/api/cli/mcp-proxy/m3'",
		"--prompt-file " + agents.ShellQuote(promptFile),
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("missing %q in bridge line: %s", want, line)
		}
	}
	if strings.Contains(line, "mcp-docs=") {
		t.Fatalf("server already in antigravity config must not be duplicated: %s", line)
	}
	roLine, err := a.bridgeLine("/usr/bin/harnessly", "ws-1", "", &agents.Launch{Conversation: "tab-test", ReadOnly: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(roLine, "--mcp 'harnessly-hub=/api/cli/mcp-hub-ro'") || strings.Contains(roLine, "mcp-acme-chat=") {
		t.Fatalf("read-only bridge line must expose only read-only hub: %s", roLine)
	}
}
