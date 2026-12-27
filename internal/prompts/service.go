package prompts

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/chatguard"
	"github.com/ly-solutions/harnessly/internal/jscompat"
	"github.com/ly-solutions/harnessly/internal/screen"
	"github.com/ly-solutions/harnessly/internal/tmux"
	"github.com/ly-solutions/harnessly/internal/typist"
)

const (
	retryDelay = 1500 * time.Millisecond
	// blockedRetry: a menu or foreign text in the box, or an agent not resumed yet, is looked at again this late.
	blockedRetry = 5 * time.Second
	// resumeBurst resumes at most go out within resumeWindow, whatever the number of queues waiting on a gone agent:
	// the rest wait their turn (ten chats resumed in the same second when a hung NFS folder came back).
	resumeBurst  = 3
	resumeWindow = 20 * time.Second
	// noTabGrace: a tab the keeper does not know, or one without its tmux session, this long has its queue given up.
	noTabGrace = 30 * time.Second
	// maxDeliveryTries: a message whose typing failed this many times in a row is given up; the tries back off from
	// retryDelay, doubling up to maxRetryDelay.
	maxDeliveryTries = 6
	maxRetryDelay    = 30 * time.Second
	// occupiedLimit: an agent input box that holds someone else's text this long gives the queue up, so the person sees
	// why nothing goes out instead of a queue that waits without a word.
	occupiedLimit = 10 * time.Minute
	// composerIDMax is the longest composer message id kept.
	composerIDMax = 64
)

// Config wires a Service.
type Config struct {
	Panes     Panes
	Tabs      Tabs
	Agents    Agents
	Events    Events
	Broadcast Broadcaster
	// Clock is the real clock when nil.
	Clock Clock
	// QueueFile keeps the queue across restarts ("" in memory only).
	QueueFile string
	Editor    EditorConfig
	// Procs reads the process table (the machine's when its functions are nil).
	Procs Procs
	// ReadTranscript reads a transcript's tail as lines (ReadTranscriptTail when nil).
	ReadTranscript func(path string) ([]string, bool)
	// IsShell says whether a pane's foreground program is only its shell (tmux.SafeShells when nil).
	IsShell func(command string) bool
	// TerminalOff says that the machine's policy has switched the terminal off for the hub (nil: it is on). While it is,
	// text goes only into a tab whose agent runs in the pane's foreground, and never as a bash-mode line ("!…"), because
	// a bare shell would run what it is given: see internal/chatguard.
	TerminalOff func() bool
	// Log writes a log line with key/value pairs; nil logs nothing.
	Log func(level, msg string, kv ...any)
}

// Service is the prompt queue, its delivery and every route that types into an agent's pane.
type Service struct {
	cfg     Config
	clock   Clock
	queue   *Queue
	reg     *Registry
	enter   *EnterClock
	flights *flights
	editor  *editor

	mu     sync.Mutex
	timers map[string]Timer
	// missing is since when each tab with a queue was not found; relaunch holds the tabs whose failed launch a retry
	// asked to try again.
	missing  map[string]time.Time
	relaunch map[string]bool
	// tries counts the failed tries of each message in a row; occupied is since when a tab's box held foreign text;
	// waits is what each tab's queue last waited on, logged when it changes.
	tries    map[string]int
	occupied map[string]time.Time
	waits    map[string]string
	// resumes are when the last resumes for queued messages went out, oldest first (resumeBurst within resumeWindow).
	resumes []time.Time
}

// New builds a Service and loads the queue. The keeper schedules its deliveries and runs the watchdog over them.
func New(cfg Config) *Service {
	if cfg.Clock == nil {
		cfg.Clock = SystemClock{}
	}
	if cfg.Log == nil {
		cfg.Log = func(string, string, ...any) {}
	}
	if cfg.ReadTranscript == nil {
		cfg.ReadTranscript = ReadTranscriptTail
	}
	if cfg.IsShell == nil {
		cfg.IsShell = func(c string) bool { return tmux.SafeShells[c] }
	}
	if cfg.TerminalOff == nil {
		cfg.TerminalOff = func() bool { return false }
	}
	procs := machineProcs()
	if cfg.Procs.Children != nil {
		procs.Children = cfg.Procs.Children
	}
	if cfg.Procs.Args != nil {
		procs.Args = cfg.Procs.Args
	}
	if cfg.Procs.Environ != nil {
		procs.Environ = cfg.Procs.Environ
	}
	s := &Service{cfg: cfg, clock: cfg.Clock, timers: map[string]Timer{}, flights: newFlights(), missing: map[string]time.Time{},
		relaunch: map[string]bool{}, tries: map[string]int{}, occupied: map[string]time.Time{}, waits: map[string]string{}}
	s.queue = NewQueue(cfg.QueueFile, cfg.Clock)
	s.queue.warn = s.warn
	s.reg = NewRegistry(cfg.Clock, cfg.Log)
	s.enter = NewEnterClock(cfg.Clock)
	s.editor = newEditor(cfg.Editor, cfg.Panes, procs, cfg.Clock, s.enter, s.warn)
	s.queue.OnChange(func(tabID string, items []Item) {
		if cfg.Broadcast != nil {
			cfg.Broadcast.Broadcast(QueueUpdate{Type: "prompt-queue:update", TabID: tabID, Items: items})
		}
	})
	return s
}

func (s *Service) warn(msg string, kv ...any) { s.cfg.Log("warn", msg, kv...) }
func (s *Service) info(msg string, kv ...any) { s.cfg.Log("info", msg, kv...) }

// Queue is the prompt queue.
func (s *Service) Queue() *Queue { return s.queue }

// Registry is the dispatch registry shared by every route that types a message (the terminal's composer included).
func (s *Service) Registry() *Registry { return s.reg }

// EnterClock is when the runtime last pressed Enter in each pane; the status machine takes it at prompt-submit.
func (s *Service) EnterClock() *EnterClock { return s.enter }

// ClaimPrompt is the terminal's claim of a composer message (its id cut to 64 characters) typed into a session.
func (s *Service) ClaimPrompt(id, session, text string) bool {
	return s.reg.Claim(jscompat.Slice(id, composerIDMax), RouteComposer, session, text)
}

// PromptEnter notes an Enter the terminal passed on in a session.
func (s *Service) PromptEnter(session string) { s.enter.Note(session) }

// QueueSync is the message a page gets on connect and on request: every queue.
func (s *Service) QueueSync() QueueSync {
	return QueueSync{Type: "prompt-queue:sync", Queues: s.queue.All()}
}

// --- scheduling -------------------------------------------------------------------------------------------------

// Stop cancels every pending delivery and writes the queue file.
func (s *Service) Stop() {
	s.mu.Lock()
	for id, t := range s.timers {
		t.Stop()
		delete(s.timers, id)
	}
	s.mu.Unlock()
	s.queue.Flush()
}

// Schedule delivers the head of a tab's queue after delay, replacing a pending delivery; nothing when no message of the
// queue waits (failed ones wait for the person).
func (s *Service) Schedule(tabID string, delay time.Duration) {
	if !s.queue.Waiting(tabID) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := s.timers[tabID]; t != nil {
		t.Stop()
	}
	var t Timer
	t = s.clock.AfterFunc(delay, func() {
		s.mu.Lock()
		current := s.timers[tabID] == t
		if current {
			delete(s.timers, tabID)
		}
		s.mu.Unlock()
		if current {
			s.deliverHead(tabID)
		}
	})
	s.timers[tabID] = t
}

// PendingDelivery says whether a delivery of the tab's queue is scheduled (the watchdog leaves such a tab alone).
func (s *Service) PendingDelivery(tabID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, pending := s.timers[tabID]
	return pending
}

// TabRemoved drops a closed tab's queue (the pages are told it is empty) and its pending delivery.
func (s *Service) TabRemoved(tabID string) {
	s.mu.Lock()
	if t := s.timers[tabID]; t != nil {
		t.Stop()
		delete(s.timers, tabID)
	}
	delete(s.missing, tabID)
	delete(s.relaunch, tabID)
	delete(s.occupied, tabID)
	delete(s.waits, tabID)
	s.mu.Unlock()
	s.queue.Drop(tabID)
}

// waiting logs what the tab's queue waits on when that changed since the last look: a queue that does not move says
// why once, not on every retry. "" (sent, emptied) starts over.
func (s *Service) waiting(tabID, on string, kv ...any) {
	s.mu.Lock()
	changed := s.waits[tabID] != on
	if on == "" {
		delete(s.waits, tabID)
	} else {
		s.waits[tabID] = on
	}
	s.mu.Unlock()
	if changed && on != "" {
		s.info("queued prompt waits", append([]any{"tabId", tabID, "on", on}, kv...)...)
	}
}

// resumeTurn takes a resume slot: 0 when one is free now (and it is taken), else how long until the oldest of the
// window's resumes leaves it.
func (s *Service) resumeTurn() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now()
	kept := s.resumes[:0]
	for _, at := range s.resumes {
		if now.Sub(at) < resumeWindow {
			kept = append(kept, at)
		}
	}
	s.resumes = kept
	if len(s.resumes) >= resumeBurst {
		return max(s.resumes[0].Add(resumeWindow).Sub(now), retryDelay)
	}
	s.resumes = append(s.resumes, now)
	return 0
}

// failedTry counts a failed try of the message and says how long to wait before the next one; give up: it was the
// last.
func (s *Service) failedTry(id string) (next time.Duration, try int, giveUp bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tries[id]++
	try = s.tries[id]
	if try >= maxDeliveryTries {
		delete(s.tries, id)
		return 0, try, true
	}
	return min(retryDelay<<(try-1), maxRetryDelay), try, false
}

// boxOccupied: the agent's input box holds text (no menu is open): whose it is the delivery decided, this only says
// whether waiting can end without the person.
func (s *Service) boxOccupied(session string) bool {
	styled, ok := s.cfg.Panes.CaptureStyled(session)
	if !ok {
		return false
	}
	st := screen.Read(styled)
	return st.Menu == nil && st.InputLine && !blank(st.Input)
}

// giveUp fails every message of the tab still waiting: nothing would deliver them, so they stop being retried and the
// pages show why.
func (s *Service) giveUp(tabID, reason string) {
	if n := s.queue.Fail(tabID, reason, nil); n > 0 {
		s.warn("queued prompts given up", "tabId", tabID, "reason", reason, "count", n)
	}
}

// expire fails the tab's messages that waited longer than QueuedLifetime (since they were queued or last retried).
func (s *Service) expire(tabID string) {
	limit := s.clock.Now().Add(-QueuedLifetime).UnixMilli()
	if n := s.queue.Fail(tabID, ReasonExpired, func(it Item) bool { return max(it.CreatedAt, it.RetriedAt) < limit }); n > 0 {
		s.warn("queued prompts given up", "tabId", tabID, "reason", ReasonExpired, "count", n)
	}
}

// tabMissing: a tab with a queue is not found; past noTabGrace its queue is given up, until then it is looked at again.
func (s *Service) tabMissing(tabID string) {
	now := s.clock.Now()
	s.mu.Lock()
	since, seen := s.missing[tabID]
	if !seen {
		s.missing[tabID] = now
	}
	s.mu.Unlock()
	if seen && now.Sub(since) >= noTabGrace {
		s.mu.Lock()
		delete(s.missing, tabID)
		s.mu.Unlock()
		s.giveUp(tabID, ReasonNoTab)
		return
	}
	s.Schedule(tabID, noTabGrace)
}

// deliverHead brings the tab's agent to take the queue head: a launch under way is waited for, a gone agent resumed (or
// its launch given up when it has no session), a running one gets the message when it waits for a prompt. Retries
// continue while the queue holds messages; the keeper's watchdog restarts any chain that stopped.
func (s *Service) deliverHead(tabID string) {
	s.expire(tabID)
	// what the agent's transcript already holds (steered, sent now, typed into its own box) leaves the queue
	// before anything is typed — on every look, so a working agent's queue is cleaned by the keeper's watchdog too.
	s.dropRecorded(tabID)
	if !s.queue.Waiting(tabID) {
		return
	}
	tab, ok := s.cfg.Tabs.Tab(tabID)
	if !ok || tab.Session == "" {
		s.tabMissing(tabID)
		return
	}
	s.mu.Lock()
	delete(s.missing, tabID)
	relaunch := s.relaunch[tabID]
	delete(s.relaunch, tabID)
	s.mu.Unlock()
	running := s.cfg.Agents.Running(tab)
	if !running && !tab.Launching && s.cfg.Agents.Unreadable(tab) {
		// "No agent" read from processes that cannot be read is not known: nothing is resumed over an agent that may be
		// there, waiting on a hung folder. Looked at again later.
		s.waiting(tabID, "agent-unreadable")
		s.Schedule(tabID, blockedRetry)
		return
	}
	hasSession := tab.HasAgentSession || s.cfg.Agents.RecoverSession(tab)
	switch QueueAgentAction(tab.Launching, tab.LaunchFailed && !relaunch, running, hasSession) {
	case ActionLaunching:
		s.waiting(tabID, "launching")
		return
	case ActionGaveUp:
		s.giveUp(tabID, ReasonLaunchFailed)
		return
	case ActionUnrecoverable:
		s.cfg.Agents.GiveUpLaunch(tabID)
		s.giveUp(tabID, ReasonNoSession)
		return
	case ActionResume:
		if wait := s.resumeTurn(); wait > 0 {
			s.waiting(tabID, "resume-paced", "burst", resumeBurst, "window", resumeWindow.String(), "next", wait.String())
			s.Schedule(tabID, wait)
			return
		}
		switch r := s.cfg.Agents.Resume(tab); r {
		case ResumeNoSession:
			s.cfg.Agents.GiveUpLaunch(tabID)
			s.giveUp(tabID, ReasonNoSession)
		case ResumeResumed, ResumeRunning:
			s.waiting(tabID, "resume", "result", r)
			s.Schedule(tabID, retryDelay)
		default:
			// A shell still starting (a session the machine recreated after a reboot) is busy only for a moment.
			s.info("agent of a queued message not resumed yet, trying again", "tabId", tabID, "result", r)
			s.Schedule(tabID, blockedRetry)
		}
		return
	}
	steps := NewSteps(s.clock)
	steps.Mark("agent_check")
	if fresh, ok := s.cfg.Tabs.Tab(tabID); ok {
		tab = fresh
	}
	// A state not known yet (no hook seen since the page or the runtime came up) does not hold the queue when the agent
	// is plainly there: a program other than a bare shell runs in the pane's foreground (fail-closed: tmux not saying
	// counts as no), and the screen then decides — a prompt box with no spinner, no menu and an empty input takes the
	// message. A shell never gets it: its prompt may look like the agent's and the text would run as a command.
	ready := MayDeliverQueue(tab.CliState, false) || (tab.CliState == StateUnknown && s.agentInForeground(tab.Session)) ||
		(tab.CliState == StateNeedsInput && s.questionOnScreen(tab.Session))
	head, headText := "", ""
	if items := s.queue.List(tabID); len(items) > 0 {
		if i := slices.IndexFunc(items, Item.Waiting); i >= 0 {
			head, headText = items[i].ID, items[i].Text
		}
	}
	if s.cfg.TerminalOff() {
		// The terminal is off: a queued line that starts a bash mode is not typed (it may have been queued before the
		// terminal went off), and nothing is typed into a pane whose agent is not in its foreground, whatever state the
		// tab was last seen in.
		if chatguard.BashMode(headText) {
			s.warn("queued prompt would run as a shell command and the terminal is off; given up", "tabId", tabID, "promptId", head)
			s.queue.Fail(tabID, ReasonNotDelivered, func(it Item) bool { return it.ID == head })
			s.Schedule(tabID, retryDelay)
			return
		}
		ready = ready && s.mayTypeAnything(tab)
	}
	outcome := s.Pump(tabID, ready, s.deliveryDriver(tab))
	if outcome != PumpBlocked {
		s.mu.Lock()
		delete(s.occupied, tabID)
		s.mu.Unlock()
	}
	switch outcome {
	case PumpSent:
		steps.Mark("enter")
		s.mu.Lock()
		delete(s.tries, head)
		s.mu.Unlock()
		s.waiting(tabID, "")
		s.info("queued prompt sent", "tabId", tabID, "steps", steps)
		return
	case PumpEmpty:
		s.waiting(tabID, "")
		return
	case PumpNotReady:
		s.waiting(tabID, string(outcome), "cliState", tab.CliState)
		return
	case PumpFailed:
		next, try, last := s.failedTry(head)
		if last {
			s.warn("queued prompt did not reach the agent; given up", "tabId", tabID, "promptId", head, "tries", try)
			s.queue.Fail(tabID, ReasonNotDelivered, func(it Item) bool { return it.ID == head })
			s.Schedule(tabID, retryDelay)
			return
		}
		s.warn("queued prompt did not reach the agent; it stays in the queue", "tabId", tabID, "promptId", head, "try", try, "nextMs", next.Milliseconds())
		s.Schedule(tabID, next)
		return
	case PumpBlocked:
		s.waiting(tabID, string(outcome))
		if s.boxOccupied(tab.Session) {
			now := s.clock.Now()
			s.mu.Lock()
			since, seen := s.occupied[tabID]
			if !seen {
				s.occupied[tabID], since = now, now
			}
			s.mu.Unlock()
			if now.Sub(since) >= occupiedLimit {
				s.mu.Lock()
				delete(s.occupied, tabID)
				s.mu.Unlock()
				s.giveUp(tabID, ReasonInputOccupied)
				return
			}
		} else {
			s.mu.Lock()
			delete(s.occupied, tabID)
			s.mu.Unlock()
		}
		s.Schedule(tabID, blockedRetry)
		return
	}
	s.waiting(tabID, string(outcome))
	s.Schedule(tabID, retryDelay)
}

// PumpOutcome is one step of sending a tab's queue.
type PumpOutcome string

const (
	PumpEmpty    PumpOutcome = "empty"
	PumpNotReady PumpOutcome = "not-ready"
	PumpSent     PumpOutcome = "sent"
	PumpWait     PumpOutcome = "wait"
	PumpBlocked  PumpOutcome = "blocked"
	PumpFailed   PumpOutcome = "failed"
	PumpInFlight PumpOutcome = "in-flight"
)

// hold takes the pane's lock — the one v2's typist takes before it types into the same box — and returns what lets it
// go. Every Legacy writer of an agent's pane holds it for the whole of what it does there: a paste, a wait and its
// Enter must not be cut by another writer's keys. A session of "" has no pane: nothing is held.
func hold(session string) func() {
	if session == "" {
		return func() {}
	}
	return typist.Lock(session)
}

// holdTab is hold for the pane of a tab.
func (s *Service) holdTab(tabID string) func() {
	if tab, ok := s.cfg.Tabs.Tab(tabID); ok {
		return hold(tab.Session)
	}
	return func() {}
}

// Pump sends the head of the tab's queue when ready: under the tab's single flight the head leaves the queue before it
// is typed and comes back to the head unless it went in, so it is never lost or sent twice. One message per call; the
// head is the first message still waiting, failed ones are passed over.
func (s *Service) Pump(tabID string, ready bool, d DeliveryDriver) PumpOutcome {
	items := s.queue.List(tabID)
	i := slices.IndexFunc(items, Item.Waiting)
	if i < 0 {
		return PumpEmpty
	}
	if !ready {
		return PumpNotReady
	}
	head := items[i]
	out := PumpEmpty
	if !s.flights.run(tabID, func() {
		s.queue.Quietly(tabID, func() {
			item, ok := s.queue.Take(tabID, head.ID)
			if !ok {
				return
			}
			unlock := s.holdTab(tabID)
			res := Deliver(item, d, s.reg, false, tabID)
			unlock()
			// A try that broke after the text went in (Enter lost, tmux gone) may still have reached the agent: it is
			// not put back to be typed a second time.
			if res == OutcomeFailed && s.isRecorded(tabID, item) {
				res = OutcomeSent
			}
			if res != OutcomeSent {
				s.queue.Restore(tabID, item)
			}
			out = PumpOutcome(res)
		})
	}) {
		return PumpInFlight
	}
	return out
}

// --- the composer's text ------------------------------------------------------------------------------------------

var (
	// ErrNoTab: the tab is unknown or has no tmux session.
	ErrNoTab = errors.New("no such tab")
)

// SubmitText types a text into a Claude pane the composer's way (its editor, or a paste) and submits it.
func (s *Service) SubmitText(session, text string) error {
	defer hold(session)()
	_, err := s.editor.submitPromptText(session, text, nil)
	return err
}

// MinPaneCols and MinPaneRows: smaller panes wrap the prompt box and spinner, so their screen is not read for a menu.
const (
	MinPaneCols = 60
	MinPaneRows = 12
)

var menuCapable = map[string]bool{StateBusy: true, StateUnknown: true, StateIdle: true, StateReadyForReview: true}

// MarkNeedsInputFromScreen: after a command left a menu open, the agent waits for an answer whatever state the tab was
// in. True when the tab moved to needs-input.
func (s *Service) MarkNeedsInputFromScreen(tabID string) bool {
	tab, ok := s.cfg.Tabs.Tab(tabID)
	if !ok || tab.Session == "" || !menuCapable[tab.CliState] {
		return false
	}
	d := s.cfg.Panes.PaneDetail(tab.Session)
	if d.Width < MinPaneCols || d.Height < MinPaneRows {
		return false
	}
	content, ok := s.cfg.Panes.Capture(tab.Session)
	if !ok || content == "" || screen.FindMenu(content) == nil {
		return false
	}
	return s.cfg.Events.MenuOnScreen(tabID)
}

// RunCommand runs a slash line in a session and does what follows a run: a confirmed model or effort becomes the
// conversation's launch, a plugin or skill reload makes the catalog stale, and a Claude tab is checked for being stuck.
func (s *Service) RunCommand(in RunInput) RunResult {
	defer func() {
		if in.Provider != ProviderClaude {
			return
		}
		if tab, ok := s.cfg.Tabs.TabOfSession(in.Session); ok {
			go s.cfg.Events.RecheckStuck(tab.ID)
		}
	}()
	unlock := hold(in.Session)
	r := RunCommandLine(in, commandDriver{s}, s.clock)
	unlock()
	body, ok := r.Body.(*RunBody)
	if r.Status != 200 || !ok {
		return r
	}
	if body.Outcome == "confirmed" && body.Applied != nil {
		s.cfg.Events.LaunchChosen(in.Session, *body.Applied)
	}
	if lower := strings.ToLower(body.Command); lower == "/reload-plugins" || lower == "/reload-skills" {
		s.cfg.Events.CommandsReloaded(in.Provider)
	}
	return r
}

// questionOnScreen: the agent waits on its AskUserQuestion dialog (not a permission prompt): a message for it is the
// person's answer in words, delivered through «Chat about this».
func (s *Service) questionOnScreen(session string) bool {
	plain, ok := s.cfg.Panes.Capture(session)
	if !ok {
		return false
	}
	key, _ := screen.LeaveQuestionKey(plain)
	return key != ""
}

// mayTypeAnything: with the terminal off, keys go only to an agent that is there to read them.
func (s *Service) mayTypeAnything(tab Tab) bool {
	if !s.cfg.TerminalOff() {
		return true
	}
	return tab.Provider != "" && s.cfg.Agents.Running(tab) && s.agentInForeground(tab.Session)
}

// agentInForeground: a program other than a bare shell runs in the foreground of the session's pane; false when tmux
// does not say.
func (s *Service) agentInForeground(session string) bool {
	command := s.cfg.Panes.PaneCurrentCommand(session)
	return command != "" && !tmux.SafeShells[command]
}
