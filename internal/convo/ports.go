package convo

import (
	"context"
	"errors"
	"time"

	"github.com/ly-solutions/harnessly/internal/feed"
	"github.com/ly-solutions/harnessly/internal/handoff"
	"github.com/ly-solutions/harnessly/internal/msgindex"
	"github.com/ly-solutions/harnessly/internal/sessionmeta"
	"github.com/ly-solutions/harnessly/internal/shots"
	"github.com/ly-solutions/harnessly/internal/sources"
	"github.com/ly-solutions/harnessly/internal/transcriptindex"
	"github.com/ly-solutions/harnessly/internal/typist"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// The runtime reaches the machine only through these, so a test plays tmux, the process table, the launcher and the
// clock without them.

// Machine is the conversations' panes and processes.
type Machine interface {
	// Pane is the agent pane of a tmux session, nil when the session has none.
	Pane(session string) typist.Pane
	// Probe is what runs in the session now.
	Probe(session string) Probe
}

// StartProber is a Machine whose look at a start of the runtime is believed at once. Probe may take the first sight of
// a missing session for a passing moment and report the agent as still running; at a start, when tmux may have gone
// down with the runtime, that would keep a chat that was at work from being resumed.
type StartProber interface {
	ProbeAtStart(session string) Probe
}

// Probe is the process under a session's pane.
type Probe struct {
	// Session: the tmux session exists.
	Session bool
	// OOMDuringLoss: a fresh kernel OOM kill in this profile coincided with
	// the disappearance of a session we had just seen alive.
	OOMDuringLoss bool
	// Foreground: the agent CLI, not a shell, is in the pane's foreground.
	Foreground bool
	// Shell: a bare shell is in the foreground (the agent exited).
	Shell bool
	// Resumable: the agent has a session to start again on.
	Resumable bool
	// HandOver: the running tool can be handed to the background (Claude: Bash, an MCP call).
	HandOver bool
}

// SessionForgetter is a Machine that keeps something of every session it was asked about (the last probe, a capture
// of a tall dialog). ForgetScreen drops what it kept of the screen of a session whose terminal ended; ForgetSession
// drops everything, for a session nobody will look at again.
type SessionForgetter interface {
	ForgetScreen(session string)
	ForgetSession(session string)
}

// TranscriptForgetter is a Background that keeps a place in every transcript it read: Forget drops the one of a
// conversation that is deleted or whose actor was let go.
type TranscriptForgetter interface {
	Forget(c wire.Conversation)
}

// ChannelForgetter is a Publisher that keeps something for every channel: Forget drops a conversation's channel no
// page holds, and says whether it is gone.
type ChannelForgetter interface {
	Forget(ch wire.Channel) bool
}

// SeqTeller is a Publisher that tells a channel's last seq.
type SeqTeller interface {
	Seq(ch wire.Channel) int64
}

// Profiles knows the backend profiles: another vendor's models behind an agent CLI. A conversation runs on one from its
// start to its end; the profile is on its record as Model.Profile.
type Profiles interface {
	// Lookup says which CLI a profile runs through, whether a key is saved for it and which models it has; ok is false
	// for a profile the machine does not know.
	Lookup(id string) (via wire.Provider, configured bool, models []string, ok bool)
	// Model is the capability record a choice's effort is checked against.
	Model(profile, model string) (wire.AgentModel, bool)
	// OwnsModel says whether the id is a model of some profile, configured or not. A conversation on the CLI's own account
	// is not started on it or switched to it unless that account lists the id too (Deps.vendorOnly): Codex signed in with
	// ChatGPT has the ids of the built-in GPT profile as its own.
	OwnsModel(model string) bool
	// Window is the context window of a model of the profile, in tokens; 0 when the profile or the model is not known.
	Window(profile, model string) int
}

// OwnPlans is what Profiles may say besides: the profile is one more sign-in of the agent CLI itself (another ChatGPT
// account of Codex). Its chats run on a plan of the CLI, whose words name the usage limit and its reset.
type OwnPlans interface {
	OwnPlan(profile string) bool
}

// Input is the agents' structured channel: a message handed over it is a record with the client's id, and the agent's
// own protocol says it has it — nothing is typed and no screen is read. Send returns nil once the agent has the
// message. ErrInputUncertain: it may have it, and only the transcript can say. Any other error: it does not, and the
// message is typed in the terminal as before.
type Input interface {
	Send(ctx context.Context, conv wire.Conversation, m InputMessage) error
}

// InputMessage is a message for Input: ClientID is the message's own id, the same at every try.
type InputMessage struct {
	ClientID string
	Text     string
	Images   []string
	// Steer puts the message into the turn that runs.
	Steer bool
}

// Interrupter is an Input that stops the conversation's running turn itself, instead of an Escape in its terminal.
type Interrupter interface {
	Interrupt(ctx context.Context, conv wire.Conversation) error
}

// Configurer is an Input that changes the model, the effort and the permission mode of the running agent: "" and nil
// leave one as it is.
type Configurer interface {
	Configure(ctx context.Context, conv wire.Conversation, model string, effort *wire.Effort, permission wire.PermissionMode) error
}

// ErrInputUncertain: the channel broke after the message was written, and the agent does not show it.
var ErrInputUncertain = errors.New("the agent's channel did not say whether it took the message")

// Launcher starts agents. Its calls return at once; the steps, the ready and the failure come back through
// Runtime.Launch*.
type Launcher interface {
	Launch(req LaunchRequest) error
	// Resume starts a stopped agent again on its session.
	Resume(conv wire.Conversation) error
}

// SessionEnder is a Launcher that can end the tmux session of a launch that failed, with whatever still runs in it: a
// shell that hung before the agent started runs the launch line when it comes back, and that agent has no chat
// a launch made anew beside a session left alive gave one chat two agents.
type SessionEnder interface {
	EndSession(session string)
}

// SeatChecker is a Launcher that says whether a chat may be given another agent, before its own is stopped for it: the
// tab may be one that cannot change (a check's, one limited to a plan), the CLI not installed or not signed in, the
// profile without a key, its budget spent. "" for a move that may go on. It may read the disk, so it runs off the actor.
type SeatChecker interface {
	CheckSeat(conv wire.Conversation, provider wire.Provider, model wire.Model) wire.RefuseCode
}

// ModeKeeper is a Launcher that keeps the fast and permission modes a chat last ran in on its tab, so the
// next start of its agent, the runtime's own resume at startup too, starts in them again.
type ModeKeeper interface {
	KeepModes(session string, fast bool, permission wire.PermissionMode)
}

// LaunchRequest is a conversation to start.
type LaunchRequest struct {
	ID       string
	Cwd      string
	Provider wire.Provider
	Model    *wire.Model
	// KeptModel: nobody picked Model for this launch, it is the one the conversation forked off runs on. The CLI may no
	// longer list it (a full id out of an old session, a model since renamed), and the agent starts on it all the same,
	// as that conversation's own resume does.
	KeptModel bool
	// ResumeSessionID starts the agent on a session it kept (the model stays the session's own); TranscriptPath is that
	// session's transcript, which the conversation already shows.
	ResumeSessionID string
	TranscriptPath  string
	// Fork starts the agent on a fork of ResumeSessionID made by its CLI (Codex's `fork`): a session of its own with the
	// other's history, found as a fresh one's is. TranscriptPath is "" then.
	Fork bool
	// First is the text the agent starts with as its first prompt (a message the conversation carries by the launch,
	// never typed); "" for none.
	First string
	// Apps are the apps on in the conversation, which its agent starts with (internal/apps); Claude Code and Codex.
	Apps []string
}

// AgentSession is a session an agent CLI kept on the machine.
type AgentSession struct {
	Title          string
	Cwd            string
	TranscriptPath string
}

// Background reads and ends the work an agent runs beside its turn: shells, monitors, subagents.
type Background interface {
	// Tasks are the tasks running now. pane is the agent's screen as the last look saw it ("" when there was none):
	// the footer of an agent that counts its shells is the authority on how many run.
	Tasks(c wire.Conversation, pane string) []wire.BackgroundTask
	// Stop ends a task the agent can no longer be asked about, and returns once it is over; an error when it cannot be
	// found or does not end.
	Stop(c wire.Conversation, taskID string) error
}

// Waker is a Background that also knows the agent's own scheduled wakeup: the chat waits for it as for a task, but it
// is no task a person can open or stop.
type Waker interface {
	// Wakeup is when the pending wakeup comes (epoch ms); 0 when the agent has none.
	Wakeup(c wire.Conversation) wire.Ms
}

// CronKeeper is a Background that also knows the agent's pending cron jobs (Claude Code's CronCreate, /loop with an
// interval). They live only in the agent's session: a chat that holds one is not stopped for standing idle.
type CronKeeper interface {
	// Crons is how many of the agent's cron jobs made since since (epoch ms; 0: any) are still pending. A job made
	// before the agent's process last started died with the process before it.
	Crons(c wire.Conversation, since wire.Ms) int
}

// Closer ends a conversation's pane and its tab: what a deleted conversation leaves behind.
type Closer interface {
	// Close kills the tmux session of the conversation and removes its tab from the layout; it returns once both are done.
	Close(c wire.Conversation) error
}

// Terminals end the conversations' terminals and say what runs in them: terminal.stop and the idle stop (reap.go).
// Every call may touch tmux and /proc, so none runs on an actor.
type Terminals interface {
	// Owned: the session is the agent pane of a chat of this runtime, which it may end — never the session the runtime
	// itself runs in, nor one of a Legacy tab that is no chat, nor one of another program.
	Owned(session string) bool
	// Sample is the process tree under the session's pane now; false when it cannot be read.
	Sample(session string) (PaneSample, bool)
	// Watched: someone has the chat or its terminal open now (a page subscribed to the conversation, a terminal
	// attached to the pane).
	Watched(convID, session string) bool
	// Stop ends the agent and everything under the pane, then the tmux session, and returns once they are gone, with
	// the resident memory they held (0 when unknown).
	Stop(session string) (freedBytes int64, err error)
}

// SessionFinder is a Terminals that says whether a tmux session is there now, not as the last list of the panes had it.
type SessionFinder interface {
	HasSession(session string) bool
}

// PaneSample is the process tree under a pane at one moment.
type PaneSample struct {
	// Root is the pane's own process (its shell).
	Root int
	// Procs are every process of the tree, Root included.
	Procs []Proc
}

// Proc is one process of a pane's tree as /proc tells it.
type Proc struct {
	PID, PPID int
	// Comm is the process's name (/proc/<pid>/comm), Argv its command line.
	Comm string
	Argv []string
	// CPU is the processor time it has used so far (user and system).
	CPU time.Duration
	// RSS is its resident memory in bytes.
	RSS int64
}

// Uploads finds the files the page uploaded before it sent.
type Uploads interface {
	// Resolve is the attachments of ids and their paths on the machine, one per attachment; a refuse code when one is
	// missing or wrong.
	Resolve(ids []string) ([]wire.AttachmentRef, []string, wire.RefuseCode)
}

// TextKeeper is Uploads that can also keep a text the runtime wrote as a file of the message: a long message goes to
// the agent as a file, not a paste (attach.IsLongText). The ref and its path on the machine; false when it could not.
type TextKeeper interface {
	Keep(name string, body []byte) (wire.AttachmentRef, string, bool)
}

// Refs describes the places a message points at that only the machine knows how to name (a design of the library), and
// notes that the conversation points at them (the design lists the chat among its own).
type Refs interface {
	// Line is the agent's line for r, said of conversation conv; a refuse code when r is not there (not-found).
	Line(conv string, r wire.MessageRef) (string, wire.RefuseCode)
}

// Clock is the actors' time: now, and a timer the runner waits on. Tests move it by hand.
type Clock interface {
	typist.Clock
	// After fires once at d from now.
	After(d time.Duration) <-chan time.Time
}

// SystemClock is the wall clock.
type SystemClock struct{ typist.SystemClock }

func (SystemClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// Logger is where the actors write what a person reading the journal needs.
type Logger interface {
	Info(msg string, kv ...any)
	Warn(msg string, kv ...any)
}

// Deps is what a Runtime is built on.
type Deps struct {
	// DesktopMark marks the agent's session (its tmux session) with the Harnessly Desktop the person's prompt came
	// from, nil taking the mark away (internal/desktoporigin); it must not block. nil: nothing is marked.
	DesktopMark func(session string, origin *wire.DesktopOrigin)
	// PersonOf is the address of the person a command's context carries (their page session), "" for the runtime's own
	// person; a new conversation keeps it (wire.Conversation.Person). nil: every chat is the runtime's person's.
	PersonOf func(context.Context) string
	// epoch is the runtime's, set by New: a conversation stamps its agent state with it.
	epoch string
	// startResumes holds a place for each chat resuming its agent after a start (life.go), set by New.
	startResumes chan struct{}
	MachineID    string
	Publisher    Publisher
	// ProjectsChanged is told the machine's whole project list after a project was made, changed or deleted; it must
	// not block. nil: nobody listens.
	ProjectsChanged func([]wire.Project)
	Machine         Machine
	Launcher        Launcher
	// Input is the structured channel some conversations take their messages through; nil types every message.
	Input   Input
	Uploads Uploads
	// Refs names the designs a message points at; nil refuses a design reference (unsupported), the other kinds need none.
	Refs  Refs
	Clock Clock
	Log   Logger
	// Store keeps the conversations and the op answers; nil keeps nothing (tests).
	Store *Store
	// Handoffs keeps private full-history and oversized-text artifacts; nil does not support those handoffs.
	Handoffs *handoff.ArtifactStore
	// Moves names the conversations moved to another machine, which take no more messages; nil names none.
	Moves Moves
	// Source opens a conversation's transcript; nil reads the files of internal/transcript.
	Source func(c wire.Conversation) feed.Source
	// Closer closes the pane and tab of a deleted conversation; nil leaves them.
	Closer Closer
	// Background is where the background tasks come from; nil knows none.
	Background Background
	// Meta reads the effort and the goal off a Claude transcript; nil knows none.
	Meta *sessionmeta.Reader
	// Transcripts reads what a Claude transcript gains once for the feed and the transcript's other readers; nil has
	// the feed read its transcript itself.
	Transcripts *transcriptindex.Index
	// Titler names a conversation from its first message and the agent's first answer, for an agent that wrote no title
	// of its own (Codex, or Claude before it did), and looks at its subject again later (TitleAsk.Now); nil never names
	// one, and the first message stays the title.
	Titler func(ask TitleAsk) (string, error)
	// AutoTitles is the setting of the automatic titles; nil is on. Off, a conversation is named only by a person: by
	// their rename, or by their ask to name it anew.
	AutoTitles func() bool
	// SessionName reads the agent's session index. A legacy name has a zero timestamp.
	SessionName func(c wire.Conversation) (string, time.Time)
	// Spare says whether the plan the conversation runs on has room for a call nobody asked for: false near its limit.
	// nil is always.
	Spare func(c wire.Conversation) bool
	// NextPrompt is the setting of the hint of the next message; nil is off.
	NextPrompt func() wire.NextPromptMode
	// Suggester checks the selected account’s quota and asks its model for that hint, "" when it has none; nil leaves the hints
	// to the agent's own CLI.
	Suggester func(ask SuggestAsk) (string, error)
	// Secret says whether a text holds what looks like a secret: such a hint is not shown. nil finds none.
	Secret func(text string) bool
	// Summarizer writes a few lines on what the agent did in a turn, from the person's message and the agent's replies
	// (never the tools' input or output); nil writes none, and the notification keeps the start of the answer.
	// provider and model are the ones SummaryModel picked, else the chat's provider and ""; the implementation takes its
	// cheap model for "".
	Summarizer func(p wire.Provider, model, message string, replies []string) (string, error)
	// SummaryModel is the setting of the summaries' model; nil is «Авто».
	SummaryModel func() *wire.NoticeSummaryModel
	// Worktree makes a git worktree for a conversation and returns its folder; nil: a git worktree off the HEAD of the
	// repository the folder is in (a folder that is none is used as it is).
	Worktree func(cwd, name string) (string, error)
	// Shots reads the pictures the agent and its subagents looked at off a Claude transcript; nil knows none.
	Shots *shots.Reader
	// PictureRoots are the folders, besides a conversation's own, a picture its messages name may be shown from (Claude's
	// scratchpads, the uploads); nil shows none, the conversation's folder included.
	PictureRoots []string
	// PaneLinks names the services whose links the right pane tells apart. With it a conversation's snapshot and
	// channel carry what the pane reads of it (wire.Pane); nil sends none, and the page reads it by itself.
	PaneLinks *sources.Links
	// Models are the models an agent CLI takes; nil knows none, and the model command then trusts the id's shape.
	Models func(p wire.Provider) []wire.AgentModel
	// Profiles are the backend profiles (Kimi, GLM, Grok) a conversation may run on; nil knows none, and a conversation
	// asked to start on one is refused.
	Profiles Profiles
	// SessionAccount is told the backend profile a session of the agent runs on, once the session is known: the report
	// of spend counts the session to that account. nil tells nobody; a conversation on the CLI's own sign-in is not told.
	SessionAccount func(p wire.Provider, agentSessionID, profile string)
	// AgentSession finds a session the agent CLI kept; nil knows none, and a conversation cannot then be opened on one.
	AgentSession func(p wire.Provider, sessionID string) (AgentSession, bool)
	// AgentSessionForPoll may share negative lookups between stopped chats.
	// Explicit reads and live agents always use AgentSession.
	AgentSessionForPoll func(p wire.Provider, sessionID string) (AgentSession, bool)
	// FolderGone tells a folder that is no more (removed, or not a folder): a conversation asked to start in one is
	// refused{not-found} at once, and its first message stays with the person (GitHub #108). A folder that does not
	// answer (a network disk that hangs) is refused{timeout} as soon as the check gives up, not after the command's
	// whole budget. "" is a folder that is there; nil checks none.
	FolderGone func(dir string) wire.RefuseCode
	// DefaultCwd is the folder a new conversation starts in when the person names none: it goes to the page with the
	// projects. Empty offers none.
	DefaultCwd string
	Limits     wire.Limits
	// Terminals end the conversations' terminals; nil: terminal.stop is refused{unsupported} and nothing is stopped
	// for standing idle.
	Terminals Terminals
	// Index keeps the messages of the conversations for search; nil: nothing is searched.
	Index *msgindex.Index
	// Digest cuts another conversation to about budget characters for a message that points at it (wire.RefChat); nil:
	// such a reference is refused (unsupported).
	Digest func(ctx context.Context, conv string, budget int) (wire.ChatDigest, error)
	// ExportDir is where a conversation is written whole as Markdown for another agent to read; empty: no digest.
	ExportDir string
	// IdleStop is after how long without work a chat's terminal is stopped by itself, read at every sweep; nil or 0
	// never.
	IdleStop func() time.Duration
	// IdleFloor is after how long without activity a Claude chat's terminal is stopped whatever IdleStop says and
	// whoever has the chat open, read at every sweep (life.go, idleWindows); nil or 0: no floor.
	IdleFloor func() time.Duration
	// MemoryShort says the machine is short of memory now, and PressureStop is the floor that holds while it is
	// (0: none). Either nil: memory changes nothing.
	MemoryShort  func() bool
	PressureStop func() time.Duration
	// LegacyLife gives the chats' sessions back to the keepers of the agent tabs (life.go): the tabs' idle sleep and
	// startup resume act on chats too, and the layouts restore their sessions at a start.
	LegacyLife bool
	// Rewinder binds a rewound chat to its new session and keeps the folder's snapshots; nil (or no Terminals): rewind
	// is refused{unsupported}.
	Rewinder Rewinder
	// AutoContinue says which of the runtime's own continuations are on, read each time one is due: after a usage
	// limit resets, after a restart cut a turn short. nil: both on.
	AutoContinue func() (limit, restart bool)
	// Window is the window the agent itself reports for a session — its statusline for Claude, the transcript's
	// model_context_window for Codex — and the tokens its last answer was asked with (0 where it says nothing). nil: the
	// window is guessed from the model id.
	Window func(p wire.Provider, sessionID, transcriptPath string) (used, limit int64)
	// Cost is what a session cost by the agent's own count, in USD (Claude's statusline); 0 where it says nothing. nil:
	// never known.
	Cost func(p wire.Provider, sessionID string) float64
	// Compact is what the agent is set to compact at in a chat of the folder on the model, by its settings: Claude's
	// autoCompactWindow (window, the window it counts compaction from) and Codex's model_auto_compact_token_limit (at,
	// the tokens it compacts at); 0 where nothing is set. nil: nothing is ever set.
	Compact func(p wire.Provider, cwd, model string) (window, at int64)
	// LimitReset is when the provider's usage limit resets by the limits it last reported — the window it ran out of —
	// for a notice that names no time; 0 when they say nothing. profile is the sign-in of the CLI the chat runs on
	// (OwnPlans), "" for the main one. nil: never known.
	LimitReset func(p wire.Provider, profile string, now time.Time) wire.Ms

	// TerminalOff says that the machine's policy keeps the terminal off for the hub; nil: it is on. While it is, a
	// message that would start Claude's bash mode ("!…") is refused{forbidden}, and one queued earlier is not typed
	// (see internal/chatguard, which also guards the pane the typist writes to).
	TerminalOff func() bool

	// AppsOK checks the apps a conversation is asked to turn on: each installed on this machine and working in a chat.
	// It answers the id of the first that is not, or "". nil: no app can be turned on (refused{unsupported}).
	AppsOK func(ids []string) string

	// AppsLive says whether the running agent of a conversation takes its apps changed to ids as it runs: the
	// tools of the apps it did not start with come to it live, their words on its next turn. false (or nil) stops an
	// agent at rest, and the next message brings it back with the apps.
	AppsLive func(rec wire.Conversation, ids []string) bool

	// AlwaysApps are the apps a new chat starts with: the installed ones that ask to be on in every chat. nil or
	// empty: a new chat has none.
	AlwaysApps func() []string

	// Notify hears what a chat's agent did that the person is told of or that is kept for later: the end of a turn
	// (Notice*), a question or permission it waits on. Called on the conversation's actor, so it must not block; nil
	// tells nobody.
	Notify func(n Notice)
}
