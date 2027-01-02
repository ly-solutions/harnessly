package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/agents/claude"
	"github.com/ly-solutions/harnessly/internal/shots"
)

func TestClaudeTempFallback(t *testing.T) {
	tmp, cache := t.TempDir(), filepath.Join(t.TempDir(), "user's cache")
	t.Setenv("TMPDIR", tmp)
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv(claudeTempEnv, "")
	t.Setenv("HOME", filepath.Dir(cache))
	uid := os.Getuid()
	name := "claude-" + strconv.Itoa(uid)
	root := filepath.Join(tmp, name)
	configureClaudeTemp()
	if os.Getenv(claudeTempEnv) != "" {
		t.Fatal("fresh machine changed")
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	configureClaudeTemp()
	if os.Getenv(claudeTempEnv) != "" {
		t.Fatal("healthy scratch changed")
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), root); err != nil {
		t.Fatal(err)
	}
	configureClaudeTemp()
	base := os.Getenv(claudeTempEnv)
	st, err := os.Lstat(base)
	if err != nil || st.Mode().Perm() != 0700 || !ownedBy(st, uid) || shots.ScratchRoot() != filepath.Join(base, name) {
		t.Fatalf("scratch base %q, stat %v, err %v", base, st, err)
	}
	if _, err := os.Readlink(root); err != nil {
		t.Fatal("the original link was modified")
	}
	// The client already has a login shell and tmux server. No inherited variables.
	ag := &coreAgents{envDir: t.TempDir()}
	launcher := filepath.Join(t.TempDir(), "test launcher")
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\nprintf %s \"$CLAUDE_CODE_TMPDIR\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	command, err := claude.LauncherCommand(launcher)
	if err != nil {
		t.Fatal(err)
	}
	probe := func(want string) {
		t.Helper()
		line := agents.ForAnyShell(ag.envSource(agents.Claude) + command)
		cmd := exec.Command("/bin/sh", "-c", line)
		cmd.Env = []string{"PATH=/usr/bin:/bin"}
		if got, err := cmd.CombinedOutput(); err != nil || string(got) != want {
			t.Fatalf("got %q, want %q (%v)", got, want, err)
		}
	}
	probe(base)
	if strings.Contains(ag.envSource(agents.Codex), claudeTempEnv) {
		t.Fatal("Claude override in Codex launch")
	}
	writeEnvFiles(t, ag.envDir, map[string]string{agents.Claude: "CLAUDE_CODE_TMPDIR='/custom path'\n"})
	probe("/custom path")
	t.Setenv(claudeTempEnv, "/explicit")
	configureClaudeTemp()
	if os.Getenv(claudeTempEnv) != "/explicit" {
		t.Fatal("explicit override lost")
	}
}

func TestClaudeTempForeignOwner(t *testing.T) {
	tmp := t.TempDir()
	other := os.Getuid() + 1
	if err := os.Mkdir(filepath.Join(tmp, "claude-"+strconv.Itoa(other)), 0700); err != nil {
		t.Fatal(err)
	}
	// Emulate the other uid's process without chown or privileges.
	called := false
	_, err := claudeTempBase(tmp, other, func() (string, error) {
		called = true
		return t.TempDir(), nil
	})
	if !called || err == nil {
		t.Fatal("must try the fallback and reject a foreign-owned fallback too")
	}
}

// Running from a machine with a pre-existing, foreign-owned scratch folder
// must not change the command assembled after the runtime chose its directory.
func TestClaudeTempLauncherKeepsRuntimeOverride(t *testing.T) {
	t.Setenv(claudeTempEnv, filepath.Join(t.TempDir(), "custom"))
	for _, launcher := range []string{"", "/opt/managed launcher"} {
		line, err := claude.LauncherCommand(launcher)
		if err != nil || strings.Contains(line, claudeTempEnv+"=") {
			t.Fatalf("launcher replaced the selected temporary directory: %q, %v", line, err)
		}
	}
}
