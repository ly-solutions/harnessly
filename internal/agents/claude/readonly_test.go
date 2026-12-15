package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A read-only chat starts in the CLI's restricted mode with reading tools only: no MCP server, no plugin,
// no skipped permissions, the write and send commands denied, and so does its resume.
func TestReadOnlyLaunchFlags(t *testing.T) {
	c := testConfig(t)
	c.HooksPath = filepath.Join(t.TempDir(), "hooks.json")
	if err := os.WriteFile(c.HooksPath, []byte(`{"hooks":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c.PluginDir = func() string { return "/data/skills" }
	l := launch("opus", "")
	l.ReadOnly = true
	got, err := c.Flags("work", l, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--restricted", "--strict-mcp-config", "--tools 'Read,Grep,Glob,Bash'", "--permission-mode dontAsk", "--model 'opus'"} {
		if !strings.Contains(got, want) {
			t.Fatalf("no %s in %q", want, got)
		}
	}
	for _, never := range []string{"--mcp-config", "--plugin-dir", "--dangerously-skip-permissions", "bypassPermissions"} {
		if strings.Contains(got, never) {
			t.Fatalf("%s in %q", never, got)
		}
	}
	f := strings.Fields(got)
	i := slices.Index(f, "--settings")
	if i < 0 {
		t.Fatalf("no settings: %q", got)
	}
	raw, err := os.ReadFile(strings.Trim(f[i+1], "'"))
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Permissions struct{ Allow, Deny []string } `json:"permissions"`
	}
	_ = json.Unmarshal(raw, &s)
	for _, d := range []string{"Edit", "Write", "WebFetch", "Bash(harnessly issue comment:*)"} {
		if !slices.Contains(s.Permissions.Deny, d) {
			t.Fatalf("%s not denied: %v", d, s.Permissions.Deny)
		}
	}
	for _, cmd := range []string{"Bash(harnessly dot search:*)", "Bash(harnessly dot chat-search:*)"} {
		if !slices.Contains(s.Permissions.Allow, cmd) {
			t.Fatalf("missing %s", cmd)
		}
	}
	if slices.Contains(s.Permissions.Allow, "Bash(harnessly dot:*)") || slices.Contains(s.Permissions.Allow, "Bash") || !slices.Contains(s.Permissions.Allow, "Bash(git log:*)") {
		t.Fatalf("allow %v", s.Permissions.Allow)
	}
	resume, err := c.ResumeCommand(session, "work", l)
	if err != nil || !strings.Contains(resume, "--restricted") || strings.Contains(resume, "--mcp-config") {
		t.Fatalf("resume: %q %v", resume, err)
	}
}

// A read-only chat with ReadOnlyMCP gets that one MCP server, the read-only hub, and the rule that allows
// its tools; the connections list is among its commands.
func TestReadOnlyLaunchGetsReadOnlyHub(t *testing.T) {
	c := testConfig(t)
	c.HooksPath = filepath.Join(t.TempDir(), "hooks.json")
	if err := os.WriteFile(c.HooksPath, []byte(`{"hooks":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c.ExtraMCP = func() (string, []string) { return "/data/mcp/all.json", []string{"mcp__mcp-linear"} }
	c.ReadOnlyMCP = func() (string, []string) { return "/data/mcp/hub-ro.json", []string{"mcp__harnessly-hub"} }
	l := launch("opus", "")
	l.ReadOnly = true
	got, err := c.Flags("work", l, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "--mcp-config '/data/mcp/hub-ro.json'") || strings.Contains(got, "all.json") || !strings.Contains(got, "--strict-mcp-config") {
		t.Fatalf("flags %q", got)
	}
	f := strings.Fields(got)
	raw, err := os.ReadFile(strings.Trim(f[slices.Index(f, "--settings")+1], "'"))
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Permissions struct{ Allow []string } `json:"permissions"`
	}
	_ = json.Unmarshal(raw, &s)
	for _, a := range []string{"mcp__harnessly-hub", "Bash(harnessly connections)", "Bash(harnessly dot report:*)"} {
		if !slices.Contains(s.Permissions.Allow, a) {
			t.Fatalf("%s not allowed: %v", a, s.Permissions.Allow)
		}
	}
	if slices.Contains(s.Permissions.Allow, "mcp__mcp-linear") {
		t.Fatal("a read-only chat got the person's own servers")
	}
}

// The read step of a Metis run: with the read-guard hook a read-only chat keeps the person's environment —
// settings, plugins, skills, MCP servers — and the hook, failing closed, decides what reads.
func TestReadStepKeepsTheEnvironment(t *testing.T) {
	c := testConfig(t)
	c.HooksPath = filepath.Join(t.TempDir(), "hooks.json")
	if err := os.WriteFile(c.HooksPath, []byte(`{"hooks":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c.PluginDir = func() string { return "/data/skills" }
	c.ReadGuardHook = "/bin/harnessly hook read-guard"
	l := launch("haiku", "")
	l.ReadOnly = true
	got, err := c.Flags("work", l, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--permission-mode dontAsk", "--plugin-dir '/data/skills'"} {
		if !strings.Contains(got, want) {
			t.Fatalf("no %s in %q", want, got)
		}
	}
	for _, never := range []string{"--restricted", "--strict-mcp-config", "--tools ", "--dangerously-skip-permissions"} {
		if strings.Contains(got, never) {
			t.Fatalf("%s in %q", never, got)
		}
	}
	f := strings.Fields(got)
	raw, err := os.ReadFile(strings.Trim(f[slices.Index(f, "--settings")+1], "'"))
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Permissions struct{ Allow, Deny []string }
		Hooks       map[string][]struct {
			Hooks []struct{ Command string }
		}
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s.Permissions.Allow, "Skill") || !slices.Contains(s.Permissions.Deny, "Edit") {
		t.Fatalf("rules: %+v", s.Permissions)
	}
	pre := s.Hooks["PreToolUse"]
	if len(pre) == 0 || !strings.Contains(pre[len(pre)-1].Hooks[0].Command, "hook read-guard") ||
		!strings.Contains(pre[len(pre)-1].Hooks[0].Command, `"deny"`) {
		t.Fatalf("no failing-closed read guard: %+v", pre)
	}
}

func TestRestrictedGPTUsesRelaySettingsAndRetainsDeny(t *testing.T) {
	c := testConfig(t)
	dir := t.TempDir()
	c.HooksPath = filepath.Join(dir, "native.json")
	profile := filepath.Join(dir, "relay.json")
	if err := os.WriteFile(profile, []byte(`{"env":{"ANTHROPIC_BASE_URL":"http://localhost:9999"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	c.Profiles = fixedProfile{path: profile}
	l := launch("gpt-6-luna", "")
	l.Profile = "gpt"
	l.ReadOnly = true
	got, err := c.Flags("work", l, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := strings.Fields(got)
	raw, err := os.ReadFile(strings.Trim(f[slices.Index(f, "--settings")+1], "'"))
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Env         map[string]string
		Permissions struct{ Deny []string }
	}
	if err = json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	if s.Env["ANTHROPIC_BASE_URL"] != "http://localhost:9999" || !slices.Contains(s.Permissions.Deny, "Write") || !strings.Contains(got, "--permission-mode dontAsk") {
		t.Fatal("restricted launch lost transport or restrictions")
	}
}

func (f fixedProfile) SubscriptionSettings(profile, model, hooks string) (string, error) {
	if profile != "gpt" {
		return "", ErrNoProfiles
	}
	return f.ClaudeSettings(profile, model, hooks)
}

// The sorting of a Metis run: light, it stays out of the person's environment though the machine has the read
// guard, and the guard still watches it.
func TestLightReadStepIsBare(t *testing.T) {
	c := testConfig(t)
	c.HooksPath = filepath.Join(t.TempDir(), "hooks.json")
	if err := os.WriteFile(c.HooksPath, []byte(`{"hooks":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c.PluginDir = func() string { return "/data/skills" }
	c.ReadGuardHook = "/bin/harnessly hook read-guard"
	l := launch("haiku", "")
	l.ReadOnly, l.Light = true, true
	got, err := c.Flags("work", l, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--restricted", "--strict-mcp-config", "--permission-mode dontAsk"} {
		if !strings.Contains(got, want) {
			t.Fatalf("no %s in %q", want, got)
		}
	}
	if strings.Contains(got, "--plugin-dir") {
		t.Fatalf("plugins in %q", got)
	}
	f := strings.Fields(got)
	raw, err := os.ReadFile(strings.Trim(f[slices.Index(f, "--settings")+1], "'"))
	if err != nil || !strings.Contains(string(raw), "hook read-guard") {
		t.Fatalf("no read guard: %v %s", err, raw)
	}
}
