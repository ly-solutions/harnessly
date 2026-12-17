package dotexec

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/preflight"
)

func TestCodexScriptRunsInReadOnlySandboxWithNothingAsked(t *testing.T) {
	script := codexScript("", "/tmp/d", "gpt-6.2-sol", "", "/tmp/d/p it.txt", "/tmp/d/a.txt", "/tmp/d/e.txt")
	for _, want := range []string{"'codex' 'exec' '--sandbox' 'read-only'", `'approval_policy="never"'`, "'-m' 'gpt-6.2-sol'", "'-o' '/tmp/d/a.txt'",
		"<'/tmp/d/p it.txt'", "2>'/tmp/d/e.txt'"} {
		if !strings.Contains(script, want) {
			t.Fatalf("script lacks %q: %s", want, script)
		}
	}
	for _, bad := range []string{"danger", "--yolo", "workspace-write", "bypass"} {
		if strings.Contains(script, bad) {
			t.Fatalf("script contains %q: %s", bad, script)
		}
	}
	if DefaultCodexEffort("gpt-6.1-terra") != "high" {
		t.Fatal("gpt-6.1-terra must run with an explicit high reasoning effort")
	}
}

func TestAgyScriptRunsUnderItsRules(t *testing.T) {
	script := agyScript("", "/tmp/d", "gemini-4-carbon-low", "/tmp/d/p it.txt", "/tmp/d/a.txt", "/tmp/d/e.txt")
	for _, want := range []string{"cd '/tmp/d' && 'agy' '--sandbox' '--settings' '/tmp/d/settings.json' '--output-format' 'text' '--disable-slash-commands'",
		"'--model' 'gemini-4-carbon-low'", "<'/tmp/d/p it.txt'", ">'/tmp/d/a.txt'", "2>'/tmp/d/e.txt'"} {
		if !strings.Contains(script, want) {
			t.Fatalf("script lacks %q: %s", want, script)
		}
	}
	for _, bad := range []string{"dangerously-skip-permissions", "accept-edits", "--mode' 'auto"} {
		if strings.Contains(script, bad) {
			t.Fatalf("script contains %q: %s", bad, script)
		}
	}
}

type fakeShell func(script string) (preflight.LoginResult, error)

func (f fakeShell) RunLogin(_ context.Context, script string, _ ...string) (preflight.LoginResult, error) {
	return f(script)
}

func TestRunGivesTheAnswerAndCleansUp(t *testing.T) {
	var dir string
	sh := fakeShell(func(script string) (preflight.LoginResult, error) {
		answer := regexp.MustCompile(`'-o' '([^']+)'`).FindStringSubmatch(script)[1]
		dir = filepath.Dir(answer)
		prompt, err := os.ReadFile(filepath.Join(dir, "prompt.txt"))
		if err != nil || string(prompt) != "sort it" {
			t.Errorf("prompt %q, %v", prompt, err)
		}
		_ = os.WriteFile(answer, []byte(`{"outcome":"quiet"}`), 0o600)
		_ = os.WriteFile(answer+".ndjson", []byte(`{"t":1}`), 0o600)
		return preflight.LoginResult{}, nil
	})
	res, err := Run(t.Context(), sh, "", Request{Provider: "codex", Model: "gpt-6.1-terra", Prompt: "sort it"}, Tools{})
	if err != nil || res.Failed || res.Answer != `{"outcome":"quiet"}` || res.Telemetry != `{"t":1}` {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the run's folder stayed: %v", err)
	}
}

func TestRunTellsAFailureAndRefusesWhatItDoesNotRun(t *testing.T) {
	sh := fakeShell(func(script string) (preflight.LoginResult, error) {
		_ = os.WriteFile(regexp.MustCompile(`2>'([^']+)'`).FindStringSubmatch(script)[1], []byte("not logged in"), 0o600)
		return preflight.LoginResult{Exit: 1}, errors.New("exit 1")
	})
	res, err := Run(t.Context(), sh, "", Request{Provider: "antigravity", Prompt: "p"}, Tools{})
	if err != nil || !res.Failed || res.TimedOut || res.Exit != 1 || res.Stderr != "not logged in" {
		t.Fatalf("%+v %v", res, err)
	}
	for _, bad := range []Request{{Provider: "claude", Prompt: "p"}, {Provider: "codex", Prompt: " "}} {
		if _, err := Run(t.Context(), sh, "", bad, Tools{}); err == nil {
			t.Errorf("%+v ran", bad)
		}
	}
}

func TestAgyRunFindsTheCommandItReadsWith(t *testing.T) {
	var ran string
	sh := fakeShell(func(script string) (preflight.LoginResult, error) {
		ran = script
		return preflight.LoginResult{}, nil
	})
	if _, err := Run(t.Context(), sh, "", Request{Provider: "antigravity", Prompt: "p"}, Tools{Bin: "/r/bin pane", DataDir: "/d"}); err != nil {
		t.Fatal(err)
	}
	path, agy := strings.Index(ran, `export PATH='/r/bin pane':"$PATH"`), strings.Index(ran, "'agy'")
	if path < 0 || path > agy || !strings.Contains(ran, "export HARNESSLY_DATA_DIR='/d'") {
		t.Fatal(ran)
	}
}

func TestAgyRunHasItsRulesHookAndHub(t *testing.T) {
	for _, tools := range []Tools{{}, {Guard: "'/b/harnessly' hook read-guard --agent antigravity", MCP: []byte(`{"mcpServers":{}}`)}} {
		dir := t.TempDir()
		if err := writeAgyTools(dir, tools); err != nil {
			t.Fatal(err)
		}
		hooks, _ := os.ReadFile(filepath.Join(dir, ".agents", "hooks.json"))
		settings, _ := os.ReadFile(filepath.Join(dir, "settings.json"))
		_, mcpErr := os.Stat(filepath.Join(dir, ".agents", "mcp_config.json"))
		if !strings.Contains(string(hooks), "deny") || strings.Contains(string(hooks), "read-guard") != (tools.Guard != "") ||
			!strings.Contains(string(settings), "write_file(*)") || strings.Contains(string(settings), "command(*)") || (mcpErr == nil) != (tools.Guard != "") {
			t.Fatalf("%s %s %v", hooks, settings, mcpErr)
		}
	}
}
