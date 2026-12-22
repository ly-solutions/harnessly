package wire

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/ly-solutions/harnessly/internal/jsonlog"
	"github.com/ly-solutions/harnessly/internal/safego"
)

// Service is what the protocol asks of the conversations: convo.Service, which imports this package, has exactly
// these methods (see its comments). NotFound and UnknownCursor on Server tell its errors apart.
// StepsPager is a Service that gives a page of turns with the steps of every turn in it (`…/turns?steps=all`): the
// agent backfills the cluster's copy from it, so a folded turn of a backfilled chat opens from the copy. A
// Service without it answers the plain page.
type StepsPager interface {
	TurnsWithSteps(ctx context.Context, id, beforeTurnID string, limit int) (TurnsPage, error)
}

type Service interface {
	Conversations(ctx context.Context) (ConvsSnapshot, error)
	Conversation(ctx context.Context, id string) (ConvSnapshot, error)
	ConversationAfter(ctx context.Context, id, afterEntryID string) (ConvSnapshot, error)
	Turns(ctx context.Context, id, beforeTurnID string, limit int) (TurnsPage, error)
	TurnEntries(ctx context.Context, id, turnID string) (EntriesPage, error)
	EntryOutput(ctx context.Context, id, entryID string) (OutputPage, error)
	Do(ctx context.Context, device string, cmd Command) CmdResult
}

// ErrRewindTooManyFiles: the folder holds more files than a snapshot takes, so it cannot be compared with one.
var ErrRewindTooManyFiles = errors.New("too many files to compare")

// RewindFilesError: a plan's files could not be counted; the plan beside it stands without them.
type RewindFilesError struct{ Err error }

func (e *RewindFilesError) Error() string { return "rewind files: " + e.Err.Error() }
func (e *RewindFilesError) Unwrap() error { return e.Err }

// RewindSource is the rewinds of the conversations (convo.Runtime).
type RewindSource interface {
	// Plan is what a rewind to the person's message entryID would do. A *RewindFilesError comes with the plan of the
	// conversation alone.
	Plan(ctx context.Context, conv, entryID string) (RewindPlan, error)
	// Rewound is the turns the conversation's rewind n (an index into its Rewinds) left behind, oldest first.
	Rewound(ctx context.Context, conv string, n int) (TurnsPage, error)
}

// Server serves /api/v2: hello, the socket, the commands, the pages and the uploads, on a Service and a machine
// source. Its fields are set before it serves.
type Server struct {
	Hub     *Hub
	Service Service
	Machine MachineSource
	Ops     *OpLog
	Uploads *Uploads
	// Dirs lists the folders offered for a new project; nil: GET /api/v2/dirs is a 404.
	Dirs func(ctx context.Context) ([]Dir, error)
	// Sessions lists the agent sessions of the machine that no conversation holds, the newest first; nil: GET
	// /api/v2/sessions is a 404.
	Sessions func(ctx context.Context) ([]AgentSession, error)
	// Terminals gives the conversations' terminals; nil: /api/v2/terminal and .../terminals are 404s.
	Terminals TerminalSource
	// Voice recognizes a recording (lang is ru, en or auto) and returns its text; nil: POST /api/v2/voice is a 404.
	// ErrVoiceUnavailable: this machine cannot recognize.
	Voice func(ctx context.Context, audio io.Reader, lang, engine string) (Transcript, error)
	// SideChat answers a question about a conversation with a stream of server-sent frames (delta, done, error) written
	// to w, and the refusals of its own (unsupported, no-session, busy); it returns nil once it has written anything.
	// convo.ErrNotFound: the conversation is not here. nil: POST /api/v2/conversations/{id}/side-chat is a 404.
	SideChat func(w http.ResponseWriter, r *http.Request, conv string) error
	// ComputerPlan answers one planning step of an agent on the person's computer with the conversation's own
	// subscription (cmd/runtime/v2_computer_plan.go; its first client, Freefall, is gone): an NDJSON stream of
	// {"type":"delta","text"}, then {"type":"done"} or {"type":"error","message","code"}, written to w with the
	// refusals of its own. It returns nil once it has written anything; convo.ErrNotFound: the conversation is not
	// here. nil: POST /api/v2/conversations/{id}/computer/plan is a 404.
	ComputerPlan func(w http.ResponseWriter, r *http.Request, conv string) error
	// ComputerLive serves the card of the chat's live session (internal/livesession): GET
	// /api/v2/conversations/{id}/computer/live lists its tasks, POST {action: warm} readies it, POST …/live/{task}
	// {action: steer|stop, text?} corrects or stops a task; rest is what follows /live. nil: a 404.
	ComputerLive func(w http.ResponseWriter, r *http.Request, conv string, rest []string) error
	// Rewind says what a rewind to one of the person's messages would do and shows what a rewind left behind; nil:
	// .../rewind and .../rewinds/{n}/turns are 404s.
	Rewind RewindSource
	// HandoffDraft writes the text a handoff or a merge of a conversation carries (an excerpt, a note, a fork's result);
	// ErrDraftUnsupported when there is nothing to make it of. nil: POST …/handoff-draft is a 404.
	HandoffDraft func(ctx context.Context, conv string, req HandoffDraftRequest) (HandoffDraft, error)
	// Move serves /api/v2/move/*: a conversation carried to another machine of the person. It is the cluster's
	// to call, not the page's; nil answers not-found.
	Move http.Handler
	// Tasks is the agent's task list of a conversation; nil: .../tasks is a 404.
	Tasks func(ctx context.Context, conv string) ([]Task, error)
	// Context is how full a conversation's agent window is; nil: .../context is a 404.
	Context func(ctx context.Context, conv string) (ConvContext, error)
	// MessageStatus is the runtime's word on a conversation's messages by their client ids, one per id in order; nil:
	// .../messages is a 404.
	MessageStatus func(ctx context.Context, conv string, ids []string) (MessageStatuses, error)
	// Legacy is the Legacy tab a conversation runs in; nil: .../legacy is a 404.
	Legacy func(ctx context.Context, conv string) (LegacyTab, error)
	// Download hands over files of a conversation to be saved: GET .../download?path=<p>[&path=<p>…][&name=<zip>] sends one
	// file whole or in ranges, a folder or several paths as one zip made while it is sent. It writes the
	// answer itself, with no time budget: a download may take as long as it takes. nil: a 404.
	Download func(w http.ResponseWriter, r *http.Request, conv string)
	// GitSide answers GET .../file-git?path=<p>[&ref=HEAD]: a file as a git revision has it, for the editor's diff
	// nil: a 404.
	GitSide func(w http.ResponseWriter, r *http.Request, conv string)
	// FindText answers GET .../find?q=<text>[&path=<folder>]: the lines of the folder's text files that hold the text,
	// for «Найти в файлах». nil: a 404.
	FindText func(w http.ResponseWriter, r *http.Request, conv string)
	// EntryOp answers POST .../file-op {op, path, name}: a new empty file, a new name or the trash for an entry of
	// «Файлы». nil: a 404.
	EntryOp func(w http.ResponseWriter, r *http.Request, conv string)
	// Files reads the folders of the conversations: .../files lists a folder, .../file reads a text file. nil: both are
	// 404s.
	Files FilesSource
	// Notebook explicitly executes cells of a conversation's notebook; nil: a 404.
	// It owns its execution timeout, which can exceed the ordinary page budget.
	Notebook func(w http.ResponseWriter, r *http.Request, conv string)
	// PaneSelection hears what is selected in a file open in a chat's pane: POST /api/v2/pane-selection. nil: a 404.
	PaneSelection http.Handler
	// FileBytes reads a file's revision and saves a file the viewer edits as bytes (a spreadsheet): GET and PUT
	// /api/v2/file-bytes?path=. nil: a 404.
	FileBytes http.Handler
	// Search finds the messages of the conversations that hold the words of a query; nil: GET /api/v2/search is a 404.
	Search func(ctx context.Context, query string, limit int) (MessageSearch, error)
	// Digest cuts a conversation to a block of about budget characters for another agent's context and writes the whole
	// of it to a file; nil: .../digest is a 404.
	Digest func(ctx context.Context, conv string, budget int) (ChatDigest, error)
	// Glance gives what a conversation said last (the newest message of each side), read from the search index and
	// written nowhere; nil: .../glance is a 404.
	Glance func(ctx context.Context, conv string) (ChatGlance, error)
	// Shot opens a picture the conversation lists in its snapshot's shots; ErrNoShot for any other id. nil: .../shot is
	// a 404.
	Shot func(ctx context.Context, conv, id string) (ShotFile, error)
	// Designly is the machine's design library; nil: /api/v2/designly/* are 404s.
	Designly DesignlySource
	// MachineTool serves the Machine tool: GET /api/v2/machine/stats and POST .../machine/processes/stop; nil: both are
	// 404s.
	MachineTool MachineToolSource
	// Open is where a chip or a link of a conversation opens in the right pane; ErrNothingToOpen for what opens nothing.
	// nil: .../open is a 404.
	Open func(ctx context.Context, conv, ref string) (OpenTarget, error)
	// OpenAll is Open for many refs at once (GET .../open-refs), one answer per ref, nil for what opens nothing; nil:
	// the refs are asked of Open one by one. Both nil: .../open-refs is a 404.
	OpenAll func(ctx context.Context, conv string, refs []string) ([]*OpenTarget, error)
	// Made is what a chat made, opened or changed (GET .../made); nil: it is a 404. A runtime that sets it announces
	// FeatureMade.
	Made func(ctx context.Context, conv string) (ChatMade, error)
	// Apps serves the Apps screen: GET /api/v2/apps; nil: it is a 404.
	Apps AppsSource
	// AgentSettings serves the Settings screen: GET and PATCH /api/v2/agent-settings/<provider>; nil: both are 404s.
	AgentSettings AgentSettingsSource
	// Profiles serves the backend profiles: GET /api/v2/providers, PUT and DELETE .../<id>/key, POST .../<id>/test; nil:
	// all are 404s.
	Profiles ProfilesSource
	// Logins signs the agents in and out: GET/POST/DELETE /api/v2/agents/<provider>/login, POST .../login/code, PUT
	// .../key, POST .../logout; nil: no such routes.
	Logins LoginSource
	// AccountLogins gives the sign-in of one more account of a CLI (`?account=<id>` on the sign-in routes): a home of
	// its own beside the main one. nil, or false for an account it does not know, answers «not found».
	AccountLogins func(p Provider, account string) (LoginSource, bool)
	// RuntimeSettings are the runtime's own settings: GET and PUT /api/v2/runtime-settings; nil: both are 404s.
	RuntimeSettings RuntimeSettingsStore
	// Me is the person of a runtime on its own; nil: /api/v2/me is a 404 (the cluster's gateway answers it itself).
	Me MeStore
	// Looks keeps the pictures of the person's looks (POST/GET /api/v2/me/looks, looks.go); nil: 404s.
	Looks    LookBlobs
	Version  string
	Features []Feature
	Limits   Limits
	// NotFound and UnknownCursor report whether an error of the Service is convo.ErrNotFound, convo.ErrUnknownCursor.
	NotFound      func(error) bool
	UnknownCursor func(error) bool

	// Work is the chats' work the replica socket hands the agent ({"k":"work"}); nil sends none.
	Work WorkFeed
	// Slot is the smart notice's open questions the replica socket hands the agent ({"k":"slot"}); nil sends none.
	Slot WorkFeed
}

// The heartbeat (§2): the page pings every 15 s and calls a socket stale after 20 s without a frame; the runtime
// closes one that sent nothing for SocketIdle, and one that did not say hello within HelloWithin.
//
// A browser stretches the timers of a hidden tab to a minute, so the page's own ping cannot be what keeps its socket.
// The runtime beats by itself: every PingEvery it sends a pong nobody asked for (T is BeatT) to a page it has not
// heard from lately. A page that knows the beat answers it with a ping at once (a frame's handler is not a timer),
// which is the frame the idle limit waits for; a page that does not is kept by SocketIdle being longer than the
// minute between its stretched pings, and the beat is the frame that keeps it from calling the socket dead.
const (
	PingEvery   = 15 * time.Second
	StaleAfter  = 20 * time.Second
	SocketIdle  = 90 * time.Second
	HelloWithin = 10 * time.Second
)

// BeatT is the T of the pong the runtime sends by itself; a page's ping carries its clock, never 0.
const BeatT = 0

// socketIdle is SocketIdle and socketBeat is PingEvery; a test makes them shorter.
var socketIdle, socketBeat atomic.Int64

func init() {
	socketIdle.Store(int64(SocketIdle))
	socketBeat.Store(int64(PingEvery))
}

// The socket's own limits: subscriptions per socket, the largest frame from the page, how much may wait unsent
// before the socket is closed (the page comes back with its cursor), how long one frame may take to write, and the
// size from which frames are compressed.
const (
	MaxSubs      = 64
	readLimit    = 64 << 10
	maxBacklog   = 8 << 20
	writeTimeout = 10 * time.Second
	compressFrom = 1024
)

// Close codes: a restart (new epoch) and a stop are told apart from a page that was too slow to read.
const (
	closeRestart   = websocket.StatusServiceRestart
	closeGoingAway = websocket.StatusGoingAway
	closeSlow      = websocket.StatusPolicyViolation
)

// client is one open socket.
type client struct {
	ws     *websocket.Conn
	device string
	caps   Caps                      // what the page reads of the optional parts (Cap), from the socket's address
	subs   map[Channel]*subscription // under the hub's lock

	mu     sync.Mutex
	queue  [][]byte
	queued int
	closed bool
	wake   chan struct{}
	done   chan struct{}
	once   sync.Once
	// heard is when the page's last frame came, in unix nanoseconds.
	heard atomic.Int64

	// subs are the subscribe and unsubscribe frames in the order they came: a snapshot can take its time (a busy
	// actor, a loaded disk), and the reader that answers pings never waits for one.
	ops chan func()
	// detached: the hub let the socket go (under the hub's lock); it takes no subscription after.
	detached bool
	// workerDone closes when the worker has returned; nil while no worker was started.
	workerDone chan struct{}
}

func (c *client) enqueue(frames ...[]byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.enqueueLocked(frames...)
}

func (c *client) enqueueLocked(frames ...[]byte) {
	if c.closed || len(frames) == 0 {
		return
	}
	for _, f := range frames {
		c.queue = append(c.queue, f)
		c.queued += len(f)
	}
	if c.queued > maxBacklog {
		c.closed = true
		safego.Go("wire socket kill", func() { c.kill(closeSlow, "too far behind") })
		return
	}
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// deliver is the hub's fan-out: held while the subscription waits for its snapshot, queued after.
func (c *client) deliver(s *subscription, frame []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s.hold {
		s.held = append(s.held, frame)
		return
	}
	c.enqueueLocked(frame)
}

// beat sends the runtime's own pong every socketBeat while the page is quiet, until the socket is done.
func (c *client) beat() {
	every := time.Duration(socketBeat.Load())
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-t.C:
			// A page that pings on time has just been answered: it needs no other frame.
			if time.Since(time.Unix(0, c.heard.Load())) < every/2 {
				continue
			}
			c.send(PongFrame{T: BeatT})
		}
	}
}

func (c *client) send(v any) {
	b, err := Marshal(v)
	if err != nil {
		jsonlog.Log("error", "v2: frame does not encode", jsonlog.F{K: "error", V: err.Error()})
		return
	}
	c.enqueue(b)
}

// kill closes the socket with a close frame; cut drops its connection without one.
func (c *client) kill(code websocket.StatusCode, reason string) {
	c.once.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		close(c.done)
		safego.Go("wire socket close", func() { _ = c.ws.Close(code, reason) })
	})
}

func (c *client) cut() {
	c.once.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		close(c.done)
		_ = c.ws.CloseNow()
	})
}

// worker runs the subscription operations one after another.
func (c *client) worker() {
	defer close(c.workerDone)
	for {
		select {
		case <-c.done:
			return
		case f := <-c.ops:
			select {
			case <-c.done: // the socket went while the operation waited its turn
				return
			default:
			}
			f()
		}
	}
}

// later queues a subscription operation behind the earlier ones; a page that sends more than it may is cut off.
func (c *client) later(f func()) {
	select {
	case c.ops <- f:
	default:
		c.kill(closeSlow, "too many frames")
	}
}

func (c *client) writer(ctx context.Context) {
	for {
		select {
		case <-c.done:
			return
		case <-c.wake:
		}
		c.mu.Lock()
		batch := c.queue
		c.queue, c.queued = nil, 0
		c.mu.Unlock()
		for _, f := range batch {
			wctx, cancel := context.WithTimeout(ctx, writeTimeout)
			err := c.ws.Write(wctx, websocket.MessageText, f)
			cancel()
			if err != nil {
				c.cut()
				return
			}
		}
	}
}

// Socket serves GET /api/v2/socket: one socket per machine and page, its channels by subscription.
func (s *Server) Socket(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// The page's session is checked before (the same as the Legacy sockets'); the cluster's gateway is in front.
		InsecureSkipVerify:   true,
		CompressionMode:      websocket.CompressionContextTakeover,
		CompressionThreshold: compressFrom,
	})
	if err != nil {
		return
	}
	ws.SetReadLimit(readLimit)
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	defer cancel()
	c := &client{ws: ws, caps: CapsOf(r), subs: map[Channel]*subscription{}, wake: make(chan struct{}, 1), done: make(chan struct{}),
		ops: make(chan func(), 4*MaxSubs)}
	safego.Go("wire socket done", func() {
		<-c.done
		cancel()
	})
	s.Hub.attach(c)
	defer func() {
		// The socket is closed first, and its worker is waited for: an operation of the queue that ran after the detach
		// would put the socket back on its channels and on the machine's demand for good.
		c.kill(websocket.StatusNormalClosure, "")
		if c.workerDone != nil {
			<-c.workerDone
		}
		s.Hub.detach(c)
	}()
	// A writer or a worker that died leaves a socket that says nothing: it is closed, and the page connects again.
	safego.Go("wire socket writer", func() {
		if !safego.Run("wire socket writer", func() { c.writer(ctx) }) {
			c.kill(websocket.StatusInternalError, "internal error")
		}
	})

	if !s.hello(ctx, c) {
		return
	}
	c.workerDone = make(chan struct{})
	safego.Go("wire socket worker", func() {
		if !safego.Run("wire socket worker", c.worker) {
			c.kill(websocket.StatusInternalError, "internal error")
		}
	})
	c.heard.Store(time.Now().UnixNano())
	safego.Go("wire socket beat", c.beat)
	for {
		rctx, rcancel := context.WithTimeout(ctx, time.Duration(socketIdle.Load()))
		typ, b, err := ws.Read(rctx)
		rcancel()
		if err != nil {
			return
		}
		c.heard.Store(time.Now().UnixNano())
		if typ != websocket.MessageText {
			c.send(ErrorFrame{Code: FrameErrProto})
			continue
		}
		s.frame(ctx, c, b)
	}
}

// hello waits for the page's hello and answers welcome; false when the socket is done.
func (s *Server) hello(ctx context.Context, c *client) bool {
	rctx, cancel := context.WithTimeout(ctx, HelloWithin)
	defer cancel()
	_, b, err := c.ws.Read(rctx)
	if err != nil {
		return false
	}
	f, err := DecodeClientFrame(b)
	hello, ok := f.(HelloFrame)
	if err != nil || !ok {
		// Written here, not queued: the page reads why before the close.
		b, _ := json.Marshal(ErrorFrame{Code: FrameErrProto})
		wctx, wcancel := context.WithTimeout(ctx, writeTimeout)
		_ = c.ws.Write(wctx, websocket.MessageText, b)
		wcancel()
		c.kill(websocket.StatusProtocolError, "hello first")
		return false
	}
	c.device = hello.Device
	snap, err := s.Machine.Snapshot(ctx, false)
	if err != nil {
		jsonlog.Log("warn", "v2: no machine for welcome", jsonlog.F{K: "error", V: err.Error()})
		c.kill(websocket.StatusInternalError, "no machine")
		return false
	}
	c.send(WelcomeFrame{Proto: Proto, Epoch: s.Hub.Epoch(), ServerTime: time.Now().UnixMilli(), Machine: snap.Machine,
		Features: s.Features, Limits: s.Limits})
	return true
}

// frame answers one frame after hello.
func (s *Server) frame(ctx context.Context, c *client, b []byte) {
	f, err := DecodeClientFrame(b)
	if err != nil {
		var head struct {
			F  FrameKind `json:"f"`
			Ch Channel   `json:"ch"`
		}
		if json.Unmarshal(b, &head) == nil && (head.F == FrameSub || head.F == FrameUnsub) && !head.Ch.Valid() {
			c.send(ErrorFrame{Ch: "", Code: FrameErrBadChannel})
			return
		}
		c.send(ErrorFrame{Code: FrameErrProto})
		return
	}
	switch f := f.(type) {
	case PingFrame:
		c.send(PongFrame(f))
	case UnsubFrame:
		c.later(func() { s.Hub.unsubscribe(c, f.Ch) })
	case SubFrame:
		c.later(func() { s.sub(ctx, c, f) })
	default: // a second hello
		c.send(ErrorFrame{Code: FrameErrProto})
	}
}

// sub subscribes c to a channel: the missed events from the ring when the cursor allows, else a snapshot — "after"
// the entry cursor of a conversation when the transcript has it, else whole. A conversation's replay is followed by a
// snapshot "after" it that adds no turns and no entries: the page learns that it has caught up (a replay of nothing
// is otherwise silent) and gets the state of now with it.
func (s *Server) sub(ctx context.Context, c *client, f SubFrame) {
	s.Hub.unsubscribe(c, f.Ch)
	if s.unknownProvider(ctx, c.caps, f.Ch) {
		c.send(ErrorFrame{Ch: f.Ch, Code: FrameErrNotFound})
		return
	}
	s.Hub.mu.Lock()
	n := len(c.subs)
	s.Hub.mu.Unlock()
	if n >= MaxSubs {
		c.send(ErrorFrame{Ch: f.Ch, Code: FrameErrTooManySubs})
		return
	}
	sub, seq, replayed := s.Hub.subscribe(c, f.Ch, f.Epoch, f.AfterSeq)
	if sub == nil { // the socket is gone
		return
	}
	load := f.Opts != nil && f.Opts.Load != nil && *f.Opts.Load
	if f.Ch == ChannelMachine {
		s.Hub.machineDemand(sub, true, load)
	}
	if replayed {
		if _, conv := f.Ch.ConvID(); conv {
			s.caughtUp(ctx, sub, f.Ch, seq)
		}
		return
	}
	snap, code := s.snapshot(ctx, f, seq, load)
	if code != "" {
		s.Hub.unsubscribe(c, f.Ch)
		c.send(ErrorFrame{Ch: f.Ch, Code: code})
		return
	}
	b, err := Marshal(snapshotFor(snap, c.caps))
	if err != nil {
		jsonlog.Log("error", "v2: snapshot does not encode", jsonlog.F{K: "ch", V: string(f.Ch)}, jsonlog.F{K: "error", V: err.Error()})
		s.Hub.unsubscribe(c, f.Ch)
		c.send(ErrorFrame{Ch: f.Ch, Code: FrameErrNotFound})
		return
	}
	s.Hub.release(sub, b)
}

// unknownProvider tells whether ch is the channel of a conversation whose provider the page does not know: a page
// without CapAntigravity never learned of such a chat from the lists, and a link to it is not found for it, as a
// turn the agent answers would name the provider and the page's decoder would refuse the frame (GitHub #115).
func (s *Server) unknownProvider(ctx context.Context, caps Caps, ch Channel) bool {
	id, conv := ch.ConvID()
	if caps.Antigravity || !conv {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(s.Limits.CmdBudgetMs)*time.Millisecond)
	defer cancel()
	cs, err := s.Service.Conversations(ctx)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(cs.Conversations, func(c Conversation) bool { return c.ID == id && c.Provider == ProviderAntigravity })
}

// caughtUp ends a conversation's replay with its snapshot "after" the events replayed; when the conversation does not
// answer, the replay stands alone, as before.
func (s *Server) caughtUp(ctx context.Context, sub *subscription, ch Channel, seq int64) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(s.Limits.CmdBudgetMs)*time.Millisecond)
	defer cancel()
	id, _ := ch.ConvID()
	cv, err := s.Service.Conversation(ctx, id)
	if err != nil {
		s.Hub.release(sub, nil)
		return
	}
	cv.Turns, cv.Entries, cv.BeforeTurnID = []Turn{}, []Entry{}, nil
	cv = FitConv(cv)
	b, err := Marshal(snapshotFor(SnapshotFrame{Ch: ch, Seq: seq, Mode: SnapshotAfter, Conv: &cv}, sub.c.caps))
	if err != nil {
		b = nil
	}
	s.Hub.release(sub, b)
}

func (s *Server) snapshot(ctx context.Context, f SubFrame, seq int64, load bool) (SnapshotFrame, FrameErrorCode) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(s.Limits.CmdBudgetMs)*time.Millisecond)
	defer cancel()
	snap := SnapshotFrame{Ch: f.Ch, Seq: seq, Mode: SnapshotReplace}
	switch f.Ch {
	case ChannelMachine:
		m, err := s.Machine.Snapshot(ctx, load)
		if err != nil {
			return snap, FrameErrNotFound
		}
		snap.Machine = &m
	case ChannelConvs:
		cs, err := s.Service.Conversations(ctx)
		if err != nil {
			return snap, FrameErrNotFound
		}
		cs = FitConvs(cs)
		snap.Convs = &cs
	default:
		id, _ := f.Ch.ConvID()
		var cv ConvSnapshot
		err := errUnknown
		if f.AfterEntryID != "" {
			cv, err = s.Service.ConversationAfter(ctx, id, f.AfterEntryID)
			if err == nil {
				snap.Mode = SnapshotAfter
			}
		}
		if err != nil && (f.AfterEntryID == "" || s.UnknownCursor(err)) {
			cv, err = s.Service.Conversation(ctx, id)
		}
		if err != nil {
			if !s.NotFound(err) {
				jsonlog.Log("warn", "v2: conversation snapshot failed", jsonlog.F{K: "ch", V: string(f.Ch)}, jsonlog.F{K: "error", V: err.Error()})
			}
			return snap, FrameErrNotFound
		}
		cv = FitConv(cv)
		snap.Conv = &cv
	}
	return snap, ""
}

var errUnknown = errors.New("v2: not asked yet")
