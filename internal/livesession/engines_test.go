package livesession

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

// fakeProc is a process that answers its stdin with a handler.
type fakeProc struct {
	inR   *io.PipeReader
	inW   *io.PipeWriter
	outR  *io.PipeReader
	outW  *io.PipeWriter
	done  chan struct{}
	once  sync.Once
	mu    sync.Mutex
	said  string
	queue chan []byte

	bin  string
	args []string
	env  []string
}

func (p *fakeProc) Stdin() io.Writer  { return p.inW }
func (p *fakeProc) Stdout() io.Reader { return p.outR }
func (p *fakeProc) Wait() (string, error) {
	<-p.done
	return p.said, nil
}
func (p *fakeProc) Kill() {
	p.once.Do(func() {
		_ = p.inW.Close()
		_ = p.outW.Close()
		close(p.done)
	})
}

// emit writes a line as a pipe of the system would: without waiting for the reader.
func (p *fakeProc) emit(v any) {
	raw, _ := json.Marshal(v)
	p.queue <- append(raw, '\n')
}

// spawner makes fake processes whose stdin goes to handle; it keeps them.
type spawner struct {
	mu     sync.Mutex
	procs  []*fakeProc
	handle func(p *fakeProc, msg map[string]any)
}

func (s *spawner) spawn(bin string, args, env []string, dir string) (Proc, error) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	p := &fakeProc{inR: inR, inW: inW, outR: outR, outW: outW, done: make(chan struct{}), bin: bin, args: args, env: env,
		queue: make(chan []byte, 256)}
	go func() {
		for line := range p.queue {
			if _, err := p.outW.Write(line); err != nil {
				return
			}
		}
	}()
	s.mu.Lock()
	s.procs = append(s.procs, p)
	s.mu.Unlock()
	go lines(inR, func(line []byte) {
		var msg map[string]any
		if json.Unmarshal(line, &msg) == nil {
			s.handle(p, msg)
		}
	})
	return p, nil
}

func (s *spawner) proc(i int) *fakeProc {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.procs[i]
}

func (p *fakeProc) answer() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.said
}

func (s *spawner) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.procs)
}

// recSink records what a run reports.
type recSink struct {
	mu    sync.Mutex
	steps int
	calls []Call
	ended chan endedAt
}

type endedAt struct {
	text string
	err  error
}

func newRecSink() *recSink { return &recSink{ended: make(chan endedAt, 8)} }

func (s *recSink) Usage(c Call)                 { s.mu.Lock(); s.calls = append(s.calls, c); s.mu.Unlock() }
func (s *recSink) Step()                        { s.mu.Lock(); s.steps++; s.mu.Unlock() }
func (s *recSink) Ended(text string, err error) { s.ended <- endedAt{text, err} }

func (s *recSink) wait(t *testing.T) endedAt {
	t.Helper()
	select {
	case e := <-s.ended:
		return e
	case <-time.After(3 * time.Second):
		t.Fatal("the turn did not end")
	}
	return endedAt{}
}

// claudeFake answers like Claude Code in stream-json: control requests, and a turn per user message with one tool step.
func claudeFake(tools []string, servers []string) func(p *fakeProc, msg map[string]any) {
	return func(p *fakeProc, msg map[string]any) {
		switch msg["type"] {
		case "control_request":
			req := msg["request"].(map[string]any)
			id := msg["request_id"]
			var resp any = map[string]any{}
			switch req["subtype"] {
			case "initialize":
				resp = map[string]any{"account": map[string]any{"email": "me@example.com", "subscriptionType": "Claude Max"}}
			case "mcp_status":
				var list []any
				for _, s := range servers {
					list = append(list, map[string]any{"name": s, "status": "connected"})
				}
				resp = map[string]any{"mcpServers": list}
			case "interrupt":
				p.emit(map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true, "session_id": "s1", "uuid": "r-int"})
			}
			p.emit(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": id, "response": resp}})
		case "user":
			p.emit(map[string]any{"type": "user", "message": msg["message"], "isReplay": true})
			p.emit(map[string]any{"type": "system", "subtype": "init", "tools": tools})
			p.emit(map[string]any{"type": "assistant", "message": map[string]any{"id": "msg_1", "content": []any{
				map[string]any{"type": "tool_use", "name": "mcp__live__computer_snapshot"}}}})
			// Claude asks whether a tool outside the live set may run: it may not.
			p.emit(map[string]any{"type": "control_request", "request_id": "perm-1", "request": map[string]any{"subtype": "can_use_tool", "tool_name": "Bash", "input": map[string]any{}}})
			p.emit(map[string]any{"type": "user", "message": map[string]any{"content": []any{map[string]any{"type": "tool_result"}}}})
			p.emit(map[string]any{"type": "assistant", "message": map[string]any{"id": "msg_2", "content": []any{
				map[string]any{"type": "text", "text": "Done."}}}})
			p.emit(map[string]any{"type": "result", "subtype": "success", "result": "Done.", "session_id": "s1", "uuid": "r1",
				"usage": map[string]any{"input_tokens": 3, "output_tokens": 7, "cache_read_input_tokens": 100,
					"cache_creation": map[string]any{"ephemeral_5m_input_tokens": 0, "ephemeral_1h_input_tokens": 20}},
				"modelUsage": map[string]any{"claude-sonnet-5-5": map[string]any{}}})
		case "control_response":
			resp := msg["response"].(map[string]any)
			if resp["request_id"] == "perm-1" {
				p.mu.Lock()
				p.said = resp["response"].(map[string]any)["behavior"].(string)
				p.mu.Unlock()
			}
		}
	}
}

func newTestClaude(t *testing.T, s *spawner) *Claude {
	t.Helper()
	c, err := NewClaude(ClaudeConfig{Binary: "claude", Model: "sonnet", Settings: `{"disableAllHooks":true}`, URL: "http://127.0.0.1:1/api/cli/live/mcp",
		Header: "x-live-token", Token: "live.secret", Spawn: s.spawn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestClaudeRunsATurnWithASpareBehind(t *testing.T) {
	s := &spawner{handle: claudeFake([]string{"mcp__live__computer_snapshot", "mcp__live__task_finish"}, []string{"live"})}
	c := newTestClaude(t, s)
	if err := c.Warm(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c.Payer().Account != "me@example.com · Claude Max" || c.Payer().Provider != "claude" {
		t.Fatalf("%+v", c.Payer())
	}
	args := s.proc(0).args
	for _, want := range []string{"--tools", "--strict-mcp-config", "--setting-sources", "--disable-slash-commands", "--no-session-persistence", "--replay-user-messages"} {
		if !slices.Contains(args, want) {
			t.Fatalf("%s missing in %v", want, args)
		}
	}
	if i := slices.Index(args, "--tools"); args[i+1] != "" {
		t.Fatal("built-in tools are on")
	}
	if strings.Contains(strings.Join(args, " "), "live.secret") {
		t.Fatal("the token is in argv")
	}
	mcp, _ := os.ReadFile(args[slices.Index(args, "--mcp-config")+1])
	if !strings.Contains(string(mcp), "live.secret") || !strings.Contains(string(mcp), `"live"`) {
		t.Fatalf("%s", mcp)
	}
	sink := newRecSink()
	run, err := c.Start(context.Background(), RunSpec{Prompt: "Goal: x"}, sink)
	if err != nil {
		t.Fatal(err)
	}
	e := sink.wait(t)
	if e.err != nil || e.text != "Done." {
		t.Fatalf("%+v", e)
	}
	sink.mu.Lock()
	if sink.steps != 1 || len(sink.calls) != 1 || sink.calls[0].Input != 3 || sink.calls[0].CacheWrite1h != 20 || sink.calls[0].Model != "claude-sonnet-5-5" {
		t.Fatalf("%+v", sink)
	}
	sink.mu.Unlock()
	waitFor(t, "the permission's answer", func() bool { return s.proc(0).answer() != "" })
	if s.proc(0).answer() != "deny" {
		t.Fatalf("a tool outside the live set was let run: %q", s.proc(0).answer())
	}
	// The task took the warm process; a new spare stands behind it.
	waitFor(t, "the spare", func() bool { return s.count() == 2 })
	run.Close()
	waitFor(t, "the task's process ended", func() bool {
		select {
		case <-s.proc(0).done:
			return true
		default:
			return false
		}
	})
}

func TestClaudeRefusesAToolBesidesTheLiveOnes(t *testing.T) {
	s := &spawner{handle: claudeFake([]string{"mcp__live__computer_snapshot", "Bash"}, []string{"live"})}
	c := newTestClaude(t, s)
	sink := newRecSink()
	if _, err := c.Start(context.Background(), RunSpec{Prompt: "x"}, sink); err != nil {
		t.Fatal(err)
	}
	e := sink.wait(t)
	if !isReason(e.err, ReasonUnavailable) || !strings.Contains(e.err.Error(), "Bash") {
		t.Fatalf("%+v", e)
	}
}

func TestClaudeRefusesAnotherMCPServer(t *testing.T) {
	s := &spawner{handle: claudeFake(nil, []string{"live", "github"})}
	c := newTestClaude(t, s)
	if err := c.Warm(context.Background()); !isReason(err, ReasonUnavailable) {
		t.Fatalf("%v", err)
	}
}

func TestClaudeCrashEndsTheTurn(t *testing.T) {
	s := &spawner{}
	s.handle = func(p *fakeProc, msg map[string]any) {
		if msg["type"] == "control_request" {
			claudeFake(nil, []string{"live"})(p, msg)
			return
		}
		if msg["type"] == "user" {
			p.Kill()
		}
	}
	c := newTestClaude(t, s)
	sink := newRecSink()
	if _, err := c.Start(context.Background(), RunSpec{Prompt: "x"}, sink); err != nil {
		t.Fatal(err)
	}
	if e := sink.wait(t); e.err != ErrCrashed {
		t.Fatalf("%+v", e)
	}
}

// codexFake answers like codex app-server: a thread per task, a turn with a tool call, usage and the end.
func codexFake(servers map[string][]string) func(p *fakeProc, msg map[string]any) {
	var mu sync.Mutex
	turns := 0
	return func(p *fakeProc, msg map[string]any) {
		id, method := msg["id"], msg["method"]
		params, _ := msg["params"].(map[string]any)
		reply := func(result any) { p.emit(map[string]any{"id": id, "result": result}) }
		switch method {
		case "initialize":
			reply(map[string]any{})
		case "mcpServerStatus/list":
			var data []any
			for name, tools := range servers {
				ts := map[string]any{}
				for _, t := range tools {
					ts[t] = map[string]any{}
				}
				data = append(data, map[string]any{"name": name, "tools": ts})
			}
			reply(map[string]any{"data": data})
		case "thread/start":
			if params["developerInstructions"] != SystemPrompt || params["ephemeral"] != true || params["sandbox"] != "read-only" {
				p.emit(map[string]any{"id": id, "error": map[string]any{"code": 1, "message": "bad thread"}})
				return
			}
			reply(map[string]any{"thread": map[string]any{"id": "th_1"}})
		case "turn/start":
			mu.Lock()
			turns++
			turn := "tu_" + string(rune('0'+turns))
			mu.Unlock()
			reply(map[string]any{"turn": map[string]any{"id": turn, "status": "inProgress"}})
			p.emit(map[string]any{"method": "turn/started", "params": map[string]any{"threadId": "th_1", "turn": map[string]any{"id": turn}}})
			p.emit(map[string]any{"method": "item/started", "params": map[string]any{"threadId": "th_1", "item": map[string]any{"type": "mcpToolCall", "id": "i1"}}})
			p.emit(map[string]any{"method": "thread/tokenUsage/updated", "params": map[string]any{"threadId": "th_1", "turnId": turn,
				"tokenUsage": map[string]any{"last": map[string]any{"inputTokens": 120, "cachedInputTokens": 100, "outputTokens": 9, "reasoningOutputTokens": 2, "totalTokens": 129}}}})
			text := params["input"].([]any)[0].(map[string]any)["text"].(string)
			if strings.Contains(text, "wait") {
				return // the turn runs until interrupted
			}
			p.emit(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": "th_1", "item": map[string]any{"type": "agentMessage", "id": "i2", "text": "Finished."}}})
			p.emit(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "th_1", "turn": map[string]any{"id": turn, "status": "completed"}}})
		case "turn/steer":
			reply(map[string]any{})
		case "turn/interrupt":
			reply(map[string]any{})
			p.emit(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "th_1", "turn": map[string]any{"id": params["turnId"], "status": "interrupted"}}})
		}
	}
}

func TestCodexRunsAThreadPerTask(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("[mcp_servers.github]\ncommand = \"gh\"\n\n[mcp_servers.\"my srv\"]\nurl = \"http://x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &spawner{handle: codexFake(map[string][]string{"live": LiveToolNames()})}
	c, err := NewCodex(CodexConfig{Home: home, URL: "http://127.0.0.1:1/api/cli/live/mcp", Header: "x-live-token", Token: "live.secret", Spawn: s.spawn})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Warm(context.Background()); err != nil {
		t.Fatal(err)
	}
	args := strings.Join(s.proc(0).args, " ")
	for _, want := range []string{"app-server", "--disable shell_tool", "--disable apps", "--disable plugins", "--disable hooks",
		"--disable view_image", "--disable computer_use", "sandbox_mode=\"read-only\"", "notify=[]", "project_doc_max_bytes=0",
		"mcp_servers.github.enabled=false", `mcp_servers."my srv".enabled=false`, `web_search="disabled"`} {
		if !strings.Contains(args, want) {
			t.Fatalf("%q missing in %s", want, args)
		}
	}
	if strings.Contains(args, "include_apply_patch_tool") || strings.Contains(args, "tools.view_image") || strings.Contains(args, "--disable code_mode_host") {
		t.Fatal("Codex 0.180 needs valid CLI settings and the live MCP tool host")
	}
	if strings.Contains(args, "live.secret") || !slices.Contains(s.proc(0).env, "HARNESSLY_LIVE_TOKEN=live.secret") {
		t.Fatal("the token is not passed in the environment alone")
	}
	sink := newRecSink()
	run, err := c.Start(context.Background(), RunSpec{Prompt: "Goal"}, sink)
	if err != nil {
		t.Fatal(err)
	}
	if e := sink.wait(t); e.err != nil || e.text != "Finished." {
		t.Fatalf("%+v", e)
	}
	sink.mu.Lock()
	if sink.steps != 1 || len(sink.calls) != 1 || sink.calls[0].Input != 20 || sink.calls[0].CacheRead != 100 {
		t.Fatalf("%+v", sink.calls)
	}
	sink.mu.Unlock()
	// An answer starts the next turn of the same thread; a stop interrupts it.
	if err := run.Send("please wait"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if err := run.Interrupt(); err != nil {
		t.Fatal(err)
	}
	if e := sink.wait(t); e.err != nil {
		t.Fatalf("%+v", e)
	}
	run.Close()
	if s.count() != 1 {
		t.Fatal("a second app-server started for the chat")
	}
}

func TestCodexRefusesAToolBesidesTheLiveOnes(t *testing.T) {
	for _, incomplete := range []map[string][]string{{}, {"live": {"computer_snapshot"}}} {
		s := &spawner{handle: codexFake(incomplete)}
		c, _ := NewCodex(CodexConfig{Spawn: s.spawn})
		if err := c.Warm(t.Context()); !isReason(err, ReasonUnavailable) {
			t.Errorf("missing live tools accepted: %v", err)
		}
		c.Close()
	}
	s := &spawner{handle: codexFake(map[string][]string{"live": {"computer_act", "shell"}})}
	c, _ := NewCodex(CodexConfig{Spawn: s.spawn})
	defer c.Close()
	if err := c.Warm(context.Background()); !isReason(err, ReasonUnavailable) {
		t.Fatalf("%v", err)
	}
	s2 := &spawner{handle: codexFake(map[string][]string{"live": {"computer_act"}, "github": {"create_issue"}})}
	c2, _ := NewCodex(CodexConfig{Spawn: s2.spawn})
	defer c2.Close()
	if err := c2.Warm(context.Background()); !isReason(err, ReasonUnavailable) {
		t.Fatalf("%v", err)
	}
}

func TestStepperCallsOneToolPerStep(t *testing.T) {
	var mu sync.Mutex
	var asked [][]StepMessage
	answers := []string{
		`{"tool": "computer_snapshot", "arguments": {}}`,
		"```json\n{\"tool\": \"task_finish\", \"arguments\": {\"outcome\": \"completed\", \"summary\": \"ok\"}}\n```",
	}
	st := &Stepper{Who: Payer{Provider: "antigravity"}, Ask: func(ctx context.Context, system string, msgs []StepMessage) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if !strings.Contains(system, "task_finish") || !strings.Contains(system, "exactly one JSON object") {
			t.Errorf("the protocol is not told")
		}
		asked = append(asked, msgs)
		a := answers[0]
		answers = answers[1:]
		return a, nil
	}}
	if !st.Payer().Slow {
		t.Fatal("not slow")
	}
	var called []string
	sink := newRecSink()
	_, err := st.Start(context.Background(), RunSpec{Prompt: "Goal: x", ToolDefs: LiveToolDefs(), Tools: func(ctx context.Context, name string, args *jsvalue.Object) *jsvalue.Object {
		called = append(called, name)
		if name == "computer_snapshot" {
			return jsvalue.NewObject("content", []any{jsvalue.NewObject("type", "text", "text", "Mail"),
				jsvalue.NewObject("type", "image", "mimeType", "image/png", "data", fakeFrame)})
		}
		return jsvalue.NewObject("content", []any{jsvalue.NewObject("type", "text", "text", "Recorded.")})
	}}, sink)
	if err != nil {
		t.Fatal(err)
	}
	if e := sink.wait(t); e.err != nil {
		t.Fatalf("%+v", e)
	}
	if strings.Join(called, ",") != "computer_snapshot,task_finish" || sink.steps != 2 {
		t.Fatalf("%v %d", called, sink.steps)
	}
	mu.Lock()
	defer mu.Unlock()
	second := asked[1]
	if last := second[len(second)-1]; len(last.Images) != 1 || !strings.Contains(last.Text, "Mail") {
		t.Fatalf("%+v", last)
	}
}
