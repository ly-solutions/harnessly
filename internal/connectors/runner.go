package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/privatefile"
)

// What the runner keeps on the machine for each connection, in dir/state/<id>.json, written at once with every batch:
// the cursor after the last batch, the fingerprints already emitted (so a source that reads again after a crash
// doubles nothing) and the outbox of envelopes some destination has not taken yet (so nothing is lost while the hub
// or the inbox is away). A batch is kept before the source moves on; an envelope leaves the outbox only when every
// destination it is for took it.

const (
	// seenMax fingerprints are remembered per connection: far more than one batch of any source.
	seenMax = 5000
	// outboxMax envelopes wait per connection; the oldest are dropped past it.
	outboxMax = 1000
	// giveUp drops a destination of an envelope it has not taken for this long.
	giveUp = 72 * time.Hour
)

// Destination is where envelopes go: the hub's rules, the inbox. Deliver answers the fingerprints it took; an error
// with none taken keeps them all for later.
type Destination interface {
	Name() string
	// Wants says whether an envelope is for it (the inbox takes only connectors with Spec.Inbox).
	Wants(e Envelope) bool
	Deliver(ctx context.Context, batch []Envelope) (taken []string, err error)
}

// absentDest is a destination that may not exist on this machine (an inbox app nobody installed). While it is absent it
// gets no events, and the ones that wait for it are let go without a word: nobody was to read them there.
type absentDest interface{ Absent() bool }

func absent(d Destination) bool {
	a, ok := d.(absentDest)
	return ok && a.Absent()
}

type outItem struct {
	Envelope Envelope `json:"envelope"`
	// To are the destinations that have not taken it yet.
	To    []string  `json:"to"`
	Since time.Time `json:"since"`
}

type connState struct {
	Cursor Cursor    `json:"cursor"`
	Seen   []string  `json:"seen"`
	Outbox []outItem `json:"outbox"`
}

type runner struct {
	s   *Service
	log *slog.Logger

	mu      sync.Mutex
	ctx     context.Context
	dests   []Destination
	running map[string]context.CancelFunc
	// ended is closed when the source of a connection stopped (its goroutine returned): a bot's long poll is over.
	ended map[string]chan struct{}
	// sources counts the sources' goroutines and the delivery loop still running, for WaitStopped: a stopped runtime
	// must not hand an outbox to the hub beside the next one (the same envelope twice).
	sources sync.WaitGroup
	// relays counts the proposals still being offered or settled in a chat, for WaitStopped.
	relays sync.WaitGroup
	// states are serialized per connection by stateMu.
	stateMu sync.Mutex
	kick    chan struct{}
	// restart is how long a source waits after an error before it runs again.
	restart time.Duration
	// every is how often the outboxes are tried even when nothing kicked them.
	every time.Duration
	// ackEvery is how often an ack source looks whether its last batch was taken (1s when 0; tests set it).
	ackEvery time.Duration
	// managed runs the connections the hub keeps (managed.go); the local ones above never go through it.
	managed *Managed
	// healthyAfter is how long a source runs without an error before a connection marked «error» is «ok» again.
	healthyAfter time.Duration
}

func newRunner(s *Service) *runner {
	r := &runner{s: s, log: slog.Default().With("part", "connectors"), running: map[string]context.CancelFunc{}, ended: map[string]chan struct{}{},
		kick: make(chan struct{}, 1), restart: time.Minute, every: 30 * time.Second, healthyAfter: 2 * time.Minute}
	r.managed = newManaged(r)
	return r
}

// load reads a connection's state. A file that does not parse is never read as empty in silence: it is set
// aside as <id>.json.corrupt-<time> for a person to look at, the connection says so, and the source starts afresh.
func (r *runner) load(id string) connState {
	var st connState
	if !stateName(id) {
		return st
	}
	path := id + ".json"
	root, err := os.OpenRoot(filepath.Join(r.s.dir, "state"))
	var raw []byte
	if err == nil {
		defer root.Close()
		raw, err = root.ReadFile(path)
	}
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			r.log.Warn("connector state not read", "connection", id, "error", err)
			Trace.Add(id, "source", TraceError, "state not read: "+err.Error(), nil)
		}
		return st
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		var since time.Time
		if fi, serr := root.Stat(path); serr == nil {
			since = fi.ModTime().UTC()
		}
		aside := fmt.Sprintf("%s.corrupt-%d", path, r.s.now().Unix())
		if rerr := root.Rename(path, aside); rerr != nil {
			aside = "(not moved: " + rerr.Error() + ")"
		}
		r.log.Error("connector state damaged, set aside", "connection", id, "file", aside, "error", err)
		r.warn(id, "source", fmt.Sprintf("The connection's saved state was damaged and was set aside (%s): it started again from now, so events since %s may have been missed",
			filepath.Base(aside), since.Format("2006-01-02 15:04 UTC")), map[string]any{"file": aside, "error": err.Error()})
		return connState{}
	}
	return st
}

// warn tells the person about a loss or a gap the runner saw: kept on the connection (shown while it is «ok») until a
// check of the connection or another warning, and written to the trace.
func (r *runner) warn(id, part, msg string, data any) {
	Trace.Add(id, part, TraceWarn, "warning: "+msg, data)
	r.setWarning(id, func(x *Conn) { x.LossWarning = msg })
}

// sourceWarn is Instance.Warn of a connection: its source's own words, which "" takes back.
func (r *runner) sourceWarn(id string) func(msg string) {
	return func(msg string) {
		if msg != "" {
			Trace.Add(id, "source", TraceWarn, "warning: "+msg, nil)
		}
		r.setWarning(id, func(x *Conn) { x.SourceWarning = msg })
	}
}

// setWarning changes a part of a connection's warning and shows the whole.
func (r *runner) setWarning(id string, change func(*Conn)) {
	got, err := r.s.Get(id)
	if err != nil {
		return
	}
	next := got
	change(&next)
	next.Warning = strings.TrimSpace(next.LossWarning + " " + next.SourceWarning)
	if next.Warning == got.Warning && next.LossWarning == got.LossWarning && next.SourceWarning == got.SourceWarning {
		return
	}
	_, _ = r.s.update(id, func(x *Conn) {
		change(x)
		x.Warning = strings.TrimSpace(x.LossWarning + " " + x.SourceWarning)
	})
	r.s.changed()
}

// alive puts a connection the runner marked «error» back to «ok»: its source works again.
func (r *runner) alive(id string) {
	got, err := r.s.Get(id)
	if err != nil || got.State != StateError {
		return
	}
	Trace.Add(id, "source", TraceInfo, "source works again", nil)
	_, _ = r.s.update(id, func(x *Conn) {
		if x.State == StateError {
			x.State, x.Error = StateOK, ""
		}
	})
	r.s.changed()
}

func (r *runner) save(id string, st connState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return r.s.writeState(id, ".json", raw)
}

func (s *Service) writeState(id, suffix string, raw []byte) error {
	if !stateName(id) {
		return os.ErrInvalid
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	base, err := os.OpenRoot(s.dir)
	if err != nil {
		return err
	}
	defer base.Close()
	if err = base.MkdirAll("state", 0700); err != nil {
		return err
	}
	state, err := base.OpenRoot("state")
	if err != nil {
		return err
	}
	defer state.Close()
	return privatefile.Write(state, id+suffix, raw)
}

// run starts every kept connection's source and the delivery loop; it returns at once.
func (r *runner) run(ctx context.Context, dests []Destination) {
	r.mu.Lock()
	r.ctx, r.dests = ctx, dests
	r.mu.Unlock()
	list, err := r.s.List()
	if err != nil {
		r.log.Warn("connections not read", "error", err)
	}
	for _, c := range list {
		r.start(c)
	}
	r.sources.Add(1)
	go func() {
		defer r.sources.Done()
		r.deliverLoop(ctx)
	}()
}

// start (re)starts a connection's source when the runner runs and the connector has one.
func (r *runner) start(c Conn) {
	conn, ok := Lookup(c.Connector)
	if !ok {
		return
	}
	// A connection the hub runs, or one moving there now, is the managed path's.
	if cur, err := r.s.Get(c.ID); err != nil || cur.HubID != "" || cur.HubPending || r.s.isMoving(c.ID) {
		return
	}
	src := sourceOf(conn)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx == nil || src == nil {
		return
	}
	if stop := r.running[c.ID]; stop != nil {
		stop()
	}
	ctx, cancel := context.WithCancel(r.ctx)
	r.running[c.ID] = cancel
	end := make(chan struct{})
	r.ended[c.ID] = end
	r.sources.Add(1)
	go func() {
		defer r.sources.Done()
		defer close(end)
		r.watch(ctx, c, conn, src)
	}()
}

// stopWait stops the source of a connection and waits until it has stopped (HRN-1822 stage 5): a bot's getUpdates or a
// session must be over on this machine before the hub's path starts it, or the two would read the same token. false
// when it did not stop within ctx.
func (r *runner) stopWait(ctx context.Context, id string) bool {
	r.mu.Lock()
	end := r.ended[id]
	if stop := r.running[id]; stop != nil {
		stop()
		delete(r.running, id)
	}
	r.mu.Unlock()
	if end == nil {
		return true
	}
	select {
	case <-end:
		return true
	case <-ctx.Done():
		return false
	}
}

// drained waits until the outbox of the connection id is empty: every destination took what the source emitted. An
// ack source polls only then, since its poll acknowledges the batch before to the service.
func (r *runner) drained(ctx context.Context, id string) bool {
	for {
		r.stateMu.Lock()
		left := len(r.load(id).Outbox)
		r.stateMu.Unlock()
		if left == 0 {
			return true
		}
		select {
		case r.kick <- struct{}{}:
		default:
		}
		t := time.NewTimer(r.ackWait())
		select {
		case <-ctx.Done():
			t.Stop()
			return false
		case <-t.C:
		}
	}
}

// ackWait is how often an ack source looks whether its batch was taken.
func (r *runner) ackWait() time.Duration {
	if r.ackEvery > 0 {
		return r.ackEvery
	}
	return time.Second
}

func (r *runner) stop(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if stop := r.running[id]; stop != nil {
		stop()
		delete(r.running, id)
	}
}

// watch runs a source until ctx ends, again after each error, always from the last kept cursor.
func (r *runner) watch(ctx context.Context, c Conn, conn Connector, src Watcher) {
	sp := conn.Spec()
	for ctx.Err() == nil {
		cur, err := r.s.Get(c.ID)
		if err != nil {
			return
		}
		in := r.s.instance(cur, nil)
		in.Warn = r.sourceWarn(c.ID)
		in.Alive = func() { r.alive(c.ID) }
		r.stateMu.Lock()
		from := r.load(c.ID).Cursor
		r.stateMu.Unlock()
		Trace.Add(c.ID, "source", TraceInfo, "source started", map[string]any{"connector": sp.ID, "cursor": from})
		run := src
		if p, ok := src.(polling); ok && acks(conn, in) {
			p.drained = func(ctx context.Context) bool { return r.drained(ctx, c.ID) }
			run = p
		}
		healthy := time.AfterFunc(r.healthyAfter, func() { r.alive(c.ID) })
		err = watchSafe(ctx, run, in, from, func(events []Event, next Cursor) error {
			return r.commit(sp, in, cur.Account, events, next)
		})
		healthy.Stop()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			r.log.Warn("connector source stopped", "connection", c.ID, "connector", sp.ID, "error", err)
			Trace.Add(c.ID, "source", TraceError, "source stopped: "+sayOf(err), map[string]any{"restartIn": r.restart.String()})
			_, _ = r.s.update(c.ID, func(x *Conn) { x.State, x.Error = StateError, sayOf(err) })
			r.s.changed()
		}
		t := time.NewTimer(r.restart)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// commit keeps a batch and the cursor after it in one write, dropping what was already emitted.
func (r *runner) commit(sp Spec, in Instance, account string, events []Event, next Cursor) error {
	now := r.s.now().UTC()
	r.mu.Lock()
	dests := slices.Clone(r.dests)
	r.mu.Unlock()
	if len(events) > 0 {
		dests = slices.DeleteFunc(dests, absent)
	}
	r.stateMu.Lock()
	st := r.load(in.ID)
	seen := map[string]bool{}
	for _, f := range st.Seen {
		seen[f] = true
	}
	fresh := 0
	for _, ev := range events {
		env, err := seal(sp, in, account, ev, now)
		if err != nil {
			r.log.Warn("connector event refused", "connection", in.ID, "connector", sp.ID, "error", err)
			Trace.Add(in.ID, "commit", TraceWarn, "event refused: "+err.Error(), map[string]any{"id": ev.ID, "type": ev.Type})
			continue
		}
		if seen[env.Fingerprint] {
			Trace.Add(in.ID, "commit", TraceInfo, "event already emitted, dropped", map[string]any{"id": ev.ID, "fingerprint": env.Fingerprint})
			continue
		}
		seen[env.Fingerprint] = true
		st.Seen = append(st.Seen, env.Fingerprint)
		var to []string
		for _, d := range dests {
			if d.Wants(env) {
				to = append(to, d.Name())
			}
		}
		if len(to) > 0 {
			st.Outbox = append(st.Outbox, outItem{Envelope: env, To: to, Since: now})
		}
		if Trace.On() {
			where := "no destination wants it"
			if len(to) > 0 {
				where = "to " + strings.Join(to, ", ")
			}
			Trace.Add(in.ID, "commit", TraceInfo, env.Type+" "+ev.ID+": "+where, map[string]any{"to": to, "envelope": env})
		}
		fresh++
	}
	if len(st.Seen) > seenMax {
		st.Seen = slices.Clone(st.Seen[len(st.Seen)-seenMax:])
	}
	dropped := 0
	if len(st.Outbox) > outboxMax {
		dropped = len(st.Outbox) - outboxMax
		r.log.Warn("connector outbox full, oldest dropped", "connection", in.ID, "dropped", dropped)
		st.Outbox = slices.Clone(st.Outbox[len(st.Outbox)-outboxMax:])
	}
	st.Cursor = next
	err := r.save(in.ID, st)
	r.stateMu.Unlock()
	if err != nil {
		return err
	}
	if dropped > 0 {
		r.warn(in.ID, "commit", fmt.Sprintf("%d events waited too long for delivery (more than %d) and the oldest were dropped", dropped, outboxMax),
			map[string]any{"dropped": dropped})
	}
	if fresh == 0 {
		// A batch kept is a source at work: an «error» it had is over.
		r.alive(in.ID)
	}
	if fresh > 0 {
		_, _ = r.s.update(in.ID, func(x *Conn) { x.LastEventAt, x.State, x.Error = now, StateOK, "" })
		select {
		case r.kick <- struct{}{}:
		default:
		}
	}
	return nil
}

func (r *runner) deliverLoop(ctx context.Context) {
	t := time.NewTicker(r.every)
	defer t.Stop()
	for {
		r.deliverAll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-r.kick:
		}
	}
}

// deliverAll tries every connection's outbox once.
func (r *runner) deliverAll(ctx context.Context) {
	list, err := r.s.List()
	if err != nil {
		return
	}
	for _, c := range list {
		r.deliver(ctx, c.ID)
	}
}

// deliver hands a connection's outbox to its destinations and keeps what is left. The outbox is read and written
// under stateMu, but the destinations are called outside it, so a slow hub never holds a source's commit.
func (r *runner) deliver(ctx context.Context, id string) {
	r.mu.Lock()
	dests := r.dests
	r.mu.Unlock()
	r.stateMu.Lock()
	box := r.load(id).Outbox
	r.stateMu.Unlock()
	if len(box) == 0 {
		return
	}
	taken := map[string]map[string]bool{} // destination → fingerprints
	gone := map[string]bool{}             // destinations this machine does not have
	for _, d := range dests {
		var batch []Envelope
		for _, it := range box {
			if slices.Contains(it.To, d.Name()) {
				batch = append(batch, it.Envelope)
			}
		}
		if len(batch) == 0 {
			continue
		}
		if absent(d) {
			gone[d.Name()] = true
			continue
		}
		got, err := d.Deliver(ctx, batch)
		if err != nil && !errors.Is(err, context.Canceled) {
			r.log.Info("connector events wait for a destination", "connection", id, "to", d.Name(), "left", len(batch)-len(got), "error", err)
		}
		traceDeliver(id, d.Name(), batch, got, err)
		set := map[string]bool{}
		for _, f := range got {
			set[f] = true
		}
		// What a destination refused for good leaves the outbox at once, said aloud, not retried for days.
		var ref *RefusedError
		if errors.As(err, &ref) && len(ref.Fingerprints) > 0 {
			for _, f := range ref.Fingerprints {
				set[f] = true
			}
			r.log.Warn("connector events refused by a destination", "connection", id, "to", d.Name(), "refused", len(ref.Fingerprints), "error", ref.Reason)
			r.warn(id, "deliver", fmt.Sprintf("%s refused %d events and they were dropped: %s", d.Name(), len(ref.Fingerprints), ref.Reason),
				map[string]any{"to": d.Name(), "fingerprints": ref.Fingerprints})
		}
		taken[d.Name()] = set
	}
	now := r.s.now()
	r.stateMu.Lock()
	defer r.stateMu.Unlock()
	st := r.load(id)
	keep := st.Outbox[:0]
	late := map[string]int{} // destination → events dropped for it
	for _, it := range st.Outbox {
		left := it.To[:0]
		for _, to := range it.To {
			if gone[to] || taken[to][it.Envelope.Fingerprint] {
				continue
			}
			if now.Sub(it.Since) > giveUp {
				r.log.Warn("connector event dropped: not taken in time", "connection", id, "to", to, "fingerprint", it.Envelope.Fingerprint)
				late[to]++
				continue
			}
			left = append(left, to)
		}
		if len(left) > 0 {
			it.To = left
			keep = append(keep, it)
		}
	}
	st.Outbox = keep
	if err := r.save(id, st); err != nil {
		r.log.Warn("connector state not written", "connection", id, "error", err)
	}
	for to, n := range late {
		r.warn(id, "deliver", fmt.Sprintf("%s did not take %d events in %s and they were dropped", to, n, giveUp), map[string]any{"to": to, "dropped": n})
	}
}

// watchSafe runs a source, a panic of it becoming its error: one broken connection stops, the runtime does not.
func watchSafe(ctx context.Context, src Watcher, in Instance, from Cursor, emit Emit) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("connector source panicked: %v", p)
		}
	}()
	return src.Watch(ctx, in, from, emit)
}

// traceDeliver writes what a destination took (the hub's journal, the inbox, the rules) and what waits for it.
func traceDeliver(id, to string, batch []Envelope, got []string, err error) {
	if !Trace.On() {
		return
	}
	data := map[string]any{"to": to, "sent": len(batch), "taken": got}
	if err != nil {
		data["error"] = err.Error()
		Trace.Add(id, "deliver", TraceWarn, fmt.Sprintf("%s took %d of %d, the rest waits: %v", to, len(got), len(batch), err), data)
		return
	}
	Trace.Add(id, "deliver", TraceInfo, fmt.Sprintf("%s took %d of %d", to, len(got), len(batch)), data)
}
