package mcpconn

// Local servers: an MCP server that is a program of this machine, spoken to over stdin/stdout, started by
// the runtime with the person's keys in its environment. Agents reach it through the same proxy as a remote one: the
// proxy hands each JSON-RPC message of the agent here, and the answer goes back as a plain JSON answer of streamable
// HTTP. One process serves every chat of the machine: the runtime makes the initialize handshake itself once, answers
// the agents' own initialize from it, and gives every request an id of its own so two chats' "id 1" never meet. A
// process nobody called for a while is stopped; the next call starts it again.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ly-solutions/harnessly/internal/privatefile"
	"github.com/ly-solutions/harnessly/internal/secrets"
)

const (
	// localIdle is how long a local server lives with no call.
	localIdle = 15 * time.Minute
	// localStart bounds starting a server and its handshake: the first npx or uvx run downloads the package.
	localStart = 150 * time.Second
	// localLineMax is the longest line a server may write: one JSON-RPC message.
	localLineMax = 32 << 20
)

// localSpec is what starts one local server.
type localSpec struct {
	executable string
	command    []string
	env        map[string]string
	dir        string
	// keys are the values of env that must not come back in the runtime's own messages.
	keys map[string]string
}

// key changes when anything that started the process changes: new keys restart it.
func (sp localSpec) key() string {
	h := sha256.New()
	h.Write([]byte(sp.dir))
	h.Write([]byte{0})
	h.Write([]byte(sp.executable))
	h.Write([]byte{0})
	for _, c := range sp.command {
		h.Write([]byte(c))
		h.Write([]byte{0})
	}
	for _, k := range slices.Sorted(maps.Keys(sp.env)) {
		h.Write([]byte(k + "=" + sp.env[k]))
		h.Write([]byte{0})
		// File-backed keys keep the same path after rotation.
		h.Write([]byte(sp.keys[k]))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ErrNoRuntime: the program that runs the server (npx, uvx) is not on this machine.
var ErrNoRuntime = errors.New("no-runtime")

// errBroken: the server's package does not run (a module missing, no such version): new keys will not help.
var errBroken = fmt.Errorf("%w: the package does not run", ErrUnreachable)

// brokenRe finds a package that cannot run in what a server wrote to stderr before it stopped.
var brokenRe = regexp.MustCompile(`ERR_MODULE_NOT_FOUND|Cannot find module|SyntaxError|No solution found|No matching distribution|npm ERR! (code E404|404)|npm error (code E404|404)|ModuleNotFoundError|ImportError|is not in the npm registry|Unsupported engine`)

// errKeysRefused: the server stopped because the service refused its keys (a session token that expired, a revoked
// key): the person has to sign in again or put new keys, so the connection asks for that instead of "unreachable".
var errKeysRefused = fmt.Errorf("%w: the service refused the server's keys", ErrSignInRequired)

// refusedRe finds a refusal of the keys in what a server wrote to stderr before it stopped.
var refusedRe = regexp.MustCompile(`(?i)\b401\b|unauthori[sz]ed|authentication failed|invalid (or expired )?(api[ _-]?)?(key|token|session)|(token|session) (has )?expired|session_expired`)

// stderrSays tells what the server's stderr says about why it stopped, in our words only (its own may carry keys).
func (p *localProc) stderrSays() error {
	p.stderr.mu.Lock()
	tail := string(p.stderr.buf)
	p.stderr.mu.Unlock()
	if brokenRe.MatchString(tail) {
		return errBroken
	}
	if refusedRe.MatchString(tail) {
		return errKeysRefused
	}
	return nil
}

// lookCommand finds the program: on PATH, then where installers put it (the runtime may run with a short PATH).
func lookCommand(name string) (string, error) {
	if name == "" || strings.ContainsAny(name, "\x00\r\n") {
		return "", ErrNoRuntime
	}
	if strings.ContainsRune(name, filepath.Separator) {
		if !filepath.IsAbs(name) {
			return "", ErrNoRuntime
		}
		if st, err := os.Stat(name); err == nil && !st.IsDir() {
			return name, nil
		}
		return "", fmt.Errorf("%w: %s", ErrNoRuntime, filepath.Base(name))
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	if p, ok := findInstalled(name); ok {
		return p, nil
	}
	if (name == "uvx" || name == "uv") && installUV() {
		if p, ok := findInstalled(name); ok {
			return p, nil
		}
	}
	return "", fmt.Errorf("%w: %s", ErrNoRuntime, name)
}

var (
	uvOnce sync.Once
	uvOK   bool
)

// installUV puts uv (and uvx) in ~/.local/bin once, by Astral's installer, for the Python servers of the catalog: a
// machine that runs agents has curl and sh, and uv is one static binary of the person's own.
func installUV() bool {
	uvOnce.Do(func() {
		if _, err := exec.LookPath("sh"); err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "sh", "-c", "curl -LsSf https://astral.sh/uv/install.sh | sh")
		cmd.Env = append(os.Environ(), "UV_NO_MODIFY_PATH=1", "INSTALLER_NO_MODIFY_PATH=1")
		uvOK = cmd.Run() == nil
	})
	return uvOK
}

func findInstalled(name string) (string, bool) {
	home, _ := os.UserHomeDir()
	for _, dir := range []string{filepath.Join(home, ".local", "bin"), filepath.Join(home, ".cargo", "bin"),
		filepath.Join(home, ".volta", "bin"), "/usr/local/bin", "/opt/homebrew/bin", "/usr/bin"} {
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p, true
		}
	}
	return "", false
}

// localEnv is the environment of a server: only what a program needs to run and the server's own keys, never the
// runtime's (its tokens).
func localEnv(sp localSpec) []string {
	var env []string
	for _, k := range []string{"PATH", "HOME", "USER", "LANG", "LC_ALL", "TMPDIR", "TZ", "SSL_CERT_FILE", "SSL_CERT_DIR",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy", "NODE_EXTRA_CA_CERTS",
		"XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "SYSTEMROOT", "APPDATA", "LOCALAPPDATA", "USERPROFILE"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	home, _ := os.UserHomeDir()
	extra := []string{filepath.Join(home, ".local", "bin"), filepath.Join(home, ".cargo", "bin"), "/usr/local/bin"}
	env = append(env, "PATH="+strings.Join(append([]string{os.Getenv("PATH")}, extra...), string(os.PathListSeparator)),
		"npm_config_yes=true", "npm_config_update_notifier=false", "npm_config_fund=false", "NO_UPDATE_NOTIFIER=1",
		"PYTHONUNBUFFERED=1", "UV_NO_PROGRESS=1")
	for k, v := range sp.env {
		env = append(env, k+"="+v)
	}
	return env
}

// rpcIn is one JSON-RPC message as it comes, either way.
type rpcIn struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
}

func (m rpcIn) hasID() bool { return len(m.ID) > 0 && string(m.ID) != "null" }

// localProc is one running server.
type localProc struct {
	key      string
	keys     map[string]string
	cmd      *exec.Cmd
	in       io.WriteCloser
	wmu      sync.Mutex
	stopOnce sync.Once
	next     atomic.Int64

	mu      sync.Mutex
	pending map[int64]chan rpcIn
	used    time.Time
	dead    bool
	done    chan struct{}

	// A replacement or a list_changed notification invalidates discovery.
	toolsChanged atomic.Bool
	// init is the server's answer to the runtime's initialize, given to every agent's initialize.
	init json.RawMessage
	// stderr keeps the last lines the server wrote there, for the runtime's log only: they may carry its keys.
	stderr tailBuffer
}

// startLocal starts the server and makes the handshake.
func startLocal(ctx context.Context, sp localSpec) (*localProc, error) {
	if sp.executable == "" {
		return nil, fmt.Errorf("%w: no command", ErrBadRequest)
	}
	path, err := lookCommand(sp.executable)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(path) {
		return nil, ErrNoRuntime
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, ErrNoRuntime
	}
	cmd := exec.Command(path, sp.command...)
	cmd.Env = localEnv(sp)
	if sp.dir != "" && os.MkdirAll(sp.dir, 0o700) == nil {
		cmd.Dir = sp.dir
	}
	setProcGroup(cmd)
	p := &localProc{key: sp.key(), keys: sp.keys, cmd: cmd, pending: map[int64]chan rpcIn{}, used: time.Now(), done: make(chan struct{})}
	cmd.Stderr = &p.stderr
	if p.in, err = cmd.StdinPipe(); err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = p.in.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	// StdoutPipe must be drained before Wait closes it. Otherwise a final
	// reply immediately followed by exit can be lost.
	go func() {
		p.read(out)
		_ = cmd.Wait()
	}()
	res, err := p.request(ctx, "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "harnessly", "version": "1"}})
	if err != nil {
		p.stop()
		if why := p.stderrSays(); why != nil {
			return nil, why
		}
		return nil, err
	}
	var init struct{ ProtocolVersion string }
	if json.Unmarshal(res, &init) != nil || init.ProtocolVersion == "" {
		p.stop()
		return nil, notMCP("bad local initialize result")
	}
	p.init = res
	if err := p.write(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}); err != nil {
		p.stop()
		return nil, fmt.Errorf("%w: local handshake interrupted", ErrUnreachable)
	}
	return p, nil
}

func (p *localProc) read(out io.Reader) {
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 64<<10), localLineMax)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue // a server that prints a banner to stdout
		}
		var m rpcIn
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		switch {
		case m.Method != "" && m.hasID():
			// The server asks the client (sampling, roots, elicitation): we offered none of it.
			_ = p.write(map[string]any{"jsonrpc": "2.0", "id": m.ID,
				"error": map[string]any{"code": -32601, "message": "not supported by this client"}})
		case m.Method == "notifications/tools/list_changed":
			p.toolsChanged.Store(true)
		case m.Method != "":
			// Log and progress notifications do not carry replies.
		case m.hasID():
			var id int64
			if json.Unmarshal(m.ID, &id) != nil {
				continue
			}
			p.mu.Lock()
			ch := p.pending[id]
			delete(p.pending, id)
			p.used = time.Now()
			p.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		}
	}
	p.stop()
}

func (p *localProc) die() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dead {
		return
	}
	p.dead = true
	close(p.done)
	for id, ch := range p.pending {
		close(ch)
		delete(p.pending, id)
	}
}

func (p *localProc) alive() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.dead
}

func (p *localProc) stop() {
	p.stopOnce.Do(func() {
		p.die()
		killProcGroup(p.cmd)
		_ = p.in.Close()
	})
}

// stopUnused stops p unless a request waits for its answer. One that comes at the same moment is refused before it is
// sent, never cut off after it.
func (p *localProc) stopUnused() bool { return p.stopIdle(0) }

// The idle check and the reservation of the stop share send's mutex.
func (p *localProc) stopIdle(after time.Duration) bool {
	p.mu.Lock()
	if len(p.pending) > 0 || (after > 0 && time.Since(p.used) < after) {
		p.mu.Unlock()
		return false
	}
	if !p.dead {
		p.dead = true
		close(p.done)
	}
	p.mu.Unlock()
	p.stop()
	return true
}

func (p *localProc) write(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	p.wmu.Lock()
	defer p.wmu.Unlock()
	_, err = p.in.Write(append(raw, '\n'))
	return err
}

// send writes one request with an id of the runtime's own and waits for its answer.
func (p *localProc) send(ctx context.Context, method string, params json.RawMessage) (rpcIn, error) {
	if err := ctx.Err(); err != nil {
		return rpcIn{}, err
	}
	id := p.next.Add(1)
	ch := make(chan rpcIn, 1)
	p.mu.Lock()
	if p.dead {
		p.mu.Unlock()
		return rpcIn{}, fmt.Errorf("%w: the server stopped", ErrUnreachable)
	}
	p.pending[id] = ch
	p.used = time.Now()
	p.mu.Unlock()
	msg := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if len(params) > 0 {
		msg["params"] = params
	}
	if err := p.write(msg); err != nil {
		p.stop() // its pipe is broken: the next request starts it anew
		return rpcIn{}, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	select {
	case m, ok := <-ch:
		if !ok {
			return rpcIn{}, fmt.Errorf("%w: the server stopped", ErrUnreachable)
		}
		p.mu.Lock()
		p.used = time.Now()
		p.mu.Unlock()
		return m, nil
	case <-ctx.Done():
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
		_ = p.write(map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled",
			"params": map[string]any{"requestId": id, "reason": "the client gave up"}})
		return rpcIn{}, fmt.Errorf("%w: %v", ErrUnreachable, ctx.Err())
	}
}

// request is send for the runtime's own calls: the result, or the server's error as rpcError.failure says it.
func (p *localProc) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	var raw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return nil, err
		}
		raw = b
	}
	m, err := p.send(ctx, method, raw)
	if err != nil {
		return nil, err
	}
	if len(m.Error) > 0 && string(m.Error) != "null" {
		var refused rpcError
		_ = json.Unmarshal(m.Error, &refused)
		return nil, refused.failure(scrubKeys(refused.Message, p.keys))
	}
	if len(m.Result) == 0 || string(m.Result) == "null" {
		return nil, notMCP("local reply without a result")
	}
	return m.Result, nil
}

// tools is tools/list of the process, every page.
func (p *localProc) tools(ctx context.Context) ([]Tool, error) {
	return toolSummaries(readToolSpecs(ctx, localCaller{p}))
}

// answer is the agent's message answered by the process: the JSON to send back, nil for a notification.
func (p *localProc) answer(ctx context.Context, m rpcIn) (json.RawMessage, error) {
	reply := func(field string, v any) (json.RawMessage, error) {
		return json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID, field: v})
	}
	if !m.hasID() {
		switch m.Method {
		case "notifications/initialized", "notifications/cancelled", "":
			// The handshake is the runtime's; a cancel names the agent's id, which the server never saw.
		default:
			_ = p.write(map[string]any{"jsonrpc": "2.0", "method": m.Method, "params": m.Params})
		}
		return nil, nil
	}
	switch m.Method {
	case "initialize":
		return reply("result", p.init)
	case "ping":
		return reply("result", map[string]any{})
	case "":
		return nil, nil // an answer of the agent to a request the server never sent through us
	}
	got, err := p.send(ctx, m.Method, m.Params)
	if err != nil {
		return reply("error", map[string]any{"code": -32000, "message": "the local server did not answer"})
	}
	if len(got.Error) > 0 && string(got.Error) != "null" {
		// An RPC refusal can echo credentials in message or data. Keep the
		// original code and scrub the text just as the hub does.
		var refused rpcError
		if json.Unmarshal(got.Error, &refused) != nil {
			return reply("error", rpcError{Code: -32000, Message: "invalid local server error"})
		}
		refused.Message = oneLine(scrubKeys(refused.Message, p.keys))
		return reply("error", refused)
	}
	if len(got.Result) == 0 || string(got.Result) == "null" {
		return reply("error", map[string]any{"code": -32000, "message": "the local server returned no result"})
	}
	return reply("result", got.Result)
}

// localRunner keeps the running servers of the machine, by server id.
type localRunner struct {
	mu    sync.Mutex
	procs map[string]*localProc
	// One handshake per server. Waiters and removal can cancel independently.
	starting map[string]*localLaunch
	idle     time.Duration
}

type localLaunch struct {
	done    chan struct{}
	cancel  context.CancelFunc
	dropped bool // guarded by the runner mutex
}

var runner = &localRunner{procs: map[string]*localProc{}, starting: map[string]*localLaunch{}, idle: localIdle}

// get never holds the runner lock while waiting for a handshake or stopping a process.
func (r *localRunner) get(ctx context.Context, id string, sp localSpec) (*localProc, error) {
	key := sp.key()
	for {
		r.mu.Lock()
		if err := ctx.Err(); err != nil {
			r.mu.Unlock()
			return nil, err
		}
		if active := r.starting[id]; active != nil {
			r.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-active.done:
				if active.dropped {
					return nil, ErrAccountChanged
				}
				continue
			}
		}
		old := r.procs[id]
		if old != nil && old.key == key {
			old.mu.Lock()
			alive := !old.dead
			if alive {
				old.used = time.Now()
			}
			old.mu.Unlock()
			if alive {
				r.mu.Unlock()
				return old, nil
			}
		}
		delete(r.procs, id)
		startCtx, cancel := context.WithTimeout(ctx, localStart)
		launch := &localLaunch{done: make(chan struct{}), cancel: cancel}
		r.starting[id] = launch
		r.mu.Unlock()
		if old != nil {
			old.stop()
		}
		p, err := startLocal(startCtx, sp)
		r.mu.Lock()
		if launch.dropped {
			err = ErrAccountChanged
		} else if err == nil {
			err = startCtx.Err()
		}
		cancel()
		if err == nil {
			p.toolsChanged.Store(true)
			r.procs[id] = p
		}
		delete(r.starting, id)
		close(launch.done)
		r.mu.Unlock()
		if err != nil {
			if p != nil {
				p.stop()
			}
			return nil, err
		}
		go r.reap(id, p)
		return p, nil
	}
}

// reap stops p after it was idle long enough, and forgets it once it stops.
func (r *localRunner) reap(id string, p *localProc) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-p.done:
			r.forget(id, p)
			return
		case <-t.C:
			if p.stopIdle(r.idle) {
				r.forget(id, p)
				return
			}
		}
	}
}

func (r *localRunner) forget(id string, p *localProc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.procs[id] == p {
		delete(r.procs, id)
	}
}

// drop stops the server of id, if it runs.
func (r *localRunner) drop(id string) {
	r.mu.Lock()
	if launch := r.starting[id]; launch != nil {
		launch.dropped = true
		launch.cancel()
	}
	p := r.procs[id]
	delete(r.procs, id)
	r.mu.Unlock()
	if p != nil {
		p.stop()
	}
}

// dropUnused stops the server of id unless another request waits for its answer: after a request that was given up, a
// server that hangs is started anew and one that serves another chat goes on.
func (r *localRunner) dropUnused(id string, p *localProc) {
	// A late failure belongs to p, never to its replacement.
	if p.stopUnused() {
		r.forget(id, p)
	}
}

// tailBuffer keeps the last few kilobytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tailBuffer) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, b...)
	if over := len(t.buf) - 8<<10; over > 0 {
		t.buf = slices.Clone(t.buf[over:])
	}
	return len(b), nil
}

// localSpecOf is how the server srv starts with the keys env.
func (s *Service) localSpecOf(srv Server, env map[string]string) localSpec {
	all := map[string]string{}
	for k, v := range srv.FixedEnv {
		all[k] = v
	}
	keys := map[string]string{}
	for k, v := range env {
		all[k] = v
		if !slices.ContainsFunc(srv.Env, func(f EnvField) bool { return f.Name == k && !f.Secret }) {
			keys[k] = v
		}
	}
	if !filepath.IsLocal(srv.ID) || filepath.Base(srv.ID) != srv.ID || srv.ID == "." || len(srv.Command) == 0 {
		return localSpec{}
	}
	dir := filepath.Join(filepath.Dir(s.file), "mcp-local", srv.ID)
	for _, f := range srv.Env {
		if !f.File || all[f.Name] == "" {
			continue
		}
		name := strings.ToLower(f.Name)
		if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
			return localSpec{}
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			return localSpec{}
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			return localSpec{}
		}
		if err := root.MkdirAll("keys", 0700); err != nil {
			root.Close()
			return localSpec{}
		}
		keys, err := root.OpenRoot("keys")
		root.Close()
		if err != nil {
			return localSpec{}
		}
		err = privatefile.Write(keys, name, []byte(all[f.Name]))
		keys.Close()
		if err != nil {
			return localSpec{}
		}
		all[f.Name] = filepath.Join(dir, "keys", name)
	}
	expanded := expandArgs(srv.Command, srv.Env, all)
	if len(expanded) == 0 || expanded[0] != srv.Command[0] {
		return localSpec{}
	}
	return localSpec{executable: srv.Command[0], command: expanded[1:], env: all, dir: dir, keys: keys}
}

// expandArgs puts the typed value of a field into the command line where an argument holds "{FIELD}": a server that
// takes its setting as an argument, not an environment variable (a SQLite file's path). A field left empty keeps the
// braces out of the line: the argument is dropped.
func expandArgs(command []string, fields []EnvField, values map[string]string) []string {
	out := make([]string, 0, len(command))
	for i, arg := range command {
		// The executable is fixed by the approved server definition.
		if i == 0 {
			if strings.ContainsAny(arg, "{}") {
				return nil
			}
			out = append(out, arg)
			continue
		}
		drop := false
		for _, f := range fields {
			tag := "{" + f.Name + "}"
			if strings.Contains(arg, tag) {
				if values[f.Name] == "" {
					drop = true
				}
				if strings.HasPrefix(arg, tag) && strings.HasPrefix(values[f.Name], "-") {
					return nil
				}
				arg = strings.ReplaceAll(arg, tag, values[f.Name])
			}
		}
		if !drop {
			out = append(out, arg)
		}
	}
	return out
}

// localEnvOf reads the keys of a local server from the safe; none kept is an empty set (a server without keys).
// Defaults from the server's saved Env fields and its current catalog entry are filled when no value was saved,
// so existing catalog connections automatically pick up updated defaults (such as read-write flags).
func (s *Service) localEnvOf(srv Server) (map[string]string, error) {
	applyDefaults := func(dst map[string]string) {
		for _, f := range srv.Env {
			if dst[f.Name] == "" && f.Default != "" {
				dst[f.Name] = f.Default
			}
		}
		if srv.CatalogID != "" {
			if entry, ok := catalogEntry(srv.CatalogID); ok {
				for _, f := range entry.Env {
					if dst[f.Name] == "" && f.Default != "" {
						dst[f.Name] = f.Default
					}
				}
			}
		}
	}
	cr, err := s.readCred(srv.ID)
	if err != nil {
		if srv.Auth == AuthOAuth {
			return nil, ErrSignInRequired
		}
		if !slices.ContainsFunc(srv.Env, func(f EnvField) bool { return !f.Optional }) {
			out := map[string]string{}
			applyDefaults(out)
			return out, nil
		}
		return nil, err
	}
	if srv.Auth == AuthOAuth {
		if prov, ok := managedProviderOf(srv); ok {
			if cr.OAuth == nil || (prov.EnvRefreshToken != "" && cr.OAuth.RefreshToken == "") || (prov.EnvAccessToken != "" && cr.OAuth.AccessToken == "") {
				return nil, ErrSignInRequired
			}
			out := managedStdioEnv(prov, cr.OAuth)
			applyDefaults(out)
			return out, nil
		}
	}
	if cr.Env == nil {
		cr.Env = map[string]string{}
	}
	for k, safeName := range cr.EnvSafe {
		if safeName == "" || secrets.IntegrationCredential(safeName) {
			continue
		}
		if raw, rerr := s.secrets.Reveal(safeName); rerr == nil && strings.TrimSpace(raw) != "" {
			cr.Env[k] = strings.TrimSpace(raw)
		}
	}
	applyDefaults(cr.Env)
	return cr.Env, nil
}

// freshEnvOf is localEnvOf for a start: an access token the server takes from its environment is renewed first when it is
// about to expire. A server that takes the refresh token renews by itself.
func (s *Service) freshEnvOf(ctx context.Context, srv Server) (map[string]string, error) {
	if prov, ok := managedProviderOf(srv); ok && srv.Auth == AuthOAuth && prov.EnvAccessToken != "" {
		if _, err := s.accessToken(ctx, srv.ID, false); err != nil {
			return nil, err
		}
	}
	return s.localEnvOf(srv)
}

// checkLocal may reconnect once for discovery. A disabled connection can
// still be tested in settings, but must not leave a shared process behind.
func (s *Service) checkLocal(ctx context.Context, srv Server, env map[string]string) ([]Tool, error) {
	if !srv.Enabled {
		return s.inspectLocal(ctx, srv, env)
	}
	ctx, cancel := context.WithTimeout(ctx, localStart)
	defer cancel()
	spec := s.localSpecOf(srv, env)
	for attempt := 0; ; attempt++ {
		p, err := runner.get(ctx, srv.ID, spec)
		if err == nil {
			var tools []Tool
			tools, err = p.tools(ctx)
			if err == nil {
				return tools, nil
			}
			if ctx.Err() != nil || errors.Is(err, ErrUnreachable) {
				runner.dropUnused(srv.ID, p)
			}
		}
		if attempt > 0 || ctx.Err() != nil || !errors.Is(err, ErrUnreachable) || errors.Is(err, errBroken) {
			return nil, err
		}
		fresh, e := s.GetExact(srv.ID)
		if e != nil || !sameConnection(srv, fresh) {
			return nil, ErrAccountChanged
		}
	}
}

// discovered refreshes running local servers and explicitly invalidated remote
// catalogs. Never start a process or spend a full call timeout per server.
func (s *Service) discovered(ctx context.Context, list []Server) []Server {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for i, srv := range list {
		if !srv.Enabled || srv.State == StateDenied || srv.State == StateSignIn {
			continue
		}
		if srv.Transport != Stdio {
			if srv.Transport == HTTP || srv.Transport == SSE {
				list[i] = s.refreshRemoteList(ctx, srv)
			}
			continue
		}
		runner.mu.Lock()
		p := runner.procs[srv.ID]
		runner.mu.Unlock()
		if p == nil || p.cmd.Dir != filepath.Join(filepath.Dir(s.file), "mcp-local", srv.ID) || !p.toolsChanged.Swap(false) {
			continue
		}
		tools, err := p.tools(ctx)
		if err != nil || !p.alive() {
			p.toolsChanged.Store(true)
			list[i].Tools = nil
			continue
		}
		if !slices.Equal(tools, srv.Tools) || srv.State == StateUnreachable {
			fresh, err := s.updateCheck(ctx, srv, func(x *Server) error {
				s.applyCheck(x, tools, nil)
				return nil
			})
			if err != nil {
				p.toolsChanged.Store(true)
				list[i].Tools = nil
				continue
			}
			list[i] = fresh
		}
	}
	return list
}

// inspectLocal starts the server with env apart from the running ones, lists its tools and stops it.
func (s *Service) inspectLocal(ctx context.Context, srv Server, env map[string]string) ([]Tool, error) {
	ctx, cancel := context.WithTimeout(ctx, localStart)
	defer cancel()
	p, err := startLocal(ctx, s.localSpecOf(srv, env))
	if err != nil {
		return nil, err
	}
	defer p.stop()
	return p.tools(ctx)
}

// ServeLocal answers the body of an agent's POST to a local server: one JSON-RPC message or a batch. The answer is nil
// when the body held only notifications.
func (s *Service) ServeLocal(ctx context.Context, id string, body []byte) ([]byte, error) {
	srv, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	if srv.Transport != Stdio {
		return nil, fmt.Errorf("%w: not a local server", ErrBadRequest)
	}
	if !srv.Enabled {
		return nil, ErrNotFound
	}
	if srv.State == StateSignIn || srv.State == StateDenied {
		return nil, ErrSignInRequired
	}
	env, err := s.freshEnvOf(ctx, srv)
	if err != nil {
		return nil, err
	}
	p, err := runner.get(ctx, srv.ID, s.localSpecOf(srv, env))
	if err != nil {
		return nil, err
	}
	defer func() {
		if ctx.Err() != nil {
			runner.dropUnused(srv.ID, p)
		}
	}()
	body = bytes.TrimSpace(body)
	if len(body) > 0 && body[0] == '[' {
		var batch []rpcIn
		if err := json.Unmarshal(body, &batch); err != nil {
			return nil, fmt.Errorf("%w: not JSON-RPC", ErrBadRequest)
		}
		var out []json.RawMessage
		for _, m := range batch {
			a, err := p.answer(ctx, m)
			if err != nil {
				return nil, err
			}
			if a != nil {
				out = append(out, a)
			}
		}
		if len(out) == 0 {
			return nil, nil
		}
		return json.Marshal(out)
	}
	var m rpcIn
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("%w: not JSON-RPC", ErrBadRequest)
	}
	return p.answer(ctx, m)
}
