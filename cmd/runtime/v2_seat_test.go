package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ly-solutions/harnessly/internal/budget"
	"github.com/ly-solutions/harnessly/internal/launch"
	"github.com/ly-solutions/harnessly/internal/preflight"
	"github.com/ly-solutions/harnessly/internal/providers"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// What stands in the way of another agent is told before the agent the chat has is stopped for it.
func TestTheSeatIsCheckedBeforeTheOldAgentIsStopped(t *testing.T) {
	t.Setenv("RUNTIME_ANTIGRAVITY_NATIVE", "")
	c := budgetCore(t, "stop")
	c.newLauncher()
	runs := preflight.Result{}
	runs.Claude.Installed, runs.Codex.Installed = true, true
	on := true
	c.agents = &coreAgents{preflight: func() preflight.Result { return runs }, launchOn: func() bool { return on }, starter: &launch.Starter{}}
	l := &v2Launcher{v: &v2Live{c: c, profiles: &providers.Store{Dir: t.TempDir()}}}
	conv := wire.Conversation{ID: "t-sonnet", Session: "s-sonnet", Provider: wire.ProviderClaude, Model: &wire.Model{ID: "claude-sonnet-4-5"}}
	codex := wire.Model{ID: c.agents.options.Launch("codex").Models[0].ID}
	check := func(what string, p wire.Provider, m wire.Model, want wire.RefuseCode) {
		t.Helper()
		if got := l.CheckSeat(conv, p, m); got != want {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	check("Codex, installed", wire.ProviderCodex, codex, "")
	check("a model the machine does not know", wire.ProviderClaude, wire.Model{ID: "claude-nobody-9"}, wire.RefuseOptionUnknown)
	check("a profile without its key", wire.ProviderClaude, wire.Model{ID: "glm-5", Profile: "zai"}, wire.RefuseForbidden)
	check("an agent this machine does not have", wire.ProviderAntigravity, wire.Model{ID: "gemini"}, wire.RefuseUnsupported)

	runs.Codex.Installed = false
	check("Codex, not installed", wire.ProviderCodex, codex, wire.RefuseUnsupported)
	runs.Codex.Installed = true

	if err := os.WriteFile(budget.Path(c.cfg.DataDir), []byte(`{"version":2,"mode":"stop","entries":[{"user":"ann@x.ru","status":"stop","reason":"All chats are stopped","ruleId":"r2"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	check("a budget that is spent", wire.ProviderCodex, codex, wire.RefuseRateLimited)
	_ = os.Remove(budget.Path(c.cfg.DataDir))

	on = false
	check("a machine that starts no agents", wire.ProviderCodex, codex, wire.RefuseUnsupported)
	on = true

	// A check's own chat keeps the agent it was started with.
	layout := filepath.Join(c.cfg.DataDir, "workspaces", "ws-a", "layout.json")
	for _, flag := range []string{"readOnly", "subscriptionOnly"} {
		if err := os.WriteFile(layout, []byte(`{"root":{"type":"pane","id":"pane-a","tabs":[{"id":"t-sonnet","sessionName":"s-sonnet","name":"Claude Code","order":0,"cwd":"/x",`+
			`"panelType":"claude-code","meta":{"launch":{"model":"claude-sonnet-4-5","effort":null,"`+flag+`":true}}}],"activeTabId":"t-sonnet"},"activePaneId":"pane-a"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		fresh := newCore(c.cfg)
		fresh.agents, fresh.launcher = c.agents, c.launcher
		l.v.c = fresh
		check("a tab that is "+flag, wire.ProviderCodex, codex, wire.RefuseUnsupported)
	}
}
