package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/agentskills"
	"github.com/ly-solutions/harnessly/internal/docsreader"
	"github.com/ly-solutions/harnessly/internal/hooksetup"
)

func clearServices(t *testing.T) {
	t.Helper()
	for _, k := range []string{"RUNTIME_BOARDS_URL", "RUNTIME_ARTIFACTS_URL", "RUNTIME_WORKSPACE_PROMPTS_FILE", "RUNTIME_RELEASE_FILE",
		"RUNTIME_BROWSER", "RUNTIME_AGENT_SKILLS", "RUNTIME_AGENT_BIN_DIR", "RUNTIME_PANE_BIN_DIR", "CODEX_HOME"} {
		t.Setenv(k, "")
	}
}

// Without a prompts file the agents still learn where they are and what they have: the open install ships no file.
func TestBuiltInWorkspacePrompts(t *testing.T) {
	clearServices(t)
	t.Setenv("RUNTIME_BOARDS_URL", "https://boards.example.com")
	t.Setenv("RUNTIME_ARTIFACTS_URL", "https://docs.example.com")
	p := workspacePrompts()
	for _, provider := range []string{"claude", "codex", "antigravity"} {
		text, ok := p.Text(provider, "ws-1")
		if !ok {
			t.Fatalf("%s has no prompt", provider)
		}
		for _, want := range []string{"`ws-1`", "harnessly open", "harnessly tab create", "`artifacts`", "https://docs.example.com", "`boards`", "https://boards.example.com", "`harnessly`, `boards`, `artifacts`"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s prompt lacks %q:\n%s", provider, want, text)
			}
		}
		// The documented secret-run reference is a safe entry name, not a token value.
		withoutSafeReference := strings.ReplaceAll(text, "BOARDS_TOKEN=boards-token", "")
		if strings.Contains(withoutSafeReference, "TOKEN=") || strings.Contains(text, "{{") {
			t.Errorf("%s prompt has a placeholder or a token:\n%s", provider, text)
		}
	}
	if text, _ := p.Text("codex", "ws-1"); !strings.Contains(text, "You are Codex") {
		t.Error("the Codex prompt names Codex")
	}
	if text, _ := p.Text("claude", "ws-1"); !strings.Contains(text, "You are Claude Code") {
		t.Error("the Claude prompt names Claude Code")
	}
	if text, _ := p.Text("antigravity", "ws-1"); !strings.Contains(text, "You are Antigravity") {
		t.Error("the Antigravity prompt names Antigravity")
	}

	// A service that is not configured is not promised.
	t.Setenv("RUNTIME_BOARDS_URL", "")
	t.Setenv("RUNTIME_ARTIFACTS_URL", "")
	text, _ := workspacePrompts().Text("claude", "ws-1")
	if strings.Contains(text, "`artifacts`") || strings.Contains(text, "`boards`") || strings.Contains(text, "Documents and boards") || !strings.Contains(text, "harnessly open") {
		t.Errorf("no services:\n%s", text)
	}
}

func TestWorkspacePromptsFileWins(t *testing.T) {
	clearServices(t)
	file := filepath.Join(t.TempDir(), "prompts.json")
	_ = os.WriteFile(file, []byte(`{"claude":"mine {{workspaceId}}"}`), 0o600)
	t.Setenv("RUNTIME_WORKSPACE_PROMPTS_FILE", file)
	if text, _ := workspacePrompts().Text("claude", "w"); text != "mine w" {
		t.Errorf("got %q", text)
	}
	// Providers missing from the prompts file still receive their built-in prompts.
	if text, ok := workspacePrompts().Text("antigravity", "w"); !ok || !strings.Contains(text, "You are Antigravity") {
		t.Errorf("missing built-in fallback for antigravity: ok=%v text=%q", ok, text)
	}
	// A file that cannot be read falls back to the built-in prompts.
	_ = os.WriteFile(file, []byte(`not json`), 0o600)
	if _, ok := workspacePrompts().Text("codex", "w"); !ok {
		t.Error("no fallback")
	}
}

func TestPromptsAreWrittenForAWorkspace(t *testing.T) {
	clearServices(t)
	data := t.TempDir()
	if err := workspacePrompts().Write(data, "ws-abc"); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"claude-prompt.md", "codex-prompt.md", "antigravity-prompt.md"} {
		raw, err := os.ReadFile(filepath.Join(data, "workspaces", "ws-abc", f))
		if err != nil || !strings.Contains(string(raw), "`ws-abc`") {
			t.Errorf("%s: %v", f, err)
		}
	}
	var _ hooksetup.Prompts = workspacePrompts()
}

func TestProvisionFollowsTheConfiguredServices(t *testing.T) {
	clearServices(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	data := filepath.Join(home, ".harnessly")
	t.Setenv("RUNTIME_BOARDS_URL", "https://boards.example.com")
	provisionAgentSkills(data)
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }
	if !exists(filepath.Join(home, ".codex", "skills", "harnessly", "boards", "SKILL.md")) ||
		!exists(filepath.Join(home, ".codex", "skills", "harnessly", "harnessly", "SKILL.md")) ||
		!exists(filepath.Join(home, ".gemini", "config", "skills", "boards", "SKILL.md")) ||
		!exists(filepath.Join(home, ".gemini", "config", "skills", "harnessly", "SKILL.md")) ||
		!exists(filepath.Join(home, ".local", "bin", "boards")) {
		t.Fatal("boards and the workspace skill are installed")
	}
	if exists(filepath.Join(home, ".codex", "skills", "harnessly", "artifacts")) || exists(filepath.Join(home, ".local", "bin", "artifacts")) {
		t.Error("artifacts is installed without a catalog")
	}
	if got := skillsPluginDir(data); got != agentskills.ClaudePluginDir(data) {
		t.Errorf("plugin dir %q", got)
	}
	if got := paneBinDir(home); got != filepath.Join(home, ".local", "bin") {
		t.Errorf("pane bin dir %q", got)
	}
}

func TestSkillsOffInstallsNothing(t *testing.T) {
	clearServices(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("RUNTIME_AGENT_SKILLS", "off")
	t.Setenv("RUNTIME_BOARDS_URL", "https://boards.example.com")
	t.Setenv("RUNTIME_ARTIFACTS_URL", "https://docs.example.com")
	provisionAgentSkills(filepath.Join(home, ".harnessly"))
	entries, _ := os.ReadDir(home)
	if len(entries) != 0 {
		t.Errorf("wrote into the home: %v", entries)
	}
	if skillsPluginDir(home) != "" || paneBinDir(home) != "" {
		t.Error("off leaves no plugin folder and no pane bin dir")
	}
	// An explicit pane bin dir is the deployment's.
	t.Setenv("RUNTIME_PANE_BIN_DIR", "/opt/bin")
	if paneBinDir(home) != "/opt/bin" {
		t.Error("RUNTIME_PANE_BIN_DIR")
	}
}

func TestCodexHomeAndBinDirOverrides(t *testing.T) {
	clearServices(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, "cx"))
	t.Setenv("RUNTIME_AGENT_BIN_DIR", filepath.Join(home, "tools"))
	t.Setenv("RUNTIME_ARTIFACTS_URL", "https://docs.example.com")
	provisionAgentSkills(filepath.Join(home, "data"))
	for _, f := range []string{filepath.Join(home, "cx", "skills", "harnessly", "artifacts", "SKILL.md"), filepath.Join(home, "tools", "artifacts")} {
		if _, err := os.Stat(f); err != nil {
			t.Error(err)
		}
	}
}

func TestAgentBrowserWorkspacePrompt(t *testing.T) {
	clearServices(t)
	for _, mode := range []string{"", "off"} {
		t.Setenv("RUNTIME_BROWSER", mode)
		p := workspacePrompts()
		for _, provider := range []string{"claude", "codex", "antigravity"} {
			text, _ := p.Text(provider, "ws-browser")
			for _, phrase := range []string{"## Browser", "`chrome_*`", "`harnessly browser`", "never ask for passwords",
				"`chrome_fill_secret`", "`chrome_request_login`"} {
				if strings.Contains(text, phrase) != (mode != "off") {
					t.Errorf("provider %s, mode %q: wrong presence of %q", provider, mode, phrase)
				}
			}
		}
	}
}

func TestWorkspacePromptAsksForFewChecks(t *testing.T) {
	clearServices(t)
	for _, provider := range []string{"claude", "codex", "antigravity"} {
		text, _ := workspacePrompts().Text(provider, "ws-1")
		for _, want := range []string{"Checks on a shared machine", "end of the task", "only the package or test", "leave the full run to CI",
			"people's chats", "not a reason to run the command again"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s prompt lacks %q", provider, want)
			}
		}
	}
}

func TestHeavyLaunchersOn(t *testing.T) {
	for v, want := range map[string]bool{"": true, "on": true, "off": false, "0": false, "No": false} {
		if got := heavyLaunchersOn(func(string) string { return v }); got != want {
			t.Errorf("RUNTIME_HEAVY_LAUNCHERS=%q: %v", v, got)
		}
	}
}

func TestThePromptsFollowWhereDocumentsGo(t *testing.T) {
	clearServices(t)
	noDocs(t)
	prompts := func(check func(provider, text string)) {
		p := workspacePrompts()
		for _, provider := range []string{"claude", "codex", "antigravity"} {
			text, _ := p.Text(provider, "ws-1")
			if strings.Contains(text, "./report.md") {
				t.Errorf("%s is shown how to open a local report", provider)
			}
			check(provider, text)
		}
	}
	const never = "never publish secrets, private drafts"
	prompts(func(provider, text string) {
		if strings.Count(text, never) != 1 {
			t.Errorf("%s: a board and a page are published where there are no documents too, and nothing forbids secrets", provider)
		}
		if strings.Contains(text, "docs publish") || strings.Contains(text, "artifacts publish") || strings.Contains(text, "## Documents") {
			t.Errorf("%s is told to publish where nothing keeps documents", provider)
		}
	})
	// A hub that did not say: the rule stands, and the command has the last word.
	t.Setenv("RUNTIME_HUB_URL", "https://hub.example.com")
	prompts(func(provider, text string) {
		if strings.Count(text, "## Documents\n") != 1 || !strings.Contains(text, "harnessly docs publish report.md") || !strings.Contains(text, "Nobody said yet") {
			t.Errorf("%s: an older hub is taken for one without documents", provider)
		}
	})
	t.Setenv("RUNTIME_HUB_URL", "")
	// The hub alone is enough: no address of the documents service on the machine.
	t.Setenv(docsreader.EnvReader, "https://hub.example.com/agents/docs/")
	prompts(func(provider, text string) {
		if strings.Count(text, "## Documents\n") != 1 || !strings.Contains(text, "harnessly docs publish report.md") || strings.Contains(text, "artifacts publish") ||
			!strings.Contains(text, "A document is private until") || strings.Count(text, never) != 1 {
			t.Errorf("%s has no rule on documents through the hub", provider)
		}
	})
	t.Setenv(docsreader.EnvReader, docsreader.None)
	t.Setenv("RUNTIME_ARTIFACTS_URL", "https://docs.example.com")
	prompts(func(provider, text string) {
		if !strings.Contains(text, "artifacts publish --file report.md") || strings.Contains(text, "docs publish") ||
			strings.Contains(text, "is private until") || !strings.Contains(text, "Everyone who can sign in to the catalog can find and read it") {
			t.Errorf("%s has no rule on documents of the catalog", provider)
		}
	})
}
