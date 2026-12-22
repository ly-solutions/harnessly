// Package dot implements the proactive agent «Dot» in the hub:
//   - Hub-side watch_items (reminders with 14d TTL and 1-level cases with wake_at alarms) and item_links (stable ID + 3-line summary)
//   - Deterministic 0-token delta filter (drops done/closed, empty, stale >14d backlog, duplicates, and active chats)
//   - Hidden background worker pool capped at 2 active slots per person, 15m hard timeout, limitContinue=false,
//     and code-enforced read-only+draft safety mode for external inputs
//   - Calm unified chat stream with Dot + urgent push delivery even when the person's laptop sleeps.
package dot

import (
	"context"
	"encoding/json"
	"github.com/ly-solutions/harnessly/internal/watchspec"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/jobs"
	"github.com/ly-solutions/harnessly/internal/hub/link"
	"github.com/ly-solutions/harnessly/internal/hub/ratelimit"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Switch is the rollout switch for Dot (docs/hub/rollout-switches.md): off for a person, every Dot endpoint answers 404.
const Switch = "hub-dot"

// SwitchCodeWork is the per-person rollout switch enabling «Метис пишет код» (SafetyFull in start_task chats).
const SwitchCodeWork = "hub-dot-code-work"

const (
	// MaxActiveSlotsPerUser caps concurrent hidden background workers per person.
	MaxActiveSlotsPerUser = 6
	// WorkerTimeout is the hard execution timeout for every background worker run.
	WorkerTimeout = 15 * time.Minute
	// ReminderTTL is how long a fired reminder stays before automatic cleanup.
	ReminderTTL = 14 * 24 * time.Hour
	// StaleDeltaAge drops old backlog events without fresh activity (0 tokens).
	StaleDeltaAge = 14 * 24 * time.Hour
	// StaleChatAge: a chat's message older than this is not sorted: a catch-up load after a pause or of a
	// new account must not pour the past into the sorting.
	StaleChatAge = 6 * time.Hour
	// TickEvery is how often the hub checks due alarms, expired reminders, and timed-out workers.
	TickEvery = 15 * time.Second

	maxBodyBytes   = 64 << 10
	maxMessagesOut = 100
	maxWatchItems  = 200
	startTimeout   = 45 * time.Second
)

// Watch item kinds.
const (
	KindReminder = "reminder"
	KindCase     = "case"
	// KindWatcher is a watcher on the bus. It is not a case: the lists of cases (ListWatchItems, «На
	// контроле», matchCases) leave it out, so watchers never push cases out of their window.
	KindWatcher = "watcher"
)

// Watch item statuses.
const (
	StatusActive   = "active"
	StatusFired    = "fired"
	StatusDone     = "done"
	StatusArchived = "archived"
)

// Source ownership & worker safety modes.
const (
	SourceOwn      = "own"
	SourceExternal = "external"

	SafetyFull          = "full"
	SafetyReadOnlyDraft = "read_only_draft"
)

// Worker run statuses & trigger kinds.
const (
	RunQueued  = "queued"
	RunRunning = "running"
	RunDone    = "done"
	RunFailed  = "failed"
	RunSkipped = "skipped"

	TriggerWake      = "wake"
	TriggerDelta     = "delta"
	TriggerUserReply = "user_reply"
)

// Message roles.
const (
	RoleDot  = "dot"
	RoleUser = "user"
)

// Link reference kinds.
const (
	RefChat  = "chat"
	RefMR    = "mr"
	RefBoard = "board"
	RefIssue = "issue"
	RefDoc   = "doc"
	RefURL   = "url"
)

// Gate checks rollout switches (switches.Store).
type Gate interface {
	On(ctx context.Context, feature, person, machine string) bool
}

// Linker dispatches commands to a person's connected machine.
type Linker interface {
	Get(machineID string) *link.Link
	Do(ctx context.Context, machineID, op string, params any, timeout time.Duration) (json.RawMessage, error)
}

// BellFunc delivers an urgent notice into the person's bell of the hub.
type BellFunc func(ctx context.Context, userID, email, icon, key, title, text, link string) bool

// TelegramFunc pushes a short text to the person's own Telegram and reports whether it was sent.
type TelegramFunc func(ctx context.Context, userID, text string) bool

// SendTelegramFunc sends a confirmed draft reply to a specific Telegram chat through the person's own connection.
type SendTelegramFunc func(ctx context.Context, userID, chatID, text string) error

// Deps configures the Dot service.
type Deps struct {
	// FilterKey is the OpenRouter key of the cheap filter: with it the hub judges the events whose text
	// it has itself; without it, and for a chat whose text stays on the machine, a machine judges.
	FilterKey string
	// EventContent is the sealed text of a bus event (the message and what its attachments say); nil or
	// empty: the hub has no text of it and a machine reads it.
	EventContent        func(ctx context.Context, owner, eventID string) (string, error)
	RecentWork          func(ctx context.Context, owner, query string, from, through time.Time) ([]hubproto.HistorySearchHit, error)
	DB                  *store.DB
	Sources             *sources.Service
	Bus                 *eventbus.Bus
	Jobs                *jobs.Service
	Gate                Gate
	ExplicitAutomations func(context.Context, string) bool
	Links               Linker
	Limiter             *ratelimit.Limiter
	Require             func(func(http.ResponseWriter, *http.Request, *auth.Principal) error) httpx.Handler
	Bell                BellFunc
	Telegram            TelegramFunc
	SendTelegram        SendTelegramFunc
	RoutineResult       func(context.Context, RoutineResult) (RoutineDisplay, error)
	Log                 *slog.Logger
	// PersonName stands for the person's name where the hub has no user to ask: the evals' stand.
	PersonName string
	// StandSwitches are the rollout switches the evals' stand has on for its person, where the hub has no user and no
	// gate to ask: a scenario of a switched feature renders the prompt that person's runs get.
	StandSwitches []string
	// Now overrides the clock in tests.
	Now func() time.Time
	// ChatDebounce is the quiet window before a newly arrived chat.message starts sorting: consecutive messages in a
	// private chat or live exchange coalesce into one run instead of racing parallel workers. Zero in tests.
	ChatDebounce time.Duration
	// EnvPrefix starts every variable the worker is given: the machine's runtime lets a started chat set only its own
	// prefix's (RUNTIME_START_ENV_PREFIX), HARNESS_ by default, another where the operator set one. EnvPrefixOf reads it off
	// the hub's automations token variable, which is set to match it.
	EnvPrefix string
	// TokenEnv is the variable of the run's report token; EnvPrefix + DOT_TOKEN when empty.
	TokenEnv string
	// PortEnv is the variable the machine agent puts its port in (HUB_AUTOMATIONS_PORT_ENV).
	PortEnv string
	// WatcherCall and WatcherCheck replace how watchers read connections and ask models (tests, evals); nil: the
	// connections' broker and a cheap model on one of the person's machines.
	WatcherCall  watchspec.Caller
	WatcherCheck watchspec.Checker
	// DeliverToChat replaces how a watcher's message reaches the chat that made it (tests); nil: peers.deliver.
	DeliverToChat func(ctx context.Context, owner, machine, chat, text string) error
}

// EnvPrefixOf is the prefix of a variable's name: its first word with the underscore, "" for a name without one.
func EnvPrefixOf(name string) string {
	if i := strings.Index(name, "_"); i > 0 {
		return name[:i+1]
	}
	return ""
}

// The areas of a message: the person's work, or the rest of their life (friends, family, trips, sport, purchases).
const (
	AreaWork = "work"
	AreaLife = "life"
)

// Service is the hub-side Dot coordinator.
type Service struct {
	automationCatalog sync.Map // owner + machine ID -> *modelProbe
	d                 Deps
	// sourceSearcher searches places outside the hub for FederatedSearch (Metis vNext); nil uses the built-in Telegram adapter.
	// Set once at start (SetSourceSearcher), never while serving.
	sourceSearcher SourceSearcher
	// linkSweep is when AutoLinkChats last looked at the chats (Unix ms); 0 until the first sweep of this process.
	linkSweep       atomic.Int64
	entitySweep     atomic.Int64
	dailyScoutSweep atomic.Int64
	costSweep       atomic.Int64
	recoverySweep   atomic.Int64
	questionSweep   atomic.Int64
	// caseDaily and caseWeekly are when this process last ran the upkeep of cases.
	caseDaily   atomic.Int64
	caseWeekly  atomic.Int64
	dispatching atomic.Uint64 // active pass plus coalesced requests during that pass
	replayPass  atomic.Bool
	running     atomic.Bool
	// starts are the task chats this process started on its own lately (person|KEY → when): a guard against two
	// workers of one person starting the same task at once, and the hourly limit.
	starts autoStarts
	// filterFails counts the filter's failed calls in a row; filterPauseUntil (Unix ms) stops calling the API after
	// too many of them: the runs wait in the queue instead of passing unjudged.
	filterFails      atomic.Int32
	filterPauseUntil atomic.Int64
}

// New creates a Dot service.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	if d.EnvPrefix == "" {
		d.EnvPrefix = "HARNESS_"
	}
	if d.TokenEnv == "" {
		d.TokenEnv = d.EnvPrefix + "DOT_TOKEN"
	}
	if d.PortEnv == "" {
		d.PortEnv = d.EnvPrefix + "AGENT_REPORT_PORT"
	}
	return &Service{d: d}
}

// WatchItem is a reminder (TTL 14d after firing) or 1-level case kept in Hub memory-tracker.
type WatchItem struct {
	Paused      bool       `json:"paused,omitempty"`
	ID          string     `json:"id"`
	UserID      string     `json:"userId"`
	Kind        string     `json:"kind"`
	ParentID    string     `json:"parentId,omitempty"`
	Title       string     `json:"title"`
	Notes       string     `json:"notes,omitempty"`
	ExternalRef string     `json:"externalRef,omitempty"`
	SourceKind  string     `json:"sourceKind"`
	Status      string     `json:"status"`
	WakeAt      int64      `json:"wakeAt,omitempty"`
	ExpiresAt   int64      `json:"expiresAt,omitempty"`
	CreatedAt   int64      `json:"createdAt"`
	UpdatedAt   int64      `json:"updatedAt"`
	Expectation bool       `json:"expectation,omitempty"`
	Links       []ItemLink `json:"links,omitempty"`
}

// ItemLink attaches a stable session/MR/board/issue reference and a 3-line summary to a WatchItem.
type ItemLink struct {
	ID            string `json:"id"`
	ItemID        string `json:"itemId"`
	UserID        string `json:"userId"`
	RefKind       string `json:"refKind"`
	RefID         string `json:"refId"`
	Title         string `json:"title,omitempty"`
	Summary3Lines string `json:"summary3Lines,omitempty"`
	CreatedAt     int64  `json:"createdAt"`
	UpdatedAt     int64  `json:"updatedAt"`
}

// Attachment is an optional calm preview card embedded inside a Dot message (diff, draft, table).
type Attachment struct {
	Kind       string            `json:"kind"`           // "diff" | "draft" | "reconcile" | "doc"
	Tone       string            `json:"tone,omitempty"` // "term" | "draft" | "dark"
	Icon       string            `json:"icon,omitempty"` // hx-icon name
	Title      string            `json:"title"`
	Subtitle   string            `json:"subtitle,omitempty"`
	Preview    string            `json:"preview,omitempty"`
	Lines      []string          `json:"lines,omitempty"`
	DetailCode string            `json:"detailCode,omitempty"`
	DetailRows []AttachmentRow   `json:"detailRows,omitempty"`
	Meta       map[string]string `json:"meta,omitempty"`
}

// AttachmentRow is a key/value row for structured reconciliation previews in the right pane.
type AttachmentRow struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// ActionButton is an inline action shown under a Dot message.
type ActionButton struct {
	Sending  bool   `json:"sending,omitempty"`
	ID       string `json:"id"`
	Label    string `json:"label"`
	Primary  bool   `json:"primary,omitempty"`
	Kind     string `json:"kind,omitempty"` // "ack" | "merge" | "send" | "open_pane" | "edit" | "dismiss" | "next_step"
	Done     bool   `json:"done,omitempty"`
	DoneText string `json:"doneText,omitempty"`
	Payload  string `json:"payload,omitempty"`
	// Chat is the runner a start_task started: the feed draws its live work, then its result, in place.
	Chat *TaskChat `json:"chat,omitempty"`
}

// TaskChat is a chat started on a machine to do a task.
type TaskChat struct {
	Machine   string `json:"machine"`
	Conv      string `json:"conv"`
	StartedAt int64  `json:"startedAt"`
	Key       string `json:"key,omitempty"`
}

// Message is one entry in the person's Dot chat stream.
type Message struct {
	episode         *publication // not part of the wire format
	caseRetired     bool
	CaseVersion     int            `json:"caseVersion,omitempty"`
	ThreadID        string         `json:"threadId,omitempty"`
	Result          *Result        `json:"result,omitempty"`
	ReplyTo         string         `json:"replyTo,omitempty"`
	Pinned          bool           `json:"pinned,omitempty"`
	ID              string         `json:"id"`
	UserID          string         `json:"userId"`
	Role            string         `json:"role"`
	Body            string         `json:"body"`
	StepNote        string         `json:"stepNote,omitempty"`
	Attachment      *Attachment    `json:"attachment,omitempty"`
	Actions         []ActionButton `json:"actions,omitempty"`
	SourceKind      string         `json:"sourceKind"`
	WatchItemID     string         `json:"watchItemId,omitempty"`
	WorkerChatID    string         `json:"workerChatId,omitempty"`
	WorkerMachineID string         `json:"workerMachineId,omitempty"`
	TelegramSentAt  int64          `json:"telegramSentAt,omitempty"`
	CreatedAt       int64          `json:"createdAt"`
	// Area is the part of the person's life the message is about: work or life ("" — not said).
	Area string `json:"area,omitempty"`
	// Importance is how much the message matters to the person now, 1 (noise for the digest) to 5 (a person waits, money,
	// prod, today's deadline); 0 — not judged. ImportanceWhy says why in one line.
	Importance    int    `json:"importance,omitempty"`
	ImportanceWhy string `json:"importanceWhy,omitempty"`
	// Feedback is the person's active mark on the card: a dislike's reason or «important».
	Feedback string `json:"feedback,omitempty"`
	// Self-cleaning feed & Last-Mile prepared action.
	CardHidden     bool                      `json:"cardHidden,omitempty"`
	CardAction     string                    `json:"cardAction,omitempty"` // keep | hide | replace_with_outcome | update_cta | prepared_confirmed
	PreparedAction *dotreport.PreparedAction `json:"preparedAction,omitempty"`
	// Multi-reaction tags on the card: 3 layers (tag | signal | command).
	Tags []CardTag `json:"tags,omitempty"`
}

// CardTag is one active multi-reaction tag on a feed card.
type CardTag struct {
	ID        string `json:"id"`
	MessageID string `json:"messageId"`
	Tag       string `json:"tag"`
	Layer     string `json:"layer"` // tag | signal | command
	Note      string `json:"note,omitempty"`
	CreatedAt int64  `json:"createdAt"`
}

// WorkerRun tracks one hidden background worker execution.
type WorkerRun struct {
	BackgroundProvider string `json:"backgroundProvider,omitempty"`
	RecoverAt          int64  `json:"recoverAt,omitempty"`
	ID                 string `json:"id"`
	UserID             string `json:"userId"`
	TriggerKind        string `json:"triggerKind"`
	SourceKind         string `json:"sourceKind"`
	SafetyMode         string `json:"safetyMode"`
	DedupeKey          string `json:"dedupeKey,omitempty"`
	Status             string `json:"status"`
	SkipReason         string `json:"skipReason,omitempty"`
	PromptContext      string `json:"promptContext,omitempty"`
	MachineID          string `json:"machineId,omitempty"`
	ConversationID     string `json:"conversationId,omitempty"`
	WatchItemID        string `json:"watchItemId,omitempty"`
	TimeoutAt          int64  `json:"timeoutAt,omitempty"`
	Error              string `json:"error,omitempty"`
	CreatedAt          int64  `json:"createdAt"`
	StartedAt          int64  `json:"startedAt,omitempty"`
	FinishedAt         int64  `json:"finishedAt,omitempty"`
}

// DeltaEvent is a fresh inbound event submitted to the Hub deterministic code filter before any LLM call.
type DeltaEvent struct {
	Source         string   `json:"source"`                   // "youtrack" | "gitlab" | "telegram" | "mail" | "calendar" | "github"
	SourceKind     string   `json:"sourceKind,omitempty"`     // "own" | "external"
	ExternalRef    string   `json:"externalRef,omitempty"`    // e.g. "PROJ-1234", "MR !1184"
	ExternalStatus string   `json:"externalStatus,omitempty"` // e.g. "Done", "Closed", "Open"
	DedupeKey      string   `json:"dedupeKey,omitempty"`
	Title          string   `json:"title,omitempty"`
	Text           string   `json:"text,omitempty"`
	UpdatedAt      int64    `json:"updatedAt,omitempty"` // Unix ms
	Urgent         bool     `json:"urgent,omitempty"`
	ActiveChatRefs []string `json:"activeChatRefs,omitempty"`
}

// FilterDecision is the deterministic 0-token outcome of EvaluateDelta.
type FilterDecision struct {
	Allow      bool   `json:"allow"`
	Reason     string `json:"reason,omitempty"`
	SourceKind string `json:"sourceKind"`
	SafetyMode string `json:"safetyMode"`
	DedupeKey  string `json:"dedupeKey"`
}

// StateResponse is returned by GET /api/dot/state.
type StateResponse struct {
	ReadThrough       *readCursor     `json:"readThrough,omitempty"`
	WindowStart       string          `json:"windowStart,omitempty"`
	UnreadAfterWindow int             `json:"unreadAfterWindow,omitempty"`
	Threads           []ThreadSummary `json:"threads,omitempty"`
	PinnedMessages    []Message       `json:"pinnedMessages"`
	Activity          string          `json:"activity,omitempty"`
	Sources           []SourceRow     `json:"sources,omitempty"`
	Watched           *int            `json:"watched,omitempty"` // how many connections Metis hears from (watchedSources)
	Paused            bool            `json:"paused"`
	ActiveSlots       int             `json:"activeSlots"`
	MaxSlots          int             `json:"maxSlots"`
	Messages          []Message       `json:"messages"`
	WatchItems        []WatchItem     `json:"watchItems"`
	Rules             []Rule          `json:"rules,omitempty"`
	RulePresets       []RulePreset    `json:"rulePresets,omitempty"`
	WorkStepFloor     int             `json:"workStepFloor,omitempty"`
}

// WatchUpsertSpec is a watch item (reminder or case) proposed by a Dot worker in its report.
type WatchUpsertSpec struct {
	Kind        string `json:"kind,omitempty"`
	ParentID    string `json:"parentId,omitempty"`
	ParentRef   string `json:"parentRef,omitempty"`
	ParentTitle string `json:"parentTitle,omitempty"`
	Title       string `json:"title"`
	Notes       string `json:"notes,omitempty"`
	ExternalRef string `json:"externalRef,omitempty"`
	WakeAt      int64  `json:"wakeAt,omitempty"`
	WakeRaw     string `json:"wake,omitempty"`
}

// WorkerReport is sent by a hidden Dot worker when it finishes.
type WorkerReport struct {
	scoutBody string
	// Preserve the worker's explicit quiet verdict across the high-importance
	// fallback. Only the hub can check subsequent activity of this owner.
	requestedQuiet   bool
	ThreadSummary    bool              `json:"threadSummary,omitempty"`
	Result           *Result           `json:"result,omitempty"`
	RunID            string            `json:"runId"`
	ResultToken      string            `json:"resultToken"`
	Quiet            bool              `json:"quiet,omitempty"`
	Body             string            `json:"body,omitempty"`
	StepNote         string            `json:"stepNote,omitempty"`
	Attachment       *Attachment       `json:"attachment,omitempty"`
	Actions          []ActionButton    `json:"actions,omitempty"`
	RoutineState     *string           `json:"routineState,omitempty"`
	RoutineArtifacts []map[string]any  `json:"routineArtifacts,omitempty"`
	WatchPlan        json.RawMessage   `json:"watchPlan,omitempty"`
	WatchUpserts     []WatchUpsertSpec `json:"watchUpserts,omitempty"`
	WatchDone        []string          `json:"watchDone,omitempty"`
	RuleUpserts      []RuleUpsertSpec  `json:"ruleUpserts,omitempty"`
	RuleDeletes      []string          `json:"ruleDeletes,omitempty"`
	AutoStartTask    bool              `json:"autoStartTask,omitempty"`
	// Deed: what AutoStartTask starts is a promise of the person's team made in a chat (a promo code, a short link, a
	// prepared mailing), not a task of code (promises.go).
	Deed          bool   `json:"deed,omitempty"`
	Urgent        bool   `json:"urgent,omitempty"`
	Error         string `json:"error,omitempty"`
	Area          string `json:"area,omitempty"`
	Importance    int    `json:"importance,omitempty"`
	ImportanceWhy string `json:"importanceWhy,omitempty"`
}
