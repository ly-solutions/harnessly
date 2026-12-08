package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/agents/antigravity"
	"github.com/ly-solutions/harnessly/internal/state"
	"github.com/ly-solutions/harnessly/internal/terminal"
	"github.com/ly-solutions/harnessly/internal/tmux"
)

func TestLayoutTabsCacheAndInvalidation(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	tm := tmux.NewConfig(tmux.Config{
		Names:      tmux.Names{Socket: "hs-test-cache-unused", Prefix: "hs-"},
		ConfigFile: "/dev/null",
		Home:       home,
	})
	wsFile := filepath.Join(dir, "workspaces.json")
	if err := os.WriteFile(wsFile, []byte(`{"workspaces":[{"id":"ws-a","name":"A","directories":["`+home+`"]}],"sidebarCollapsed":false,"sidebarWidth":240}`), 0o600); err != nil {
		t.Fatal(err)
	}
	layoutDir := filepath.Join(dir, "workspaces", "ws-a")
	if err := os.MkdirAll(layoutDir, 0o700); err != nil {
		t.Fatal(err)
	}
	layoutPath := filepath.Join(layoutDir, "layout.json")
	writeLayout := func(cliState, provider string, bumpTime time.Time) {
		t.Helper()
		raw := `{"root":{"type":"pane","id":"pane-1","tabs":[{"id":"tab-1","sessionName":"hs-ws-a-pane-1-tab-1","name":"One","panelType":"claude-code","cliState":"` + cliState + `","cwd":"` + home + `","agentState":{"providerId":"` + provider + `","sessionId":"sess-1"}}],"activeTabId":"tab-1"},"activePaneId":"pane-1"}`
		if err := os.WriteFile(layoutPath, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if !bumpTime.IsZero() {
			if err := os.Chtimes(layoutPath, bumpTime, bumpTime); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeLayout("ready", agents.Claude, time.Time{})

	c := newCore(coreConfig{DataDir: dir, Home: home, Tmux: tm, Term: terminal.New(terminal.Config{Tmux: tm, Home: home}), MetaKey: "meta"})

	// First lookup populates the cache; repeated lookups serve from cache with O(1) index.
	found, ok := c.FindTab("tab-1")
	if !ok || found.Tab.CliState != "ready" || found.Cwd != home || found.Tab.Agent.AgentState == nil || found.Tab.Agent.AgentState.ProviderID != agents.Claude {
		t.Fatalf("first FindTab: %+v %v", found, ok)
	}
	// Mutating the returned AgentState must not corrupt the cached entry.
	found.Tab.Agent.AgentState.ProviderID = "mutated"
	found2, ok := c.FindTab("tab-1")
	if !ok || found2.Tab.Agent.AgentState.ProviderID != agents.Claude {
		t.Fatalf("cache was mutated through returned tab: %+v %v", found2, ok)
	}
	if _, ok := c.FindTab("tab-missing"); ok {
		t.Fatal("expected missing tab to return false")
	}

	// Store write invalidates the cache immediately.
	if err := c.store.UpdateTabCliStatus("hs-ws-a-pane-1-tab-1", "busy", nil, nil); err != nil {
		t.Fatal(err)
	}
	found3, ok := c.FindTab("tab-1")
	if !ok || found3.Tab.CliState != "busy" {
		t.Fatalf("expected updated cliState after Store write, got %+v %v", found3, ok)
	}
	tabs, ok := (coreLayouts{store: c.store, cache: c.layoutTabs}).Tabs("ws-a")
	if !ok || len(tabs) != 1 || tabs[0].CliState != "busy" {
		t.Fatalf("coreLayouts.Tabs after Store write: %+v %v", tabs, ok)
	}

	// External disk update (new mtime) invalidates the cache.
	writeLayout("idle", agents.Codex, time.Now().Add(2*time.Second))
	found4, ok := c.FindTab("tab-1")
	if !ok || found4.Tab.CliState != "idle" || found4.Tab.Agent.AgentState.ProviderID != agents.Codex {
		t.Fatalf("expected cache refresh on external file change, got %+v %v", found4, ok)
	}

	// Removing layout.json invalidates the cache and returns false.
	if err := os.Remove(layoutPath); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.FindTab("tab-1"); ok {
		t.Fatal("expected false after layout.json removal")
	}
	if _, ok := c.layoutTabs.Tabs("ws-a"); ok {
		t.Fatal("expected Tabs false after layout.json removal")
	}
}

func TestNativePaneOwnerSkipsLayoutWhenNotAntigravityForeground(t *testing.T) {
	t.Setenv("RUNTIME_ANTIGRAVITY_NATIVE", "on")
	home := t.TempDir()
	tm := tmux.NewConfig(tmux.Config{
		Names:      tmux.Names{Socket: "hs-test-native-owner-unused", Prefix: "hs-"},
		ConfigFile: "/dev/null",
		Home:       home,
	})
	// store is intentionally nil: if nativePaneOwner called FindTab before checking PaneCurrentCommand,
	// it would dereference c.store and panic.
	c := &core{
		cfg: coreConfig{Tmux: tm, Home: home},
		agents: &coreAgents{
			antigravity: antigravity.LaunchConfig{Launcher: "agy"},
		},
	}
	if c.nativePaneOwner("hs-ws-a-pane-1-tab-1") {
		t.Fatal("expected false when tmux session is absent")
	}
	// Invalid workspace ID in cache stat must also safely return false.
	cache := newLayoutTabsCache(t.TempDir(), state.New(state.Config{DataDir: t.TempDir()}))
	if _, ok := cache.Tabs("../escape"); ok {
		t.Fatal("expected invalid workspace id to return false")
	}
}

func TestNativePaneOwnerSkipsTmuxExecForNonAntigravityTab(t *testing.T) {
	t.Setenv("RUNTIME_ANTIGRAVITY_NATIVE", "on")
	dir, home := t.TempDir(), t.TempDir()
	// Write a fake `tmux` wrapper that records every invocation to a marker file.
	marker := filepath.Join(t.TempDir(), "tmux-invoked")
	fakeTmuxBin := filepath.Join(t.TempDir(), "tmux")
	if err := os.WriteFile(fakeTmuxBin, []byte("#!/bin/sh\necho called >> '"+marker+"'\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RUNTIME_TMUX_BIN", fakeTmuxBin)
	tm := tmux.NewConfig(tmux.Config{
		Names:      tmux.Names{Socket: "hs-test-no-exec", Prefix: "hs-"},
		ConfigFile: "/dev/null",
		Home:       home,
	})
	layoutDir := filepath.Join(dir, "workspaces", "ws-a")
	if err := os.MkdirAll(layoutDir, 0o700); err != nil {
		t.Fatal(err)
	}
	raw := `{"root":{"type":"pane","id":"pane-1","tabs":[{"id":"tab-1","sessionName":"hs-ws-a-pane-1-tab-1","name":"Claude","panelType":"claude-code","cliState":"idle"}],"activeTabId":"tab-1"},"activePaneId":"pane-1"}`
	if err := os.WriteFile(filepath.Join(layoutDir, "layout.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	st := state.New(state.Config{DataDir: dir, Tmux: state.FromTmux(tm), Home: home, MetaKey: "meta"})
	c := &core{
		cfg:        coreConfig{DataDir: dir, Home: home, Tmux: tm},
		store:      st,
		layoutTabs: newLayoutTabsCache(dir, st),
		agents: &coreAgents{
			antigravity: antigravity.LaunchConfig{Launcher: "agy"},
		},
	}
	if c.nativePaneOwner("hs-ws-a-pane-1-tab-1") {
		t.Fatal("expected false for claude-code tab")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("nativePaneOwner forked tmux for a non-Antigravity tab")
	}
}
