package livesession

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/safego"
)

const (
	// DirectControlConv is the synthetic conversation ID used by Harnessly Desktop's direct fast computer-control
	// session (no chat agent middleman, no chat history creation).
	DirectControlConv = "tab-desktop-control"
	// MaxWarm is how many chats keep a warm session on one machine (a warm claude is ~300 MB).
	MaxWarm = 4
	// Idle is how long a session without a task stays warm, and how long a question waits for its answer.
	Idle = 10 * time.Minute
	// RefreshAfter is how many steps a process takes in a task before a fresh one goes on with what was done.
	RefreshAfter = 16
	// GoalMax is the longest goal or answer, in bytes.
	GoalMax = 4000
	// keepEnded is how many ended tasks the machine remembers for the cards.
	keepEnded = 100
	// stopWait is how long a stop waits for the turn to end before it ends the task itself.
	stopWait = 5 * time.Second
)

// Refusal is a call the manager would not take: no device, a task that runs, the machine's sessions all busy.
type Refusal struct {
	Code    string
	Message string
}

func (r *Refusal) Error() string { return r.Code + ": " + r.Message }

func refuse(code, format string, a ...any) error {
	return &Refusal{Code: code, Message: fmt.Sprintf(format, a...)}
}

// Refusal codes.
const (
	CodeBusy        = "busy"
	CodeDeviceBusy  = "device_busy"
	CodeNoDevice    = "device_not_found"
	CodeOffline     = "device_offline"
	CodeBadRequest  = "invalid_request"
	CodeNotFound    = "not_found"
	CodeWrongState  = "wrong_state"
	CodeUnavailable = "ui_unavailable"
)

// Config is what a manager needs of the runtime.
type Config struct {
	// Devices are the person's devices as the hub lists them, or a problem code (devices_off, ui_unavailable).
	Devices func(ctx context.Context) ([]hubproto.DeviceInfo, string)
	// CallDevice calls a tool of a device for the conversation.
	CallDevice func(ctx context.Context, device, conv, tool string, args *jsvalue.Object) *jsvalue.Object
	// NewEngine makes the engine of a chat's session; token is what the session's MCP client sends (Header) so the
	// runtime's live route knows the chat. A *Failure says why the chat cannot have one.
	NewEngine func(conv, token string) (Engine, error)
	// Admit is the reason the chat's account may not spend now (its budget), "" when it may; nil admits all.
	Admit func(conv string, payer Payer) string
	// Wake tells the chat's agent a task's news, into its running turn; nil tells nobody.
	Wake func(conv, text string) error
	// Spend records a model call of a task as the chat's spend; nil records nothing.
	Spend func(conv, task string, payer Payer, c Call)
	// Changed says a chat's tasks changed (for the page); nil says nothing.
	Changed func(conv string)
	// Ended hears a task that ended, after its outcome is kept; nil hears nothing.
	Ended func(t Task)
	// Store is the file the ended tasks are kept in, "" keeps them in memory only.
	Store string
	// MaxWarm, Idle and RefreshAfter override the defaults (tests).
	MaxWarm      int
	Idle         time.Duration
	RefreshAfter int
	// ApprovalWait and ApprovalPoll override how long a call waits for the person's approval and how often it asks.
	ApprovalWait, ApprovalPoll time.Duration
	Now                        func() time.Time
	Log                        func(msg string, kv ...any)
}

// Manager owns the live sessions of one runtime.
type Manager struct {
	cfg Config

	mu     sync.Mutex
	chats  map[string]*chat   // by conversation
	tokens map[string]string  // session token → conversation
	tasks  map[string]*runner // tasks that have not ended, by id
	leases map[string]string  // device → task id
	ended  []*Task            // newest last
	closed bool
	stop   chan struct{}
}

// chat is the session of one conversation.
type chat struct {
	conv, token string
	engine      Engine
	used        time.Time
	task        *runner
	ready       chan struct{} // closed when the engine is made and warm (or failed: err)
	err         error
}

// runner is a task that has not ended.
type runner struct {
	t       Task
	run     Run
	gen     int
	steps   int
	asked   string // a question task_ask put in this turn
	finish  *finished
	stop    string // the reason a stop asked for
	refresh bool   // the run is interrupted to go on in a fresh process
	cancel  context.CancelFunc
	ctx     context.Context
	changed chan struct{}
	touched time.Time
}

type finished struct {
	ok      bool
	summary string
}

// New makes a manager and starts its idle sweep; Close stops it.
func New(cfg Config) *Manager {
	if cfg.MaxWarm <= 0 {
		cfg.MaxWarm = MaxWarm
	}
	if cfg.Idle <= 0 {
		cfg.Idle = Idle
	}
	if cfg.RefreshAfter <= 0 {
		cfg.RefreshAfter = RefreshAfter
	}
	if cfg.ApprovalWait <= 0 {
		cfg.ApprovalWait = approvalWait
	}
	if cfg.ApprovalPoll <= 0 {
		cfg.ApprovalPoll = approvalPoll
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	m := &Manager{cfg: cfg, chats: map[string]*chat{}, tokens: map[string]string{}, tasks: map[string]*runner{},
		leases: map[string]string{}, stop: make(chan struct{})}
	m.load()
	safego.Go("live sessions idle sweep", m.sweepLoop)
	return m
}

func (m *Manager) log(msg string, kv ...any) {
	if m.cfg.Log != nil {
		m.cfg.Log(msg, kv...)
	}
}

func newID(prefix string) string { return prefix + strings.ToLower(rand.Text()[:12]) }

// --- the chat's agent: computer_task, computer_task_status, computer_stop, computer_task_reply ---

// Submit gives the chat's session a goal on a device ("" for the one online device that can). It answers at once with
// the task running; the session warms and starts behind it.
func (m *Manager) Submit(ctx context.Context, conv, goal, device, app string) (Task, error) {
	goal = strings.TrimSpace(goal)
	if goal == "" || len(goal) > GoalMax {
		return Task{}, refuse(CodeBadRequest, "text is the whole goal, 1 to %d bytes", GoalMax)
	}
	dev, err := m.device(ctx, strings.TrimSpace(device))
	if err != nil {
		return Task{}, err
	}
	now := m.cfg.Now()
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return Task{}, refuse(CodeUnavailable, "the runtime is stopping")
	}
	if c := m.chats[conv]; c != nil && c.task != nil {
		id := c.task.t.ID
		m.mu.Unlock()
		return Task{}, refuse(CodeBusy, "this chat's task %s has not ended: wait for it (computer_task_status), answer it (computer_task_reply) or stop it (computer_stop)", id)
	}
	if holder, ok := m.leases[dev]; ok {
		m.mu.Unlock()
		return Task{}, refuse(CodeDeviceBusy, "another chat's task (%s) acts on this device now; try again when it ends", holder)
	}
	c, err := m.chatLocked(conv, now)
	if err != nil {
		m.mu.Unlock()
		return Task{}, err
	}
	r := &runner{t: Task{ID: newID("lt_"), Conv: conv, Device: dev, Goal: goal, App: strings.TrimSpace(app), State: StateRunning,
		Started: ms(now)}, changed: make(chan struct{}), touched: now}
	r.ctx, r.cancel = context.WithCancel(context.Background())
	r.t.log(Entry{At: ms(now), Kind: EntryGoal, Text: goal})
	c.task, c.used = r, now
	m.tasks[r.t.ID] = r
	m.leases[dev] = r.t.ID
	m.mu.Unlock()
	m.changed(conv)
	snap := m.snap(r)
	safego.Go("live session task", func() { m.begin(c, r) })
	return snap, nil
}

// chatLocked is the conversation's session, made (and the oldest idle one closed) when it has none.
func (m *Manager) chatLocked(conv string, now time.Time) (*chat, error) {
	if c := m.chats[conv]; c != nil {
		return c, nil
	}
	if len(m.chats) >= m.cfg.MaxWarm {
		var oldest *chat
		for _, c := range m.chats {
			if c.task == nil && (oldest == nil || c.used.Before(oldest.used)) {
				oldest = c
			}
		}
		if oldest == nil {
			return nil, refuse(CodeBusy, "%d live sessions work on this machine now, the most it keeps; try again when one ends", m.cfg.MaxWarm)
		}
		m.dropLocked(oldest)
	}
	c := &chat{conv: conv, token: "live." + rand.Text() + rand.Text(), used: now, ready: make(chan struct{})}
	m.chats[conv] = c
	m.tokens[c.token] = conv
	safego.Go("live session warm", func() { m.warm(c) })
	return c, nil
}

// dropLocked forgets a chat's session and closes its engine.
func (m *Manager) dropLocked(c *chat) {
	delete(m.chats, c.conv)
	delete(m.tokens, c.token)
	safego.Go("live session close", func() {
		<-c.ready
		if c.engine != nil {
			c.engine.Close()
		}
	})
}

// warm makes the chat's engine and warms it.
func (m *Manager) warm(c *chat) {
	defer close(c.ready)
	if m.cfg.NewEngine == nil {
		c.err = &Failure{Reason: ReasonUnavailable, Message: "no live session engine on this machine"}
		return
	}
	e, err := m.cfg.NewEngine(c.conv, c.token)
	if err != nil {
		c.err = err
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := e.Warm(ctx); err != nil {
		e.Close()
		c.err = err
		return
	}
	c.engine = e
}

// Warm readies the chat's session ahead of a task (the person types in a chat with a device chosen). It makes nothing
// when all the machine's sessions are busy.
func (m *Manager) Warm(conv string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	if c := m.chats[conv]; c != nil {
		c.used = m.cfg.Now()
		return
	}
	_, _ = m.chatLocked(conv, m.cfg.Now())
}

// begin waits for the warm engine, asks the budget and starts the task's first run.
func (m *Manager) begin(c *chat, r *runner) {
	<-c.ready
	if c.err != nil {
		reason, msg := reasonOf(c.err)
		if reason == ReasonCrashed {
			reason = ReasonUnavailable
		}
		m.mu.Lock()
		// The engine that failed is made anew for the next task.
		if m.chats[c.conv] == c {
			delete(m.chats, c.conv)
			delete(m.tokens, c.token)
		}
		m.mu.Unlock()
		m.end(r, StateStopped, reason, msg)
		return
	}
	payer := c.engine.Payer()
	m.mu.Lock()
	r.t.Payer = payer
	m.mu.Unlock()
	if m.cfg.Admit != nil {
		if why := m.cfg.Admit(c.conv, payer); why != "" {
			m.end(r, StateStopped, ReasonQuota, why)
			return
		}
	}
	m.startRun(c, r, goalPrompt(m.snap(r)))
}

// startRun starts a run of the task with prompt; a run that cannot start ends the task.
func (m *Manager) startRun(c *chat, r *runner, prompt string) {
	m.mu.Lock()
	if r.t.done() {
		m.mu.Unlock()
		return
	}
	r.gen++
	gen := r.gen
	r.steps, r.refresh = 0, false
	stopping := r.stop != ""
	m.mu.Unlock()
	if stopping {
		m.end(r, StateStopped, ReasonCancelled, "")
		return
	}
	run, err := c.engine.Start(r.ctx, RunSpec{Prompt: prompt, Tools: func(ctx context.Context, name string, args *jsvalue.Object) *jsvalue.Object {
		return m.callFor(ctx, c.conv, name, args)
	}, ToolDefs: LiveToolDefs()}, &sink{m: m, r: r, gen: gen})
	if err != nil {
		reason, msg := reasonOf(err)
		m.end(r, StateStopped, reason, msg)
		return
	}
	m.mu.Lock()
	if r.t.done() || r.gen != gen {
		m.mu.Unlock()
		run.Close()
		return
	}
	r.run = run
	stopping = r.stop != ""
	m.mu.Unlock()
	if stopping {
		_ = run.Interrupt()
	}
}

// Status is a task of the chat, waiting up to wait for it to change from what it was.
func (m *Manager) Status(ctx context.Context, conv, id string, wait time.Duration) (Task, error) {
	return m.StatusAfter(ctx, conv, id, wait, -1)
}

// StatusAfter returns the task immediately if it is no longer running or already has more than afterEntries journal
// entries; otherwise waits up to wait for its next state/journal change.
func (m *Manager) StatusAfter(ctx context.Context, conv, id string, wait time.Duration, afterEntries int) (Task, error) {
	m.mu.Lock()
	r := m.tasks[id]
	if r == nil {
		m.mu.Unlock()
		if t, ok := m.endedTask(conv, id); ok {
			return t, nil
		}
		return Task{}, refuse(CodeNotFound, "no task %s in this chat", id)
	}
	if r.t.Conv != conv {
		m.mu.Unlock()
		return Task{}, refuse(CodeNotFound, "no task %s in this chat", id)
	}
	if afterEntries >= 0 && (len(r.t.Entries) > afterEntries || r.t.State != StateRunning) {
		snap := r.snapshot()
		m.mu.Unlock()
		return snap, nil
	}
	ch := r.changed
	m.mu.Unlock()
	if wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-ch:
		case <-t.C:
		case <-ctx.Done():
		}
	}
	return m.snap(r), nil
}

func (m *Manager) endedTask(conv, id string) (Task, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.ended {
		if t.ID == id && t.Conv == conv {
			return *t, true
		}
	}
	return Task{}, false
}

// current is the chat's task that has not ended, or the one named.
func (m *Manager) runnerOf(conv, id string) (*runner, error) {
	if id == "" {
		if c := m.chats[conv]; c != nil && c.task != nil {
			return c.task, nil
		}
		return nil, refuse(CodeNotFound, "this chat has no task running")
	}
	r := m.tasks[id]
	if r == nil || r.t.Conv != conv {
		for _, t := range m.ended {
			if t.ID == id && t.Conv == conv {
				return nil, refuse(CodeWrongState, "task %s has ended (%s)", id, t.State)
			}
		}
		return nil, refuse(CodeNotFound, "no task %s in this chat", id)
	}
	return r, nil
}

// Stop stops the chat's task (id "" the one that runs): the running turn is interrupted and the device cancels the
// batches of this chat. by says who stopped it, for the journal.
func (m *Manager) Stop(ctx context.Context, conv, id, by string) (Task, error) {
	m.mu.Lock()
	r, err := m.runnerOf(conv, id)
	if err != nil {
		m.mu.Unlock()
		return Task{}, err
	}
	first := r.stop == ""
	r.stop = ReasonCancelled
	run, state := r.run, r.t.State
	r.t.log(Entry{At: ms(m.cfg.Now()), Kind: EntryCancel, Text: by})
	m.mu.Unlock()
	if first {
		r.cancel() // a device call that waits ends now
		if m.cfg.CallDevice != nil {
			cctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_ = m.cfg.CallDevice(cctx, r.t.Device, conv, "computer_cancel", jsvalue.NewObject())
			cancel()
		}
	}
	if run == nil || state == StateNeedsInput {
		// Nothing runs a turn: no end of a turn will come to say it.
		m.end(r, StateStopped, ReasonCancelled, "")
		return m.snap(r), nil
	}
	if err := run.Interrupt(); err != nil {
		m.end(r, StateStopped, ReasonCancelled, "")
		return m.snap(r), nil
	}
	m.mu.Lock()
	// The driver may have acknowledged the interrupt before the RPC returned.
	// end closes and replaces changed under this same lock. Do not wait on
	// the replacement channel of a task that has already finished.
	if r.t.done() {
		result := r.snapshot()
		m.mu.Unlock()
		return result, nil
	}
	ch := r.changed
	m.mu.Unlock()
	select {
	case <-ch:
	case <-time.After(stopWait):
	case <-ctx.Done():
	}
	m.mu.Lock()
	done := r.t.done()
	m.mu.Unlock()
	if !done {
		m.end(r, StateStopped, ReasonCancelled, "")
	}
	return m.snap(r), nil
}

// Reply answers the question a task waits on: the same session goes on with it.
func (m *Manager) Reply(ctx context.Context, conv, id, answer string) (Task, error) {
	answer = strings.TrimSpace(answer)
	if answer == "" || len(answer) > GoalMax {
		return Task{}, refuse(CodeBadRequest, "answer: 1 to %d bytes", GoalMax)
	}
	m.mu.Lock()
	r, err := m.runnerOf(conv, id)
	if err != nil {
		m.mu.Unlock()
		return Task{}, err
	}
	if r.t.State != StateNeedsInput || r.run == nil {
		m.mu.Unlock()
		return Task{}, refuse(CodeWrongState, "task %s does not wait for an answer (%s)", r.t.ID, r.t.State)
	}
	r.t.State, r.t.Question, r.asked = StateRunning, "", ""
	r.t.log(Entry{At: ms(m.cfg.Now()), Kind: EntryAnswer, Text: answer})
	run := r.run
	m.bumpLocked(r)
	m.mu.Unlock()
	m.changed(conv)
	if err := run.Send("The person answers your question: " + answer); err != nil {
		reason, msg := reasonOf(err)
		m.end(r, StateStopped, reason, msg)
	}
	return m.snap(r), nil
}

// Steer gives the running turn a correction (from the card or the agent); a task that waits for an answer takes it as
// the answer.
func (m *Manager) Steer(ctx context.Context, conv, id, text string) (Task, error) {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > GoalMax {
		return Task{}, refuse(CodeBadRequest, "text: 1 to %d bytes", GoalMax)
	}
	m.mu.Lock()
	r, err := m.runnerOf(conv, id)
	if err != nil {
		m.mu.Unlock()
		return Task{}, err
	}
	if r.t.State == StateNeedsInput {
		m.mu.Unlock()
		return m.Reply(ctx, conv, r.t.ID, text)
	}
	run := r.run
	if run == nil {
		m.mu.Unlock()
		return Task{}, refuse(CodeWrongState, "task %s has not started yet; try again in a moment", r.t.ID)
	}
	r.t.log(Entry{At: ms(m.cfg.Now()), Kind: EntrySteer, Text: text})
	m.bumpLocked(r)
	m.mu.Unlock()
	m.changed(conv)
	if err := run.Send("A correction from the person, for the task you work on now: " + text); err != nil {
		return Task{}, refuse(CodeUnavailable, "the correction did not reach the session: %v", err)
	}
	return m.snap(r), nil
}

// Tasks are the chat's tasks for its card: the one that runs and the latest that ended, oldest first.
func (m *Manager) Tasks(conv string) []Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Task
	for _, t := range m.ended {
		if t.Conv == conv {
			out = append(out, *t)
		}
	}
	if len(out) > 10 {
		out = out[len(out)-10:]
	}
	if c := m.chats[conv]; c != nil && c.task != nil {
		out = append(out, c.task.snapshot())
	}
	return out
}

// --- the end of a task ---

// end gives the task its outcome (once), lets go of the device and the run, and wakes the chat's agent.
func (m *Manager) end(r *runner, state, reason, summary string) {
	m.mu.Lock()
	if r.t.done() {
		m.mu.Unlock()
		return
	}
	now := m.cfg.Now()
	r.t.State, r.t.Ended = state, ms(now)
	if state == StateStopped {
		r.t.Reason = reason
	}
	if summary = strings.TrimSpace(summary); summary != "" {
		r.t.Summary = clip(summary, 4000)
	}
	r.t.Question = ""
	text := state
	if r.t.Reason != "" {
		text += " (" + r.t.Reason + ")"
	}
	r.t.log(Entry{At: ms(now), Kind: EntryOutcome, Text: text, Status: state})
	delete(m.tasks, r.t.ID)
	if m.leases[r.t.Device] == r.t.ID {
		delete(m.leases, r.t.Device)
	}
	if c := m.chats[r.t.Conv]; c != nil && c.task == r {
		c.task, c.used = nil, now
	}
	run := r.run
	r.run = nil
	snap := r.snapshot()
	m.ended = append(m.ended, &snap)
	if len(m.ended) > keepEnded {
		m.ended = m.ended[len(m.ended)-keepEnded:]
	}
	m.bumpLocked(r)
	m.mu.Unlock()
	r.cancel()
	if run != nil {
		run.Close()
	}
	m.save()
	m.changed(r.t.Conv)
	if m.cfg.Ended != nil {
		m.cfg.Ended(snap)
	}
	m.wake(snap)
}

func (m *Manager) bumpLocked(r *runner) {
	close(r.changed)
	r.changed = make(chan struct{})
	r.touched = m.cfg.Now()
}

func (m *Manager) changed(conv string) {
	if m.cfg.Changed != nil {
		m.cfg.Changed(conv)
	}
}

func (m *Manager) wake(t Task) {
	if m.cfg.Wake == nil {
		return
	}
	text := WakeText(t)
	safego.Go("live session wake", func() {
		if err := m.cfg.Wake(t.Conv, text); err != nil {
			m.log("live session: the chat's agent was not woken", "conversation", t.Conv, "task", t.ID, "error", err.Error())
		}
	})
}

// snap is a copy of the task, taken under the lock.
func (m *Manager) snap(r *runner) Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	return r.snapshot()
}

func (r *runner) snapshot() Task {
	t := r.t
	t.Entries = slices.Clone(r.t.Entries)
	return t
}

// --- the run's sink ---

type sink struct {
	m   *Manager
	r   *runner
	gen int
}

func (s *sink) current() bool { return s.r.gen == s.gen && !s.r.t.done() }

func (s *sink) Usage(c Call) {
	m := s.m
	m.mu.Lock()
	// Every call is spend, also one of a run that a refresh or a stop let go.
	s.r.t.Usage.add(c)
	payer, conv, id := s.r.t.Payer, s.r.t.Conv, s.r.t.ID
	m.mu.Unlock()
	if m.cfg.Spend != nil {
		m.cfg.Spend(conv, id, payer, c)
	}
}

func (s *sink) Step() {
	m := s.m
	m.mu.Lock()
	if !s.current() {
		m.mu.Unlock()
		return
	}
	s.r.steps++
	s.r.t.Steps++
	run := s.r.run
	due := s.r.steps >= m.cfg.RefreshAfter && !s.r.refresh && s.r.stop == ""
	if due {
		s.r.refresh = true
	}
	m.mu.Unlock()
	if due && run != nil {
		_ = run.Interrupt()
	}
}

func (s *sink) Ended(text string, err error) {
	m := s.m
	r := s.r
	m.mu.Lock()
	if !s.current() {
		m.mu.Unlock()
		return
	}
	switch {
	case r.stop != "":
		m.mu.Unlock()
		m.end(r, StateStopped, r.stop, text)
	case err != nil:
		m.mu.Unlock()
		reason, msg := reasonOf(err)
		if msg == "" {
			msg = text
		}
		m.end(r, StateStopped, reason, msg)
	case r.refresh:
		// A fresh process goes on with what was done: the old context (its pictures) is let go.
		old := r.run
		r.run = nil
		r.t.log(Entry{At: ms(m.cfg.Now()), Kind: EntryRefresh, Text: fmt.Sprintf("a fresh session after %d steps", r.steps)})
		c := m.chats[r.t.Conv]
		prompt := continuePrompt(r.snapshot(), text)
		m.mu.Unlock()
		if old != nil {
			old.Close()
		}
		if c == nil || c.engine == nil {
			m.end(r, StateStopped, ReasonCrashed, "the session went away")
			return
		}
		safego.Go("live session refresh", func() { m.startRun(c, r, prompt) })
	case r.finish != nil:
		f := r.finish
		m.mu.Unlock()
		summary := f.summary
		if summary == "" {
			summary = text
		}
		if f.ok {
			m.end(r, StateCompleted, "", summary)
		} else {
			m.end(r, StateStopped, ReasonFailed, summary)
		}
	case r.asked != "":
		r.t.State, r.t.Question = StateNeedsInput, r.asked
		m.bumpLocked(r)
		snap := r.snapshot()
		m.mu.Unlock()
		m.changed(snap.Conv)
		m.wake(snap)
	default:
		m.mu.Unlock()
		// A model can return ordinary text (including a refusal) without ever
		// reaching a device. Only task_finish can claim completion.
		if strings.TrimSpace(text) == "" {
			text = "The session ended without confirming the outcome."
		}
		m.end(r, StateStopped, ReasonFailed, text)
	}
}

// --- idle ---

func (m *Manager) sweepLoop() {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
			m.Sweep()
		}
	}
}

// Sweep closes the sessions idle for Idle and stops the questions unanswered as long.
func (m *Manager) Sweep() {
	now := m.cfg.Now()
	var stale []*runner
	m.mu.Lock()
	for _, c := range m.chats {
		switch {
		case c.task == nil && now.Sub(c.used) >= m.cfg.Idle:
			m.dropLocked(c)
		case c.task != nil && c.task.t.State == StateNeedsInput && now.Sub(c.task.touched) >= m.cfg.Idle:
			stale = append(stale, c.task)
		}
	}
	m.mu.Unlock()
	for _, r := range stale {
		m.end(r, StateStopped, ReasonIdle, "nobody answered the question within "+m.cfg.Idle.String())
	}
}

// Close stops every task (shutdown) and every session.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	close(m.stop)
	var running []*runner
	for _, r := range m.tasks {
		running = append(running, r)
	}
	m.mu.Unlock()
	for _, r := range running {
		m.end(r, StateStopped, ReasonShutdown, "")
	}
	m.mu.Lock()
	for _, c := range m.chats {
		m.dropLocked(c)
	}
	m.mu.Unlock()
}

// --- devices ---

// turnOn is what the person does to let the agents act on their computer; the chat's agent passes it on.
const turnOn = "the person enables «Управление компьютером» in Harnessly Desktop on the intended computer, links this chat and sends a new prompt from it"

// noHub ends the search for a way around: every tool of the person's computer goes through the same hub.
const noHub = "the person's computer is not reachable now: the hub did not list the devices. The other tools of that computer (mac_browser_*, files_*) go the same way and fail too: do not call them and do not repeat this. Tell the person; when the hub answers again, " + turnOn

// liveTools are the tools a device must offer to be acted on by a live session. The Mac agents before the Cua adapter
// offer computer_snapshot too, with other arguments and no computer_act.
var liveTools = []string{"computer_snapshot", "computer_act"}

// update is what the person does when the app on their computer observes it and cannot act by our contract.
const update = "Desktop is online and offers computer_snapshot without computer_act; it may be read-only or outdated. The person checks permissions and updates Harnessly Desktop if needed, then " + turnOn

// device is the device a task acts on: the one asked, or the only online one that offers the live tools.
func (m *Manager) device(ctx context.Context, asked string) (string, error) {
	if m.cfg.Devices == nil {
		if asked == "" {
			return "", refuse(CodeNoDevice, "no paired device is known to this machine")
		}
		return asked, nil
	}
	list, problem := m.cfg.Devices(ctx)
	switch problem {
	case "":
	case hubproto.DevicesOff:
		return "", refuse(hubproto.DevicesOff, "devices are switched off on the hub: "+turnOn)
	default:
		return "", refuse(CodeUnavailable, noHub)
	}
	var candidates []string
	online, old := false, false
	for _, d := range list {
		if asked != "" && d.ID != asked {
			continue
		}
		if !d.Online {
			continue
		}
		online = true
		offers := func(name string) bool { return slices.Contains(d.Tools, name) }
		switch {
		case !slices.ContainsFunc(liveTools, func(name string) bool { return !offers(name) }):
			candidates = append(candidates, d.ID)
		case offers(liveTools[0]):
			old = true
		}
	}
	switch {
	case asked != "" && !slices.ContainsFunc(list, func(d hubproto.DeviceInfo) bool { return d.ID == asked }):
		return "", refuse(CodeNoDevice, "no paired device %s", asked)
	case len(list) == 0:
		return "", refuse(CodeNoDevice, "no paired Desktop device on this hub account: sign in to Harnessly Desktop on this hub")
	case !online:
		return "", refuse(CodeOffline, "no matching Desktop device is connected to this hub now; check the connection in Harnessly Desktop, then "+turnOn)
	case len(candidates) == 0 && old:
		return "", refuse(hubproto.DeviceNeedsPermission, update)
	case len(candidates) == 0:
		return "", refuse(hubproto.DeviceNeedsPermission, "Desktop is online but does not offer both computer_snapshot and computer_act: "+turnOn)
	case len(candidates) > 1:
		return "", refuse(CodeBadRequest, "name the device: %s", strings.Join(candidates, ", "))
	}
	return candidates[0], nil
}

// --- the journal on disk ---

type stored struct {
	Tasks []*Task `json:"tasks"`
}

func (m *Manager) load() {
	if m.cfg.Store == "" {
		return
	}
	raw, err := os.ReadFile(m.cfg.Store)
	if err != nil {
		return
	}
	var s stored
	if json.Unmarshal(raw, &s) != nil {
		return
	}
	for _, t := range s.Tasks {
		if t == nil || t.ID == "" {
			continue
		}
		if !t.done() {
			// It ran when the runtime went down: it ended there, and nothing of it is repeated.
			t.State, t.Reason = StateStopped, ReasonCrashed
		}
		m.ended = append(m.ended, t)
	}
}

func (m *Manager) save() {
	if m.cfg.Store == "" {
		return
	}
	m.mu.Lock()
	raw, err := json.Marshal(stored{Tasks: m.ended})
	m.mu.Unlock()
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(m.cfg.Store), 0o700); err != nil {
		return
	}
	tmp := m.cfg.Store + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return
	}
	if err := os.Rename(tmp, m.cfg.Store); err != nil {
		m.log("live session: the journal was not saved", "error", err.Error())
	}
}

// ConvOf is the conversation whose session holds token; false for a token no session holds.
func (m *Manager) ConvOf(token string) (string, bool) {
	if token == "" {
		return "", false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	conv, ok := m.tokens[token]
	return conv, ok
}
