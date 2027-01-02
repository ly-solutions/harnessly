package convo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/handoff"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// world is a machine with the three agent CLIs on it. Each start runs a CLI in a tmux session of its own, which keeps a
// transcript in its own format and place, takes messages the way it does in life (typed, over its channel, with the
// launch) and goes on in the same file when it is started on a session it kept. The chat in it is moved from one agent
// to another, and after every turn of the clock the world checks what must hold at any moment.
type world struct {
	*rig
	home  string
	files *handoff.ArtifactStore
	log   *fakeLog
	terms *worldTerms
	seats *worldSeats
	// clis are the agents ever started, oldest first; starts what was asked of the launcher; due the starts it has not
	// come to yet.
	clis   []*cli
	starts []LaunchRequest
	due    []LaunchRequest
	// goes says how the next starts of a seat go ("" as they should); lost are the native sessions that do not open.
	goes map[string]string
	lost map[string]bool
	// said is everything of the chat in its order, as the page must show it; wrote what the agents put down, as they did.
	said  []string
	wrote []written
	op    int
	stop  bool // the launcher does nothing: a start hangs
	// later is what the CLIs tell the runtime a moment after it asked them for something.
	later []func()
	// ended are the tmux sessions that are gone.
	ended map[string]bool
	// writes counts how often the chat was written down; the runtime dies right after the write dieAt (0: it does not),
	// down is true from then until the machine starts it again, died says it happened.
	writes, dieAt int
	down, died    bool
}

const (
	startRefused = "refused" // the launcher does not take it
	startExits   = "exits"   // the CLI ends at once
	startNoCli   = "no-cli"  // it is not installed
	startSilent  = "silent"  // the terminal is there, the agent never shows its prompt
	startSignIn  = "sign-in" // it stands at its sign-in
)

type written struct {
	by   *cli
	text string
}

// cli is one running agent.
type cli struct {
	w        *world
	provider wire.Provider
	model    wire.Model
	tmux     string
	session  string
	path     string
	pane     *fakePane
	alive    bool
	busy     bool
	resumed  bool
	deaf     bool // it takes a message and writes nothing of it down
	void     bool // its start was given up: what it was given and wrote is no part of the chat
	got      []string
	typed    string
}

func seatOf(p wire.Provider, profile string) string {
	if profile == "" {
		return string(p)
	}
	return string(p) + "/" + profile
}

func newWorld(t *testing.T) *world {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	w := &world{rig: newRig(t), home: home, log: &fakeLog{}, goes: map[string]string{}, lost: map[string]bool{}, ended: map[string]bool{}}
	w.terms = &worldTerms{w: w}
	w.seats = &worldSeats{fakeProfiles: fakeProfiles{via: wire.ProviderClaude, configured: true}, refuse: map[string]wire.RefuseCode{}}
	store, err := handoff.NewArtifactStore(w.dir)
	if err != nil {
		t.Fatal(err)
	}
	w.files = store
	w.deps = func(d *Deps) {
		d.Handoffs, d.Terminals, d.Launcher, d.Log, d.Input, d.Profiles = store, w.terms, worldLauncher{w}, w.log, worldInput{w}, w.seats
		d.Models = func(p wire.Provider) []wire.AgentModel {
			switch p {
			case wire.ProviderCodex:
				return []wire.AgentModel{{ID: "gpt-6.1-sol", Efforts: []wire.Effort{wire.EffortLow, wire.EffortHigh}}, {ID: "gpt-6-astra"}}
			case wire.ProviderAntigravity:
				return []wire.AgentModel{{ID: "gemini-3-pro"}}
			}
			return []wire.AgentModel{{ID: "opus", Efforts: wire.Efforts}, {ID: "sonnet", Efforts: []wire.Effort{wire.EffortLow, wire.EffortHigh}}}
		}
	}
	w.rt = w.runtime()
	return w
}

// mortal has the runtime die after the write it is told (dieAt): what it does past it reaches neither the disk nor the
// machine.
func (w *world) mortal() {
	deps := w.deps
	w.deps = func(d *Deps) {
		deps(d)
		store, write := d.Store, d.Store.write
		d.Store.write = func(path string, raw []byte) error {
			if w.down {
				return nil
			}
			err := write(path, raw)
			if store.convOfPath(path) != "" {
				w.writes++
				w.down = w.writes == w.dieAt
				w.died = w.died || w.down
			}
			return err
		}
	}
	w.rt = w.runtime()
}

// chat makes the world's chat, on the agent and with the first message given.
func (w *world) chat(p wire.Provider, profile, model, first string) {
	w.t.Helper()
	w.op++
	res := w.do(wire.ConversationCreateCmd{OpID: fmt.Sprintf("op-%d", w.op), Provider: p, Cwd: w.dir, Profile: profile, Model: &wire.Model{ID: model},
		First: &wire.FirstMessage{ClientID: "first", Text: first, AttachmentIDs: []string{}}})
	w.id = w.made(res)
	w.said = append(w.said, first)
	w.until("the chat's agent is at work", func() bool { return w.now() != nil && slices.Contains(w.now().got, first) })
}

// now is the agent that runs, nil for none; two at once are one too many.
func (w *world) now() *cli {
	var up []*cli
	for _, c := range w.clis {
		if c.alive {
			up = append(up, c)
		}
	}
	if len(up) > 1 {
		w.t.Fatalf("%d agents run in one chat: %s beside %s", len(up), up[0].tmux, up[1].tmux)
	}
	if len(up) == 0 {
		return nil
	}
	return up[0]
}

// tick is a second of the machine: what the launcher was asked for is done, then the runtime looks.
func (w *world) tick(d time.Duration) {
	w.t.Helper()
	if w.down {
		w.reboot()
	}
	later := w.later
	w.later = nil
	for _, f := range later {
		f()
	}
	if !w.stop {
		due := w.due
		w.due = nil
		for _, req := range due {
			w.start(req)
		}
	}
	w.rig.tick(d)
	if !w.down {
		w.holds()
	}
}

func (w *world) until(what string, ok func() bool) {
	w.t.Helper()
	for range 900 {
		if ok() {
			return
		}
		w.tick(time.Second)
	}
	w.t.Fatalf("it never came: %s\n%s", what, w.where())
}

func (w *world) where() string {
	rec := w.recordOf(w.id)
	var b strings.Builder
	fmt.Fprintf(&b, "state %+v\nprovider %s model %+v session %s\npending %+v\nqueue %+v\n", rec.State, rec.Provider, rec.Model, rec.Session, rec.PendingModel, rec.Queue)
	for _, m := range w.snap().Messages {
		fmt.Fprintf(&b, "message %s %s %+v\n", m.ClientID, m.State.K, m.State)
	}
	for _, c := range w.clis {
		fmt.Fprintf(&b, "%s %s alive %v busy %v got %d\n", c.tmux, c.provider, c.alive, c.busy, len(c.got))
	}
	for _, l := range w.log.lines[max(0, len(w.log.lines)-12):] {
		fmt.Fprintln(&b, l.msg, l.kv)
	}
	return b.String()
}

// holds checks what is true of the chat at any moment: one agent at a time, the record of a chat at rest names the one
// that runs, and no message was given to two of them.
func (w *world) holds() {
	w.t.Helper()
	up := w.now()
	rec := w.recordOf(w.id)
	if up != nil && rec.PendingModel == nil && len(w.due) == 0 {
		if rec.Provider != up.provider || rec.Session != up.tmux {
			w.t.Fatalf("the record names %s in %s, and %s runs in %s\n%s", rec.Provider, rec.Session, up.provider, up.tmux, w.where())
		}
	}
	given := map[string]string{}
	for _, c := range w.clis {
		if c.void {
			continue
		}
		for _, text := range c.got {
			if handoff.IsTakeover(text) || strings.HasPrefix(text, "Продолжай") {
				continue // the runtime's own words
			}
			if at, twice := given[text]; twice {
				w.t.Fatalf("%q was given to %s and to %s", text, at, c.tmux)
			}
			given[text] = c.tmux
		}
	}
}

// --- the person ---

// ask sends a message and lets the agent take it.
func (w *world) ask(text string) *cli {
	w.t.Helper()
	w.queue(text)
	w.until("the agent has "+text, func() bool { c := w.now(); return c != nil && slices.Contains(c.got, text) })
	return w.now()
}

func (w *world) queue(text string) {
	w.t.Helper()
	w.op++
	if res := w.send(fmt.Sprintf("msg-%d", w.op), text, wire.ModeQueue); res.R == wire.ResultRefused {
		w.t.Fatalf("%q was not taken: %+v", text, res)
	}
	w.said = append(w.said, text)
}

// answer ends the agent's turn with the reply, the way its CLI does.
func (w *world) answer(text string) {
	w.t.Helper()
	c := w.now()
	if c == nil || !c.busy {
		w.t.Fatalf("no agent is at work to say %q\n%s", text, w.where())
	}
	given := len(c.got)
	c.reply(text)
	w.said = append(w.said, text)
	w.until("the turn is over", func() bool {
		k := w.state().K
		return k == wire.StateReady || k == wire.StateIdle || len(c.got) > given || w.now() != c // the next message or another agent may come at once
	})
}

// talk is a message and its answer.
func (w *world) talk(q, a string) *cli {
	w.t.Helper()
	c := w.ask(q)
	w.answer(a)
	return c
}

func (w *world) pick(p wire.Provider, profile, model string, with ...func(*wire.ModelCmd)) wire.CmdResult {
	w.t.Helper()
	w.op++
	cmd := wire.ModelCmd{OpID: fmt.Sprintf("op-%d", w.op), ID: w.id, Provider: p, Profile: profile, Model: model}
	for _, f := range with {
		f(&cmd)
	}
	return w.do(cmd)
}

// move picks another agent and waits until it has the chat.
func (w *world) move(p wire.Provider, profile, model string, with ...func(*wire.ModelCmd)) *cli {
	w.t.Helper()
	if res := w.pick(p, profile, model, with...); res.R != wire.ResultAccepted {
		w.t.Fatalf("%s was refused: %+v\n%s", seatOf(p, profile), res, w.where())
	}
	return w.arrive(p, profile)
}

func (w *world) arrive(p wire.Provider, profile string) *cli {
	w.t.Helper()
	w.until("the chat is with "+seatOf(p, profile), func() bool {
		rec := w.recordOf(w.id)
		return rec.PendingModel == nil && rec.Provider == p && profileOf(rec.Model) == profile && w.now() != nil
	})
	return w.now()
}

// takesOver lets the agent the chat came to answer the message that handed it over.
func (w *world) takesOver(c *cli, reply string) string {
	w.t.Helper()
	w.until("the agent has the takeover message", func() bool { return len(c.got) > 0 && handoff.IsTakeover(c.got[len(c.got)-1]) })
	text := c.got[len(c.got)-1]
	w.said = append(w.said, text)
	w.answer(reply)
	return text
}

func withCarry(k wire.ModelCarry) func(*wire.ModelCmd) { return func(m *wire.ModelCmd) { m.Carry = k } }
func rightNow(m *wire.ModelCmd)                        { m.Now = true }

// shown is every message of the chat as the page gets it, page by page from the end; an entry under an id another one
// has fails the test.
func (w *world) shown() []string {
	w.t.Helper()
	var out []string
	seen := map[string]bool{}
	before := ""
	for range 200 {
		p, err := w.rt.Turns(context.Background(), w.id, before, 2)
		if err != nil {
			w.t.Fatalf("the turns before %q: %v", before, err)
		}
		var page []string
		for _, e := range p.Entries {
			if seen[e.ID] {
				w.t.Fatalf("two entries of the chat are %s", e.ID)
			}
			seen[e.ID] = true
			switch {
			case e.T == wire.EntryUser:
				page = append(page, e.Text)
			case e.MD != "":
				page = append(page, e.MD)
			}
		}
		out = append(page, out...)
		if p.BeforeTurnID == nil {
			return out
		}
		before = *p.BeforeTurnID
	}
	w.t.Fatal("the chat's turns do not end")
	return nil
}

// readByAgent is every message of the chat as an agent that reads it whole gets it (read_conversation), from its end back.
func (w *world) readByAgent() (out []string) {
	w.t.Helper()
	before := ""
	for range 2000 {
		es, more, err := w.rt.EntriesBefore(context.Background(), w.id, before, 3)
		if err != nil {
			w.t.Fatalf("the entries before %q: %v", before, err)
		}
		var page []string
		for _, e := range es {
			switch {
			case e.T == wire.EntryUser:
				page = append(page, e.Text)
			case e.MD != "":
				page = append(page, e.MD)
			}
		}
		out = append(page, out...)
		if !more {
			return out
		}
		before = es[0].ID
	}
	w.t.Fatal("the reading never came to the start of the chat")
	return nil
}

// whole: the page and an agent that reads the chat get all that was said, once, in its order.
func (w *world) whole() {
	w.t.Helper()
	if got := w.readByAgent(); !slices.Equal(got, w.said) {
		w.t.Fatalf("an agent reads\n  %s\nwant\n  %s", strings.Join(short(got), "\n  "), strings.Join(short(w.said), "\n  "))
	}
	if got := w.shown(); !slices.Equal(got, w.said) {
		w.t.Fatalf("the chat shows\n  %s\nwant\n  %s", strings.Join(short(got), "\n  "), strings.Join(short(w.said), "\n  "))
	}
}

func short(texts []string) []string {
	out := make([]string, len(texts))
	for i, s := range texts {
		out[i] = strings.ReplaceAll(s, "\n", "⏎")
		if len(out[i]) > 90 {
			out[i] = out[i][:90] + "…"
		}
	}
	return out
}

// reboot starts the runtime again: the terminals outlive it, the launches under way go down with it.
func (w *world) reboot() {
	w.t.Helper()
	w.rt.Stop()
	w.due, w.later, w.down = nil, nil, false
	w.restart()
}

// --- the machine ---

var errDown = errors.New("the runtime is dead")

type worldTerms struct{ w *world }

func (t worldTerms) Owned(session string) bool      { return !t.w.ended[session] }
func (t worldTerms) HasSession(session string) bool { return !t.w.ended[session] }
func (worldTerms) Sample(string) (PaneSample, bool) { return idleTree(), true }
func (worldTerms) Watched(string, string) bool      { return false }
func (t worldTerms) Stop(session string) (int64, error) {
	if t.w.down {
		return 0, errDown
	}
	t.w.kill(session)
	return 1, nil
}

// kill ends a tmux session with the agent in it.
func (w *world) kill(session string) {
	for _, c := range w.clis {
		if c.tmux == session {
			c.alive = false
		}
	}
	w.ended[session] = true
	delete(w.machine.panes, session)
	delete(w.machine.probes, session)
}

// lags: the list of the panes, which the looks read, still has a session that has ended, for one more look.
func (w *world) lags(session string) {
	w.machine.probes[session] = Probe{Session: true, Foreground: true}
	w.later = append(w.later, func() { delete(w.machine.probes, session) })
}

type worldSeats struct {
	fakeProfiles
	refuse map[string]wire.RefuseCode
}

type worldLauncher struct{ w *world }

func (l worldLauncher) Launch(req LaunchRequest) error {
	if l.w.down {
		return errDown
	}
	l.w.starts = append(l.w.starts, req)
	if l.w.goes[seatOf(req.Provider, profileOf(req.Model))] == startRefused {
		return errors.New("launcher: not now")
	}
	l.w.due = append(l.w.due, req)
	return nil
}

func (l worldLauncher) Resume(c wire.Conversation) error {
	if l.w.down {
		return errDown
	}
	if c.Session == "" {
		return errors.New("launcher: no tab to resume in")
	}
	req := LaunchRequest{ID: c.ID, Cwd: c.Cwd, Provider: c.Provider, Model: c.Model, ResumeSessionID: c.AgentSessionID, TranscriptPath: c.TranscriptPath}
	l.w.starts = append(l.w.starts, req)
	l.w.due = append(l.w.due, req)
	return nil
}

func (l worldLauncher) EndSession(session string) {
	if l.w.down {
		return
	}
	for _, c := range l.w.clis {
		c.void = c.void || c.tmux == session
	}
	l.w.kill(session)
}

func (l worldLauncher) CheckSeat(_ wire.Conversation, p wire.Provider, m wire.Model) wire.RefuseCode {
	return l.w.seats.refuse[seatOf(p, m.Profile)]
}

// start is what the launcher does once it was asked: the CLI's process in a new terminal, bound to the chat.
func (w *world) start(req LaunchRequest) {
	w.t.Helper()
	w.rt.LaunchStep(req.ID, wire.StepCli)
	how := w.goes[seatOf(req.Provider, profileOf(req.Model))]
	if how == startNoCli {
		w.rt.LaunchFailed(req.ID, wire.LaunchFailedCliMissing)
		return
	}
	if how == startExits || w.lost[req.ResumeSessionID] {
		w.rt.LaunchFailed(req.ID, wire.LaunchFailedExited)
		return
	}
	n := len(w.clis) + 1
	c := &cli{w: w, provider: req.Provider, tmux: fmt.Sprintf("world-%d", n), alive: true, session: req.ResumeSessionID, path: req.TranscriptPath}
	if req.Model != nil {
		c.model = *req.Model
	}
	if c.session == "" {
		c.session = fmt.Sprintf("%08d-1111-4222-8333-444444444444", n)
		switch req.Provider {
		case wire.ProviderClaude:
			c.path = filepath.Join(w.home, ".claude", "projects", "-w", c.session+".jsonl")
		case wire.ProviderCodex:
			c.path = filepath.Join(w.home, ".codex", "sessions", "rollout-"+c.session+".jsonl")
		case wire.ProviderAntigravity:
			c.path = filepath.Join(w.home, ".gemini", "antigravity-cli", "brain", c.session, ".system_generated", "logs", "transcript_full.jsonl")
		}
	} else {
		c.resumed = true
	}
	c.pane = &fakePane{onSend: c.key}
	c.rest()
	w.clis = append(w.clis, c)
	w.machine.panes[c.tmux], w.machine.probes[c.tmux] = c.pane, Probe{Session: true, Foreground: true, Resumable: true}
	w.rt.LaunchStep(req.ID, wire.StepPrompt)
	if err := w.rt.Attach(req.ID, c.tmux, "", ""); err != nil {
		w.t.Fatal(err)
	}
	switch how {
	case startSilent:
		c.pane.screen = "starting…"
		return
	case startSignIn:
		c.pane.screen = tui(w.t, "claude-2.1.312-login-method.ansi.txt")
		return
	}
	if err := w.rt.Attach(req.ID, "", c.path, c.session); err != nil {
		w.t.Fatal(err)
	}
	if c.provider == wire.ProviderClaude {
		if err := w.rt.Hook(req.ID, Hook{Kind: "session-start"}); err != nil {
			w.t.Fatal(err)
		}
	}
	if req.First != "" {
		c.take(req.First)
	}
}

// --- one agent ---

func (c *cli) rest() {
	c.busy = false
	name := "claude-idle-placeholder.ansi.txt"
	if c.provider == wire.ProviderCodex {
		name = "codex-idle-placeholder.ansi.txt"
	}
	c.pane.screen = tui(c.w.t, name)
	if c.provider == wire.ProviderAntigravity {
		c.pane.screen = strings.Repeat("─", 60) + "\n> \n" + strings.Repeat("─", 60) + "\n ? for shortcuts\n"
	}
}

func (c *cli) work() {
	c.busy = true
	c.pane.screen = tui(c.w.t, "claude-busy-spinner.ansi.txt")
	if c.provider != wire.ProviderClaude {
		c.pane.screen = "• Working (2s • esc to interrupt)\n"
	}
}

// key is what the CLI does with a key or a text in its terminal.
func (c *cli) key(call string) {
	switch {
	case c.w.down:
		return
	case strings.HasPrefix(call, "line:/"), strings.HasPrefix(call, "paste:/"):
		return // a command of the CLI's own
	case strings.HasPrefix(call, "line:"):
		c.take(strings.TrimPrefix(call, "line:"))
	case strings.HasPrefix(call, "paste:"):
		c.typed = strings.TrimPrefix(call, "paste:")
		box := c.typed
		if n := strings.Count(box, "\n"); n > 0 {
			box = fmt.Sprintf("[Pasted text #1 +%d lines]", n) // the CLI folds a paste of several lines
		}
		c.pane.screen = withInput(c.w.t, box)
	case call == "keys:Enter" && c.typed != "":
		text := c.typed
		c.typed = ""
		c.take(text)
	case call == "keys:Escape" && c.busy:
		c.interrupted()
	}
}

func (c *cli) stamp() string { return c.w.clock.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

func (c *cli) write(format string, args ...any) {
	c.w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(c.path), 0o700); err != nil {
		c.w.t.Fatal(err)
	}
	f, err := os.OpenFile(c.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		c.w.t.Fatal(err)
	}
	defer f.Close()
	if _, err := fmt.Fprintf(f, format+"\n", args...); err != nil {
		c.w.t.Fatal(err)
	}
}

func (c *cli) take(text string) {
	if c.deaf {
		return
	}
	c.got = append(c.got, text)
	c.w.wrote = append(c.w.wrote, written{c, text})
	switch c.provider {
	case wire.ProviderClaude:
		c.write(`{"uuid":%q,"timestamp":%q,"type":"user","message":{"role":"user","content":%q}}`, c.w.uuid(), c.stamp(), text)
	case wire.ProviderCodex:
		c.write(`{"timestamp":%q,"type":"event_msg","payload":{"type":"task_started","turn_id":"t%d"}}`, c.stamp(), len(c.got))
		c.write(`{"timestamp":%q,"type":"event_msg","payload":{"type":"user_message","message":%q}}`, c.stamp(), text)
	case wire.ProviderAntigravity:
		c.write(`{"step_index":%d,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":%q,"content":%q}`, c.w.step(), c.stamp(),
			"<USER_REQUEST>"+text+"</USER_REQUEST>")
	}
	c.work()
}

// tool is a call and its result in the turn that runs.
func (c *cli) tool(command, out string) {
	id := fmt.Sprintf("call-%d", c.w.step())
	switch c.provider {
	case wire.ProviderClaude:
		c.write(`{"uuid":%q,"timestamp":%q,"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":%q,"name":"Bash","input":{"command":%q}}]}}`, c.w.uuid(), c.stamp(), id, command)
		c.write(`{"uuid":%q,"timestamp":%q,"type":"user","message":{"role":"user","content":[{"tool_use_id":%q,"type":"tool_result","content":%q,"is_error":false}]}}`, c.w.uuid(), c.stamp(), id, out)
	case wire.ProviderCodex:
		c.write(`{"timestamp":%q,"type":"response_item","payload":{"type":"function_call","name":"lookup","arguments":"{}","call_id":%q}}`, c.stamp(), id)
		c.write(`{"timestamp":%q,"type":"response_item","payload":{"type":"function_call_output","call_id":%q,"output":%q}}`, c.stamp(), id, out)
	}
}

func (c *cli) speak(text string) {
	c.w.wrote = append(c.w.wrote, written{c, text})
	switch c.provider {
	case wire.ProviderClaude:
		c.write(`{"uuid":%q,"timestamp":%q,"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":%q}]}}`, c.w.uuid(), c.stamp(), text)
	case wire.ProviderCodex:
		c.write(`{"timestamp":%q,"type":"event_msg","payload":{"type":"agent_message","message":%q}}`, c.stamp(), text)
	case wire.ProviderAntigravity:
		c.write(`{"step_index":%d,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":%q,"content":%q}`, c.w.step(), c.stamp(), text)
	}
}

func (c *cli) reply(text string) {
	c.w.t.Helper()
	c.speak(text)
	c.ended()
}

// ended is the end of a turn as the CLI tells it: on its transcript, on its screen, by its hook or its channel.
func (c *cli) ended() {
	c.w.t.Helper()
	switch c.provider {
	case wire.ProviderClaude:
		c.write(`{"uuid":%q,"timestamp":%q,"type":"system","subtype":"stop_hook_summary"}`, c.w.uuid(), c.stamp())
	case wire.ProviderCodex:
		c.write(`{"timestamp":%q,"type":"event_msg","payload":{"type":"task_complete","turn_id":"t%d"}}`, c.stamp(), len(c.got))
	}
	c.rest()
	if c.provider != wire.ProviderAntigravity {
		if err := c.w.rt.Hook(c.w.id, Hook{Kind: "stop"}); err != nil {
			c.w.t.Fatal(err)
		}
	}
	if c.provider != wire.ProviderClaude {
		if err := c.w.rt.InputTurnEnded(c.w.id, false, ""); err != nil {
			c.w.t.Fatal(err)
		}
	}
}

func (c *cli) interrupted() {
	switch c.provider {
	case wire.ProviderClaude:
		c.write(`{"uuid":%q,"timestamp":%q,"type":"user","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]}}`, c.w.uuid(), c.stamp())
	case wire.ProviderCodex:
		c.write(`{"timestamp":%q,"type":"event_msg","payload":{"type":"turn_aborted","turn_id":"t%d","reason":"interrupted"}}`, c.stamp(), len(c.got))
	case wire.ProviderAntigravity:
		c.w.later = append(c.w.later, func() {
			if c.alive {
				_ = c.w.rt.InputTurnEnded(c.w.id, false, "")
			}
		})
	}
	c.rest()
}

// runsOut ends the turn on the usage limit of the agent's plan, which resets in five hours.
func (c *cli) runsOut() {
	c.w.t.Helper()
	c.outOfLimit()
	c.w.until("the chat is held on its limit", func() bool { return c.w.recordOf(c.w.id).Limited != nil })
}

func (c *cli) outOfLimit() {
	c.w.t.Helper()
	const words = "You've hit your session limit · resets 11:50pm (UTC)"
	reset := c.w.clock.Now().Add(5 * time.Hour)
	switch c.provider {
	case wire.ProviderClaude:
		c.write(`{"uuid":%q,"timestamp":%q,"type":"assistant","message":{"model":"<synthetic>","role":"assistant","stop_reason":"stop_sequence","type":"message","content":[{"type":"text","text":%q}]},"quotaLimits":{"status":"rejected","resetsAt":%d,"rateLimitType":"five_hour"},"error":"rate_limit","isApiErrorMessage":true,"apiErrorStatus":429}`,
			c.w.uuid(), c.stamp(), words, reset.Unix())
	case wire.ProviderCodex:
		c.write(`{"timestamp":%q,"type":"event_msg","payload":{"type":"error","message":"You've hit your usage limit. Try again in 5 hours.","codex_error_info":"usage_limit_exceeded"}}`, c.stamp())
	}
	c.ended()
}

func (w *world) step() int { w.n++; return w.n }

// worldInput is the structured channel of Codex and Antigravity.
type worldInput struct{ w *world }

func (in worldInput) Send(_ context.Context, conv wire.Conversation, m InputMessage) error {
	if in.w.down {
		return errDown
	}
	for _, c := range in.w.clis {
		if c.alive && c.tmux == conv.Session && c.provider == conv.Provider && c.provider != wire.ProviderClaude {
			c.take(m.Text)
			return nil
		}
	}
	return errors.New("no channel")
}

func (in worldInput) Interrupt(_ context.Context, conv wire.Conversation) error {
	if in.w.down {
		return errDown
	}
	for _, c := range in.w.clis {
		if c.alive && c.tmux == conv.Session && c.busy {
			c.interrupted()
		}
	}
	return nil
}

// history is the file a takeover message names, "" for none.
func historyFile(text string) string {
	for line := range strings.Lines(text) {
		if path, ok := strings.CutPrefix(strings.TrimSpace(line), "Private context file: "); ok {
			return path
		}
	}
	return ""
}

// told is what the agent the chat came to reads of it: the file its message names.
func (w *world) told(takeover string) string {
	w.t.Helper()
	path := historyFile(takeover)
	if path == "" {
		w.t.Fatalf("no file in\n%s", takeover)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		w.t.Fatal(err)
	}
	return string(raw)
}

func (w *world) legsDir() []string {
	var out []string
	_ = filepath.Walk(filepath.Join(w.dir, "v2", "legs"), func(p string, st os.FileInfo, err error) error {
		if err == nil && !st.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func (w *world) startsOf(seat string) int {
	n := 0
	for _, s := range w.starts {
		if seatOf(s.Provider, profileOf(s.Model)) == seat {
			n++
		}
	}
	return n
}
