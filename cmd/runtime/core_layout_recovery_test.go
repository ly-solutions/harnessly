package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/agents/claude"
	"github.com/ly-solutions/harnessly/internal/history"
	"github.com/ly-solutions/harnessly/internal/state"
	"github.com/ly-solutions/harnessly/internal/status"
	"github.com/ly-solutions/harnessly/internal/tmux"
)

func TestRecoverSessionsUsesOneHistoryAndRechecksLayout(t *testing.T) {
	dir := t.TempDir()
	tm := tmux.New(tmux.Names{Socket: "unused", Prefix: "tk-"})
	previous := tmuxNames
	tmuxNames = tm
	t.Cleanup(func() { tmuxNames = previous })
	l := coreLayouts{
		store:  state.New(state.Config{DataDir: dir, Tmux: state.FromTmux(tm)}),
		claude: &claude.Detector{Dir: dir}, history: &history.Store{File: filepath.Join(dir, "history.json")},
	}
	const first = "11111111-1111-4111-8111-111111111111"
	const second = "22222222-2222-4222-8222-222222222222"
	project := filepath.Join(dir, "projects", "test")
	path := filepath.Join(dir, "workspaces", "ws-x")
	for _, d := range []string{project, path} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{first, second} {
		if err := os.WriteFile(filepath.Join(project, id+".jsonl"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	raw := `{"root":{"type":"pane","tabs":[
		{"id":"tab-1","sessionName":"tk-ws-x-pane-1-tab-1","panelType":"claude-code","claudeJsonlPath":"` + filepath.Join(project, first+".jsonl") + `"},
		{"id":"tab-2","sessionName":"tk-ws-x-pane-1-tab-2","panelType":"claude-code"},
		{"id":"tab-3","sessionName":"tk-ws-x-pane-1-tab-3","panelType":"claude-code"}
	]}}`
	if err := os.WriteFile(filepath.Join(path, "layout.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	tabs, ok := l.Tabs("ws-x")
	if !ok || len(tabs) != 3 {
		t.Fatal("layout fixture")
	}
	add := func(tab, provider, id string, at int) {
		t.Helper()
		if err := l.history.Add(history.Entry{ID: id, TabID: tab, ProviderID: provider, AgentSessionID: &id, CompletedAt: history.Number(at)}); err != nil {
			t.Fatal(err)
		}
	}
	add("tab-1", agents.Claude, second, 50)
	add("tab-2", agents.Claude, second, 2)
	add("tab-2", agents.Claude, first, 1)
	add("tab-2", agents.Codex, first, 3)
	add("tab-3", agents.Claude, first, 3)
	h := &recoveryHistory{store: l.history}
	if got := l.findRecovery(tabs[0].Agent, h); got == nil || got.SessionID != first || h.byTab != nil {
		t.Fatal("a valid path must win without reading history")
	}
	if got := l.findRecovery(tabs[1].Agent, h); got == nil || got.SessionID != second {
		t.Fatal("did not choose newest matching Claude session")
	}
	add("tab-3", agents.Claude, second, 4)
	if got := l.findRecovery(tabs[2].Agent, h); got == nil || got.SessionID != first {
		t.Fatal("reread history during the same scan")
	}
	saved := l.RecoverSessions(t.Context(), tabs, func(tab, id string) bool { return tab != "tab-3" })
	if len(saved) != 2 || saved["tab-1"] != first || saved["tab-2"] != second {
		t.Fatalf("recovered %+v", saved)
	}
	after, _ := l.Tabs("ws-x")
	if after[2].Agent.ClaudeSessionID != nil || after[0].Agent.ClaudeSessionID == nil || *after[0].Agent.ClaudeSessionID != first {
		t.Fatal("ignored a live binding or failed to repair a missing persisted id")
	}
	if id, ok := l.RecoverSession(tabs[2].SessionName); !ok || id != second {
		t.Fatal("an explicit lookup did not read fresh history")
	}
}

func BenchmarkMissingTabRecovery(b *testing.B) {
	dir := b.TempDir()
	l := coreLayouts{claude: &claude.Detector{Dir: dir}, history: &history.Store{File: filepath.Join(dir, "history.json")}}
	var entries []history.Entry
	for i := range history.MaxEntries {
		entries = append(entries, history.Entry{ID: fmt.Sprint(i), TabID: "other", ProviderID: agents.Claude})
	}
	raw, err := json.Marshal(map[string]any{"entries": entries})
	if err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(l.history.File, raw, 0o600); err != nil {
		b.Fatal(err)
	}
	var tabs []status.Tab
	for i := range 128 {
		id := fmt.Sprintf("tab-%d", i)
		tabs = append(tabs, status.Tab{ID: id, PanelType: status.Some(agents.ClaudePanel), Agent: agents.TabAgent{ID: id}})
	}
	for _, shared := range []bool{false, true} {
		b.Run(fmt.Sprintf("shared=%t", shared), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if shared {
					l.RecoverSessions(b.Context(), tabs, func(string, string) bool { return true })
				} else {
					for _, tab := range tabs {
						l.findRecovery(tab.Agent, &recoveryHistory{store: l.history})
					}
				}
			}
		})
	}
}
