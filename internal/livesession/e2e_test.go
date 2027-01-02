package livesession

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/mcpserver"
)

// The live session end to end: the manager and a real warm model on one side, the desktop's own device channel,
// contract, executor and Cua Driver on the other, an X11 app under it. Only the hub is left out: its translation of a
// call (approval_id into _meta, refusal codes) is repeated here with hubproto. What a task did is judged by the file
// on disk, never by the model's words. It runs only when asked, uses the machine's Claude (or LIVE_E2E_CODEX binary), and needs X11:
//
//	LIVE_E2E_DESKTOP=../harnessly-desktop LIVE_E2E_RUNS=5 xvfb-run -a dbus-run-session -- go test ./internal/livesession -run TestE2E -v -timeout 20m
//
// LIVE_E2E_MODEL (sonnet), LIVE_E2E_EFFORT (low), LIVE_E2E_CLAUDE (claude), BRIDGE_LATENCY_MS (0) and LIVE_E2E_OUT (a file for the numbers, JSON lines) are optional.

type bridge struct {
	in      io.Writer
	mu      sync.Mutex
	next    int
	waiting map[int]chan json.RawMessage
	machine string
	conv    string
	tools   []*jsvalue.Object
	asked   chan struct{}
	calls   []e2eCall
}

type e2eCall struct {
	tool       string
	start, end time.Time
	code       string
}

func startBridge(t *testing.T, desktop string) *bridge {
	t.Helper()
	cmd := exec.Command("node", filepath.Join(desktop, "tools", "computer-bridge.cjs"))
	cmd.Env = append(os.Environ(), "BRIDGE_DATA="+t.TempDir())
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	b := &bridge{in: stdin, waiting: map[int]chan json.RawMessage{}, asked: make(chan struct{}, 8), next: 100}
	ready := make(chan bool, 1)
	go func() {
		lines := bufio.NewScanner(stdout)
		lines.Buffer(nil, 32<<20)
		for lines.Scan() {
			var f struct {
				Ready        bool            `json:"ready"`
				Machine      string          `json:"machine"`
				Conversation string          `json:"conversation"`
				Tools        json.RawMessage `json:"tools"`
				MS           int             `json:"ms"`
				Asked        json.RawMessage `json:"asked"`
				ID           int             `json:"id"`
				Result       json.RawMessage `json:"result"`
			}
			if json.Unmarshal(lines.Bytes(), &f) != nil {
				continue
			}
			switch {
			case f.Ready:
				b.machine, b.conv, b.tools = f.Machine, f.Conversation, parseDefs(f.Tools)
				t.Logf("the device is ready in %d ms", f.MS)
				ready <- true
			case f.Asked != nil:
				b.asked <- struct{}{}
			default:
				b.mu.Lock()
				ch := b.waiting[f.ID]
				delete(b.waiting, f.ID)
				b.mu.Unlock()
				if ch != nil {
					ch <- append(json.RawMessage(nil), f.Result...)
				}
			}
		}
		close(ready)
	}()
	t.Cleanup(func() {
		stdin.Close()
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
		}
	})
	select {
	case ok := <-ready:
		if !ok {
			t.Fatal("the bridge did not start")
		}
	case <-time.After(60 * time.Second):
		t.Fatal("the bridge is not ready in a minute")
	}
	return b
}

func (b *bridge) write(v any) {
	raw, _ := json.Marshal(v)
	b.mu.Lock()
	defer b.mu.Unlock()
	_, _ = b.in.Write(append(raw, '\n'))
}

// call is the hub's and cmd/runtime's part of a device call (hub/devices callMCP, desktop_devices.go).
func (b *bridge) call(ctx context.Context, device, conv, tool string, args *jsvalue.Object) *jsvalue.Object {
	start := time.Now()
	code := ""
	defer func() {
		b.mu.Lock()
		b.calls = append(b.calls, e2eCall{tool, start, time.Now(), code})
		b.mu.Unlock()
	}()
	deadline := start.Add(58 * time.Second).UnixMilli()
	raw, approval := hubproto.ComputerApprovalID(json.RawMessage(jsvalue.Stringify(args, "")))
	b.mu.Lock()
	b.next++
	id := b.next
	ch := make(chan json.RawMessage, 1)
	b.waiting[id] = ch
	b.mu.Unlock()
	b.write(map[string]any{"id": id, "op": "device.mcp", "message": map[string]any{"jsonrpc": "2.0", "id": "c-" + strconv.Itoa(id),
		"method": "tools/call", "params": hubproto.DeviceMCPCall{Name: tool, Arguments: raw, Meta: hubproto.DeviceMCPMeta{
			DeadlineUnixMS: deadline, IdempotencyKey: fmt.Sprintf("%d:%d", deadline, id), Conversation: conv, MachineID: b.machine, ApprovalID: approval}}}})
	select {
	case <-ctx.Done():
		code = "gone"
		return failure(hubproto.DeviceOutcomeUnknown, "the call ended")
	case answer := <-ch:
		v, err := jsvalue.Parse(answer)
		if err != nil {
			code = hubproto.DeviceOutcomeUnknown
			return failure(code, "a bad answer")
		}
		o := v.(*jsvalue.Object)
		if e := o.Object("error"); e != nil {
			code = hubproto.DeviceOutcomeUnknown
			data := e.Object("data")
			if data != nil && data.String("code") != "" {
				code = data.String("code")
			}
			out := failure(code, e.String("message"))
			if data != nil && data.Has("permissionRequest") {
				out.Object("structuredContent").Set("permissionRequest", data.Object("permissionRequest"))
			}
			return out
		}
		return o.Object("result")
	}
}

func (b *bridge) taken() []e2eCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.calls
	b.calls = nil
	return out
}

type e2e struct {
	*bridge
	m    *Manager
	mu   sync.Mutex
	hits []time.Time // tools/call requests of the session, device's and the task's own
	warm time.Duration
}

func newE2E(t *testing.T) *e2e {
	desktop := os.Getenv("LIVE_E2E_DESKTOP")
	if desktop == "" {
		t.Skip("LIVE_E2E_DESKTOP: a checkout of harnessly-desktop with build/cua")
	}
	s := &e2e{bridge: startBridge(t, desktop)}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/cli/live/mcp", func(w http.ResponseWriter, r *http.Request) {
		conv, ok := s.m.ConvOf(r.Header.Get("x-live-token"))
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		payload, err := jsvalue.Parse(raw)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if o, ok := payload.(*jsvalue.Object); ok && o.String("method") == "tools/call" {
			s.mu.Lock()
			s.hits = append(s.hits, time.Now())
			s.mu.Unlock()
		}
		srv := &mcpserver.Server{Name: ServerName, Sets: []mcpserver.Toolset{LiveTools{M: s.m, Conv: conv}}}
		status, body := srv.Handle(r.Context(), payload)
		if o, ok := payload.(*jsvalue.Object); ok {
			t.Logf("live MCP %s status=%d bytes=%d", o.String("method"), status, len(body))
		}
		if body != nil {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(status)
		_, _ = w.Write(body)
	})
	web := httptest.NewServer(mux)
	t.Cleanup(web.Close)
	model := os.Getenv("LIVE_E2E_MODEL")
	if model == "" {
		model = "sonnet"
	}
	binary := os.Getenv("LIVE_E2E_CLAUDE")
	if binary == "" {
		binary = "claude"
	}
	effort := os.Getenv("LIVE_E2E_EFFORT")
	if effort == "" {
		effort = "low"
	}
	names := make([]string, 0, len(s.tools))
	for _, d := range s.tools {
		names = append(names, d.String("name"))
	}
	s.m = New(Config{
		Devices: func(context.Context) ([]hubproto.DeviceInfo, string) {
			return []hubproto.DeviceInfo{{ID: "dv_e2e", OS: "linux", Online: true, Tools: names}}, ""
		},
		CallDevice: s.bridge.call,
		NewEngine: func(_, token string) (Engine, error) {
			if bin := os.Getenv("LIVE_E2E_CODEX"); bin != "" {
				home := os.Getenv("CODEX_HOME")
				if home == "" {
					user, err := os.UserHomeDir()
					if err != nil {
						return nil, err
					}
					home = filepath.Join(user, ".codex")
				}
				return NewCodex(CodexConfig{Binary: bin, Model: os.Getenv("LIVE_E2E_MODEL"), Home: home, Env: os.Environ(),
					URL: web.URL + "/api/cli/live/mcp", Header: "x-live-token", Token: token})
			}
			return NewClaude(ClaudeConfig{Binary: binary, Model: model, Effort: effort, Env: os.Environ(), URL: web.URL + "/api/cli/live/mcp",
				Header: "x-live-token", Token: token})
		},
	})
	t.Cleanup(s.m.Close)
	start := time.Now()
	s.m.Warm(s.conv)
	s.m.mu.Lock()
	c := s.m.chats[s.conv]
	s.m.mu.Unlock()
	<-c.ready
	if c.err != nil {
		t.Fatal(c.err)
	}
	s.warm = time.Since(start)
	t.Logf("the session is warm in %d ms", s.warm.Milliseconds())
	return s
}

func (s *e2e) wait(t *testing.T, id string, until func(Task) bool) Task {
	t.Helper()
	end := time.Now().Add(3 * time.Minute)
	for {
		task, err := s.m.Status(t.Context(), s.conv, id, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if until(task) {
			return task
		}
		if time.Now().After(end) {
			t.Fatalf("the task is %s after 3 minutes: %+v", task.State, task.Entries)
		}
	}
}

func ended(task Task) bool { return task.done() }

// The current executor inspects accessibility on every lane. Mousepad supplies
// real GTK controls over AT-SPI. Keep xedit for older, explicitly selected stands.
func fixtureEditor(t *testing.T, name, text string) (string, *exec.Cmd, string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	var cmd *exec.Cmd
	editor := os.Getenv("LIVE_E2E_EDITOR")
	switch editor {
	case "mousepad", "":
		editor = "mousepad"
		if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
			t.Fatal("run the GTK fixture in xvfb-run -a dbus-run-session")
		}
		cmd = exec.Command(editor, "--disable-server", file)
		dir := t.TempDir()
		cmd.Env = append(os.Environ(), "HOME="+dir, "XDG_CONFIG_HOME="+dir+"/config", "XDG_DATA_HOME="+dir+"/data",
			"XDG_CACHE_HOME="+dir+"/cache", "XDG_STATE_HOME="+dir+"/state", "GSETTINGS_BACKEND=memory", "GDK_BACKEND=x11", "NO_AT_BRIDGE=0")
	case "xedit":
		cmd = exec.Command(editor, file)
	default:
		t.Fatal("LIVE_E2E_EDITOR must be mousepad or xedit")
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	time.Sleep(1200 * time.Millisecond)
	return file, cmd, editor
}

func median(ds []time.Duration) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	ds = slices.Clone(ds)
	slices.Sort(ds)
	return ds[len(ds)/2]
}

// numbers of a task: when the first tool call and the first action came, the model's share of a cycle (from the answer
// of a device call to the next call), the device's share, and the whole task.
type e2eNumbers struct {
	Kind        string   `json:"kind"`
	OK          bool     `json:"ok"`
	State       string   `json:"state"`
	Reason      string   `json:"reason,omitempty"`
	WarmMS      int64    `json:"warmMs"`
	FirstCallMS int64    `json:"firstCallMs"`
	FirstActMS  int64    `json:"firstActMs"`
	ModelMS     int64    `json:"modelMs"`
	DeviceMS    int64    `json:"deviceMs"`
	TotalMS     int64    `json:"totalMs"`
	Steps       int      `json:"steps"`
	Calls       []string `json:"calls"`
	Tokens      Usage    `json:"tokens"`
	Summary     string   `json:"summary,omitempty"`
}

func (s *e2e) numbers(t *testing.T, kind string, ok bool, task Task) e2eNumbers {
	calls := s.taken()
	started := time.UnixMilli(task.Started)
	n := e2eNumbers{Kind: kind, OK: ok, State: task.State, Reason: task.Reason, WarmMS: s.warm.Milliseconds(),
		TotalMS: task.Ended - task.Started, Steps: task.Steps, Tokens: task.Usage, Summary: clip(task.Summary, 200)}
	var model, device []time.Duration
	for i, c := range calls {
		line := fmt.Sprintf("+%d %s %dms", c.start.Sub(started).Milliseconds(), c.tool, c.end.Sub(c.start).Milliseconds())
		if c.code != "" {
			line += " " + c.code
		}
		n.Calls = append(n.Calls, line)
		device = append(device, c.end.Sub(c.start))
		if i == 0 {
			n.FirstCallMS = c.start.Sub(started).Milliseconds()
		} else {
			model = append(model, c.start.Sub(calls[i-1].end))
		}
		if n.FirstActMS == 0 && c.tool == "computer_act" {
			n.FirstActMS = c.start.Sub(started).Milliseconds()
		}
	}
	n.ModelMS, n.DeviceMS = median(model).Milliseconds(), median(device).Milliseconds()
	raw, _ := json.Marshal(n)
	t.Logf("%s", raw)
	if out := os.Getenv("LIVE_E2E_OUT"); out != "" {
		if f, err := os.OpenFile(out, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			_, _ = f.Write(append(raw, '\n'))
			f.Close()
		}
	}
	return n
}

// Every device tool the session is offered is one the desktop advertises, with arguments it takes.
func TestE2EContract(t *testing.T) {
	// The schema belongs to the device. Discover it even on a runner without a model login.
	desktop := os.Getenv("LIVE_E2E_DESKTOP")
	if desktop == "" {
		t.Skip("LIVE_E2E_DESKTOP: a checkout of harnessly-desktop with build/cua")
	}
	s := startBridge(t, desktop)
	device := map[string]*jsvalue.Object{}
	for _, d := range s.tools {
		device[d.String("name")] = d
	}
	for _, d := range liveCatalog {
		name := d.String("name")
		if !deviceTools[name] {
			continue
		}
		theirs := device[name]
		if theirs == nil {
			t.Fatalf("the desktop has no %s", name)
		}
		mine, take := d.Object("inputSchema").Object("properties"), theirs.Object("inputSchema").Object("properties")
		for _, k := range mine.Keys() {
			a, _ := mine.Get(k)
			b, ok := take.Get(k)
			if !ok || string(jsvalue.Stringify(a, "")) != string(jsvalue.Stringify(b, "")) {
				t.Errorf("%s.%s: offered %s, the desktop takes %s", name, k, jsvalue.Stringify(a, ""), jsvalue.Stringify(b, ""))
			}
		}
	}
}

func TestE2ESave(t *testing.T) {
	s := newE2E(t)
	runs, _ := strconv.Atoi(os.Getenv("LIVE_E2E_RUNS"))
	runs = max(runs, 1)
	good := 0
	var totals []time.Duration
	for i := range runs {
		word := fmt.Sprintf("hello %d", i+1)
		file, app, editor := fixtureEditor(t, fmt.Sprintf("note%d.txt", i+1), "")
		s.taken()
		task, err := s.m.Submit(t.Context(), s.conv, "В "+editor+" напечатай "+word+" и сохрани файл.", "", editor)
		if err != nil {
			t.Fatal(err)
		}
		task = s.wait(t, task.ID, ended)
		saved, _ := os.ReadFile(file)
		ok := strings.TrimSpace(string(saved)) == word
		if ok {
			good++
		}
		n := s.numbers(t, "save", ok, task)
		totals = append(totals, time.Duration(n.TotalMS)*time.Millisecond)
		if !ok {
			t.Errorf("run %d: the file holds %q; %s", i+1, saved, task.Summary)
		}
		_ = app.Process.Kill()
		time.Sleep(300 * time.Millisecond)
	}
	t.Logf("saved %d of %d, median %d ms", good, runs, median(totals).Milliseconds())
}

// A stop in the middle: nothing more is typed after it, and the session takes the next task.
func TestE2EStop(t *testing.T) {
	s := newE2E(t)
	file, _, editor := fixtureEditor(t, "long.txt", "")
	task, err := s.m.Submit(t.Context(), s.conv, "В "+editor+" напечатай числа словами от одного до сорока, каждое отдельным вызовом computer_act с новой строки, и только потом сохрани файл.", "", editor)
	if err != nil {
		t.Fatal(err)
	}
	s.wait(t, task.ID, func(t Task) bool {
		n := 0
		for _, e := range t.Entries {
			if e.Kind == EntryBatch {
				n++
			}
		}
		return n >= 2 || t.done()
	})
	asked := time.Now()
	stopped, err := s.m.Stop(t.Context(), s.conv, task.ID, "the test")
	if err != nil {
		t.Fatal(err)
	}
	took := time.Since(asked)
	calls := len(s.taken())
	time.Sleep(3 * time.Second)
	late := s.taken()
	saved, _ := os.ReadFile(file)
	t.Logf("stopped in %d ms after %d calls: %s (%s)", took.Milliseconds(), calls, stopped.State, stopped.Reason)
	if stopped.State != StateStopped || stopped.Reason != ReasonCancelled || len(late) > 0 || len(saved) > 0 {
		t.Fatalf("after the stop: %s (%s), %d late calls, the file holds %q", stopped.State, stopped.Reason, len(late), saved)
	}
	next, err := s.m.Submit(t.Context(), s.conv, "Посмотри на окно "+editor+" и сразу заверши задачу.", "", editor)
	if err != nil {
		t.Fatal("the next task: ", err)
	}
	if next = s.wait(t, next.ID, ended); next.State != StateCompleted {
		t.Fatalf("the next task: %s (%s)", next.State, next.Reason)
	}
}

// A question goes to the chat's agent as needs_input, and the same session goes on with computer_task_reply.
func TestE2EAsk(t *testing.T) {
	s := newE2E(t)
	file, _, editor := fixtureEditor(t, "answer.txt", "")
	chat := ChatTools{M: s.m, Conv: s.conv}
	out := chat.Call(t.Context(), "computer_task", jsvalue.NewObject("app", editor,
		"text", "В "+editor+" напечатай любимый цвет человека одним словом и сохрани файл. Цвет знает только сам человек: спроси его."))
	id := out.Object("structuredContent").String("taskId")
	task := s.wait(t, id, func(t Task) bool { return t.done() || t.State == StateNeedsInput })
	if task.State != StateNeedsInput || task.Question == "" {
		t.Fatalf("%s (%s) %s", task.State, task.Reason, task.Summary)
	}
	t.Logf("asked: %s", task.Question)
	if out = chat.Call(t.Context(), "computer_task_reply", jsvalue.NewObject("taskId", id, "answer", "зелёный, напечатай латиницей: green")); resultText(out) == "" {
		t.Fatal("no answer to the reply")
	}
	task = s.wait(t, id, ended)
	saved, _ := os.ReadFile(file)
	ok := strings.TrimSpace(string(saved)) == "green"
	s.numbers(t, "ask", ok, task)
	if !ok {
		t.Fatalf("the file holds %q; %s", saved, task.Summary)
	}
}
