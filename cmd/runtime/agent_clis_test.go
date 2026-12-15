package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/codexaccounts"
	"github.com/ly-solutions/harnessly/internal/preflight"
)

type catalogShell struct{ scripts []string }

func (s *catalogShell) RunLogin(_ context.Context, script string, _ ...string) (preflight.LoginResult, error) {
	s.scripts = append(s.scripts, script)
	if len(s.scripts) == 1 {
		return preflight.LoginResult{Exit: 1}, nil
	}
	return preflight.LoginResult{}, nil
}

func TestCodexCatalogsEverySignedInHome(t *testing.T) {
	dir := t.TempDir()
	st := &codexaccounts.Store{Dir: dir, Main: filepath.Join(dir, "main's home")}
	if err := os.MkdirAll(st.Main, 0700); err != nil {
		t.Fatal(err)
	}
	a, err := st.Add("second")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(st.AuthFile(a.ID), []byte("{ }"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = st.Add("signed out"); err != nil {
		t.Fatal(err)
	}
	shell := &catalogShell{}
	loadCodexCatalogs(t.Context(), shell, st.Main, "", st)
	if len(shell.scripts) != 2 {
		t.Fatalf("calls: %v", shell.scripts)
	}
	for i, home := range []string{st.Main, st.Home(a.ID)} {
		if !strings.Contains(shell.scripts[i], "CODEX_HOME="+agents.ShellQuote(home)+" codex debug models >/dev/null 2>&1 </dev/null") {
			t.Fatalf("wrong probe %q", shell.scripts[i])
		}
	}
}

func TestModelRefreshCoalesces(t *testing.T) {
	var gate modelRefresh
	runs := 0
	gate.run(false, func() {
		runs++
		if runs == 1 {
			for _, force := range []bool{false, true, true} {
				gate.run(force, func() { t.Fatal("overlapping refresh") })
			}
		}
	})
	gate.run(false, func() { t.Fatal("cooldown ignored") })
	if runs != 2 {
		t.Fatalf("got %d runs, want a single follow-up after login", runs)
	}
}
