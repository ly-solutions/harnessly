package tmux

import (
	"github.com/ly-solutions/harnessly/internal/connect/remote"

	"crypto/rand"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/ly-solutions/harnessly/internal/oomguard"
)

// The variables a pane shell keeps from the environment (plus every LC_*); everything else, the runtime's own secrets
// included, is dropped by `env -i`.
var inheritedKeys = map[string]bool{
	"HOME": true, "USER": true, "LOGNAME": true, "SHELL": true, "PATH": true, "TERM": true, "COLORTERM": true,
	"LANG": true, "TMPDIR": true, "TMUX_TMPDIR": true, "SSH_AUTH_SOCK": true, "KUBECONFIG": true,
	"TELEPORT_IDENTITY_FILE": true, "TELEPORT_PROXY": true, "SSH_CONNECTION": true, "SSH_TTY": true, "DISPLAY": true,
	"WAYLAND_DISPLAY": true, "XDG_RUNTIME_DIR": true, "TZ": true,
}

// Login shells can add their own version-manager paths to this system search path.
const loginShellBasePath = "/usr/local/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Shell is the person's login shell: SHELL of the environment, else the platform's default.
func (t *Tmux) Shell() string {
	if s := lookupEnv(t.cfg.Env, "SHELL"); s != "" {
		return s
	}
	if runtime.GOOS == "darwin" {
		return "/bin/zsh"
	}
	return "/bin/bash"
}

// shellEnv is the pane shell's environment in the order of Env: the allow-listed variables, a known terminal type, and
// the PATH floor.
func (t *Tmux) shellEnv() [][2]string {
	var keys []string
	vals := map[string]string{}
	set := func(k, v string) {
		if _, seen := vals[k]; !seen {
			keys = append(keys, k)
		}
		vals[k] = v
	}
	for _, kv := range t.cfg.Env {
		k, v, ok := strings.Cut(kv, "=")
		if ok && (inheritedKeys[k] || strings.HasPrefix(k, "LC_")) {
			set(k, v)
		}
	}
	set("TERM", "xterm-256color")
	set("COLORTERM", "truecolor")
	path := loginShellBasePath
	if t.cfg.PaneBinDir != "" {
		path = t.cfg.PaneBinDir + ":" + path
	}
	// Personal CLI installers commonly use ~/.local/bin. A login shell may preserve the
	// PATH it receives, even when its interactive rc file leaves this directory out.
	if home := vals["HOME"]; filepath.IsAbs(home) && !strings.ContainsRune(home, os.PathListSeparator) {
		personal := filepath.Join(home, ".local", "bin")
		if personal != t.cfg.PaneBinDir {
			path += string(os.PathListSeparator) + personal
		}
	}
	if t.cfg.PaneBinLast != "" {
		path += string(os.PathListSeparator) + t.cfg.PaneBinLast
	}
	set("PATH", path)
	// The hooks and the CLI ask tmux for their pane's session. A tmux older or newer than the server's, first on the
	// pane's PATH, fails that question ("server exited unexpectedly"), so they ask with the runtime's own binary.
	if b := tmuxBinary(); filepath.IsAbs(b) {
		set("HARNESSLY_TMUX_BIN", b)
	}
	out := make([][2]string, len(keys))
	for i, k := range keys {
		out[i] = [2]string{k, vals[k]}
	}
	return out
}

// shellLaunchCommand is the command a new session runs: the login shell under `env -i` with the allow-listed
// environment, so neither the tmux server's cached environment nor the runtime's own variables reach the pane. TMUX and
// TMUX_PANE, set by tmux for the pane, are expanded by the shell tmux runs the command with and so survive `env -i`.
// With a niceness configured the shell runs under `nice`, so the panes yield the CPU and the server does not. tmux runs
// the command with its default-shell, which is the person's SHELL: bash and zsh exec a last simple command by
// themselves, fish does not, so `exec` makes the login shell the pane's own process (the agent CLIs are found among
// its children) whatever that shell is.
// Every way of starting a pane shell must go through it. extra are KEY=VALUE variables after the allow-listed ones; an
// entry that is not a valid variable name is dropped.
func (t *Tmux) shellLaunchCommand(extra []string) string {
	var b strings.Builder
	b.WriteString("exec ")
	if t.cfg.Nice > 0 {
		b.WriteString("nice -n " + strconv.Itoa(t.cfg.Nice) + " ")
	}
	b.WriteString(`env -i TMUX="$TMUX" TMUX_PANE="$TMUX_PANE"`)
	for _, kv := range t.shellEnv() {
		b.WriteString(" " + kv[0] + "=" + shQuote(kv[1]))
	}
	for _, kv := range extra {
		k, v, ok := strings.Cut(kv, "=")
		if ok && envNameRe.MatchString(k) {
			b.WriteString(" " + k + "=" + shQuote(v))
		}
	}
	b.WriteString(" " + shQuote(t.Shell()) + " -l")
	return b.String()
}

var envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// paneEnv is what PaneEnv adds for the session's tab.
func (t *Tmux) paneEnv(session string) []string {
	if t.cfg.PaneEnv == nil {
		return nil
	}
	return t.cfg.PaneEnv(t.TabOf(session))
}

// ParseNiceness reads a niceness setting the way the previous runtime did: unset is 10, a whole number is clamped to
// 0..19 (0 turns nice off), anything else is 10. A blank value counts as 0.
func ParseNiceness(raw string, set bool) int {
	if !set {
		return 10
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsInf(f, 0) || f != math.Trunc(f) {
		return 10
	}
	return int(math.Min(19, math.Max(0, f)))
}

// CreateSession starts a detached session of cols×rows running the pane shell in cwd (else Home), always on the current
// server; then the config is re-read on that server. The server this may start is not niced (the pane shell is): it
// answers every command of the runtime, each with a few seconds to do it.
func (t *Tmux) CreateSession(name string, cols, rows int, cwd string) error {
	return t.createSession(name, name, cols, rows, cwd)
}

// StageSession starts a detached pane for an existing tab, with that tab's
// identity. Nothing in the workspace layout points at the temporary session.
func (t *Tmux) StageSession(name, tabSession, cwd string) error {
	return t.createSession(name, tabSession, 120, 40, cwd)
}

func (t *Tmux) createSession(name, tabSession string, cols, rows int, cwd string) error {
	// A Connect device's folder is not here: the pane's shell starts at home, its agent on the device.
	if cwd == "" || remote.Is(cwd) {
		cwd = t.cfg.Home
	}
	socket := t.cfg.Socket
	args := []string{"-u", "-L", socket}
	if t.cfg.ConfigFile != "" {
		args = append(args, "-f", t.cfg.ConfigFile)
	}
	args = append(args, "new-session", "-d", "-s", name, "-x", strconv.Itoa(cols), "-y", strconv.Itoa(rows), t.shellLaunchCommand(append(t.paneEnv(tabSession), "HARNESSLY_SESSION="+tabSession)))
	program := "tmux"
	// The server this may start, and every pane on it, is what the OOM killer should take before the runtime.
	program, args = oomguard.Unprotected(program, args...)
	if r := t.runWrite(cwd, program, args...); r.timedOut {
		return &SlowError{Command: "new-session", After: r.took}
	} else if r.err != nil {
		return r.err
	}
	if t.legacyName(name) {
		t.remember(name, socket)
	}
	t.watchSoon(socket)
	// The server has the config already unless the file changed since it last read it: one stat instead of a second
	// tmux process for every session.
	if t.appliedStamp(socket) != t.configStamp()+overlayMark {
		t.ApplyConfig(socket)
	}
	return nil
}

// configStamp tells one content of the config file from the next (its time and size); "" when there is no file to
// tell by (the overlay alone is then applied once per server).
func (t *Tmux) configStamp() string {
	if t.cfg.ConfigFile == "" {
		return ""
	}
	st, err := os.Stat(t.cfg.ConfigFile)
	if err != nil {
		return ""
	}
	return strconv.FormatInt(st.ModTime().UnixNano(), 10) + "/" + strconv.FormatInt(st.Size(), 10)
}

func (t *Tmux) appliedStamp(socket string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.applied[socket]
}

// overlayMark tells a server that has the scroll overlay (below) on top of its config from one that has not.
const overlayMark = "+scroll-1"

// scrollOverlay is set on every server after its config, whoever wrote that config (a deployment's RUNTIME_TMUX_CONF, the
// standalone default, none): the page's terminal is xterm over a tmux client, and the wheel must scroll the pane's
// output (copy mode) or go to a program that asked for the mouse, never reach the program as ↑/↓. The
// window title tells the page the pane is scrolled back, for its "Down". Setting it again on a live server touches no
// session.
var scrollOverlay = [][]string{
	{"set-option", "-g", "mouse", "on"},
	{"bind-key", "-T", "root", "WheelUpPane", "if-shell", "-F", "-t", "=", "#{?pane_in_mode,1,#{mouse_any_flag}}", "send-keys -M", "copy-mode -e"},
	{"bind-key", "-T", "root", "WheelDownPane", "send-keys", "-M"},
	{"bind-key", "-T", "copy-mode", "WheelUpPane", "send-keys", "-X", "-N", "3", "scroll-up"},
	{"bind-key", "-T", "copy-mode", "WheelDownPane", "send-keys", "-X", "-N", "3", "scroll-down"},
	{"bind-key", "-T", "copy-mode-vi", "WheelUpPane", "send-keys", "-X", "-N", "3", "scroll-up"},
	{"bind-key", "-T", "copy-mode-vi", "WheelDownPane", "send-keys", "-X", "-N", "3", "scroll-down"},
	{"set-option", "-g", "set-titles", "on"},
	{"set-option", "-g", "set-titles-string", "hx-scroll:#{pane_in_mode}"},
}

// configArgs is one tmux command line: the config file read again when there is one, then the scroll overlay.
func (t *Tmux) configArgs() []string {
	var args []string
	if t.cfg.ConfigFile != "" {
		args = append(args, "source-file", t.cfg.ConfigFile, ";")
	}
	for i, c := range scrollOverlay {
		if i > 0 {
			args = append(args, ";")
		}
		args = append(args, c...)
	}
	return args
}

// ApplyConfig re-reads the config file on one server, or on every server when socket is "", and sets the scroll
// overlay over it. A server that is not running yet gets them when its first session starts.
func (t *Tmux) ApplyConfig(socket string) {
	sockets := t.Sockets()
	if socket != "" {
		sockets = []string{socket}
	}
	stamp := t.configStamp() + overlayMark
	t.each(sockets, func(_ int, s string) {
		r := t.tmux(s, t.configArgs()...)
		t.mu.Lock()
		defer t.mu.Unlock()
		if r.err != nil {
			// Not read (no server yet, or a tmux that did not answer): the next session asks again.
			delete(t.applied, s)
			return
		}
		t.applied[s] = stamp
	})
}

// each runs f for every socket at once and waits.
func (t *Tmux) each(sockets []string, f func(i int, socket string)) {
	var wg sync.WaitGroup
	for i, s := range sockets {
		wg.Add(1)
		go func() { defer wg.Done(); f(i, s) }()
	}
	wg.Wait()
}

// ListSessions are the runtime's sessions on every server: the current server's first.
func (t *Tmux) ListSessions() []string {
	sockets := t.Sockets()
	lists := make([][]string, len(sockets))
	t.each(sockets, func(i int, s string) {
		r := t.tmux(s, "ls", "-F", "#{session_name}")
		if r.err != nil {
			return
		}
		var names []string
		for _, line := range strings.Split(strings.TrimSpace(r.stdout), "\n") {
			if name := strings.TrimSpace(line); t.onSocket(name, s) {
				names = append(names, name)
			}
		}
		lists[i] = names
	})
	var out []string
	for _, l := range lists {
		out = append(out, l...)
	}
	return out
}

// KillSession ends the session: SIGTERM to its pane's process group and kill-session, checking 5 times 200 ms apart;
// then SIGKILL and kill-session again, checking 3 times. A session that still lives is left.
func (t *Tmux) KillSession(name string) {
	if !t.HasSession(name) {
		return
	}
	pid := t.PanePID(name)
	end := func(sig syscall.Signal, checks int) bool {
		if pid > 0 {
			_ = syscall.Kill(-pid, sig)
		}
		t.on(name, "kill-session", "-t", name)
		for i := 0; i < checks; i++ {
			if !t.HasSession(name) {
				return true
			}
			t.sleep(killCheckEvery)
		}
		return false
	}
	if end(syscall.SIGTERM, 5) {
		return
	}
	end(syscall.SIGKILL, 3)
}

// KillServer ends every server of the runtime and every session on them: the reset of all tabs.
func (t *Tmux) KillServer() {
	t.each(t.Sockets(), func(_ int, s string) { t.tmux(s, "kill-server") })
	t.mu.Lock()
	clear(t.applied)
	t.mu.Unlock()
}

// ResolveExistingDir is preferred, or its nearest existing ancestor folder, or Home when none exists or preferred is "".
func (t *Tmux) ResolveExistingDir(preferred string) string {
	if preferred == "" {
		return t.cfg.Home
	}
	// A folder of a Connect device is the chat's own, though not here: tmux starts the shell at home instead, and
	// the tab keeps its folder.
	if remote.Is(preferred) {
		return preferred
	}
	candidate := preferred
	for {
		if st, err := os.Stat(candidate); err == nil && st.IsDir() {
			return candidate
		}
		parent := filepath.Dir(candidate)
		if parent == candidate {
			return t.cfg.Home
		}
		candidate = parent
	}
}

// nanoid is n random characters of the URL-safe alphabet.
func nanoid(n int) string {
	const alphabet = "useandom-26T198340PX75pxJACKVERYMINDBUSHWOLF_GQZbfghjklqvwyzrict"
	b := make([]byte, n)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = alphabet[b[i]&63]
	}
	return string(b)
}
