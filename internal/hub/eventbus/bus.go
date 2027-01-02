package eventbus

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/ratelimit"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// Bus is the journal and its subscriptions on the hub's database.
type Bus struct {
	db  *store.DB
	log *slog.Logger
	now func() time.Time
	// Retention is how long the journal keeps an event; 0 keeps it for DefaultRetention.
	Retention time.Duration

	mu       sync.RWMutex
	handlers map[string]Handler
	wake     chan struct{}
	sig      signals // the hub's own signals and this replica's followers (signals.go)
	lim      *ratelimit.Limiter
	emitted  Emitted // told of events sent by API (emit.go)
	emitDef  EmitLimit
	emitMax  EmitLimit

	contentKey []byte // the hub's master key for the sealed content of events (content.go)
	// ContentRetention is how long a content lives; 0 keeps it DefaultContentRetention.
	ContentRetention time.Duration
}

// DefaultRetention is how long an event stays in the journal by default.
const DefaultRetention = 30 * 24 * time.Hour

// New makes the bus. now and log may be nil.
func New(db *store.DB, log *slog.Logger, now func() time.Time) *Bus {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.Default()
	}
	return &Bus{db: db, log: log, now: now, handlers: map[string]Handler{}, wake: make(chan struct{}, 1), lim: ratelimit.New().WithClock(now)}
}

const eventCols = `seq, id, owner_id, org_id, type, source, connection, ext, fingerprint, at, received_at, actor, url, thread, ref, mine, facts, via, machine_id, space_id, visibility`

// eventSelect reads eventCols; the columns of 0084 are nullable, and a row without them is the narrowest: no space,
// visible to its owner only.
const eventSelect = `seq, id, owner_id, org_id, type, source, connection, ext, fingerprint, at, received_at, actor, url, thread, ref, mine, facts, via, machine_id, COALESCE(space_id, ''), COALESCE(visibility, 'person')`

// Append writes an event to the journal and gives it back as written. An event whose fingerprint the owner already has
// is not written again: the one in the journal is given back with dup true, with the new way added to its via. The
// subscriptions see an appended event at their next pass; a duplicate is not delivered again. An event of a trigger
// switched off is ErrOff (counted in the catalog, not journaled); a malformed one wraps ErrInvalid.
func (b *Bus) Append(ctx context.Context, e Event) (Event, bool, error) {
	out, err := b.AppendBatch(ctx, []Event{e})
	if err != nil {
		return e, false, err
	}
	o := out[0]
	switch o.State {
	case StateInvalid:
		return o.Event, false, o.Err
	case StateOff:
		return o.Event, false, ErrOff
	}
	return o.Event, o.State == StateDup, nil
}

// The outcome of one event of a batch.
const (
	StateOK      = "ok"      // journaled
	StateDup     = "dup"     // the owner has it already: the one in the journal is given back
	StateOff     = "off"     // its trigger is off: counted in the catalog, not journaled
	StateInvalid = "invalid" // refused by the envelope's rules: Err says why
)

// Outcome is what became of one event of a batch.
type Outcome struct {
	Event Event
	State string
	Err   error
}

// AppendBatch writes events in one transaction (the commit of HRN-1822 takes the same path). The counter is
// taken first and once, for the whole batch (UPDATE bus_seq SET n = n + len): its row lock orders the writers, so seq
// follows the order of the commits, and the dedup runs under it. An event that is a duplicate, off or invalid leaves a
// hole in seq, which the cursors do not mind. One bad event never fails the others: each gets its own outcome, in the
// order given. The error is the database's only.
func (b *Bus) AppendBatch(ctx context.Context, events []Event) ([]Outcome, error) {
	now := b.now()
	out := make([]Outcome, len(events))
	valid := 0
	for i, e := range events {
		n, err := e.normalize(now)
		if err != nil {
			out[i] = Outcome{Event: e, State: StateInvalid, Err: err}
			continue
		}
		out[i] = Outcome{Event: n}
		valid++
	}
	if valid == 0 {
		return out, nil
	}
	var res []Outcome
	err := b.db.TxRetry(ctx, func(s store.Store) error {
		res = slices.Clone(out)
		return b.appendIn(ctx, s.Q(), res, valid, now)
	})
	if err != nil {
		return nil, err
	}
	grew := false
	for i := range res {
		switch res[i].State {
		case StateDup:
			got, err := b.Get(ctx, res[i].Event.Owner, res[i].Event.Seq)
			if err != nil {
				return nil, err
			}
			res[i].Event = got
		case StateOK:
			grew = true
		}
	}
	if grew {
		b.Wake()
		b.grown()
	}
	return res, nil
}

// appendIn is the one way a batch is written, inside a transaction the caller runs (AppendBatch, AppendTx): res holds
// the normalized events (invalid ones marked), valid how many are not invalid. The counter first, once for the whole
// batch; then the dedup under its lock, the catalog, the rows. res gets each event's outcome.
func (b *Bus) appendIn(ctx context.Context, q store.Q, res []Outcome, valid int, now time.Time) error {
	r, err := q.Exec(ctx, `UPDATE bus_seq SET n = n + ? WHERE id = 1`, valid)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		// The first events of the journal: the counter's row is made here. Two first writers: the loser's
		// statement waits for the winner's commit and then does nothing; its update below counts on.
		if _, err := q.Exec(ctx, `INSERT INTO bus_seq (id, n) VALUES (1, 0) ON CONFLICT (id) DO NOTHING`); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `UPDATE bus_seq SET n = n + ? WHERE id = 1`, valid); err != nil {
			return err
		}
	}
	var next int64
	if err := q.QueryRow(ctx, `SELECT n FROM bus_seq WHERE id = 1`).Scan(&next); err != nil {
		return err
	}
	next -= int64(valid) - 1
	// The owners' events already in the journal with these fingerprints: one read for the batch.
	have, err := journaled(ctx, q, res)
	if err != nil {
		return err
	}
	batch := map[[2]string]int{}     // owner, fingerprint → the place in res of its event written by this batch
	modes := map[triggerKey]string{} // the mode of each kind, from its first event of the batch
	extra := map[triggerKey]int{}    // and how many more of the kind came, counted in one update after
	var rows []int
	for i := range res {
		if res[i].State == StateInvalid {
			continue
		}
		e := res[i].Event
		fp := [2]string{e.Owner, e.Fingerprint}
		if j, ok := batch[fp]; ok { // twice in one batch: the second is the first's duplicate
			first := &res[j].Event
			first.Via = slices.Compact(slices.Sorted(slices.Values(append(first.Via, e.Via...))))
			res[i] = Outcome{Event: Event{Owner: e.Owner, Seq: first.Seq}, State: StateDup}
			continue
		}
		if old, ok := have[fp]; ok {
			merged := slices.Compact(slices.Sorted(slices.Values(append(slices.Clone(old.via), e.Via...))))
			if !slices.Equal(merged, old.via) {
				if _, err := q.Exec(ctx, `UPDATE bus_events SET via = ? WHERE seq = ?`, strings.Join(merged, ","), old.seq); err != nil {
					return err
				}
				have[fp] = journaledRow{seq: old.seq, via: merged}
			}
			e.Seq = old.seq
			res[i] = Outcome{Event: e, State: StateDup}
			continue
		}
		// The catalog counts the event and says what its owner wants done with it.
		key := triggerKey{e.Owner, e.Source, e.Connection, e.Type}
		mode, seen := modes[key]
		if seen {
			extra[key]++
		} else {
			if mode, err = touchTrigger(ctx, q, e, now); err != nil {
				return err
			}
			modes[key] = mode
		}
		if mode == ModeOff {
			res[i] = Outcome{Event: e, State: StateOff}
			continue
		}
		e.Seq, next = next, next+1
		e.ID, e.Received = store.NewID(), now.UTC().Truncate(time.Millisecond)
		res[i] = Outcome{Event: e, State: StateOK}
		batch[fp] = i
		rows = append(rows, i)
	}
	for key, n := range extra {
		if _, err := q.Exec(ctx, `UPDATE bus_triggers SET seen = seen + ? WHERE owner_id = ? AND source = ? AND connection = ? AND type = ?`,
			n, key.owner, key.source, key.connection, key.typ); err != nil {
			return err
		}
	}
	// The new events, a hundred rows a statement.
	for len(rows) > 0 {
		chunk := rows[:min(len(rows), 100)]
		rows = rows[len(chunk):]
		args := make([]any, 0, len(chunk)*21)
		for _, i := range chunk {
			e := res[i].Event
			facts, _ := json.Marshal(e.Facts)
			args = append(args, e.Seq, e.ID, e.Owner, e.Org, e.Type, e.Source, e.Connection, e.Ext, e.Fingerprint, store.Ms(e.At), store.Ms(e.Received),
				e.Actor, e.URL, e.Thread, e.Ref, boolInt(e.Mine), string(facts), strings.Join(e.Via, ","), e.Machine, e.Space, e.Visibility)
		}
		row := "(" + strings.TrimSuffix(strings.Repeat("?, ", 21), ", ") + ")"
		if _, err := q.Exec(ctx, `INSERT INTO bus_events (`+eventCols+`) VALUES `+strings.TrimSuffix(strings.Repeat(row+", ", len(chunk)), ", "), args...); err != nil {
			return err
		}
		if err := b.keepContent(ctx, q, res, chunk, now); err != nil {
			return err
		}
	}
	return nil
}

type triggerKey struct{ owner, source, connection, typ string }

type journaledRow struct {
	seq int64
	via []string
}

// journaled reads the events already in the journal with the fingerprints of a batch, by owner and fingerprint.
func journaled(ctx context.Context, q store.Q, res []Outcome) (map[[2]string]journaledRow, error) {
	byOwner := map[string][]string{}
	for _, o := range res {
		if o.State != StateInvalid {
			byOwner[o.Event.Owner] = append(byOwner[o.Event.Owner], o.Event.Fingerprint)
		}
	}
	out := map[[2]string]journaledRow{}
	for owner, fps := range byOwner {
		for len(fps) > 0 {
			chunk := fps[:min(len(fps), 200)]
			fps = fps[len(chunk):]
			args := []any{owner}
			for _, f := range chunk {
				args = append(args, f)
			}
			rows, err := q.Query(ctx, `SELECT fingerprint, seq, via FROM bus_events WHERE owner_id = ? AND fingerprint IN (`+
				strings.TrimSuffix(strings.Repeat("?, ", len(chunk)), ", ")+`)`, args...)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var fp, via string
				var seq int64
				if err := rows.Scan(&fp, &seq, &via); err != nil {
					rows.Close()
					return nil, err
				}
				out[[2]string{owner, fp}] = journaledRow{seq: seq, via: splitVia(via)}
			}
			if err := rows.Close(); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// Wake tells the dispatcher of this replica that the journal grew. The leader of another replica sees it at its next
// tick (PassEvery).
func (b *Bus) Wake() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// Get is one event of an owner by its seq.
func (b *Bus) Get(ctx context.Context, owner string, seq int64) (Event, error) {
	return scanEvent(b.db.QueryRow(ctx, `SELECT `+eventSelect+` FROM bus_events WHERE owner_id = ? AND seq = ?`, owner, seq))
}

// Query selects a page of the journal.
type Query struct {
	// ExactThreads narrows an already authorized page before its limit.
	ExactThreads []string
	// Owner is whose events; All reads every owner's (the hub's own subscriptions, an admin).
	Owner string
	All   bool
	// Spaces and Org widen a person's view (Owner) to the team events of these spaces, or of every space of the
	// organization: what Scope resolved for them. The person's own events of every visibility stay in.
	Spaces []string
	Org    string
	After  int64 // seq: only later events, oldest first
	// Before reads backwards, newest first: only events below this seq; -1 is from the newest. Ignored with After.
	Before int64
	Limit  int // at most 500; 0 is 100
	Filter
}

// List reads the journal in the order of seq.
func (b *Bus) List(ctx context.Context, q Query) ([]Event, error) {
	p, err := b.page(ctx, q)
	return p.events, err
}

// page is one read of the journal. The filter is partly applied after it, so a page may hold few events or none while
// the journal goes on: seen, the last seq looked at, is where the next read starts, and more is whether to read on.
type page struct {
	events []Event
	seen   int64
	more   bool
}

func (b *Bus) page(ctx context.Context, q Query) (page, error) {
	if q.Limit <= 0 {
		q.Limit = 100
	}
	q.Limit = min(q.Limit, 500)
	back := q.After == 0 && q.Before != 0
	sqlq, args := `SELECT `+eventSelect+` FROM bus_events WHERE seq > ?`, []any{q.After}
	if back && q.Before > 0 {
		sqlq += ` AND seq < ?`
		args = append(args, q.Before)
	}
	switch {
	case q.All:
	case q.Org != "":
		sqlq += ` AND (owner_id = ? OR (org_id = ? AND visibility = ?))`
		args = append(args, q.Owner, q.Org, VisTeam)
	case len(q.Spaces) > 0:
		sqlq += ` AND (owner_id = ? OR (space_id IN (` + strings.TrimSuffix(strings.Repeat("?, ", len(q.Spaces)), ", ") + `) AND visibility = ?))`
		args = append(args, q.Owner)
		for _, s := range q.Spaces {
			args = append(args, s)
		}
		args = append(args, VisTeam)
	default:
		sqlq += ` AND owner_id = ?`
		args = append(args, q.Owner)
	}
	if len(q.Types) == 1 && !strings.HasSuffix(q.Types[0], ".*") {
		sqlq += ` AND type = ?`
		args = append(args, q.Types[0])
	}
	if len(q.Sources) == 1 {
		sqlq += ` AND source = ?`
		args = append(args, q.Sources[0])
	}
	if len(q.ExactThreads) > 0 {
		sqlq += " AND thread IN (" + strings.TrimSuffix(strings.Repeat("?,", len(q.ExactThreads)), ",") + ")"
		for _, t := range q.ExactThreads {
			args = append(args, t)
		}
	}
	// The rest of the filter is applied here.
	order := ` ORDER BY seq LIMIT ?`
	if back {
		order = ` ORDER BY seq DESC LIMIT ?`
	}
	rows, err := b.db.Query(ctx, sqlq+order, append(args, q.Limit)...)
	if err != nil {
		return page{}, err
	}
	defer rows.Close()
	out := page{events: []Event{}}
	n := 0
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return page{}, err
		}
		n++
		out.seen = e.Seq
		if q.Filter.Match(e) {
			out.events = append(out.events, e)
		}
	}
	out.more = n == q.Limit
	return out, rows.Err()
}

// Head is the last seq written.
func (b *Bus) Head(ctx context.Context) (int64, error) {
	var n int64
	err := b.db.QueryRow(ctx, `SELECT n FROM bus_seq WHERE id = 1`).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil // nothing written yet
	}
	return n, err
}

// Sweep drops the events older than the retention, a batch at a time, and says how many went. A subscription behind
// by more than the retention loses what was dropped: the journal is not a store of record.
func (b *Bus) Sweep(ctx context.Context) (int64, error) {
	keep := b.Retention
	if keep <= 0 {
		keep = DefaultRetention
	}
	before := store.Ms(b.now().Add(-keep))
	if _, err := b.db.Exec(ctx, `DELETE FROM bus_event_content WHERE expires_at < ?`, store.Ms(b.now())); err != nil {
		return 0, err
	}
	total, err := b.sweepSignals(ctx)
	if err != nil {
		return total, err
	}
	for {
		res, err := b.db.Exec(ctx, `DELETE FROM bus_events WHERE seq IN (SELECT seq FROM bus_events WHERE received_at < ? ORDER BY seq LIMIT 1000)`, before)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
		if n < 1000 || ctx.Err() != nil {
			return total, ctx.Err()
		}
	}
}

type scanner interface{ Scan(...any) error }

func scanEvent(r scanner) (Event, error) {
	var e Event
	var at, received int64
	var mine int
	var facts, via string
	if err := r.Scan(&e.Seq, &e.ID, &e.Owner, &e.Org, &e.Type, &e.Source, &e.Connection, &e.Ext, &e.Fingerprint, &at, &received,
		&e.Actor, &e.URL, &e.Thread, &e.Ref, &mine, &facts, &via, &e.Machine, &e.Space, &e.Visibility); err != nil {
		return e, err
	}
	e.V, e.At, e.Received, e.Mine, e.Via = Version, time.UnixMilli(at).UTC(), time.UnixMilli(received).UTC(), mine == 1, splitVia(via)
	if facts != "" && facts != "{}" && facts != "null" {
		_ = json.Unmarshal([]byte(facts), &e.Facts)
	}
	return e, nil
}

func splitVia(s string) []string {
	if s == "" {
		return []string{}
	}
	return strings.Split(s, ",")
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// OwnerWindow reads the owner's journal by occurrence time. Like List, it
// returns envelopes and does not resolve references to today's source data.
func (b *Bus) OwnerWindow(ctx context.Context, owner string, from, to time.Time, sources []string, limit int) ([]Event, error) {
	if owner == "" || limit < 1 || limit > 2001 {
		return nil, errors.New("invalid event window")
	}
	query := `SELECT ` + eventSelect + ` FROM bus_events WHERE owner_id = ? AND at >= ? AND at < ?`
	args := []any{owner, from.UnixMilli(), to.UnixMilli()}
	if len(sources) > 0 {
		query += " AND source IN (" + strings.TrimSuffix(strings.Repeat("?,", len(sources)), ",") + ")"
		for _, source := range sources {
			args = append(args, source)
		}
	}
	rows, err := b.db.Query(ctx, query+" ORDER BY at, seq LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		event, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, event)
	}
	return out, rows.Err()
}

// OwnerPage reads one page of personal events and returns the last sequence
// scanned even if every envelope was filtered out. No team or admin widening.
func (b *Bus) OwnerPage(ctx context.Context, owner string, filter Filter, thread string, after, before int64, limit int) ([]Event, int64, bool, error) {
	if owner == "" {
		return nil, 0, false, invalid("missing owner")
	}
	if err := filter.valid(); err != nil {
		return nil, 0, false, err
	}
	q := Query{Owner: owner, Filter: filter, After: after, Before: before, Limit: limit}
	if thread != "" {
		q.ExactThreads = []string{thread}
	}
	p, err := b.page(ctx, q)
	return p.events, p.seen, p.more, err
}

// OwnerHead gives a subscriber a watermark without revealing activity by other owners.
func (b *Bus) OwnerHead(ctx context.Context, owner string) (int64, error) {
	var seq int64
	err := b.db.QueryRow(ctx, `SELECT COALESCE(MAX(seq),0) FROM bus_events WHERE owner_id = ?`, owner).Scan(&seq)
	return seq, err
}
