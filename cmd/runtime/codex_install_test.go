package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/agents/cliupdate"
	"github.com/ly-solutions/harnessly/internal/basepkg"
	"github.com/ly-solutions/harnessly/internal/heavy"
	"github.com/ly-solutions/harnessly/internal/preflight"
)

// nodeMachine is a home whose login shell builds a PATH of its own, as a person's profile does, with nothing of the
// runtime's PATH in it. What stands for node runs its file with sh, and what stands for npm puts a package in place, so
// that the scripts are run as they are by a real shell, and nothing is downloaded.
type nodeMachine struct {
	t    *testing.T
	home string
	sys  string // the commands of the system, without node and npm
	p    machineProbe
	sh   *preflight.Checker
}

const (
	fakeNode = "#!/bin/sh\nexec /bin/sh \"$@\"\n"
	fakeNpm  = `#!/usr/bin/env node
[ -z "$NPM_SAYS" ] || { echo "npm error code $NPM_SAYS"; exit 1; }
ver=$(cat "$HOME/npm-latest" 2>/dev/null || echo 9.9.9)
[ "$1" != view ] || { echo "$ver"; exit 0; }
while [ $# -gt 0 ]; do [ "$1" = --prefix ] && prefix=$2; shift; done
pkg="$prefix/node_modules/@openai/codex/bin"
mkdir -p "$pkg" "$prefix/node_modules/.bin"
printf '%s\n' '#!/usr/bin/env node' "echo \"codex-cli $ver \$*\"" > "$pkg/codex.js"
chmod 755 "$pkg/codex.js"
ln -s ../@openai/codex/bin/codex.js "$prefix/node_modules/.bin/codex"
`
)

func newNodeMachine(t *testing.T) *nodeMachine {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	root := t.TempDir()
	m := &nodeMachine{t: t, home: filepath.Join(root, "agent"), sys: filepath.Join(root, "sys")}
	for _, name := range []string{"sh", "bash", "env", "mkdir", "rm", "mv", "ln", "chmod", "grep", "head", "readlink", "dirname", "cat", "sleep"} {
		p, err := exec.LookPath(name)
		if err != nil {
			t.Skip("no " + name)
		}
		m.link(p, filepath.Join(m.sys, name))
	}
	profile := "PATH='" + filepath.Join(m.home, ".local", "bin") + ":" + m.sys + "'; export PATH\n"
	m.file(filepath.Join(m.home, ".bash_profile"), profile, 0o644)
	m.file(filepath.Join(m.home, ".bashrc"), profile, 0o644)
	// Harnessly's launcher of npm, which has no npm to start here.
	m.file(filepath.Join(m.home, ".local", "bin", "npm"), "#!/bin/sh\n# "+heavy.Marker+"\necho 'npm is not installed on this machine' >&2\nexit 127\n", 0o755)
	t.Setenv("PATH", filepath.Join(m.home, ".local", "bin")+":"+m.sys)
	m.sh = &preflight.Checker{Home: m.home, Shell: bash, Env: []string{"HOME=" + m.home, "PATH=" + m.sys}}
	m.p, _ = fakeProbe(t)
	m.p.Home, m.p.DataDir, m.p.BinDir = m.home, filepath.Join(m.home, ".harnessly"), filepath.Join(m.home, ".local", "bin")
	m.p.Shell, m.p.ShellPath, m.p.RunLogin = bash, m.sh.ShellPath, m.sh.RunLogin
	m.p.LookTool = lookTool
	m.p.Tools = func() preflight.Result {
		return preflight.Result{Codex: preflight.Codex{Installed: m.version() == "codex-cli 9.9.9 --version"}}
	}
	return m
}

func (m *nodeMachine) file(path, body string, mode os.FileMode) {
	m.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		m.t.Fatal(err)
	}
}

func (m *nodeMachine) link(to, path string) {
	m.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.Symlink(to, path); err != nil {
		m.t.Fatal(err)
	}
}

// version is what a chat gets from Codex: its shell is the login shell.
func (m *nodeMachine) version() string {
	res, err := m.sh.RunLogin(context.Background(), "codex --version")
	if err != nil || res.Exit != 0 {
		return ""
	}
	return strings.TrimSpace(res.Stdout)
}

// tools puts a Node.js in a folder that only the runtime's PATH knows, npm alone linked out of it.
func (m *nodeMachine) tools(dir string) {
	m.file(filepath.Join(dir, "node", "bin", "node"), fakeNode, 0o755)
	m.file(filepath.Join(dir, "node", "bin", "npm"), fakeNpm, 0o755)
	m.link("../node/bin/npm", filepath.Join(dir, "bin", "npm"))
	m.t.Setenv("PATH", os.Getenv("PATH")+":"+filepath.Join(dir, "bin"))
}

// npm is only on the runtime's PATH, and the login shell the install runs in has harnessly's launcher in its place.
func TestCodexInstallWithNpmOfTheRuntimesPath(t *testing.T) {
	m := newNodeMachine(t)
	m.tools(filepath.Join(m.home, "tools dir"))
	if err := m.p.fix(context.Background(), "install:codex"); err != nil {
		t.Fatal(err)
	}
	if got := m.version(); got != "codex-cli 9.9.9 --version" {
		t.Fatalf("a chat's shell starts %q", got)
	}
	// The updater keeps a link here, whatever the link leads to.
	if st, err := os.Lstat(filepath.Join(m.home, ".local", "bin", "codex")); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("codex is no link: %v %v", st, err)
	}
	// Once more, over an install that is there.
	if err := m.p.fix(context.Background(), "install:codex"); err != nil || m.version() == "" {
		t.Fatalf("again: %v", err)
	}
}

// The login shell has npm and node itself: they are used, and Codex starts as npm made it.
func TestCodexInstallWithNpmOfTheShell(t *testing.T) {
	m := newNodeMachine(t)
	m.file(filepath.Join(m.sys, "node"), fakeNode, 0o755)
	if err := os.Remove(filepath.Join(m.home, ".local", "bin", "npm")); err != nil {
		t.Fatal(err)
	}
	m.file(filepath.Join(m.sys, "npm"), fakeNpm, 0o755)
	if err := m.p.fix(context.Background(), "install:codex"); err != nil {
		t.Fatal(err)
	}
	if m.version() == "" {
		t.Fatal("Codex does not start")
	}
	bin := filepath.Join(cliupdate.Dir(m.home), "codex", "9.9.9", "node_modules", ".bin", "codex")
	if st, err := os.Lstat(bin); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("npm's own link was changed: %v", err)
	}
}

// The updater runs in the same shell, so it needs the same npm, and its Codex starts in a chat as well.
func TestCodexUpdateWithNpmOfTheRuntimesPath(t *testing.T) {
	m := newNodeMachine(t)
	m.tools(filepath.Join(m.home, "tools"))
	if err := m.p.fix(context.Background(), "install:codex"); err != nil {
		t.Fatal(err)
	}
	m.file(filepath.Join(m.home, "npm-latest"), "9.10.1", 0o644)
	u := cliupdate.New(cliupdate.Deps{Shell: m.sh, Home: m.home, Log: t.Logf, Node: func() cliupdate.Node {
		n, _ := cliupdate.FindNode(basepkg.LookPast(m.sh.ShellPath(), heavy.Marker), lookTool)
		return n
	}})
	u.Run(context.Background())
	if got := m.version(); got != "codex-cli 9.10.1 --version" {
		t.Fatalf("after the update: %q, %+v", got, u.Status())
	}
}

// Without any npm the runtime brings Node.js first; when it cannot, the person is told what is missing.
func TestCodexInstallBringsNode(t *testing.T) {
	m := newNodeMachine(t)
	if err := m.p.fix(context.Background(), "install:codex"); err == nil || err.Error() != msgNoNode.String() {
		t.Fatalf("no npm at all: %v", err)
	}
	m.p.BringNode = func(context.Context) error { return errors.New("no room") }
	if err := m.p.fix(context.Background(), "install:codex"); err == nil || !strings.Contains(err.Error(), "no room") {
		t.Fatalf("node cannot be brought: %v", err)
	}
	m.p.BringNode = func(context.Context) error { m.tools(filepath.Join(m.home, "own")); return nil }
	if err := m.p.fix(context.Background(), "install:codex"); err != nil {
		t.Fatal(err)
	}
	if m.version() == "" {
		t.Fatal("Codex does not start")
	}
}

// What stops npm is said in the person's words, not in npm's.
func TestCodexInstallFailures(t *testing.T) {
	m := newNodeMachine(t)
	m.tools(filepath.Join(m.home, "tools"))
	run := m.p.RunLogin
	for says, want := range map[string]string{"ENOTFOUND": msgNoRegistry.String(), "ENOSPC": msgNoRoom.String(), "E404": "E404"} {
		m.p.RunLogin = func(ctx context.Context, script string, env ...string) (preflight.LoginResult, error) {
			return run(ctx, script, append(slices.Clone(env), "NPM_SAYS="+says)...)
		}
		if err := m.p.fix(context.Background(), "install:codex"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", says, err)
		}
	}
	if m.version() != "" {
		t.Fatal("a failed install left a codex")
	}
}
