package livesession

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/safego"
)

// ServerName is the name of the live MCP server in the session's CLI: its tools are mcp__live__<tool> in Claude.
const ServerName = "live"

// claudeToolPrefix is how Claude Code names the live server's tools; any other tool in its list refuses the session.
const claudeToolPrefix = "mcp__" + ServerName + "__"

// ClaudeConfig is how a chat's Claude live session runs.
type ClaudeConfig struct {
	Binary string
	// Model is the model to run on (sonnet, or the chat profile's own).
	Model string
	// Effort is --effort, "" the CLI's own: a step is short and the person waits for it, so Claude's own models run on
	// low (a step takes about half the time, ARKLUAL-2).
	Effort string
	// Env is the process's environment (the chat's account or profile).
	Env []string
	// Settings is --settings: inline JSON that turns the hooks off. SettingsFile, when set, is a profile's settings
	// (its env may hold a key): they are written into the session's own folder and that file is passed instead.
	Settings     string
	SettingsFile []byte
	// URL is the runtime's live MCP route; Header the header the token goes in; Token the chat session's token.
	URL, Header, Token string
	// Payer is whose account it is, before the CLI names the sign-in.
	Payer Payer
	// Spawn starts the process (nil: ExecSpawn).
	Spawn Spawn
}

// claudeArgs: one warm process for one task, prompts and answers as stream-json, no built-in tools, only the live MCP
// server, no setting sources, slash commands, hooks or saved session; the live tools are allowed and any other is
// refused by the permission prompt over stdio.
func claudeArgs(model, effort, systemFile, mcpFile, settings string) []string {
	args := []string{"--print", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--replay-user-messages"}
	if model != "" {
		args = append(args, "--model", model)
	}
	if effort != "" {
		args = append(args, "--effort", effort)
	}
	return append(args, "--system-prompt-file", systemFile, "--tools", "", "--strict-mcp-config", "--mcp-config", mcpFile,
		"--setting-sources", "", "--disable-slash-commands", "--settings", settings, "--no-session-persistence",
		"--permission-prompt-tool", "stdio", "--allowedTools", "mcp__"+ServerName)
}

// Claude is a chat's Claude live session: a warm spare process waits; a task takes it and a new spare starts at once.
// Each task has a context of its own (a process of its own).
type Claude struct {
	cfg ClaudeConfig
	dir string

	mu     sync.Mutex
	spare  *claudeProc
	live   map[*claudeProc]bool
	payer  Payer
	closed bool
}

// NewClaude makes the engine; nothing starts before Warm or Start.
func NewClaude(cfg ClaudeConfig) (*Claude, error) {
	if cfg.Spawn == nil {
		cfg.Spawn = ExecSpawn
	}
	dir, err := privateDir("live-session-")
	if err != nil {
		return nil, err
	}
	mcp, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{ServerName: map[string]any{
		"type": "http", "url": cfg.URL, "headers": map[string]string{cfg.Header: cfg.Token}}}})
	if err := os.WriteFile(filepath.Join(dir, "mcp.json"), mcp, 0o600); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "system.txt"), []byte(SystemPrompt), 0o600); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "work"), 0o700); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	if cfg.SettingsFile != nil {
		file := filepath.Join(dir, "settings.json")
		if err := os.WriteFile(file, cfg.SettingsFile, 0o600); err != nil {
			os.RemoveAll(dir)
			return nil, err
		}
		cfg.Settings = file
	}
	if cfg.Settings == "" {
		cfg.Settings = `{"disableAllHooks":true}`
	}
	payer := cfg.Payer
	payer.Provider, payer.Model = "claude", cfg.Model
	return &Claude{cfg: cfg, dir: dir, live: map[*claudeProc]bool{}, payer: payer}, nil
}

func (c *Claude) Payer() Payer {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.payer
}

// Warm starts the spare when there is none and checks it: it answers, and its MCP servers are the live one alone.
func (c *Claude) Warm(ctx context.Context) error {
	_, err := c.ready(ctx, false)
	return err
}

// ready is a checked spare; take takes it (and starts the next one).
func (c *Claude) ready(ctx context.Context, take bool) (*claudeProc, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, ErrClosed
	}
	p := c.spare
	if p != nil && p.dead() {
		p, c.spare = nil, nil
	}
	if p == nil {
		var err error
		if p, err = c.spawn(); err != nil {
			c.mu.Unlock()
			return nil, err
		}
		c.spare = p
	}
	if take {
		c.spare = nil
	}
	c.mu.Unlock()
	if err := p.check(ctx); err != nil {
		p.kill()
		c.mu.Lock()
		if c.spare == p {
			c.spare = nil
		}
		c.mu.Unlock()
		return nil, err
	}
	if acct := p.account(); acct != "" {
		c.mu.Lock()
		c.payer.Account = acct
		c.mu.Unlock()
	}
	if take {
		safego.Go("live session spare", func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			_, _ = c.ready(ctx, false)
		})
	}
	return p, nil
}

// spawn starts a process; the caller holds c.mu.
func (c *Claude) spawn() (*claudeProc, error) {
	proc, err := c.cfg.Spawn(c.cfg.Binary, claudeArgs(c.cfg.Model, c.cfg.Effort, filepath.Join(c.dir, "system.txt"), filepath.Join(c.dir, "mcp.json"), c.cfg.Settings),
		c.cfg.Env, filepath.Join(c.dir, "work"))
	if err != nil {
		return nil, &Failure{Reason: ReasonUnavailable, Message: "Claude Code does not start on this machine: " + err.Error()}
	}
	p := newClaudeProc(proc, c.cfg.Model)
	c.live[p] = true
	safego.Go("live session claude wait", func() {
		<-p.done
		c.mu.Lock()
		delete(c.live, p)
		if c.spare == p {
			c.spare = nil
		}
		c.mu.Unlock()
	})
	return p, nil
}

func (c *Claude) Start(ctx context.Context, spec RunSpec, sink Sink) (Run, error) {
	p, err := c.ready(ctx, true)
	if err != nil {
		return nil, err
	}
	p.attach(sink)
	if err := p.send(spec.Prompt); err != nil {
		p.kill()
		return nil, ErrCrashed
	}
	return claudeRun{p}, nil
}

func (c *Claude) Close() {
	c.mu.Lock()
	c.closed = true
	procs := make([]*claudeProc, 0, len(c.live))
	for p := range c.live {
		procs = append(procs, p)
	}
	c.spare = nil
	c.mu.Unlock()
	for _, p := range procs {
		p.kill()
	}
	safego.Go("live session dir", func() {
		for _, p := range procs {
			<-p.done
		}
		os.RemoveAll(c.dir)
	})
}

type claudeRun struct{ p *claudeProc }

func (r claudeRun) Send(text string) error { return r.p.send(text) }
func (r claudeRun) Interrupt() error       { return r.p.interrupt() }
func (r claudeRun) Close()                 { r.p.detach(); r.p.kill() }

// claudeProc is one Claude Code process speaking stream-json.
type claudeProc struct {
	proc  Proc
	model string
	done  chan struct{}

	wmu sync.Mutex // one line at a time on stdin

	mu       sync.Mutex
	sink     Sink
	next     int
	waiting  map[string]chan controlAnswer
	pending  int  // messages written that the CLI has not taken yet
	turn     bool // a turn runs
	steps    map[string]bool
	last     string // the last assistant text of the turn
	bad      error  // the process is not one a live session may use
	acct     string
	exitTail string
}

func newClaudeProc(proc Proc, model string) *claudeProc {
	p := &claudeProc{proc: proc, model: model, done: make(chan struct{}), waiting: map[string]chan controlAnswer{}, steps: map[string]bool{}}
	safego.Go("live session claude reader", p.read)
	return p
}

func (p *claudeProc) dead() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *claudeProc) kill() { p.proc.Kill() }

func (p *claudeProc) attach(s Sink) {
	p.mu.Lock()
	p.sink = s
	p.mu.Unlock()
}

func (p *claudeProc) detach() {
	p.mu.Lock()
	p.sink = nil
	p.mu.Unlock()
}

func (p *claudeProc) account() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.acct
}

func (p *claudeProc) write(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	p.wmu.Lock()
	defer p.wmu.Unlock()
	if p.dead() {
		return ErrCrashed
	}
	_, err = p.proc.Stdin().Write(append(raw, '\n'))
	return err
}

// send writes a user message: into the running turn, or as the next one.
func (p *claudeProc) send(text string) error {
	p.mu.Lock()
	p.pending++
	p.turn = true
	p.mu.Unlock()
	err := p.write(map[string]any{"type": "user", "message": map[string]any{"role": "user",
		"content": []map[string]any{{"type": "text", "text": text}}}})
	if err != nil {
		p.mu.Lock()
		p.pending--
		p.mu.Unlock()
	}
	return err
}

// control sends a control request and waits for its answer.
func (p *claudeProc) control(ctx context.Context, request map[string]any) (json.RawMessage, error) {
	p.mu.Lock()
	p.next++
	id := "live-" + strconv.Itoa(p.next)
	ch := make(chan controlAnswer, 1)
	p.waiting[id] = ch
	p.mu.Unlock()
	if err := p.write(map[string]any{"type": "control_request", "request_id": id, "request": request}); err != nil {
		return nil, err
	}
	select {
	case a, ok := <-ch:
		if !ok {
			return nil, ErrCrashed
		}
		return a.raw, a.err
	case <-p.done:
		return nil, ErrCrashed
	case <-ctx.Done():
		p.mu.Lock()
		delete(p.waiting, id)
		p.mu.Unlock()
		return nil, ctx.Err()
	}
}

// controlAnswer is the CLI's answer to a control request.
type controlAnswer struct {
	raw json.RawMessage
	err error
}

// check asks the new process who it is and which MCP servers it has: the live one and no other.
func (p *claudeProc) check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	raw, err := p.control(ctx, map[string]any{"subtype": "initialize"})
	if err != nil {
		return p.startFailure(err)
	}
	var init struct {
		Account struct {
			Email            string `json:"email"`
			SubscriptionType string `json:"subscriptionType"`
		} `json:"account"`
	}
	if json.Unmarshal(raw, &init) == nil {
		acct := init.Account.Email
		if init.Account.SubscriptionType != "" {
			acct = strings.TrimSpace(acct + " · " + init.Account.SubscriptionType)
		}
		p.mu.Lock()
		p.acct = acct
		p.mu.Unlock()
	}
	raw, err = p.control(ctx, map[string]any{"subtype": "mcp_status"})
	if err != nil {
		return p.startFailure(err)
	}
	var st struct {
		Servers []struct {
			Name string `json:"name"`
		} `json:"mcpServers"`
	}
	if json.Unmarshal(raw, &st) == nil {
		for _, s := range st.Servers {
			if s.Name != ServerName {
				return &Failure{Reason: ReasonUnavailable, Message: "the session's Claude has an MCP server besides the live one: " + s.Name}
			}
		}
	}
	return nil
}

func (p *claudeProc) startFailure(err error) error {
	if errors.Is(err, ErrCrashed) {
		<-p.done
		p.mu.Lock()
		said := p.exitTail
		p.mu.Unlock()
		f := classify("Claude", said)
		var fail *Failure
		if errors.As(f, &fail) && fail.Reason == ReasonCrashed {
			fail.Reason = ReasonUnavailable
		}
		return f
	}
	return &Failure{Reason: ReasonUnavailable, Message: "Claude did not answer: " + err.Error()}
}

func (p *claudeProc) interrupt() error {
	if p.dead() {
		return ErrCrashed
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := p.control(ctx, map[string]any{"subtype": "interrupt"})
	return err
}

// read takes the process's stream until it ends.
func (p *claudeProc) read() {
	lines(p.proc.Stdout(), p.line)
	said, _ := p.proc.Wait()
	p.mu.Lock()
	p.exitTail = said
	sink, turn, bad := p.sink, p.turn, p.bad
	p.turn = false
	for id, ch := range p.waiting {
		close(ch)
		delete(p.waiting, id)
	}
	p.mu.Unlock()
	close(p.done)
	if sink != nil && turn {
		if bad != nil {
			sink.Ended("", bad)
			return
		}
		if f := classify("Claude", said); isReason(f, ReasonQuota) || isReason(f, ReasonUnavailable) {
			sink.Ended("", f)
			return
		}
		sink.Ended("", ErrCrashed)
	}
}

func isReason(err error, reason string) bool {
	var f *Failure
	return errors.As(err, &f) && f.Reason == reason
}

type claudeEvent struct {
	Type      string          `json:"type"`
	Subtype   string          `json:"subtype"`
	RequestID string          `json:"request_id"`
	Request   json.RawMessage `json:"request"`
	Response  struct {
		Subtype   string          `json:"subtype"`
		RequestID string          `json:"request_id"`
		Response  json.RawMessage `json:"response"`
		Error     string          `json:"error"`
	} `json:"response"`
	Tools   []string `json:"tools"`
	Message struct {
		ID      string `json:"id"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"message"`
	SessionID string `json:"session_id"`
	UUID      string `json:"uuid"`
	IsError   bool   `json:"is_error"`
	Result    string `json:"result"`
	Usage     *struct {
		Input         int64 `json:"input_tokens"`
		Output        int64 `json:"output_tokens"`
		CacheRead     int64 `json:"cache_read_input_tokens"`
		CacheCreation int64 `json:"cache_creation_input_tokens"`
		Cache         struct {
			W5m int64 `json:"ephemeral_5m_input_tokens"`
			W1h int64 `json:"ephemeral_1h_input_tokens"`
		} `json:"cache_creation"`
	} `json:"usage"`
	ModelUsage map[string]json.RawMessage `json:"modelUsage"`
	Replay     bool                       `json:"isReplay"`
}

func (p *claudeProc) line(raw []byte) {
	var ev claudeEvent
	if json.Unmarshal(raw, &ev) != nil {
		return
	}
	switch ev.Type {
	case "control_response":
		p.mu.Lock()
		ch := p.waiting[ev.Response.RequestID]
		delete(p.waiting, ev.Response.RequestID)
		p.mu.Unlock()
		if ch != nil {
			if ev.Response.Subtype == "error" {
				ch <- controlAnswer{err: errors.New("claude refused the request: " + ev.Response.Error)}
			} else {
				ch <- controlAnswer{raw: ev.Response.Response}
			}
		}
	case "control_request":
		// Answered beside the reader: a write to stdin must not hold the reading of stdout.
		id, req := ev.RequestID, ev.Request
		safego.Go("live session permission", func() { p.permission(id, req) })
	case "system":
		if ev.Subtype == "init" {
			for _, t := range ev.Tools {
				if !strings.HasPrefix(t, claudeToolPrefix) {
					p.mu.Lock()
					p.bad = &Failure{Reason: ReasonUnavailable, Message: "the session's Claude has a tool besides the live ones: " + t}
					p.mu.Unlock()
					p.kill()
					return
				}
			}
		}
	case "user":
		if !ev.Replay {
			return // a tool's result
		}
		// --replay-user-messages: the CLI took a message of ours.
		p.mu.Lock()
		if p.pending > 0 {
			p.pending--
		}
		p.mu.Unlock()
	case "assistant":
		text, tools := "", false
		for _, c := range ev.Message.Content {
			switch c.Type {
			case "text":
				text += c.Text
			case "tool_use":
				tools = true
			}
		}
		p.mu.Lock()
		if strings.TrimSpace(text) != "" {
			p.last = text
		}
		step := tools && ev.Message.ID != "" && !p.steps[ev.Message.ID]
		if step {
			p.steps[ev.Message.ID] = true
		}
		sink := p.sink
		p.mu.Unlock()
		if step && sink != nil {
			sink.Step()
		}
	case "result":
		p.mu.Lock()
		sink := p.sink
		more := p.pending > 0
		last := p.last
		if !more {
			p.turn, p.last = false, ""
		}
		p.mu.Unlock()
		if sink == nil {
			return
		}
		if ev.Usage != nil {
			model := p.model
			for m := range ev.ModelUsage {
				model = m
				break
			}
			w5, w1 := ev.Usage.Cache.W5m, ev.Usage.Cache.W1h
			if w5 == 0 && w1 == 0 {
				w5 = ev.Usage.CacheCreation
			}
			sink.Usage(Call{Key: ev.SessionID + ":" + ev.UUID, Model: model, Input: ev.Usage.Input, Output: ev.Usage.Output,
				CacheRead: ev.Usage.CacheRead, CacheWrite5m: w5, CacheWrite1h: w1})
		}
		if more {
			// A message of ours is still to be taken: the next turn begins at once.
			return
		}
		text := ev.Result
		if text == "" {
			text = last
		}
		if ev.IsError && ev.Subtype != "error_during_execution" {
			sink.Ended(text, classify("Claude", ev.Result+" "+ev.Subtype))
			return
		}
		sink.Ended(text, nil)
	}
}

// permission answers the CLI's question whether a tool may run: the live tools may, nothing else.
func (p *claudeProc) permission(id string, raw json.RawMessage) {
	var req struct {
		Subtype  string          `json:"subtype"`
		ToolName string          `json:"tool_name"`
		Input    json.RawMessage `json:"input"`
	}
	_ = json.Unmarshal(raw, &req)
	var response map[string]any
	switch {
	case req.Subtype == "can_use_tool" && strings.HasPrefix(req.ToolName, claudeToolPrefix):
		input := req.Input
		if len(input) == 0 {
			input = json.RawMessage("{}")
		}
		response = map[string]any{"behavior": "allow", "updatedInput": input}
	case req.Subtype == "can_use_tool":
		response = map[string]any{"behavior": "deny", "message": "Only the live session's tools may run."}
	default:
		_ = p.write(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "error", "request_id": id,
			"error": "not supported"}})
		return
	}
	_ = p.write(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": id,
		"response": response}})
}
