package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/agents/codex"
	"github.com/ly-solutions/harnessly/internal/wire"
)

func TestV2LaunchModes(t *testing.T) {
	v := &v2Live{machine: &liveMachine{skip: func() bool { return false }}}
	for _, provider := range []wire.Provider{wire.ProviderAntigravity, wire.ProviderClaude, wire.ProviderCodex} {
		for _, mode := range []wire.PermissionMode{"", wire.PermissionAsk, wire.PermissionPlan, wire.PermissionBypass} {
			l := agents.Launch{}
			v.applyLaunchModes(&l, provider, &wire.Model{Permission: mode})
			want := mode
			if want == "" {
				want = wire.PermissionBypass
			}
			if l.Permission != want {
				t.Fatalf("%s: %q became %q", provider, mode, l.Permission)
			}
		}
	}
	ro := agents.Launch{ReadOnly: true}
	v.applyLaunchModes(&ro, wire.ProviderClaude, nil)
	if ro.Permission != "" {
		t.Fatal("read-only launch gained a mode")
	}
}

func TestV2NeonBridgeModes(t *testing.T) {
	a := coreAgents{agyInput: newAgyInput(t.TempDir())}
	v := &v2Live{machine: &liveMachine{skip: func() bool { return false }}}
	l := v2Launcher{v: v}
	id, level := "gemini-4-neon", "medium"
	launch := agents.Launch{Conversation: "tab-test", Model: &id, Effort: &level}
	v.applyLaunchModes(&launch, wire.ProviderAntigravity, nil)
	check := func(sid, model, effort, mode string) {
		t.Helper()
		line, err := a.bridgeLine("harnessly", "ws", sid, &launch, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, flag := range []string{"--model " + agents.ShellQuote(model), "--effort " + agents.ShellQuote(effort), "--mode " + mode} {
			if !strings.Contains(line, flag) {
				t.Fatalf("missing %s: %s", flag, line)
			}
		}
	}
	check("", id, level, "bypass")
	high := wire.EffortHigh
	launch = l.resumeLaunch(launch, wire.Conversation{Provider: wire.ProviderAntigravity, Model: &wire.Model{ID: "gemini-next", Effort: &high, Permission: wire.PermissionPlan}})
	check("11111111-2222-4333-8444-555555555555", "gemini-next", "high", "plan")
}

func TestV2ResumeModes(t *testing.T) {
	l := v2Launcher{v: &v2Live{machine: &liveMachine{skip: func() bool { return false }}}}
	saved := agents.Launch{Permission: wire.PermissionAsk}
	conv := wire.Conversation{Provider: wire.ProviderCodex, Model: &wire.Model{ID: "gpt-test", Fast: true}}
	got := l.resumeLaunch(saved, conv)
	if got.Permission != wire.PermissionAsk || !got.Fast {
		t.Fatalf("lost ask or fast: %+v", got)
	}
	conv.Model.Fast = false
	got = l.resumeLaunch(got, conv)
	if got.Permission != wire.PermissionAsk || got.Fast {
		t.Fatalf("fast stayed on: %+v", got)
	}
	conv.RunsIn = wire.PermissionPlan
	if got = l.resumeLaunch(agents.Launch{}, conv); got.Permission != wire.PermissionPlan {
		t.Fatal("lost running mode")
	}
	conv.RunsIn = ""
	if got = l.resumeLaunch(agents.Launch{}, conv); got.Permission != wire.PermissionBypass {
		t.Fatal("missing default")
	}
}

func TestCodexModesWithLegacyScript(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "codex-launcher.js")
	if err := os.WriteFile(path, []byte("// old launcher"), 0o700); err != nil {
		t.Fatal(err)
	}
	a := coreAgents{codexLauncher: path, launcherScript: &codex.LauncherScriptConfig{DataDirs: []string{dir}}}
	launch := &agents.Launch{Fast: true, Permission: wire.PermissionAsk}
	cfg, err := a.codexLauncherConfig(launch)
	if err != nil {
		t.Fatal(err)
	}
	line, err := cfg.LauncherLine("ws", "", launch)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LauncherScript == path || !strings.Contains(line, "--permission 'ask'") || !strings.Contains(line, "--fast") || !strings.Contains(string(cfg.LauncherContent), "result.permission = next") {
		t.Fatalf("incompatible launcher: %s", line)
	}
}
