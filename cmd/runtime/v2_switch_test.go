package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/state"
	"github.com/ly-solutions/harnessly/internal/tmux"
	"github.com/ly-solutions/harnessly/internal/typist"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// Real pane IDs, terminal rendering and layout persistence, without any agent
// binary or API account. A stale launch must roll back the exact same swap.
func TestStagedProviderSwapsOnlyAfterValidation(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux")
	}
	socket := fmt.Sprintf("hs-test-swap-%d-%d", os.Getpid(), time.Now().UnixNano())
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_TMPDIR", "/tmp")
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	tm := tmux.New(tmux.Names{Socket: socket, Prefix: "hs-"})
	data := t.TempDir()
	dir := filepath.Join(data, "workspaces", "ws-local")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	session := tm.SessionName("ws-local", "pane-m", "tab-existing")
	dest := tm.NewSessionName()
	start := func(name, screen string) {
		file, err := filepath.Abs(filepath.Join("..", "..", "internal", "typist", "testdata", "tui", screen))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(file); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("tmux", "-L", socket, "-f", "/dev/null", "new-session", "-d", "-s", name, "-x", "160", "-y", "50", "sh", "-c", `cat "$1"; exec sleep 45`, "test", file)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("private test pane: %v %s", err, b)
		}
	}
	start(session, "claude-2.1.323-idle-placeholder.ansi.txt")
	start(dest, "codex-idle-placeholder.ansi.txt")
	path := filepath.Join(dir, "layout.json")
	layout := fmt.Sprintf(`{"root":{"type":"pane","id":"pane-m","activeTabId":"tab-existing","tabs":[{"id":"tab-existing","name":"Original","sessionName":%q,"panelType":"claude-code","meta":{"launch":{"model":"old"}}}]},"activePaneId":"pane-m","updatedAt":"2026-09-25T00:00:00.000Z"}`, session)
	if err := os.WriteFile(path, []byte(layout), 0600); err != nil {
		t.Fatal(err)
	}
	c := &core{store: state.New(state.Config{DataDir: data, Home: data, MetaKey: "meta", Tmux: state.FromTmux(tm)})}
	l := &v2Launcher{v: &v2Live{c: c}}
	model := "next"
	r := &stagedProvider{l: l, tm: tm, stage: dest, tab: "tab-existing", ws: "ws-local", old: wire.Conversation{ID: "tab-existing", Session: session, Provider: wire.ProviderClaude, Model: &wire.Model{Profile: "stale"}}, provider: wire.ProviderCodex, launch: &agents.Launch{Model: &model}}
	r.previousPane, r.newPane = r.pane(session), r.pane(dest)
	if r.previousPane == "" || r.previousPane == r.newPane || r.newPane == "" {
		t.Fatal("missing panes")
	}
	for until := time.Now().Add(3 * time.Second); !r.free(session, r.old.Provider) || !r.free(dest, r.provider); {
		if time.Now().After(until) {
			t.Fatalf("idle fixtures not ready, old=%v new=%v", r.free(session, r.old.Provider), r.free(dest, r.provider))
		}
		time.Sleep(20 * time.Millisecond)
	}
	l.preparing.Store(session, r)
	if err := r.Commit(); err == nil || r.pane(session) != r.previousPane || r.pane(dest) != r.newPane {
		t.Fatalf("stale login should roll back: %v", err)
	}
	r.old.Model.Profile = ""
	if err := r.Commit(); err != nil {
		t.Fatal(err)
	}
	if r.pane(session) != r.newPane || r.pane(dest) != "" {
		t.Fatal("target pane not installed in the original tab")
	}
	if _, found := l.preparing.Load(session); found {
		t.Fatal("leftover candidate")
	}
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), `"tab-existing"`) || !strings.Contains(string(raw), `"codex-cli"`) || !strings.Contains(string(raw), `"next"`) {
		t.Fatal("model and tab were not persisted", err)
	}
}

func TestStagedProviderDoesNotWriteAfterCancellation(t *testing.T) {
	// No tmux object is installed. A blocked or stale writer must not reach it.
	r := &stagedProvider{stage: "hs-test-staged-cancel"}
	unlock := typist.Lock(r.stage)
	defer unlock()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := r.start(ctx, "ignored"); err == nil {
		t.Fatal("cancelled launch accepted")
	}
}
