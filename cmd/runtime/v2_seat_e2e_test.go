//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// seatRig is a runtime of the real binary on a private tmux server, with stand-ins for the terminals of Claude Code and of
// Codex (testdata/fake-*-tui.sh), driven as the page drives it.
type seatRig struct {
	t                  *testing.T
	home, project, dir string
	base, cookie       string
	env                []string
	socket             string
	runtime            *exec.Cmd
	log                *os.File
	client             *http.Client
	ops                int
}

func newSeatRig(t *testing.T) *seatRig {
	t.Helper()
	if testing.Short() {
		t.Skip("builds and runs the runtime")
	}
	tools := map[string]string{}
	for _, tool := range []string{"go", "tmux", "bash", "curl", "sed", "node"} {
		path, err := exec.LookPath(tool)
		if err != nil {
			t.Skip("no " + tool)
		}
		tools[tool] = path
	}
	root, err := os.MkdirTemp("", "hsseat") // a tmux socket path is short: the default temp dir of a test is not
	if err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	r := &seatRig{t: t, home: filepath.Join(root, "h"), dir: root, base: "http://127.0.0.1:" + strconv.Itoa(port),
		socket: "hs-test-seat-" + strconv.Itoa(os.Getpid()), client: &http.Client{Timeout: 20 * time.Second}}
	r.project = filepath.Join(r.home, "project")
	fakes, tmuxDir := filepath.Join(r.home, "bin"), filepath.Join(root, "t")
	for _, d := range []string{fakes, r.project, tmuxDir, filepath.Join(r.home, ".claude"), filepath.Join(r.home, ".codex")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, file := range map[string]string{"claude": "fake-claude-tui.sh", "codex": "fake-codex-tui.sh"} {
		script, err := os.ReadFile(filepath.Join("testdata", file))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(fakes, name), script, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(tools["node"], filepath.Join(fakes, "node")); err != nil {
		t.Fatal(err)
	}
	// The panes' shells are login shells that build their own PATH, where a real agent may come first.
	_ = os.WriteFile(filepath.Join(r.home, ".profile"), []byte("PATH=\"$HOME/bin:$PATH\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(r.home, ".codex", "auth.json"), []byte(`{"tokens":{"access_token":"x","account_id":"acc"}}`), 0o600)
	bin := filepath.Join(root, "runtime")
	buildRuntime(t, tools["go"], bin)
	r.env = []string{
		"HOME=" + r.home, "USER=agent", "LOGNAME=agent", "SHELL=/bin/bash", "LANG=C.UTF-8", "TMUX_TMPDIR=" + tmuxDir,
		"PATH=" + fakes + ":/usr/local/bin:/usr/bin:/bin",
		"RUNTIME_GATE_LISTEN=127.0.0.1:" + strconv.Itoa(port), "RUNTIME_GATE_UPSTREAM=", "AGENT_DATA_DIR=" + filepath.Join(r.home, ".hl"),
		"AGENT_VERSION=9.9.9", "RUNTIME_TMUX_SOCKET=" + r.socket, "RUNTIME_SESSION_PREFIX=hs-", "INIT_PASSWORD=pw-test",
		"RUNTIME_WORKSPACE_DIR=" + r.project, "RUNTIME_FIRST_WORKSPACE_NAME=First", "RUNTIME_GATE_COUNT_SECONDS=3600",
		"RUNTIME_CLAUDE_LAUNCHER=" + filepath.Join(fakes, "claude"),
	}
	if r.log, err = os.Create(filepath.Join(root, "runtime.log")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if r.runtime != nil {
			r.stop()
		}
		if t.Failed() {
			raw, _ := os.ReadFile(r.log.Name())
			t.Logf("runtime log:\n%s", tail(string(raw), 8000))
			for _, name := range r.sessions() {
				t.Logf("pane %s:\n%s", name, strings.TrimSpace(r.pane(name)))
			}
			t.Logf("claude calls:\n%s\ncodex calls:\n%s", cutLines(r.read("claude-calls.log"), 400), cutLines(r.read("codex-calls.log"), 400))
		}
		_ = r.tmux("kill-server").Run()
		time.Sleep(300 * time.Millisecond)
		_ = r.log.Close()
		_ = os.RemoveAll(root)
	})
	r.start(bin)
	return r
}

func cutLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if len(l) > n {
			lines[i] = l[:n/2] + " … " + l[len(l)-n/2:]
		}
	}
	return strings.Join(lines, "\n")
}

func (r *seatRig) read(name string) string {
	raw, _ := os.ReadFile(filepath.Join(r.home, name))
	return string(raw)
}

func (r *seatRig) tmux(args ...string) *exec.Cmd {
	c := exec.Command("tmux", append([]string{"-L", r.socket}, args...)...)
	c.Env = r.env
	return c
}

func (r *seatRig) sessions() []string {
	out, _ := r.tmux("list-sessions", "-F", "#{session_name}").Output()
	return strings.Fields(string(out))
}

// agents are the terminals an agent runs in now.
func (r *seatRig) agents() []string {
	out, _ := r.tmux("list-panes", "-a", "-F", "#{session_name} #{pane_current_command}").Output()
	var up []string
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if _, cmd, _ := strings.Cut(l, " "); cmd == "claude" || cmd == "codex" || cmd == "node" {
			up = append(up, l)
		}
	}
	return up
}

func (r *seatRig) pane(session string) string {
	out, _ := r.tmux("capture-pane", "-p", "-t", session).Output()
	return string(out)
}

// start runs the runtime and signs in.
func (r *seatRig) start(bin string) {
	r.t.Helper()
	c := exec.Command(bin)
	c.Env, c.Stdout, c.Stderr = r.env, r.log, r.log
	// Own process group, and killed with the test binary: nothing the runtime started outlives the test.
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	if err := c.Start(); err != nil {
		r.t.Fatal(err)
	}
	r.runtime = c
	r.wait("the runtime", 40*time.Second, func() bool { return r.call("GET", "/api/v2/hello", nil, nil) != 0 })
	if code := r.call("POST", "/api/auth/login", map[string]string{"password": "pw-test"}, nil); code != 200 {
		r.t.Fatalf("sign in: %d", code)
	}
}

func (r *seatRig) stop() {
	pgid := r.runtime.Process.Pid
	_ = r.runtime.Process.Signal(syscall.SIGTERM)
	done := make(chan struct{})
	go func() { _ = r.runtime.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		_ = r.runtime.Process.Kill()
		<-done
	}
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
	r.runtime = nil
}

func (r *seatRig) wait(what string, limit time.Duration, ok func() bool) {
	r.t.Helper()
	for deadline := time.Now().Add(limit); !ok(); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			r.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func (r *seatRig) call(method, path string, body, out any) int {
	var in io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		in = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, r.base+path, in)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(wire.DeviceHeader, "dev-seat")
	if r.cookie != "" {
		req.Header.Set("Cookie", r.cookie)
	}
	res, err := r.client.Do(req)
	if err != nil {
		return 0
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if out != nil {
		_ = json.Unmarshal(raw, out)
	}
	for _, c := range res.Header.Values("Set-Cookie") {
		if strings.HasPrefix(c, "session-token=") {
			r.cookie, _, _ = strings.Cut(c, ";")
		}
	}
	return res.StatusCode
}

func (r *seatRig) do(op wire.Op, body any) wire.CmdResult {
	r.t.Helper()
	var res wire.CmdResult
	if code := r.call("POST", "/api/v2/cmd/"+string(op), body, &res); code != 200 {
		r.t.Fatalf("%s: %d", op, code)
	}
	return res
}

func (r *seatRig) op() string { r.ops++; return "op-" + strconv.Itoa(r.ops) }

// record is the conversation as a page that opens now sees it.
func (r *seatRig) record(id string) wire.Conversation {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(r.base, "http")+"/api/v2/socket?caps="+string(wire.CapModelSwitch)+","+string(wire.CapModelTransfer),
		&websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {r.cookie}}})
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = ws.CloseNow() }()
	ws.SetReadLimit(4 << 20)
	for _, f := range []any{wire.HelloFrame{Proto: 2, Device: "dev-seat", App: "e2e"}, wire.SubFrame{Ch: wire.ChannelConvs}} {
		raw, _ := json.Marshal(f)
		if err := ws.Write(ctx, websocket.MessageText, raw); err != nil {
			r.t.Fatal(err)
		}
	}
	for {
		_, raw, err := ws.Read(ctx)
		if err != nil {
			r.t.Fatal(err)
		}
		f, err := wire.DecodeServerFrame(raw)
		if err != nil {
			r.t.Fatalf("a frame out of contract: %v: %s", err, raw)
		}
		if snap, ok := f.(wire.SnapshotFrame); ok && snap.Convs != nil {
			i := slices.IndexFunc(snap.Convs.Conversations, func(c wire.Conversation) bool { return c.ID == id })
			if i < 0 {
				r.t.Fatalf("no conversation %s", id)
			}
			return snap.Convs.Conversations[i]
		}
	}
}

// talk is what the chat shows, one line a message: who wrote it and its text, a message of the runtime by its tag.
func (r *seatRig) talk(id string) []string {
	r.t.Helper()
	var page wire.TurnsPage
	if code := r.call("GET", "/api/v2/conversations/"+id+"/turns", nil, &page); code != 200 {
		r.t.Fatalf("turns: %d", code)
	}
	by := map[string]string{}
	for _, t := range page.Turns {
		by[t.ID] = string(t.Author.Provider)
	}
	var out []string
	for _, e := range page.Entries {
		who := ""
		if e.TurnID != nil {
			who = by[*e.TurnID]
		}
		switch e.T {
		case wire.EntryUser:
			text := e.Text
			if strings.HasPrefix(text, "<") {
				text, _, _ = strings.Cut(strings.TrimPrefix(text, "<"), " ")
				text = "[" + text + "]"
			}
			out = append(out, "person: "+text)
		case wire.EntrySay:
			out = append(out, who+": "+e.MD)
		}
	}
	return out
}

func (r *seatRig) create(p wire.Provider, model, first string) string {
	r.t.Helper()
	op := r.op()
	res := r.do(wire.OpConversationCreate, wire.ConversationCreateCmd{OpID: op, Provider: p, Cwd: r.project, Model: &wire.Model{ID: model},
		First: &wire.FirstMessage{ClientID: op, Text: first, AttachmentIDs: []string{}}})
	if res.R != wire.ResultAccepted || res.ID == nil {
		r.t.Fatalf("create: %+v", res)
	}
	return *res.ID
}

func (r *seatRig) send(id, text string) {
	r.t.Helper()
	op := r.op()
	if res := r.do(wire.OpSend, wire.SendCmd{OpID: op, ClientID: op, ConversationID: id, Text: text, AttachmentIDs: []string{},
		Mode: wire.ModeQueue, Kind: wire.KindPrompt}); res.R != wire.ResultQueued && res.R != wire.ResultAccepted {
		r.t.Fatalf("send %q: %+v", text, res)
	}
}

func (r *seatRig) pick(id string, m wire.ModelCmd) {
	r.t.Helper()
	m.OpID, m.ID = r.op(), id
	if res := r.do(wire.OpModel, m); res.R != wire.ResultAccepted && res.R != wire.ResultQueued {
		r.t.Fatalf("model %+v: %+v", m, res)
	}
}

// says waits until the chat shows the answer at its end, with the agent at rest.
func (r *seatRig) says(id, answer string) {
	r.t.Helper()
	var got []string
	var rec wire.Conversation
	for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		got, rec = r.talk(id), r.record(id)
		if len(got) > 0 && got[len(got)-1] == answer && rec.State.K == wire.StateReady {
			return
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("timed out waiting for «%s»; the chat is %s on %s (%+v) and shows:\n%s", answer, rec.State.K, rec.Provider, rec.PendingModel, strings.Join(got, "\n"))
		}
	}
}

// codexModel is the model this machine offers Codex with, once it has looked at its agents.
func (r *seatRig) codexModel() string {
	r.t.Helper()
	model := ""
	r.wait("Codex among the machine's agents", 40*time.Second, func() bool {
		var machines []wire.Machine
		r.call("GET", "/api/v2/machines", nil, &machines)
		for _, m := range machines {
			for _, a := range m.Agents {
				if a.Provider == wire.ProviderCodex && a.Status == wire.InstallReady && len(a.Models) > 0 {
					model = a.Models[0].ID
				}
			}
		}
		return model != ""
	})
	return model
}

// One chat goes from Claude Code to Codex and back, on the real binary, tmux and hooks: every message is answered once, by
// the agent chosen for it; the agent the chat comes back to goes on in its own session; the terminals of the agents it left
// are gone; the runtime that starts again has the same chat; and a chat whose agent was stopped, or is in the middle of a
// turn, goes to another all the same.
func TestAChatGoesBetweenAgentsEndToEnd(t *testing.T) {
	r := newSeatRig(t)
	gpt := r.codexModel()
	id := r.create(wire.ProviderClaude, "sonnet", "Первый вопрос")
	r.says(id, "claude: done: Первый вопрос")
	claude := r.record(id)

	r.pick(id, wire.ModelCmd{Model: gpt, Provider: wire.ProviderCodex})
	r.wait("Codex", 60*time.Second, func() bool {
		c := r.record(id)
		return c.Provider == wire.ProviderCodex && c.PendingModel == nil && c.State.K == wire.StateReady
	})
	if up := r.agents(); len(up) != 1 || strings.HasSuffix(up[0], " claude") {
		t.Fatalf("the agents after the move, want only Codex: %v", up)
	}
	first := strings.SplitN(r.read("codex-calls.log"), "\n", 2)[0]
	if !strings.Contains(first, "<handoff ") || !strings.Contains(first, "/handoffs/") {
		t.Fatalf("Codex was not told what was said before it: %s", cutLines(first, 1200))
	}
	r.send(id, "Второй вопрос")
	r.says(id, "codex: codex: Второй вопрос")
	codex := r.record(id)
	if len(codex.ModelLog) != 1 || codex.ModelLog[0].ToProvider != wire.ProviderCodex || codex.ModelLog[0].Refused != nil {
		t.Fatalf("the log of the moves: %+v", codex.ModelLog)
	}

	// Back, with the next message sent before Claude is there.
	r.pick(id, wire.ModelCmd{Model: "sonnet", Provider: wire.ProviderClaude})
	r.send(id, "Третий вопрос")
	r.says(id, "claude: done: Третий вопрос")
	back := r.record(id)
	if back.AgentSessionID != claude.AgentSessionID || back.TranscriptPath != claude.TranscriptPath {
		t.Fatalf("Claude did not go on in its own session: %s, then %s", claude.AgentSessionID, back.AgentSessionID)
	}
	if calls := strings.TrimSpace(r.read("claude-calls.log")); !strings.Contains(calls[strings.LastIndex(calls, "\n")+1:], "--resume "+claude.AgentSessionID) {
		t.Fatalf("Claude was not resumed: %s", cutLines(calls, 600))
	}
	talk := r.talk(id)
	for _, q := range []string{"Первый вопрос", "Второй вопрос", "Третий вопрос"} {
		if n := len(slices.DeleteFunc(slices.Clone(talk), func(l string) bool { return l != "person: "+q })); n != 1 {
			t.Fatalf("«%s» is in the chat %d times:\n%s", q, n, strings.Join(talk, "\n"))
		}
	}

	// A runtime that starts again has the same chat, and goes on with it.
	r.stop()
	r.start(filepath.Join(r.dir, "runtime"))
	r.wait("the chat", 30*time.Second, func() bool { return r.record(id).State.K == wire.StateReady })
	if got := r.talk(id); !slices.Equal(got, talk) {
		t.Fatalf("after a restart:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(talk, "\n"))
	}

	// A stopped agent: the chat goes to Codex without waking it, into the session Codex has here.
	if res := r.do(wire.OpTerminalStop, wire.TerminalStopCmd{OpID: r.op(), ID: id}); res.R != wire.ResultAccepted {
		t.Fatalf("stop: %+v", res)
	}
	r.wait("the stop", 20*time.Second, func() bool { return len(r.agents()) == 0 })
	starts := strings.Count(r.read("claude-calls.log"), "\n")
	r.pick(id, wire.ModelCmd{Model: gpt, Provider: wire.ProviderCodex, Carry: wire.CarryLink})
	r.send(id, "Четвёртый slow вопрос")
	r.wait("the slow turn", 60*time.Second, func() bool {
		c := r.record(id)
		return c.Provider == wire.ProviderCodex && c.State.K == wire.StateWorking && c.AgentSessionID == codex.AgentSessionID &&
			slices.Contains(r.talk(id), "person: Четвёртый slow вопрос")
	})
	if n := strings.Count(r.read("claude-calls.log"), "\n"); n != starts {
		t.Fatalf("the stopped Claude was started for the move (%d starts, then %d)", starts, n)
	}

	// Now: the running turn is interrupted, and nothing is lost.
	r.pick(id, wire.ModelCmd{Model: "sonnet", Provider: wire.ProviderClaude, Now: true})
	r.send(id, "Пятый вопрос")
	r.says(id, "claude: done: Пятый вопрос")
	if up := r.agents(); len(up) != 1 || !strings.HasSuffix(up[0], " claude") {
		t.Fatalf("the agents at the end, want only Claude: %v", up)
	}

	// What an agent that takes the chat over by a link reads of it, from its own terminal: all of it, part by part.
	whole := r.readAsAgent(id, 3)
	at := 0
	for _, want := range []string{"[person] Первый вопрос", "[agent] done: Первый вопрос", "[person] Второй вопрос", "[agent] codex: Второй вопрос",
		"[person] Третий вопрос", "[agent] done: Третий вопрос", "[person] Четвёртый slow вопрос", "[person] Пятый вопрос", "[agent] done: Пятый вопрос"} {
		i := strings.Index(whole[at:], want)
		if i < 0 || strings.Count(whole, want) != 1 {
			t.Fatalf("no «%s» once, in its place, in what the agent reads:\n%s", want, whole)
		}
		at += i
	}
	if strings.Contains(whole, "[person] <handoff ") || !strings.Contains(whole, "[the chat went to another agent here]") {
		t.Fatalf("the words of the moves:\n%s", whole)
	}
}

// readAsAgent reads the chat whole with `harnessly chat read` run in the chat's own terminal, n entries a call.
func (r *seatRig) readAsAgent(id string, n int) (whole string) {
	r.t.Helper()
	session, before := r.record(id).Session, ""
	for range 100 {
		raw, _ := json.Marshal(map[string]any{"session": session, "id": id, "before": before, "limit": n})
		req, _ := http.NewRequest("POST", r.base+"/api/cli/chat/read", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-cli-token", strings.TrimSpace(r.read(".hl/cli-token")))
		res, err := r.client.Do(req)
		if err != nil {
			r.t.Fatal(err)
		}
		var out struct{ Text, Detail string }
		err = json.NewDecoder(res.Body).Decode(&out)
		_ = res.Body.Close()
		if res.StatusCode != 200 || err != nil {
			r.t.Fatalf("chat read: %d %v %s", res.StatusCode, err, out.Detail)
		}
		whole = out.Text + whole
		_, older, ok := strings.Cut(out.Text, "\nolder: ")
		if !ok {
			return whole
		}
		before, _, _ = strings.Cut(older, " ")
	}
	r.t.Fatal("the reading never came to the start of the chat")
	return ""
}
