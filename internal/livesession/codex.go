package livesession

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/ly-solutions/harnessly/internal/safego"
)

// CodexConfig is how a chat's Codex live session runs.
type CodexConfig struct {
	Binary string
	// Model is the chat's model ("" Codex's own).
	Model string
	// Env is the process's environment (CODEX_HOME and a profile's key); TokenEnv is added to it.
	Env []string
	// Args are a profile's own -c pairs.
	Args []string
	// Home is the CODEX_HOME whose config.toml names the person's MCP servers, every one of which is switched off.
	Home string
	// URL is the runtime's live MCP route; Header the header the token goes in; Token the chat session's token.
	URL, Header, Token string
	Payer              Payer
	Spawn              Spawn
}

// codexTokenEnv is the variable the session's token is in: Codex sends it in Header to the live server.
const codexTokenEnv = "HARNESSLY_LIVE_TOKEN"

// codexOff are Codex's own tools and extensions a live session runs without.
var codexOff = []string{"shell_tool", "apps", "plugins", "hooks", "multi_agent", "multi_agent_v2", "image_generation",
	"computer_use", "browser_use", "browser_use_external", "in_app_browser", "remote_plugin", "code_mode_host"}

// codexArgs: an app-server over stdio with nothing of its own but the live MCP server.
func codexArgs(cfg CodexConfig, others []string) []string {
	args := []string{"app-server"}
	for _, f := range codexOff {
		// Codex 0.180 uses the code mode host to expose MCP tools to the model.
		// Turning it off leaves a healthy tools/list but no callable device.
		if f == "code_mode_host" {
			continue
		}
		args = append(args, "--disable", f)
	}
	args = append(args,
		"-c", `web_search="disabled"`,
		"--disable", "view_image",
		"-c", "project_doc_max_bytes=0",
		"-c", "notify=[]",
		"-c", `model_reasoning_effort="low"`,
		"-c", `approval_policy="never"`,
		"-c", `sandbox_mode="read-only"`,
		"-c", "mcp_servers."+ServerName+".url="+tomlString(cfg.URL),
		"-c", "mcp_servers."+ServerName+".required=true",
		"-c", "mcp_servers."+ServerName+".omit_tools_from=[]",
		"-c", "mcp_servers."+ServerName+`.default_tools_approval_mode="approve"`,
		"-c", "mcp_servers."+ServerName+".env_http_headers={"+tomlString(cfg.Header)+"="+tomlString(codexTokenEnv)+"}",
	)
	for _, name := range others {
		args = append(args, "-c", "mcp_servers."+tomlKey(name)+".enabled=false")
	}
	return append(args, cfg.Args...)
}

// CodexAlone are the arguments that leave one `codex exec` nothing to act with: no shell, web, patches or extensions, no
// hooks, no notify program and no project notes. home is the CODEX_HOME whose config.toml the run reads, for the MCP
// servers in it to stay off; "" when it reads none. The features go as settings, which a Codex that does not know one
// ignores (--disable refuses to start).
func CodexAlone(home string) []string {
	var args []string
	for _, f := range codexOff {
		args = append(args, "-c", "features."+f+"=false")
	}
	// Codex 0.180 rejects obsolete -c fields before reading the prompt.
	// The caller supplies --sandbox read-only and approval_policy=never.
	args = append(args, "-c", `web_search="disabled"`, "-c", "features.view_image=false",
		"-c", "notify=[]", "-c", "project_doc_max_bytes=0")
	for _, name := range personsMCPServers(home) {
		args = append(args, "-c", "mcp_servers."+tomlKey(name)+".enabled=false")
	}
	return args
}

// CodexOwnProvider says whether the config.toml of home sends Codex to a provider the person set there instead of
// OpenAI, whose models are not on that provider.
func CodexOwnProvider(home string) bool {
	var cfg struct {
		Provider string `toml:"model_provider"`
		Profile  string `toml:"profile"`
		Profiles map[string]struct {
			Provider string `toml:"model_provider"`
		} `toml:"profiles"`
	}
	if home == "" {
		return false
	}
	if _, err := toml.DecodeFile(filepath.Join(home, "config.toml"), &cfg); err != nil {
		return false
	}
	if p := cfg.Profiles[cfg.Profile].Provider; p != "" {
		cfg.Provider = p
	}
	return cfg.Provider != "" && cfg.Provider != "openai"
}

func tomlString(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func tomlKey(s string) string {
	for _, r := range s {
		if !(r == '_' || r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return tomlString(s)
		}
	}
	return s
}

// personsMCPServers are the MCP servers the config.toml of home names.
func personsMCPServers(home string) []string {
	if home == "" {
		return nil
	}
	var cfg struct {
		Servers map[string]any `toml:"mcp_servers"`
	}
	if _, err := toml.DecodeFile(filepath.Join(home, "config.toml"), &cfg); err != nil {
		return nil
	}
	var out []string
	for name := range cfg.Servers {
		if name != ServerName {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// Codex is a chat's Codex live session: one app-server, a thread per task.
type Codex struct {
	cfg CodexConfig
	dir string

	mu     sync.Mutex
	srv    *codexServer
	closed bool
}

func NewCodex(cfg CodexConfig) (*Codex, error) {
	if cfg.Spawn == nil {
		cfg.Spawn = ExecSpawn
	}
	if cfg.Binary == "" {
		cfg.Binary = "codex"
	}
	dir, err := privateDir("live-session-codex-")
	if err != nil {
		return nil, err
	}
	return &Codex{cfg: cfg, dir: dir}, nil
}

func (c *Codex) Payer() Payer {
	p := c.cfg.Payer
	p.Provider, p.Model = "codex", c.cfg.Model
	return p
}

func (c *Codex) Warm(ctx context.Context) error {
	_, err := c.server(ctx)
	return err
}

// server is the running, checked app-server; one is started when there is none.
func (c *Codex) server(ctx context.Context) (*codexServer, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, ErrClosed
	}
	if c.srv != nil && !c.srv.dead() {
		return c.srv, nil
	}
	env := append(slices.Clone(c.cfg.Env), codexTokenEnv+"="+c.cfg.Token)
	proc, err := c.cfg.Spawn(c.cfg.Binary, codexArgs(c.cfg, personsMCPServers(c.cfg.Home)), env, c.dir)
	if err != nil {
		return nil, &Failure{Reason: ReasonUnavailable, Message: "Codex does not start on this machine: " + err.Error()}
	}
	s := newCodexServer(proc)
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if err := s.check(cctx); err != nil {
		proc.Kill()
		return nil, err
	}
	c.srv = s
	return s, nil
}

func (c *Codex) Start(ctx context.Context, spec RunSpec, sink Sink) (Run, error) {
	s, err := c.server(ctx)
	if err != nil {
		return nil, err
	}
	params := map[string]any{"cwd": c.dir, "approvalPolicy": "never", "sandbox": "read-only", "ephemeral": true,
		"developerInstructions": SystemPrompt}
	if c.cfg.Model != "" {
		params["model"] = c.cfg.Model
	}
	var out struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := s.rpc.call(cctx, "thread/start", params, &out); err != nil || out.Thread.ID == "" {
		if err == nil {
			err = fmt.Errorf("no thread")
		}
		return nil, classifyCodex(err)
	}
	r := &codexRun{s: s, thread: out.Thread.ID, sink: sink}
	s.add(r)
	if err := r.Send(spec.Prompt); err != nil {
		s.remove(r)
		return nil, classifyCodex(err)
	}
	return r, nil
}

func classifyCodex(err error) error {
	if err == ErrCrashed {
		return err
	}
	return classify("Codex", err.Error())
}

func (c *Codex) Close() {
	c.mu.Lock()
	c.closed = true
	s := c.srv
	c.srv = nil
	c.mu.Unlock()
	if s != nil {
		s.proc.Kill()
		safego.Go("live session codex dir", func() {
			<-s.rpc.done
			os.RemoveAll(c.dir)
		})
	} else {
		os.RemoveAll(c.dir)
	}
}

// codexServer is one app-server process and its threads' runs.
type codexServer struct {
	proc Proc
	rpc  *rpc

	mu   sync.Mutex
	runs map[string]*codexRun // by thread
}

func newCodexServer(proc Proc) *codexServer {
	s := &codexServer{proc: proc, runs: map[string]*codexRun{}}
	s.rpc = newRPC(proc.Stdin(), s.handle)
	safego.Go("live session codex reader", func() {
		s.rpc.serve(proc.Stdout())
		said, _ := proc.Wait()
		s.mu.Lock()
		runs := s.runs
		s.runs = map[string]*codexRun{}
		s.mu.Unlock()
		for _, r := range runs {
			r.lost(said)
		}
	})
	return s
}

func (s *codexServer) dead() bool {
	select {
	case <-s.rpc.done:
		return true
	default:
		return false
	}
}

func (s *codexServer) add(r *codexRun) {
	s.mu.Lock()
	s.runs[r.thread] = r
	s.mu.Unlock()
}

func (s *codexServer) remove(r *codexRun) {
	s.mu.Lock()
	if s.runs[r.thread] == r {
		delete(s.runs, r.thread)
	}
	s.mu.Unlock()
}

// check greets the server and makes sure its MCP servers are the live one alone, with the live tools alone.
func (s *codexServer) check(ctx context.Context) error {
	if err := s.rpc.call(ctx, "initialize", map[string]any{"clientInfo": map[string]any{"name": "harnessly-live", "title": "Harnessly live session", "version": "1"}}, nil); err != nil {
		return startFailure("Codex", err, s.proc)
	}
	if err := s.rpc.notify("initialized"); err != nil {
		return startFailure("Codex", err, s.proc)
	}
	var st struct {
		Data []struct {
			Name  string                     `json:"name"`
			Tools map[string]json.RawMessage `json:"tools"`
		} `json:"data"`
	}
	if err := s.rpc.call(ctx, "mcpServerStatus/list", map[string]any{"detail": "toolsAndAuthOnly"}, &st); err != nil {
		return startFailure("Codex", err, s.proc)
	}
	allowed := LiveToolNames()
	found := false
	for _, srv := range st.Data {
		if srv.Name != ServerName {
			if len(srv.Tools) > 0 {
				return &Failure{Reason: ReasonUnavailable, Message: "the session's Codex has an MCP server besides the live one: " + srv.Name}
			}
			continue
		}
		found = true
		for name := range srv.Tools {
			if !slices.Contains(allowed, strings.TrimPrefix(name, ServerName+"__")) {
				return &Failure{Reason: ReasonUnavailable, Message: "the live server offers a tool that is not a live tool: " + name}
			}
		}
		for _, name := range allowed {
			if srv.Tools[name] == nil && srv.Tools[ServerName+"__"+name] == nil {
				return &Failure{Reason: ReasonUnavailable, Message: "Codex has no live tool " + name}
			}
		}
	}
	if !found {
		return &Failure{Reason: ReasonUnavailable, Message: "Codex has no live tools server"}
	}
	return nil
}

func startFailure(who string, err error, proc Proc) error {
	if err == ErrCrashed {
		said, _ := proc.Wait()
		f := classify(who, said)
		if isReason(f, ReasonCrashed) {
			return &Failure{Reason: ReasonUnavailable, Message: who + " did not start: " + strings.TrimPrefix(f.Error(), "crashed: ")}
		}
		return f
	}
	return &Failure{Reason: ReasonUnavailable, Message: who + " did not answer: " + err.Error()}
}

func (s *codexServer) handle(id json.RawMessage, method string, params json.RawMessage) {
	var p struct {
		ThreadID string `json:"threadId"`
		TurnID   string `json:"turnId"`
		Turn     struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"turn"`
		Item struct {
			Type string `json:"type"`
			ID   string `json:"id"`
			Text string `json:"text"`
		} `json:"item"`
		TokenUsage struct {
			Last struct {
				Input     int64 `json:"inputTokens"`
				Cached    int64 `json:"cachedInputTokens"`
				CacheW    int64 `json:"cacheWriteInputTokens"`
				Output    int64 `json:"outputTokens"`
				Reasoning int64 `json:"reasoningOutputTokens"`
			} `json:"last"`
		} `json:"tokenUsage"`
	}
	_ = json.Unmarshal(params, &p)
	if id != nil {
		// A request of the server's: no approvals, no questions, no elicitations in a live session.
		switch {
		case strings.HasSuffix(method, "/requestApproval"):
			_ = s.rpc.reply(id, map[string]any{"decision": "decline"})
		case method == "mcpServer/elicitation/request":
			_ = s.rpc.reply(id, map[string]any{"action": "decline"})
		default:
			_ = s.rpc.replyError(id, "not supported in a live session")
		}
		return
	}
	s.mu.Lock()
	r := s.runs[p.ThreadID]
	s.mu.Unlock()
	if r == nil {
		return
	}
	switch method {
	case "turn/started":
		r.mu.Lock()
		r.turn = p.Turn.ID
		r.mu.Unlock()
	case "item/started":
		if p.Item.Type == "mcpToolCall" {
			r.sinkOf().Step()
		}
	case "item/completed":
		if p.Item.Type == "agentMessage" && strings.TrimSpace(p.Item.Text) != "" {
			r.mu.Lock()
			r.last = p.Item.Text
			r.mu.Unlock()
		}
	case "thread/tokenUsage/updated":
		u := p.TokenUsage.Last
		r.mu.Lock()
		r.calls++
		n := r.calls
		r.mu.Unlock()
		// Codex counts cached tokens inside the input; the record keeps them apart, as the transcripts' facts do.
		input := u.Input - u.Cached
		if input < 0 {
			input = 0
		}
		r.sinkOf().Usage(Call{Key: fmt.Sprintf("%s:%s:%d", p.ThreadID, p.TurnID, n), Model: "", Input: input,
			Output: u.Output, CacheRead: u.Cached, CacheWrite5m: u.CacheW})
	case "turn/completed":
		r.mu.Lock()
		if r.turn == p.Turn.ID {
			r.turn = ""
		}
		text := r.last
		r.last = ""
		r.mu.Unlock()
		sink := r.sinkOf()
		switch p.Turn.Status {
		case "failed":
			msg := "the turn failed"
			if p.Turn.Error != nil {
				msg = p.Turn.Error.Message
			}
			sink.Ended(text, classify("Codex", msg))
		default:
			// completed, or interrupted (a stop or a refresh, which the manager knows of).
			sink.Ended(text, nil)
		}
	}
}

// codexRun is a task's thread.
type codexRun struct {
	s      *codexServer
	thread string

	mu     sync.Mutex
	sink   Sink
	turn   string
	last   string
	calls  int
	closed bool
}

type nopSink struct{}

func (nopSink) Usage(Call)          {}
func (nopSink) Step()               {}
func (nopSink) Ended(string, error) {}

func (r *codexRun) sinkOf() Sink {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.sink == nil {
		return nopSink{}
	}
	return r.sink
}

// Send steers the running turn, or starts the next one.
func (r *codexRun) Send(text string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	input := []map[string]any{{"type": "text", "text": text}}
	r.mu.Lock()
	turn := r.turn
	r.mu.Unlock()
	if turn != "" {
		err := r.s.rpc.call(ctx, "turn/steer", map[string]any{"threadId": r.thread, "expectedTurnId": turn, "input": input}, nil)
		if err == nil || !isRPCRefusal(err) {
			return err
		}
		// The turn ended meanwhile: the message starts the next one.
	}
	var out struct {
		Turn struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"turn"`
	}
	if err := r.s.rpc.call(ctx, "turn/start", map[string]any{"threadId": r.thread, "input": input, "effort": "low"}, &out); err != nil {
		return err
	}
	r.mu.Lock()
	if out.Turn.Status == "inProgress" && r.turn == "" {
		r.turn = out.Turn.ID
	}
	r.mu.Unlock()
	return nil
}

func (r *codexRun) Interrupt() error {
	r.mu.Lock()
	turn := r.turn
	r.mu.Unlock()
	if turn == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return r.s.rpc.call(ctx, "turn/interrupt", map[string]any{"threadId": r.thread, "turnId": turn}, nil)
}

func (r *codexRun) Close() {
	_ = r.Interrupt()
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	r.s.remove(r)
}

// lost: the server went away, and the thread with it (also one that waits for an answer).
func (r *codexRun) lost(said string) {
	f := classify("Codex", said)
	if isReason(f, ReasonCrashed) {
		f = ErrCrashed
	}
	r.sinkOf().Ended("", f)
}
