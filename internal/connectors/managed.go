package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/privatefile"
)

// The managed path (docs/hub/sources.md): a connection the hub keeps and binds to this machine. The hub owns
// its definition and its state; the runner here only polls its sources. Instead of the local state file and the
// destinations, each source writes its batches as frames on disk (dir/managed/<source>.json) and commits them to the
// hub one at a time, in order: a frame is written before it is sent and sent again unchanged until the hub answers, the
// next poll goes on from the cursor of the last frame, and the cursor on this disk never runs ahead of the hub — it
// lives only in frames. A connection that is not managed runs as before (runner.go), untouched by any of this.

// HubSources sends a batch to the hub's /agent/sources (through the machine's agent, which signs it).
type HubSources interface {
	Send(ctx context.Context, b hubproto.SourcesBatch) (hubproto.SourcesAnswer, error)
}

// SourceSpec is the spec of a managed source's version: the connector that polls and its config, on top of the
// connection's config.
type SourceSpec struct {
	Connector string            `json:"connector,omitempty"`
	Config    map[string]string `json:"config,omitempty"`
	Recipe    json.RawMessage   `json:"recipe,omitempty"`
}

// Materialize makes what a managed source runs with on this machine: the connector and its config. The default takes
// the spec's connector (or the connection's config "connector") and the configs merged; the runtime sets its own to
// make, for an MCP connection, the local MCP server its recipes call.
type Materialize func(ctx context.Context, b hubproto.Binding, src hubproto.BoundSource) (connector string, config map[string]string, err error)

// DefaultMaterialize is the Materialize of a connection of kind connector.
func DefaultMaterialize(_ context.Context, b hubproto.Binding, src hubproto.BoundSource) (string, map[string]string, error) {
	var spec SourceSpec
	if len(src.Spec) > 0 {
		if err := json.Unmarshal(src.Spec, &spec); err != nil {
			return "", nil, fmt.Errorf("the spec of %s: %w", src.ID, err)
		}
	}
	cfg := maps.Clone(b.Config)
	if cfg == nil {
		cfg = map[string]string{}
	}
	maps.Copy(cfg, spec.Config)
	if len(spec.Recipe) > 0 {
		cfg["recipe"] = string(spec.Recipe)
	}
	id := spec.Connector
	if id == "" {
		id = cfg["connector"]
	}
	delete(cfg, "connector")
	if id == "" {
		return "", nil, fmt.Errorf("the source %s names no connector", src.ID)
	}
	return id, cfg, nil
}

// Managed runs the managed connections of one runtime.
type Managed struct {
	r   *runner
	log *slog.Logger
	dir string

	// Hub is where batches go; Materialize makes a source's connector (DefaultMaterialize when nil).
	Hub         HubSources
	Materialize Materialize
	// BindingContext installs runtime-only dependencies for sources. The context ends when the binding is removed.
	BindingContext func(context.Context, hubproto.Binding) context.Context
	// Now is the clock (time.Now when nil). Timings may be changed before Start, for tests.
	Now        func() time.Time
	BeatEvery  time.Duration // the pulse
	EmptyEvery time.Duration // the most often a frame without events goes to the hub
	CheckEvery time.Duration // a rare poll still marks an attempt this often
	SendEvery  time.Duration // the sender's tick
	MinPoll    time.Duration // the shortest wait between two polls of a source
	AckEvery   time.Duration // how often an ack source looks whether the hub took its last batch (1s when 0)
	Every      time.Duration // when set, every source polls this often (tests)
	// Caps are what this machine can run, for the hub's requirements; found on PATH when nil.
	Caps []string
	// LocalTools: Caller and ListTools answer this machine's published local connections, and the beat says
	// so with hubproto.LocalToolsCap.
	LocalTools bool
	// Caller calls a tool of a held connection for an agent of another machine (conn.call); ListTools lists the tools
	// the holder publishes; ConnSecret reads a held connection's key from the hub's safe. nil: none of it here.
	Caller     Caller
	ListTools  ToolLister
	ConnSecret ConnSecret
	// ConnField reads a field of a held connection kept in the owner's safe in the hub (a webhook's secret).
	ConnField  ConnField
	ToolsEvery time.Duration // how often a connection's tools are listed again (10 min when 0)
	// WatchEvery is the interval a watcher's beat names (5 min when 0); Restart the wait before a stopped watcher runs
	// again (1 min when 0); SelfStop how long an ack watcher runs without a word of the hub (AckSelfStop when 0).
	WatchEvery time.Duration
	Restart    time.Duration
	SelfStop   time.Duration
	// OAuthNet is the machine's network for the hub's OAuth requests through it (proxy, CA, client certificate); nil:
	// a plain transport.
	OAuthNet OAuthNet

	mu  sync.Mutex
	ctx context.Context
	// active says the hub speaks the protocol: it sent a binding or a list once (kept on disk). Before that the sender
	// sends nothing, so a machine whose hub keeps no connections works exactly as before.
	active   bool
	conns    map[string]*mconn
	acks     []hubproto.BindAck
	version  string // of the last valid list of bindings
	synced   bool   // false after a sleep until a valid list came
	syncCh   chan struct{}
	lastBeat time.Time
	kick     chan struct{}
	wg       sync.WaitGroup
	calls    map[string]*callMemo // by call id, CallMemory
	// pending are the webhook bodies the hub's spool holds for sources here (id → source), not taken yet; taking the
	// ones asked for; spoolWant asks the list again at the next send (a nudge of the hub).
	pending   map[string]string
	taking    map[string]bool
	spoolWant bool
	streams   map[string]streamMemo // large answers kept for the hub, by call id
	oauth     oauthState
}

type mconn struct {
	// confirmed is when the hub last said this binding is the machine's (a bind, a list); an ack watcher stops when it
	// is older than SelfStop. Guarded by Managed.mu.
	confirmed time.Time
	b         hubproto.Binding
	ctx       context.Context
	cancel    context.CancelFunc
	srcs      map[string]*msrc
	done      sync.WaitGroup
	tools     toolsOf
}

// frame is one batch of a source on disk.
type frame struct {
	BaseSeq  int64                  `json:"baseSeq"`
	CommitID string                 `json:"commitId"`
	Events   []hubproto.SourceEvent `json:"events"`
	State    hubproto.FrameState    `json:"state"`
	Bytes    int                    `json:"bytes"`
	At       time.Time              `json:"at"`
	// Sent says it went to the hub: from then on it is in flight and never changes.
	Sent bool `json:"sent,omitempty"`
	// Keep the read's revision on disk as well: a retry or a rebind must never restamp an old frame.
	ConnectionVersion int64 `json:"connectionVersion,omitempty"`
	// SpoolIDs are the webhook bodies of the hub's spool the frame consumes; Unparsed those that made no events.
	SpoolIDs []string `json:"spoolIds,omitempty"`
	Unparsed []string `json:"unparsed,omitempty"`
}

// chain is a source's file: the hub's state it builds on (Seq, Cursor, Memo: what the hub applied last) and the frames
// after it, not acknowledged yet.
type chain struct {
	Connection string  `json:"connection"`
	Epoch      int64   `json:"epoch"`
	Source     string  `json:"source"`
	Seq        int64   `json:"seq"`
	Cursor     string  `json:"cursor"`
	Memo       []byte  `json:"memo,omitempty"`
	Frames     []frame `json:"frames"`
}

func (c *chain) events() int {
	n := 0
	for _, f := range c.Frames {
		n += len(f.Events)
	}
	return n
}

func (c *chain) bytes() int {
	n := 0
	for _, f := range c.Frames {
		n += f.Bytes
	}
	return n
}

// full says the chain is at its ceiling: the poll stands until frames are acknowledged.
func (c *chain) full(now time.Time) bool {
	if len(c.Frames) == 0 {
		return false
	}
	return len(c.Frames) >= hubproto.ChainFramesMax || c.events() >= hubproto.ChainEventsMax || c.bytes() >= hubproto.ChainBytesMax ||
		now.Sub(c.Frames[0].At) >= hubproto.ChainAgeMax
}

// hasSpool says a frame of the chain consumes the body id already.
func (c *chain) hasSpool(id string) bool {
	for _, f := range c.Frames {
		if slices.Contains(f.SpoolIDs, id) {
			return true
		}
	}
	return false
}

// tip is the state the next poll starts from: the last frame's, or the hub's.
func (c *chain) tip() (string, []byte) {
	if n := len(c.Frames); n > 0 {
		return c.Frames[n-1].State.Cursor, c.Frames[n-1].State.Memo
	}
	return c.Cursor, c.Memo
}

// applied drops the frames the hub applied up to its seq, moving the base to the last of them.
func (c *chain) applied(seq int64) {
	keep := c.Frames[:0]
	for _, f := range c.Frames {
		if f.BaseSeq < seq {
			c.Cursor, c.Memo = f.State.Cursor, f.State.Memo
			continue
		}
		keep = append(keep, f)
	}
	c.Frames = keep
	if seq > c.Seq {
		c.Seq = seq
	}
}

type msrc struct {
	id, conn          string
	epoch             int64
	connectionVersion int64 // only read-only MCP frames are fenced by sign-in revision
	poller            Poller
	in                Instance
	sp                Spec
	// acks: a source of the class ack — it polls only when no frame with events waits for the hub's commit.
	acks bool

	mu          sync.Mutex
	ch          chain
	memo        []byte
	lastAttempt time.Time
	lastOK      time.Time
	lastErr     string
	every       time.Duration
	paused      bool
	space       chan struct{} // closed when the chain shrinks
	lastEmpty   time.Time     // when a frame without events last went
	restart     chan hubproto.SourceState
	// gen counts the resets of the chain: a poll begun before one does not append to the new chain.
	gen int
	// polls counts the polls begun.
	polls int64
	// hook is the source's webhook receiver when the hub keeps its webhook (stage 4): bodies taken from the spool
	// queue in bodies until the hook loop made frames of them.
	hook   HubReceiver
	bodies []hubproto.SpoolBody
	wake   chan struct{}
	// class is the source's class by its connector: ack for a poll that acknowledges (AckPoller), else cursor.
	class string
	// watcher runs the source until stopped, instead of poller (stage 5).
	watcher Watcher
}

func newManaged(r *runner) *Managed {
	return &Managed{r: r, log: r.log.With("path", "managed"), dir: filepath.Join(r.s.dir, "managed"), conns: map[string]*mconn{},
		pending: map[string]string{}, taking: map[string]bool{}, synced: true, syncCh: make(chan struct{}), kick: make(chan struct{}, 1)}
}

// Managed is the managed path of the service: set Hub (and Materialize) and Start it.
func (s *Service) Managed() *Managed { return s.runner.managed }

func (m *Managed) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func dur(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// Start runs the sender until ctx ends. Bindings come with Bind and Sync.
func (m *Managed) Start(ctx context.Context) {
	m.mu.Lock()
	m.ctx = ctx
	if _, err := os.Stat(filepath.Join(m.dir, "active")); err == nil {
		m.active = true
	}
	if m.Caps == nil {
		for _, c := range []string{"node", "uvx", "npx", "python3"} {
			if _, err := exec.LookPath(c); err == nil {
				m.Caps = append(m.Caps, c)
			}
		}
	}
	m.mu.Unlock()
	// The tokens of large answers live in memory only: what an earlier run kept nobody can open.
	if err := os.RemoveAll(filepath.Join(m.dir, "results")); err != nil {
		m.log.Warn("old large answers not removed", "error", err)
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.sendLoop(ctx)
	}()
}

// Wait waits, after the context given to Start is done, for the sender and every source.
func (m *Managed) Wait() {
	m.wg.Wait()
	m.mu.Lock()
	conns := slices.Collect(maps.Values(m.conns))
	m.mu.Unlock()
	for _, c := range conns {
		c.done.Wait()
	}
}

// Bind takes a binding the hub handed over (conn.bind): a newer epoch replaces what runs.
func (m *Managed) Bind(b hubproto.Binding) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.activeLocked()
	cur := m.conns[b.Connection]
	if cur != nil && (cur.b.Epoch > b.Epoch || cur.b.Epoch == b.Epoch && cur.b.Version > b.Version) {
		return
	}
	if cur != nil && cur.b.Epoch == b.Epoch && sameSources(cur.b, b) {
		cur.confirmed = m.now()
		m.acks = append(m.acks, hubproto.BindAck{Connection: b.Connection, Epoch: b.Epoch})
		m.kickLocked()
		return
	}
	if cur != nil {
		m.stopLocked(b.Connection, cur.b.Epoch != b.Epoch)
	}
	m.startLocked(b)
}

// Unbind stops a binding the hub took away, when the epoch is the one that runs.
func (m *Managed) Unbind(u hubproto.ConnUnbind) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur := m.conns[u.Connection]; cur != nil && cur.b.Epoch == u.Epoch {
		m.stopLocked(u.Connection, true)
	}
}

// Sync takes the machine's whole list of bindings (conn.sync, the answer to a beat): what is not in it, or is there with
// another epoch, stops; what is missing starts. A list without a version is not a list: nothing changes.
func (m *Managed) Sync(l *hubproto.BindingList) {
	if l == nil || l.Version == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.activeLocked()
	want := map[string]hubproto.Binding{}
	for _, b := range l.Bindings {
		want[b.Connection] = b
	}
	for id, c := range m.conns {
		w, ok := want[id]
		if ok && (w.Epoch < c.b.Epoch || w.Epoch == c.b.Epoch && w.Version < c.b.Version) {
			continue // a list can be in flight when a newer binding arrives over the link
		}
		if !ok || w.Epoch != c.b.Epoch {
			m.stopLocked(id, true)
			continue
		}
		if !sameSources(c.b, w) {
			m.stopLocked(id, false)
			continue
		}
		c.confirmed = m.now()
	}
	for id, b := range want {
		if m.conns[id] == nil {
			m.startLocked(b)
		}
	}
	m.version = l.Version
	if !m.synced {
		m.synced = true
		close(m.syncCh)
	}
}

// StopAndWait stops a managed connection running here, whatever its epoch, and waits until its sources have stopped:
// the connection goes back to the machine's own path (FromHub), which must not read beside it (a bot's token).
func (m *Managed) StopAndWait(connection string) {
	m.mu.Lock()
	c := m.conns[connection]
	if c != nil {
		m.stopLocked(connection, true)
	}
	m.mu.Unlock()
	if c != nil {
		c.done.Wait()
	}
}

// Woke says the machine slept (the wall clock ran ahead of the monotonic one): nothing is polled again until a beat
// brought a valid list of bindings, so a holder that was replaced while it slept never reads as one.
func (m *Managed) Woke() {
	m.mu.Lock()
	if m.synced {
		m.synced = false
		m.syncCh = make(chan struct{})
	}
	m.lastBeat = time.Time{}
	m.kickLocked()
	m.mu.Unlock()
}

func (m *Managed) activeLocked() {
	if m.active {
		return
	}
	m.active = true
	if err := writeFile(filepath.Join(m.dir, "active"), []byte("sources.v1\n")); err != nil {
		m.log.Warn("managed marker not written", "error", err)
	}
}

func sameSources(a, b hubproto.Binding) bool {
	if a.Version != b.Version || len(a.Sources) != len(b.Sources) || (a.Auth == nil) != (b.Auth == nil) || a.Auth != nil && *a.Auth != *b.Auth {
		return false
	}
	for i := range a.Sources {
		if a.Sources[i].ID != b.Sources[i].ID || a.Sources[i].Version != b.Sources[i].Version {
			return false
		}
	}
	return true
}

func (m *Managed) kickLocked() {
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

func (m *Managed) loadChain(source string) (chain, bool) {
	if !stateName(source) {
		return chain{}, false
	}
	root, err := os.OpenRoot(m.dir)
	if err != nil {
		return chain{}, false
	}
	defer root.Close()
	var c chain
	raw, err := root.ReadFile(source + ".json")
	if err != nil || json.Unmarshal(raw, &c) != nil || c.Source != source {
		return chain{}, false
	}
	return c, true
}

func (m *Managed) saveChain(c chain) error {
	if !stateName(c.Source) {
		return os.ErrInvalid
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(m.dir, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(m.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return privatefile.Write(root, c.Source+".json", raw)
}

func (m *Managed) dropChain(source string) {
	if !stateName(source) {
		return
	}
	root, err := os.OpenRoot(m.dir)
	if err != nil {
		return
	}
	defer root.Close()
	_ = root.Remove(source + ".json")
}

// startLocked starts a binding's sources: each from the frames kept on disk for the same epoch, else from the hub's state.
func (m *Managed) startLocked(b hubproto.Binding) {
	if m.ctx == nil {
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	if m.BindingContext != nil {
		ctx = m.BindingContext(ctx, b)
	}
	c := &mconn{b: b, ctx: ctx, cancel: cancel, srcs: map[string]*msrc{}, confirmed: m.now()}
	m.conns[b.Connection] = c
	m.acks = append(m.acks, hubproto.BindAck{Connection: b.Connection, Epoch: b.Epoch})
	mat := m.Materialize
	if mat == nil {
		mat = DefaultMaterialize
	}
	for _, bs := range b.Sources {
		src, err := m.newSource(ctx, b, bs, mat)
		if err != nil {
			m.log.Warn("managed source not started", "connection", b.Connection, "source", bs.ID, "error", err)
			Trace.Add(b.Connection, "source", TraceError, "managed source not started: "+sayOf(err), map[string]any{"source": bs.ID})
			continue
		}
		c.srcs[bs.ID] = src
		c.done.Add(1)
		go func() {
			defer c.done.Done()
			if src.watcher != nil {
				m.watchLoop(ctx, c, src)
				return
			}
			m.pollLoop(ctx, src)
		}()
		if src.hook != nil {
			c.done.Add(1)
			go func() {
				defer c.done.Done()
				m.hookLoop(ctx, src)
			}()
			m.spoolWant = true
		}
	}
	if m.ListTools != nil {
		c.done.Add(1)
		go func() {
			defer c.done.Done()
			m.refreshTools(ctx, c)
		}()
	}
	m.kickLocked()
}

// stopLocked stops a connection's sources; drop forgets their frames (the binding is gone, or another epoch runs).
func (m *Managed) stopLocked(id string, drop bool) {
	c := m.conns[id]
	if c == nil {
		return
	}
	delete(m.conns, id)
	c.cancel()
	// Wait for any in-flight save before a replacement reads the chain. Invalidate the generation
	// so callbacks from the stopped source cannot treat their old append as current.
	for _, src := range c.srcs {
		src.mu.Lock()
		src.gen++
		src.mu.Unlock()
	}
	if drop {
		for sid := range c.srcs {
			m.dropChain(sid)
		}
		for _, bs := range c.b.Sources {
			m.dropChain(bs.ID)
		}
	}
}

func (m *Managed) newSource(ctx context.Context, b hubproto.Binding, bs hubproto.BoundSource, mat Materialize) (*msrc, error) {
	connector, cfg, err := mat(ctx, b, bs)
	if err != nil {
		return nil, err
	}
	conn, ok := Lookup(connector)
	if !ok {
		return nil, fmt.Errorf("no connector %q on this machine", connector)
	}
	// A source that runs until stopped (IMAP IDLE, a bot's long poll, a folder) is watched (stage 5); any other is polled.
	w, isWatcher := conn.(Watcher)
	p, isPoller := conn.(Poller)
	if !isWatcher && !isPoller {
		return nil, fmt.Errorf("connector %q neither polls nor watches", connector)
	}
	src := &msrc{id: bs.ID, conn: b.Connection, epoch: b.Epoch, poller: p, sp: conn.Spec(), space: make(chan struct{}), restart: make(chan hubproto.SourceState, 1)}
	if b.Kind == "mcp" {
		src.connectionVersion = b.Version
	}
	if isWatcher {
		src.watcher = w
	}
	if hr, ok := conn.(HubReceiver); ok && conn.Spec().Kind == Webhook {
		// The hub keeps this webhook: its address names the source, and its requests come from the spool.
		src.hook, src.wake = hr, make(chan struct{}, 1)
		cfg["hookSource"] = bs.ID
	}
	// The chain kept for this source: good only for the same connection and epoch, and only where it meets the hub.
	ch, ok := m.loadChain(bs.ID)
	hub := bs.State
	if !ok || ch.Connection != b.Connection || ch.Epoch != b.Epoch {
		ch = chain{Connection: b.Connection, Epoch: b.Epoch, Source: bs.ID, Seq: hub.Seq, Cursor: hub.Cursor, Memo: hub.Memo}
	} else if hub.Seq > ch.Seq {
		ch.applied(hub.Seq)
		if len(ch.Frames) == 0 || ch.Frames[0].BaseSeq != hub.Seq {
			ch = chain{Connection: b.Connection, Epoch: b.Epoch, Source: bs.ID, Seq: hub.Seq, Cursor: hub.Cursor, Memo: hub.Memo}
		}
	}
	// Reconciliation above keeps everything the hub already acknowledged. A pending frame of a known old
	// sign-in cannot be applied, nor can a new poll start from its speculative cursor.
	if src.connectionVersion > 0 && slices.ContainsFunc(ch.Frames, func(f frame) bool {
		return f.ConnectionVersion != 0 && f.ConnectionVersion != src.connectionVersion
	}) {
		ch = chain{Connection: b.Connection, Epoch: b.Epoch, Source: bs.ID, Seq: hub.Seq, Cursor: hub.Cursor, Memo: hub.Memo}
	}
	// A frame of the current sign-in that was in flight goes again unchanged.
	if err := m.saveChain(ch); err != nil {
		return nil, err
	}
	src.ch = ch
	_, src.memo = ch.tip()
	secret := func(string) (string, error) {
		return "", errors.New("a managed connection without keys has no secrets")
	}
	if b.Auth != nil && b.Auth.Kind != hubproto.AuthNone {
		secret = m.secretOf(b.Connection)
	}
	if len(b.Secrets) > 0 {
		secret = m.fieldSecret(b.Connection, b.Secrets, secret)
	}
	src.in = Instance{ID: b.Connection, Connector: connector, Name: b.Name, Config: cfg, HTTP: m.r.s.http,
		Dir:    filepath.Join(m.dir, "data", bs.ID),
		Secret: secret,
		Load: func(v any) error {
			src.mu.Lock()
			memo := src.memo
			src.mu.Unlock()
			if len(memo) == 0 {
				return nil
			}
			return json.Unmarshal(memo, v)
		},
		Store: func(v any) error {
			raw, err := json.Marshal(v)
			if err != nil {
				return err
			}
			if len(raw) > hubproto.MemoMax {
				return fmt.Errorf("the record of a source is at most %d bytes", hubproto.MemoMax)
			}
			src.mu.Lock()
			src.memo = raw
			src.mu.Unlock()
			return nil
		},
	}
	src.acks = acks(p, src.in)
	src.class = hubproto.ClassCursor
	switch {
	case b.SourceClass == hubproto.ClassExclusive:
		// Pinned by the hub (an MTProto session, a folder): like ack, it never runs on two machines at once.
		src.class = hubproto.ClassExclusive
	case acks(conn, src.in):
		src.class = hubproto.ClassAck
	}
	if origin := b.Config[hubproto.ConfigOriginID]; b.OnOrigin && filepath.IsLocal(origin) && filepath.Base(origin) == origin && origin != "." {
		// Pairing, QR login, reads and notifications serialize by instance ID. Use the same key
		// as the origin's settings page, but never borrow an identity on a different holder.
		src.in.ID = origin
		if b.SourceClass == hubproto.ClassExclusive || src.hook != nil {
			src.in.Dir = m.r.s.dataDir(origin) // even before the first session file is created
		}
		if _, relay := conn.(Relay); relay {
			src.in.Answer = func(ctx context.Context, id string, approve bool) (Proposal, error) {
				// The relay has verified the sender and the offer nonce. Only its origin
				// owns the in-memory proposal, and a stale source cannot settle it.
				if ctx.Err() != nil {
					return Proposal{}, ctx.Err()
				}
				m.mu.Lock()
				active := m.conns[b.Connection]
				held := active != nil && active.b.Epoch == b.Epoch && active.b.Version == b.Version && active.srcs[bs.ID] == src
				m.mu.Unlock()
				if !held {
					return Proposal{}, ErrNotWaiting
				}
				return m.r.s.answer(ctx, id, approve, "relay:"+origin)
			}
		}
	}
	src.in.Alive = func() { src.alive(m.now()) }
	src.in.Tried = func(err error) { src.tried(m.now(), err) }
	if src.watcher != nil {
		// A watcher's beat tells whether its connection lives (Alive, Tried), not how often it polls.
		src.every = dur(m.WatchEvery, watchEvery)
	} else {
		src.every = max(p.Interval(src.in), dur(m.MinPoll, minPoll))
		if m.Every > 0 {
			src.every = m.Every
		}
	}
	// A frame without events waits EmptyEvery from the start too: a hundred empty polls are one frame.
	src.lastEmpty = m.now()
	return src, nil
}

// pollLoop polls a source until ctx ends. An error of the service is kept and the poll tried again at its interval; a
// hub that does not answer never stops it, and the poll is never restarted for the hub's sake: the frame is sent again.
func (m *Managed) pollLoop(ctx context.Context, src *msrc) {
	src.mu.Lock()
	cur, _ := src.ch.tip()
	src.mu.Unlock()
	Trace.Add(src.conn, "source", TraceInfo, "managed source started", map[string]any{"source": src.id, "epoch": src.epoch, "cursor": cur})
	idle := 0
	for ctx.Err() == nil {
		if !m.waitSynced(ctx) {
			return
		}
		select {
		case st := <-src.restart:
			cur = st.Cursor
		default:
		}
		if src.acks && !m.committed(ctx, src) {
			return
		}
		src.mu.Lock()
		src.lastAttempt = m.now()
		src.polls++
		gen := src.gen
		src.mu.Unlock()
		began := time.Now()
		events, next, err := pollSafe(ctx, src.poller, src.in, Cursor(cur))
		tracePoll(src.in, Cursor(cur), next, events, time.Since(began), err)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			src.mu.Lock()
			src.lastErr = sayOf(err)
			src.mu.Unlock()
		} else {
			src.mu.Lock()
			src.lastOK, src.lastErr = m.now(), ""
			memo := src.memo
			_, tipMemo := src.ch.tip()
			src.mu.Unlock()
			if len(events) > 0 || string(next) != cur || string(memo) != string(tipMemo) {
				if m.appendFrames(ctx, src, gen, events, string(next), memo) {
					cur = string(next)
				} else if ctx.Err() != nil {
					return
				} else {
					// The frame was not written (a full disk): the cursor stays, so the next poll finds the events again.
					src.mu.Lock()
					src.lastErr = "the events could not be written on this machine"
					src.mu.Unlock()
				}
			}
		}
		interval := src.every
		if src.in.Config["adaptive"] == "true" && m.Every == 0 {
			if len(events) == 0 {
				idle++
			} else {
				idle = 0
			}
			interval = max(interval, min(4*time.Hour, interval<<min(idle/3, 3)))
		}
		if !m.sleep(ctx, src, interval) {
			return
		}
	}
}

// committed waits until no frame of an ack source with events is left in its chain: the hub took them, so the next
// poll may acknowledge them to the service. A frame without events (the cursor of a first poll) does not hold it back.
// False when ctx ended.
func (m *Managed) committed(ctx context.Context, src *msrc) bool {
	for {
		src.mu.Lock()
		waiting := false
		for _, f := range src.ch.Frames {
			if len(f.Events) > 0 {
				waiting = true
				break
			}
		}
		src.mu.Unlock()
		if !waiting {
			return true
		}
		t := time.NewTimer(dur(m.AckEvery, time.Second))
		select {
		case <-ctx.Done():
			t.Stop()
			return false
		case <-t.C:
		}
	}
}

// sleep waits the source's interval, marking an attempt every CheckEvery of a long one; false when ctx ended.
func (m *Managed) sleep(ctx context.Context, src *msrc, left time.Duration) bool {
	check := dur(m.CheckEvery, 5*time.Minute)
	for left > 0 {
		d := min(left, check)
		t := time.NewTimer(d)
		select {
		case <-ctx.Done():
			t.Stop()
			return false
		case <-t.C:
		case st := <-src.restart:
			t.Stop()
			src.restart <- st
			return true
		}
		left -= d
		if left > 0 {
			src.mu.Lock()
			src.lastAttempt = m.now()
			src.mu.Unlock()
		}
	}
	return true
}

func (m *Managed) waitSynced(ctx context.Context) bool {
	for {
		m.mu.Lock()
		ok, ch := m.synced, m.syncCh
		m.mu.Unlock()
		if ok {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-ch:
		}
	}
}

// appendFrames keeps a poll's batch as frames of at most CommitEventsMax events. A frame without events folds into the
// last frame not sent yet, keeping its newer state. At the ceiling of the chain the poll stands (paused) until frames
// are acknowledged: the cursor does not move and nothing is dropped. false when ctx ended first.
func (m *Managed) appendFrames(ctx context.Context, src *msrc, gen int, events []Event, next string, memo []byte) bool {
	return m.appendBatch(ctx, src, gen, events, next, memo, nil, nil, false)
}

// appendBatch keeps a poll or push. Independent memo writes and webhook bodies preserve the current cursor.
func (m *Managed) appendBatch(ctx context.Context, src *msrc, gen int, events []Event, next string, memo []byte, spool, unparsed []string, keepCursor bool) bool {
	now := m.now().UTC()
	var envs []hubproto.SourceEvent
	for _, ev := range events {
		env, err := seal(src.sp, src.in, "", ev, now)
		if err != nil {
			Trace.Add(src.conn, "commit", TraceWarn, "event refused: "+err.Error(), map[string]any{"id": ev.ID, "type": ev.Type})
			continue
		}
		envs = append(envs, hubproto.SourceEvent{Type: env.Type, Ext: env.ID, At: env.At, Actor: env.Actor, URL: env.URL,
			Thread: env.Thread, Ref: env.Ref, Mine: env.Mine, Facts: env.Facts})
	}
	state := hubproto.FrameState{Cursor: next, Memo: memo}
	batches := [][]hubproto.SourceEvent{}
	for len(envs) > hubproto.CommitEventsMax {
		batches = append(batches, envs[:hubproto.CommitEventsMax])
		envs = envs[hubproto.CommitEventsMax:]
	}
	batches = append(batches, envs)
	for i, evs := range batches {
		for {
			src.mu.Lock()
			if src.gen != gen || ctx.Err() != nil {
				// The chain was reset under this poll (or the source stops): the poll is not kept, the next one reads
				// again from the state the chain has now.
				src.mu.Unlock()
				return ctx.Err() == nil
			}
			// Only the last frame of the poll carries its cursor: the ones before it keep the tip's, so a frame
			// applied alone never moves the cursor past events still waiting.
			st := state
			if keepCursor {
				st.Cursor, _ = src.ch.tip()
				st.Memo = src.memo
			} else if src.watcher != nil {
				st.Memo = src.memo
			} // include any concurrent action's memo
			if i < len(batches)-1 {
				cur, mm := src.ch.tip()
				st = hubproto.FrameState{Cursor: cur, Memo: mm}
			}
			if !src.ch.full(m.now()) {
				src.paused = false
				var sp, un []string
				if i == len(batches)-1 {
					sp, un = spool, unparsed
				}
				// pushFrame can fold into the previous tail. Neither an appended frame nor that
				// mutable tail may be visible to the sender until the disk has accepted it.
				before := src.ch.Frames
				var tail frame
				if n := len(before); n > 0 {
					tail = before[n-1]
				}
				m.pushFrame(src, evs, st, now, sp, un)
				err := m.saveChain(src.ch)
				if err != nil {
					src.ch.Frames = before
					if n := len(before); n > 0 {
						before[n-1] = tail
					}
				}
				src.mu.Unlock()
				if err != nil {
					m.log.Warn("managed frame not written", "source", src.id, "error", err)
					return false
				}
				break
			}
			src.paused = true
			wait := src.space
			src.mu.Unlock()
			m.mu.Lock()
			m.kickLocked()
			m.mu.Unlock()
			select {
			case <-ctx.Done():
				return false
			case <-wait:
			}
		}
	}
	m.mu.Lock()
	m.kickLocked()
	m.mu.Unlock()
	return true
}

// pushFrame adds a frame to the chain under src.mu, folding into the tail when it is not sent yet and one of the two
// has no events (the newer state stays).
func (m *Managed) pushFrame(src *msrc, evs []hubproto.SourceEvent, st hubproto.FrameState, now time.Time, spool, unparsed []string) {
	c := &src.ch
	if n := len(c.Frames); n > 0 && !c.Frames[n-1].Sent && (len(evs) == 0 || len(c.Frames[n-1].Events) == 0) &&
		c.Frames[n-1].ConnectionVersion == src.connectionVersion && len(c.Frames[n-1].SpoolIDs)+len(spool) <= hubproto.SpoolListMax {
		t := &c.Frames[n-1]
		if len(evs) > 0 {
			t.Events = evs
		}
		t.State = st
		t.SpoolIDs = append(t.SpoolIDs, spool...)
		t.Unparsed = append(t.Unparsed, unparsed...)
		t.CommitID = hubproto.CommitIDSpool(t.BaseSeq, t.Events, t.State, t.SpoolIDs, t.Unparsed)
		t.Bytes = frameBytes(t.Events, t.State)
		return
	}
	base := c.Seq
	if n := len(c.Frames); n > 0 {
		base = c.Frames[n-1].BaseSeq + 1
	}
	if evs == nil {
		evs = []hubproto.SourceEvent{}
	}
	c.Frames = append(c.Frames, frame{BaseSeq: base, CommitID: hubproto.CommitIDSpool(base, evs, st, spool, unparsed), Events: evs, State: st,
		Bytes: frameBytes(evs, st), At: now, SpoolIDs: spool, Unparsed: unparsed, ConnectionVersion: src.connectionVersion})
}

func frameBytes(evs []hubproto.SourceEvent, st hubproto.FrameState) int {
	raw, _ := json.Marshal(struct {
		E []hubproto.SourceEvent
		S hubproto.FrameState
	}{evs, st})
	return len(raw)
}

func pollSafe(ctx context.Context, p Poller, in Instance, from Cursor) (events []Event, next Cursor, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("connector poll panicked: %v", r)
		}
	}()
	return p.Poll(ctx, in, from)
}

// sendLoop sends batches while ctx lasts: on a kick, on its tick, and again after a failure with a growing wait.
func (m *Managed) sendLoop(ctx context.Context) {
	tick := time.NewTicker(dur(m.SendEvery, 2*time.Second))
	defer tick.Stop()
	backoff := time.Duration(0)
	lastWall, lastMono := time.Now().Round(0), time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-m.kick:
		}
		// A machine that slept: the wall clock ran ahead of the monotonic one.
		wall, mono := time.Now().Round(0), time.Now()
		if wall.Sub(lastWall)-mono.Sub(lastMono) > 30*time.Second {
			m.log.Info("the machine slept: managed sources wait for the hub's list")
			m.Woke()
		}
		lastWall, lastMono = wall, mono
		if backoff > 0 {
			t := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
		}
		for ctx.Err() == nil {
			sent, err := m.SendOnce(ctx)
			if err != nil {
				backoff = min(max(2*backoff, time.Second), 30*time.Second)
				m.log.Info("managed batch not taken by the hub, sent again later", "error", err, "in", backoff.String())
				break
			}
			backoff = 0
			if !sent {
				break
			}
		}
	}
}

// SendOnce sends one batch if there is anything to send and takes the answer; sent says a batch went. It is the
// sender's step, for tests too.
func (m *Managed) SendOnce(ctx context.Context) (bool, error) {
	if m.Hub == nil {
		return false, errors.New("no hub for managed connections")
	}
	batch, inflight := m.batch()
	if batch.Beat == nil && len(batch.Bound) == 0 && len(batch.Commits) == 0 && len(batch.Tools) == 0 && batch.Spool == nil && len(batch.OAuth) == 0 {
		return false, nil
	}
	ans, err := m.Hub.Send(ctx, batch)
	if err != nil {
		// Never leave a failed take marked in flight: even another list only names the same id.
		m.takeSpool(batch.Spool, nil)
		if batch.Spool != nil && batch.Spool.List {
			m.SpoolNudge()
		}
		return false, err
	}
	m.take(batch, inflight, ans)
	// Another batch right away only when commits went and more frames may wait, or bodies are to be taken.
	return len(batch.Commits) > 0 || m.spoolDue(), nil
}

// batch is what goes now: the beat when due, the acknowledgements, and the head frame of each source.
func (m *Managed) batch() (hubproto.SourcesBatch, map[string]*msrc) {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	var b hubproto.SourcesBatch
	if !m.active {
		return b, nil
	}
	b.Bound = slices.Clone(m.acks)
	b.Tools = m.pendingToolsLocked()
	b.OAuth = m.spoolLocked()
	inflight := map[string]*msrc{}
	beatDue := m.lastBeat.IsZero() || now.Sub(m.lastBeat) >= dur(m.BeatEvery, time.Minute)
	var beat hubproto.Beat
	beat.Caps = append(slices.Clone(m.Caps), hubproto.NativeSourceCap)
	if m.LocalTools {
		beat.Caps = append(beat.Caps, hubproto.LocalToolsCap)
	}
	beat.Sources = []hubproto.BeatSource{}
	for _, c := range m.conns {
		for _, src := range c.srcs {
			src.mu.Lock()
			status := hubproto.SourceRunning
			if src.paused {
				status = hubproto.SourcePaused
			}
			beat.Sources = append(beat.Sources, hubproto.BeatSource{Source: src.id, Connection: src.conn, Epoch: src.epoch,
				LastAttempt: ms(src.lastAttempt), LastOK: ms(src.lastOK), LastError: src.lastErr, Every: int64(src.every / time.Second),
				Status: status, Chain: len(src.ch.Frames), Class: src.class})
			if len(src.ch.Frames) > 0 {
				f := &src.ch.Frames[0]
				// Pairing and approval callbacks can advance an ack watcher without emitting an event.
				// Its next getUpdates is fenced on this commit; do not make a person wait EmptyEvery.
				due := f.Sent || src.watcher != nil && src.class == hubproto.ClassAck || len(f.Events) > 0 || len(f.SpoolIDs) > 0 || len(src.ch.Frames) > 1 || now.Sub(src.lastEmpty) >= dur(m.EmptyEvery, hubproto.EmptyCommitEvery)
				if due && len(b.Commits) < 200 {
					if !f.Sent {
						f.Sent = true
						if len(f.Events) == 0 {
							src.lastEmpty = now
						}
						if err := m.saveChain(src.ch); err != nil {
							f.Sent = false
							src.mu.Unlock()
							continue
						}
					}
					b.Commits = append(b.Commits, hubproto.Commit{Connection: src.conn, Epoch: src.epoch, Source: src.id, BaseSeq: f.BaseSeq,
						CommitID: f.CommitID, Events: f.Events, State: f.State, SpoolIDs: f.SpoolIDs, Unparsed: f.Unparsed, ConnectionVersion: f.ConnectionVersion})
					inflight[src.id] = src
				}
			}
			src.mu.Unlock()
		}
	}
	slices.SortFunc(beat.Sources, func(a, b hubproto.BeatSource) int { return cmpStr(a.Source, b.Source) })
	if beatDue {
		b.Beat = &beat
		// With the beat, the OAuth requests still in flight: the hub does not take their silence for a lost answer.
		b.OAuthPending = m.oauthPendingLocked()
	}
	b.Spool = m.spoolAskLocked(beatDue)
	return b, inflight
}

// take applies the hub's answer to a batch.
func (m *Managed) take(batch hubproto.SourcesBatch, inflight map[string]*msrc, ans hubproto.SourcesAnswer) {
	m.mu.Lock()
	if batch.Beat != nil {
		m.lastBeat = m.now()
	}
	m.acks = slices.DeleteFunc(m.acks, func(a hubproto.BindAck) bool { return slices.Contains(batch.Bound, a) })
	m.toolsSentLocked(batch.Tools)
	m.spoolTakenLocked(ans.OAuth)
	for _, res := range ans.Commits {
		if res.Result == hubproto.CommitChanged {
			// The hub sends its refreshed bindings with this refusal. Sync replaces the old reader and
			// newSource resumes from committed state rather than retrying under different authorization.
			continue
		}
		src := inflight[res.Source]
		if src == nil {
			continue
		}
		// An answer to the replaced reader must not overwrite the replacement's chain on disk.
		if c := m.conns[src.conn]; c != nil && c.srcs[src.id] == src {
			m.result(src, res)
		}
	}
	m.mu.Unlock()
	if ans.Bindings != nil {
		m.Sync(ans.Bindings)
	}
	m.takeSpool(batch.Spool, ans.Spool)
}

func (m *Managed) result(src *msrc, res hubproto.CommitResult) {
	src.mu.Lock()
	defer src.mu.Unlock()
	shrunk := false
	switch res.Result {
	case hubproto.CommitOK, hubproto.CommitDuplicate:
		before := len(src.ch.Frames)
		src.ch.applied(res.Seq)
		shrunk = len(src.ch.Frames) < before
	case hubproto.CommitConflict:
		before := len(src.ch.Frames)
		src.ch.applied(res.Seq)
		shrunk = len(src.ch.Frames) < before
		if len(src.ch.Frames) > 0 && src.ch.Frames[0].BaseSeq != res.Seq && res.State != nil {
			// The chain does not meet the hub: what the hub has is the truth, poll again from its cursor.
			m.log.Warn("managed chain does not meet the hub, polled again from the hub's cursor", "source", src.id, "seq", res.Seq)
			src.ch = chain{Connection: src.conn, Epoch: src.epoch, Source: src.id, Seq: res.State.Seq, Cursor: res.State.Cursor, Memo: res.State.Memo}
			src.memo = res.State.Memo
			src.gen++
			shrunk = true
			select {
			case src.restart <- *res.State:
			default:
			}
		}
	case hubproto.CommitNotHolder:
		// Another machine holds the connection, or another epoch: the chain goes, the state comes with a new binding.
		m.log.Info("managed source no longer held here", "source", src.id, "connection", src.conn, "epoch", src.epoch)
		src.ch.Frames = nil
		src.gen++
		m.dropChain(src.id)
		go func() {
			m.mu.Lock()
			if c := m.conns[src.conn]; c != nil && c.srcs[src.id] == src {
				m.stopLocked(src.conn, true)
			}
			m.mu.Unlock()
		}()
		return
	case hubproto.CommitInvalid:
		// A frame the hub will never take: poll again from the state it has.
		m.log.Warn("managed frame refused by the hub, polled again from the last applied state", "source", src.id, "error", res.Error)
		src.ch.Frames = nil
		src.memo = src.ch.Memo
		src.gen++
		shrunk = true
		select {
		case src.restart <- hubproto.SourceState{Seq: src.ch.Seq, Cursor: src.ch.Cursor, Memo: src.ch.Memo}:
		default:
		}
	default:
		return // try again
	}
	if err := m.saveChain(src.ch); err != nil {
		m.log.Warn("managed chain not written", "source", src.id, "error", err)
	}
	if shrunk {
		close(src.space)
		src.space = make(chan struct{})
	}
}

// Chain is how many frames of a source wait for the hub, and its hub seq, for tests and the page.
func (m *Managed) Chain(source string) (frames int, seq int64, paused bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.conns {
		if src := c.srcs[source]; src != nil {
			src.mu.Lock()
			defer src.mu.Unlock()
			return len(src.ch.Frames), src.ch.Seq, src.paused
		}
	}
	return 0, 0, false
}

// SetCaps changes what this machine says it can run; the next beat carries it.
func (m *Managed) SetCaps(caps []string) {
	m.mu.Lock()
	m.Caps = slices.Clone(caps)
	m.mu.Unlock()
}

// Polls is how many polls a source running here began.
func (m *Managed) Polls(source string) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.conns {
		if src := c.srcs[source]; src != nil {
			src.mu.Lock()
			defer src.mu.Unlock()
			return src.polls
		}
	}
	return 0
}

// Running lists the managed connections that run here with their epochs.
func (m *Managed) Running() map[string]int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]int64{}
	for id, c := range m.conns {
		out[id] = c.b.Epoch
	}
	return out
}

func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func cmpStr(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
