// Package preflight checks the tools the runtime needs on the machine — tmux, git, Claude Code, Codex — the way the
// person's own login shell finds them.
package preflight

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ly-solutions/harnessly/internal/cliversion"
	"github.com/ly-solutions/harnessly/internal/jscompat"
)

// cmdTimeout bounds each check; a check stopped by it is uncertain, not missing.
var cmdTimeout = 5 * time.Second

const (
	runtimeTTL = 30 * time.Second
	// loginTTL is how long an agent CLI's sign-in is taken as asked: `claude auth status` and `codex login status`
	// start a node CLI, a second or two of a core each, and a minute's cache in each of seven Checkers had them
	// running all the time. The answer is asked again at once when the CLI's binary or a file that keeps
	// its sign-in changed (loginStamp), and after Invalidate.
	loginTTL       = 10 * time.Minute
	minTmuxVersion = 2.9
	maxOutput      = 1 << 20
)

// Tool is one tool's state.
type Tool struct {
	Installed bool    `json:"installed"`
	Version   *string `json:"version"`
	// Uncertain: the check ran out of time on a busy machine, the tool was not proven missing.
	Uncertain bool `json:"uncertain,omitempty"`
}

type Tmux struct {
	Tool
	Compatible bool `json:"compatible"`
}

type Claude struct {
	Installed  bool    `json:"installed"`
	Version    *string `json:"version"`
	BinaryPath *string `json:"binaryPath"`
	// LoggedIn is what `claude auth status` says (exit 0); a probe that ran out of time counts as signed in, as it
	// does not prove the opposite. A ~/.claude folder says nothing: the CLI makes it on its first start, signed in or not.
	LoggedIn bool `json:"loggedIn"`
	// Subscription is affirmative first-party OAuth evidence, not the permissive interactive login check.
	Subscription bool `json:"-"`
	// Unchecked: the runtime's screen reading was not checked against this version (cliversion's table).
	Unchecked bool `json:"unchecked,omitempty"`
}

type Codex struct {
	Installed  bool    `json:"installed"`
	Version    *string `json:"version"`
	BinaryPath *string `json:"binaryPath"`
	// LoggedIn is what `codex login status` says (exit 0); a probe that ran out of time counts as signed in, as it
	// does not prove the opposite.
	LoggedIn bool `json:"loggedIn"`
}

// Result is the runtime's preflight answer.
type Result struct {
	Tmux        Tmux        `json:"tmux"`
	Git         Tool        `json:"git"`
	Claude      Claude      `json:"claude"`
	Codex       Codex       `json:"codex"`
	Antigravity Antigravity `json:"antigravity"`
}

// Checker runs the checks and keeps the answer for half a minute.
type Checker struct {
	Home string
	// Env is the environment the runtime started with; the login shell gets the person's part of it.
	Env []string
	// Shell is the person's login shell ("" — the account's, else $SHELL, else /bin/bash).
	Shell string
	// AuthDir is the login folder a managed machine keeps Claude's sign-in in ("" — the CLI's own): the chats get it
	// as CLAUDE_SECURESTORAGE_CONFIG_DIR, so the probe asks with it too.
	AuthDir string

	mu       sync.Mutex
	result   *Result
	at       time.Time
	inflight chan struct{}

	codexMu    sync.Mutex
	codex      *Codex
	codexAt    time.Time
	codexStamp string

	antigravityMu     sync.Mutex
	antigravityBinary string
	antigravity       *Antigravity
	antigravityAt     time.Time

	claudeMu    sync.Mutex
	claude      *Claude
	claudeAt    time.Time
	claudeStamp string
}

var shared sync.Map // home → *Checker

// Shared is the process's one Checker of a home: its answers are kept once, not once per part of the runtime that
// asks (each New has a cache of its own, and each cache started the CLIs again).
func Shared(home string) *Checker {
	if c, ok := shared.Load(home); ok {
		return c.(*Checker)
	}
	c, _ := shared.LoadOrStore(home, New(home))
	return c.(*Checker)
}

// loginStamp is the size and time of the CLI's binary along path and of the files that keep its sign-in: while it
// stands, what the CLI said of its sign-in stands.
func loginStamp(name, path string, files ...string) string {
	if bin, err := lookPath(name, path); err == nil {
		files = append(files, bin)
	}
	var b strings.Builder
	for _, f := range files {
		if st, err := os.Stat(f); err == nil {
			fmt.Fprintf(&b, "%d.%d;", st.Size(), st.ModTime().UnixNano())
		} else {
			b.WriteString("-;")
		}
	}
	return b.String()
}

func New(home string) *Checker {
	return &Checker{Home: home, Env: os.Environ(), AuthDir: AuthDirOf(os.Getenv("RUNTIME_SIDE_CHAT_CONFIG"))}
}

// AuthDirOf reads `auth_directory` from the machine's runtime config, the folder its chats sign in from.
func AuthDirOf(file string) string {
	if file == "" {
		return ""
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	var cfg struct {
		AuthDirectory string `json:"auth_directory"`
	}
	if json.Unmarshal(raw, &cfg) != nil || !filepath.IsAbs(cfg.AuthDirectory) {
		return ""
	}
	return cfg.AuthDirectory
}

// Runtime is the cached answer, checked again once it is older than 30 seconds; concurrent callers share one check.
func (c *Checker) Runtime() Result {
	for {
		c.mu.Lock()
		if c.result != nil && time.Since(c.at) < runtimeTTL {
			r := *c.result
			c.mu.Unlock()
			return r
		}
		if wait := c.inflight; wait != nil {
			c.mu.Unlock()
			<-wait
			continue
		}
		done := make(chan struct{})
		c.inflight = done
		c.mu.Unlock()
		r := c.check()
		c.mu.Lock()
		if c.inflight != done {
			// A configuration change invalidated this check while it ran.
			c.mu.Unlock()
			close(done)
			continue
		}
		c.result, c.at, c.inflight = &r, time.Now(), nil
		c.mu.Unlock()
		close(done)
		return r
	}
}

// Base is whether tmux (a compatible one) and git are there. It takes the cached answer while that stands; without one it
// asks for these two alone, not for the agents' CLIs: each of those is a second or two at a cold start, and the page's
// start data, which needs only this, would hold the first screen after a restart for as long.
func (c *Checker) Base() bool {
	c.mu.Lock()
	if c.result != nil && time.Since(c.at) < runtimeTTL {
		r := *c.result
		c.mu.Unlock()
		return baseReady(r.Tmux, r.Git)
	}
	c.mu.Unlock()
	path := c.shellPath()
	var tmux Tmux
	var git Tool
	var wg sync.WaitGroup
	wg.Go(func() { tmux = c.tmuxStatus(path) })
	wg.Go(func() { git = c.tool(path, "git", "--version") })
	wg.Wait()
	return baseReady(tmux, git)
}

func baseReady(tmux Tmux, git Tool) bool { return tmux.Installed && tmux.Compatible && git.Installed }

// Invalidate drops the cached answer and the Codex probe: the next Runtime checks again, even while a check runs.
func (c *Checker) Invalidate() {
	c.mu.Lock()
	c.result, c.inflight = nil, nil
	c.mu.Unlock()
	c.codexMu.Lock()
	c.codex = nil
	c.codexMu.Unlock()
	c.antigravityMu.Lock()
	c.antigravity = nil
	c.antigravityMu.Unlock()
	c.claudeMu.Lock()
	c.claude = nil
	c.claudeMu.Unlock()
}

func (c *Checker) check() Result {
	path := c.shellPath()
	var wg sync.WaitGroup
	var r Result
	wg.Add(5)
	go func() { defer wg.Done(); r.Tmux = c.tmuxStatus(path) }()
	go func() { defer wg.Done(); r.Git = c.tool(path, "git", "--version") }()
	go func() { defer wg.Done(); r.Claude = c.claudeStatus(path) }()
	go func() { defer wg.Done(); r.Codex = c.codexStatus(path) }()
	go func() { defer wg.Done(); r.Antigravity = c.antigravityStatus(path) }()
	wg.Wait()
	return r
}

func (c *Checker) tmuxStatus(path string) Tmux {
	t := c.tool(path, "tmux", "-V")
	return Tmux{Tool: t, Compatible: tmuxCompatible(t)}
}

func (c *Checker) getenv(name string) string {
	for _, kv := range c.Env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			return v
		}
	}
	return ""
}

// withPath is the runtime's environment with PATH replaced.
func (c *Checker) withPath(path string) []string {
	out := make([]string, 0, len(c.Env)+1)
	for _, kv := range c.Env {
		if !strings.HasPrefix(kv, "PATH=") {
			out = append(out, kv)
		}
	}
	return append(out, "PATH="+path)
}

var inherited = map[string]bool{"HOME": true, "USER": true, "LOGNAME": true, "SHELL": true, "PATH": true, "TERM": true,
	"COLORTERM": true, "LANG": true, "TMPDIR": true, "TMUX_TMPDIR": true, "SSH_AUTH_SOCK": true, "KUBECONFIG": true,
	"TELEPORT_IDENTITY_FILE": true, "TELEPORT_PROXY": true, "SSH_CONNECTION": true, "SSH_TTY": true, "DISPLAY": true,
	"WAYLAND_DISPLAY": true, "XDG_RUNTIME_DIR": true, "TZ": true}

// loginShell is the account's shell from the password file, else $SHELL, else /bin/bash.
func (c *Checker) loginShell() string {
	if c.Shell != "" {
		return c.Shell
	}
	if s := accountShell(os.Getuid()); s != "" && !noLoginShell(s) {
		return s
	}
	if s := c.getenv("SHELL"); s != "" && !noLoginShell(s) {
		return s
	}
	return "/bin/bash"
}

// noLoginShell is an account shell that refuses to run anything (a service account's nologin or false): the login
// probe then uses bash, or every status reads «not installed» (Metis placed nothing on a profile machine).
func noLoginShell(shell string) bool {
	switch filepath.Base(strings.TrimSpace(shell)) {
	case "nologin", "false":
		return true
	}
	return false
}

func accountShell(uid int) string {
	f, err := os.Open("/etc/passwd")
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	want := strconv.Itoa(uid)
	for sc.Scan() {
		parts := strings.Split(sc.Text(), ":")
		if len(parts) >= 7 && parts[2] == want {
			return parts[6]
		}
	}
	return ""
}

// LoginShell is the account's shell from the password file, else $SHELL, else /bin/bash.
func (c *Checker) LoginShell() string { return c.loginShell() }

// ShellPath is the PATH the person's interactive login shell builds, else the runtime's own (getShellPath).
func (c *Checker) ShellPath() string { return c.shellPath() }

// shellPath is the PATH the person's interactive login shell builds, else the runtime's own.
func (c *Checker) shellPath() string {
	shell := c.loginShell()
	env := []string{}
	for _, kv := range c.Env {
		k, _, _ := strings.Cut(kv, "=")
		if (inherited[k] || strings.HasPrefix(k, "LC_")) && k != "TERM" && k != "COLORTERM" && k != "SHELL" {
			env = append(env, kv)
		}
	}
	env = append(env, "TERM=xterm-256color", "COLORTERM=truecolor", "SHELL="+shell, "DISABLE_AUTO_UPDATE=true", "ZSH_TMUX_AUTOSTARTED=true")
	out, err := run(shell, env, c.getenv("PATH"), "-ilc", `echo -n "`+pathMark+`$PATH`+pathMark+`"`)
	if err != nil {
		return c.getenv("PATH")
	}
	return markedPath(out)
}

// pathMark stands on both sides of the PATH in the shell's output: the person's start files may print too (a greeting,
// Ubuntu's hint about sudo in a new home), and none of that is a folder.
const pathMark = "@@harnessly-path@@"

// markedPath is what stands between the marks, or the whole output of a shell that printed none.
func markedPath(out string) string {
	if _, rest, ok := strings.Cut(out, pathMark); ok {
		if path, _, ok := strings.Cut(rest, pathMark); ok {
			return jscompat.Trim(path)
		}
	}
	return jscompat.Trim(out)
}

// lookPath finds a command along path, as a child started with that PATH would.
func lookPath(name, path string) (string, error) {
	if strings.Contains(name, "/") {
		return name, nil
	}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			dir = "."
		}
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", exec.ErrNotFound
}

// errTimedOut: the command was stopped for running too long, or died of a signal — the machine is busy, nothing is
// proven missing.
var errTimedOut = errors.New("check timed out")

type capped struct {
	strings.Builder
}

func (b *capped) Write(p []byte) (int, error) {
	if b.Len()+len(p) > maxOutput {
		return 0, errors.New("output too large")
	}
	return b.Builder.Write(p)
}

// run starts name, found along lookup, with env and returns its standard output.
func run(name string, env []string, lookup string, args ...string) (string, error) {
	bin, err := lookPath(name, lookup)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), cmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Args[0] = name
	cmd.Env = env
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = time.Second
	var out capped
	cmd.Stdout = &out
	err = cmd.Run()
	if ctx.Err() != nil {
		return "", errTimedOut
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if ws, ok := exit.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
				return "", errTimedOut
			}
		}
		return out.String(), err
	}
	return out.String(), nil
}

var versionRe = regexp.MustCompile(`(\d+\.\d+[\d.]*)`)

// Version is the first dotted version number in a tool's output.
func Version(stdout string) *string {
	m := versionRe.FindStringSubmatch(jscompat.Trim(stdout))
	if m == nil {
		return nil
	}
	return &m[1]
}

func (c *Checker) tool(path, name string, args ...string) Tool {
	out, err := run(name, c.withPath(path), path, args...)
	if errors.Is(err, errTimedOut) {
		return Tool{Installed: true, Uncertain: true}
	}
	if err != nil {
		return Tool{}
	}
	return Tool{Installed: true, Version: Version(out)}
}

var leadingNumber = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?`)

func tmuxCompatible(t Tool) bool {
	if !t.Installed {
		return false
	}
	if t.Uncertain {
		return true
	}
	if t.Version == nil {
		return false
	}
	v, err := strconv.ParseFloat(leadingNumber.FindString(*t.Version), 64)
	return err == nil && v >= minTmuxVersion
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// cliVersion is what an agent's CLI prints for --version. The CLI is started once per binary: the answer is kept
// while the file the name resolves to along path stays the same (cliversion.Of), so a preflight — the page asks one
// every half a minute, and every launch reads it — does not start a CLI each time.
func (c *Checker) cliVersion(name, path string) (string, error) {
	bin, err := lookPath(name, path)
	if err != nil {
		return "", err
	}
	return cliversion.Of(bin, func() (string, error) { return run(name, c.withPath(path), path, "--version") })
}

func (c *Checker) claudeProbe(path string) Claude {
	var r Claude
	if out, err := c.cliVersion("claude", path); err == nil {
		r.Installed, r.Version = true, Version(out)
		if r.Version != nil {
			r.Unchecked = cliversion.Note(cliversion.Claude, *r.Version) == cliversion.Unchecked
		}
	}
	if !r.Installed {
		if dir := filepath.Join(c.Home, ".local", "bin"); exists(filepath.Join(dir, "claude")) {
			r.BinaryPath = &dir
		}
	}
	if r.Installed {
		r.LoggedIn, r.Subscription = c.claudeLoggedIn(path)
	}
	return r
}

// claudeStatus is kept for loginTTL on its own, like Codex's: it starts the CLI, which may reach for the network.
func (c *Checker) claudeStatus(path string) Claude {
	c.claudeMu.Lock()
	defer c.claudeMu.Unlock()
	// Not settings.json: the runtime writes it itself (its status line, its hooks), and each write would ask again.
	files := []string{filepath.Join(c.Home, ".claude", ".credentials.json")}
	if c.AuthDir != "" {
		files = append(files, filepath.Join(c.AuthDir, ".credentials.json"))
	}
	stamp := loginStamp("claude", path, files...)
	if c.claude != nil && time.Since(c.claudeAt) < loginTTL && stamp == c.claudeStamp {
		return *c.claude
	}
	r := c.claudeProbe(path)
	c.claude, c.claudeAt, c.claudeStamp = &r, time.Now(), stamp
	return r
}

// claudeLoggedIn asks the CLI itself whether it holds a sign-in (a subscription, a key, a cloud provider): it exits 0
// when it does. A probe that ran out of time proves nothing, so it counts as signed in. So does a home that keeps
// credentials or names its own endpoint or key in the CLI's settings: the runtime gives those to the chat, not to this
// probe, and a machine that worked must not lose its agent to a stricter check.
func (c *Checker) claudeLoggedIn(path string) (bool, bool) {
	env := c.withPath(path)
	if c.AuthDir != "" {
		env = append(env, "CLAUDE_SECURESTORAGE_CONFIG_DIR="+c.AuthDir)
	}
	raw, err := run("claude", env, path, "auth", "status")
	var auth struct {
		LoggedIn                *bool `json:"loggedIn"`
		AuthMethod, APIProvider string
	}
	parsed := json.Unmarshal([]byte(raw), &auth) == nil && auth.LoggedIn != nil
	sub := err == nil && parsed && *auth.LoggedIn && auth.APIProvider == "firstParty" && (auth.AuthMethod == "claude.ai" || auth.AuthMethod == "oauth_token")
	if parsed && !*auth.LoggedIn {
		// The CLI explicitly answered loggedIn=false (e.g. expired or cancelled subscription): do not let a stale
		// .credentials.json override it, only an explicit API key / custom endpoint in settings.json.
		return c.claudeSettingsConfigured(), false
	}
	return err == nil || errors.Is(err, errTimedOut) || c.claudeConfigured(), sub
}

// claudeConfigured reports whether the home holds a sign-in of the CLI or settings that bring one.
func (c *Checker) claudeConfigured() bool {
	if c.AuthDir != "" && exists(filepath.Join(c.AuthDir, ".credentials.json")) {
		return true
	}
	dir := filepath.Join(c.Home, ".claude")
	if exists(filepath.Join(dir, ".credentials.json")) {
		return true
	}
	return c.claudeSettingsConfigured()
}

func (c *Checker) claudeSettingsConfigured() bool {
	raw, err := os.ReadFile(filepath.Join(c.Home, ".claude", "settings.json"))
	if err != nil {
		return false
	}
	for _, name := range []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "apiKeyHelper"} {
		if strings.Contains(string(raw), `"`+name+`"`) {
			return true
		}
	}
	return false
}

// codexStatus is kept for loginTTL on its own.
func (c *Checker) codexStatus(path string) Codex {
	c.codexMu.Lock()
	defer c.codexMu.Unlock()
	dir := c.getenv("CODEX_HOME")
	if dir == "" {
		dir = filepath.Join(c.Home, ".codex")
	}
	stamp := loginStamp("codex", path, filepath.Join(dir, "auth.json"), filepath.Join(dir, "config.toml"))
	if c.codex != nil && time.Since(c.codexAt) < loginTTL && stamp == c.codexStamp {
		return *c.codex
	}
	r := c.probeCodex(path)
	c.codex, c.codexAt, c.codexStamp = &r, time.Now(), stamp
	return r
}

func (c *Checker) probeCodex(path string) Codex {
	env := c.withPath(path)
	out, err := c.cliVersion("codex", path)
	if err != nil {
		return Codex{}
	}
	r := Codex{Installed: true, Version: Version(out), LoggedIn: true}
	if r.Version != nil {
		cliversion.Note(cliversion.Codex, *r.Version)
	}
	if _, err := run("codex", env, path, "login", "status"); err != nil && !errors.Is(err, errTimedOut) {
		r.LoggedIn = false
	}
	if where, err := run("which", env, path, "codex"); err == nil {
		if w := jscompat.Trim(where); w != "" {
			r.BinaryPath = &w
		}
	}
	return r
}
