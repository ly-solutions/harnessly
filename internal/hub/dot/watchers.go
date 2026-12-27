package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/watchspec"
)

// Watchers are Dot's expectations made deterministic: an agent describes one in the chat where the person
// asked for it (internal/watchspec), the hub checks it and keeps it, and from then on the hub alone matches events of
// the bus to it, polls when no event comes, asks a cheap model only where a condition cannot tell, and runs its actions.
// No agent is woken for a watcher unless its action says so, or its script breaks: then the chat that made it gets the
// error and the input, to fix it with `harnessly dot watch update`.
//
// A watcher is an expectation (dot_watch_items + dot_expectations, so it shows in Agenda and the event queue of
// expectations serves it) with a row of its own in dot_watchers: the spec, its memory, its firings, its origin chat.

// WatcherOrigin is where a watcher was made: the chat and its machine get its broken script.
type WatcherOrigin struct {
	Chat    string `json:"chat,omitempty"`
	Machine string `json:"machine,omitempty"`
}

// Watcher is a watcher as the API shows it.
type Watcher struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Status      string         `json:"status"`
	Summary     string         `json:"summary"`
	ParentID    string         `json:"parentId,omitempty"`
	Spec        watchspec.Spec `json:"spec"`
	State       map[string]any `json:"state"`
	Fires       int            `json:"fires"`
	Origin      WatcherOrigin  `json:"origin"`
	NextPollAt  int64          `json:"nextPollAt,omitempty"`
	LastEventAt int64          `json:"lastEventAt,omitempty"`
	BrokenAt    int64          `json:"brokenAt,omitempty"`
	BrokenError string         `json:"brokenError,omitempty"`
	// OutageAt is when its machine stopped answering: the hub tries again by itself, and the events wait.
	OutageAt  int64 `json:"outageAt,omitempty"`
	ExpiresAt int64 `json:"expiresAt,omitempty"`
	CreatedAt int64 `json:"createdAt"`
	UpdatedAt int64 `json:"updatedAt"`
}

// Firing is one evaluation of a watcher that did something: it fired, ended, expired or broke.
type Firing struct {
	ID        string          `json:"id"`
	Key       string          `json:"key"`
	Seq       int64           `json:"seq,omitempty"`
	Kind      string          `json:"kind"` // event, poll, expiry
	Outcome   string          `json:"outcome"`
	Reason    string          `json:"reason,omitempty"`
	Detail    json.RawMessage `json:"detail,omitempty"`
	CreatedAt int64           `json:"createdAt"`
}

// The limits of a person's watchers.
const (
	maxWatchersPerUser = 200
	watcherPollBatch   = 16
	watcherCallMax     = 45 * time.Second
	watcherHandoffMax  = 3 // handoffs of a broken watcher per day before it waits for the person
)

// watcherTitle is the title of the item of a watcher.
func watcherTitle(c *watchspec.Compiled) string { return clip(c.Spec.Title, 200) }

func (s *Service) watchersAvailable(ctx context.Context, owner string) error {
	if s.d.Bus == nil {
		return httpx.New(http.StatusServiceUnavailable, "unavailable", "Шина событий хаба недоступна")
	}
	if !s.explicitEnabled(ctx, owner) {
		return httpx.New(http.StatusNotFound, "not_found", "Наблюдатели Дота пока недоступны")
	}
	return nil
}

func specInvalid(err error) error {
	return httpx.Invalid("spec", err.Error())
}

// CheckWatcher validates a spec without keeping it: what the CLI's check and the API's dry run answer.
func (s *Service) CheckWatcher(ctx context.Context, owner string, spec watchspec.Spec) (*watchspec.Compiled, error) {
	c, err := watchspec.Compile(spec, s.d.Now())
	if err != nil {
		return nil, specInvalid(err)
	}
	if err := s.checkWatcherConnections(ctx, owner, c); err != nil {
		return nil, err
	}
	return c, nil
}

// watcherConnections are the connections a watcher's steps read.
func watcherConnections(c *watchspec.Compiled) []string {
	var out []string
	for _, st := range c.Spec.Steps {
		if st.Call != nil && !slices.Contains(out, st.Call.Connection) {
			out = append(out, st.Call.Connection)
		}
	}
	return out
}

func (s *Service) checkWatcherConnections(ctx context.Context, owner string, c *watchspec.Compiled) error {
	if s.d.WatcherCall != nil && s.d.Sources == nil {
		return nil // Unit tests without a catalog. Agent stands still check ownership.
	}
	for _, id := range watcherConnections(c) {
		if s.d.Sources == nil {
			return httpx.Invalid("spec", "Подключения хаба недоступны: шаг call не выполнить")
		}
		conn, err := s.d.Sources.Connection(ctx, id)
		if err != nil || conn.Owner != owner || !conn.Managed || conn.Scope != sources.ScopeUser || conn.Version <= 0 {
			return httpx.Invalid("spec", fmt.Sprintf("Подключение %q не найдено среди ваших: возьмите ID из harnessly connections", id))
		}
	}
	return nil
}

// planOfWatcher is the expectation plan of a watcher: what the queue of expectations reads.
func planOfWatcher(c *watchspec.Compiled) watchPlan {
	p := watchPlan{Watcher: true, Condition: c.Spec.Title, Action: actionsLine(c.Spec.Actions), Listen: c.Spec.Listen}
	if l := c.Spec.Listen; l != nil {
		if len(l.Types) > 0 {
			p.Type = l.Types[0]
		}
		if len(l.Sources) > 0 {
			p.Source = l.Sources[0]
		}
	}
	return p
}

func actionsLine(actions []watchspec.Action) string {
	var parts []string
	for _, a := range actions {
		parts = append(parts, a.Kind)
	}
	return strings.Join(parts, ", ")
}

// CreateWatcher keeps a new watcher and starts it: events from now on, and its first poll right away.
func (s *Service) CreateWatcher(ctx context.Context, owner string, spec watchspec.Spec, origin WatcherOrigin, parentID string) (Watcher, error) {
	if err := s.watchersAvailable(ctx, owner); err != nil {
		return Watcher{}, err
	}
	c, err := s.CheckWatcher(ctx, owner, spec)
	if err != nil {
		return Watcher{}, err
	}
	var n int
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_watchers w JOIN dot_watch_items i ON i.id = w.item_id
		WHERE i.user_id = ? AND i.status = ?`, owner, StatusActive).Scan(&n); err != nil {
		return Watcher{}, err
	}
	if n >= maxWatchersPerUser {
		return Watcher{}, httpx.New(http.StatusTooManyRequests, "too_many", fmt.Sprintf("Уже %d наблюдателей: остановите ненужные", n))
	}
	depth, err := s.checkWatcherLimits(ctx, owner, origin)
	if err != nil {
		return Watcher{}, err
	}
	types, threads := listenLists(c)
	head, err := s.d.Bus.Head(ctx)
	if err != nil {
		return Watcher{}, err
	}
	now := store.Ms(s.d.Now())
	id := newID("dw")
	specJSON, _ := json.Marshal(c.Spec)
	state, _ := json.Marshal(nonNilMap(c.Spec.State))
	plan, _ := json.Marshal(planOfWatcher(c))
	expires := int64(0)
	if !c.Deadline.IsZero() {
		expires = c.Deadline.UnixMilli()
	}
	every := c.Every.Milliseconds()
	nextPoll := int64(0)
	if every > 0 {
		nextPoll = now // the first poll at once: the person sees at once whether the script works
		if c.Spec.Poll.OnlyIfQuiet {
			nextPoll = now + every
		}
	}
	err = s.d.DB.Tx(ctx, func(tx store.Store) error {
		q := tx.Q()
		if parentID != "" {
			var parent string
			if err := q.QueryRow(ctx, `SELECT parent_id FROM dot_watch_items WHERE id = ? AND user_id = ? AND status = ?`,
				parentID, owner, StatusActive).Scan(&parent); err != nil || parent != "" {
				return httpx.Invalid("parentId", "Дело не найдено или вложено")
			}
		}
		if _, err := q.Exec(ctx, `INSERT INTO dot_watch_items
			(id, user_id, kind, parent_id, title, notes, status, expires_at, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, owner, KindWatcher, parentID, watcherTitle(c), clip(c.Summary(), 1000),
			StatusActive, expires, now, now); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `INSERT INTO dot_expectations (item_id, request, plan, last_seq) VALUES (?, ?, ?, ?)`,
			id, c.Spec.Title, string(plan), head); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `INSERT INTO dot_expectation_versions (item_id, version, script, examples, created_at)
			VALUES (?, 1, '', '[]', ?)`, id, now); err != nil {
			return err
		}
		_, err := q.Exec(ctx, `INSERT INTO dot_watchers (item_id, spec, state, origin_chat, origin_machine, every_ms, next_poll_at,
			listen_types, listen_threads, depth, pulse_ms, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, string(specJSON), string(state), clip(origin.Chat, 120), clip(origin.Machine, 120), every, nextPoll,
			types, threads, depth, c.Pulse.Milliseconds(), now, now)
		return err
	})
	if err != nil {
		return Watcher{}, err
	}
	return s.Watcher(ctx, owner, id)
}

func nonNilMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// UpdateWatcher replaces a watcher's spec (the fix of a broken script, or a change the person asked for). Its memory
// is kept and the new spec's state is merged into it; a broken watcher works again, and the events that waited while
// it was broken are evaluated by the new spec.
func (s *Service) UpdateWatcher(ctx context.Context, owner, id string, spec watchspec.Spec) (Watcher, error) {
	if err := s.watchersAvailable(ctx, owner); err != nil {
		return Watcher{}, err
	}
	cur, err := s.Watcher(ctx, owner, id)
	if err != nil {
		return Watcher{}, err
	}
	if cur.Status != StatusActive {
		return Watcher{}, httpx.New(http.StatusConflict, "stopped", "Наблюдатель уже остановлен: создайте новый")
	}
	c, err := s.CheckWatcher(ctx, owner, spec)
	if err != nil {
		return Watcher{}, err
	}
	state := cur.State
	for k, v := range c.Spec.State {
		state[k] = v
	}
	specJSON, _ := json.Marshal(c.Spec)
	stateJSON, _ := json.Marshal(state)
	plan, _ := json.Marshal(planOfWatcher(c))
	now := store.Ms(s.d.Now())
	expires := int64(0)
	if !c.Deadline.IsZero() {
		expires = c.Deadline.UnixMilli()
	}
	every := c.Every.Milliseconds()
	nextPoll := int64(0)
	if every > 0 {
		nextPoll = now
	}
	err = s.d.DB.Tx(ctx, func(tx store.Store) error {
		q := tx.Q()
		types, threads := listenLists(c)
		res, err := q.Exec(ctx, `UPDATE dot_watchers SET spec = ?, state = ?, every_ms = ?, next_poll_at = ?, broken_at = 0,
			broken_error = '', listen_types = ?, listen_threads = ?, pulse_ms = ?, throttled_until = 0, outage_at = 0, outage_tries = 0, updated_at = ? WHERE item_id = ?`,
			string(specJSON), string(stateJSON), every, nextPoll, types, threads, c.Pulse.Milliseconds(), now, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return httpx.New(http.StatusNotFound, "not_found", "Наблюдатель не найден")
		}
		if _, err := q.Exec(ctx, `UPDATE dot_expectations SET plan = ?, paused = 0 WHERE item_id = ?`, string(plan), id); err != nil {
			return err
		}
		_, err = q.Exec(ctx, `UPDATE dot_watch_items SET title = ?, notes = ?, expires_at = ?, updated_at = ? WHERE id = ? AND user_id = ?`,
			watcherTitle(c), clip(c.Summary(), 1000), expires, now, id, owner)
		return err
	})
	if err != nil {
		return Watcher{}, err
	}
	return s.Watcher(ctx, owner, id)
}

// StopWatcher ends a watcher: it keeps its history, and its events are no longer evaluated.
func (s *Service) StopWatcher(ctx context.Context, owner, id string) error {
	now := store.Ms(s.d.Now())
	res, err := s.d.DB.Exec(ctx, `UPDATE dot_watch_items SET status = ?, updated_at = ? WHERE id = ? AND user_id = ? AND status = ?
		AND EXISTS (SELECT 1 FROM dot_watchers WHERE item_id = dot_watch_items.id)`, StatusArchived, now, id, owner, StatusActive)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.Watcher(ctx, owner, id); err != nil {
			return err
		}
		return nil // already stopped: stopping again is fine
	}
	_, err = s.d.DB.Exec(ctx, `DELETE FROM dot_expectation_events WHERE item_id = ?`, id)
	return err
}

const watcherCols = `i.id, i.title, i.status, i.parent_id, i.expires_at, i.created_at, i.updated_at, w.spec, w.state, w.fires,
	w.origin_chat, w.origin_machine, w.next_poll_at, w.last_event_at, w.broken_at, w.broken_error, COALESCE(w.outage_at, 0)`

func scanWatcher(row interface{ Scan(...any) error }) (Watcher, error) {
	var w Watcher
	var spec, state string
	if err := row.Scan(&w.ID, &w.Title, &w.Status, &w.ParentID, &w.ExpiresAt, &w.CreatedAt, &w.UpdatedAt, &spec, &state,
		&w.Fires, &w.Origin.Chat, &w.Origin.Machine, &w.NextPollAt, &w.LastEventAt, &w.BrokenAt, &w.BrokenError, &w.OutageAt); err != nil {
		return w, err
	}
	_ = json.Unmarshal([]byte(spec), &w.Spec)
	_ = json.Unmarshal([]byte(state), &w.State)
	if w.State == nil {
		w.State = map[string]any{}
	}
	if c, err := watchspec.Compile(w.Spec, time.UnixMilli(w.CreatedAt)); err == nil {
		w.Summary = c.Summary()
	}
	return w, nil
}

// Watcher is one of a person's watchers.
func (s *Service) Watcher(ctx context.Context, owner, id string) (Watcher, error) {
	w, err := scanWatcher(s.d.DB.QueryRow(ctx, `SELECT `+watcherCols+` FROM dot_watchers w JOIN dot_watch_items i ON i.id = w.item_id
		WHERE i.id = ? AND i.user_id = ?`, id, owner))
	if errors.Is(err, sql.ErrNoRows) {
		return w, httpx.New(http.StatusNotFound, "not_found", "Наблюдатель не найден")
	}
	return w, err
}

// Watchers lists a person's watchers, the working ones first; all includes the ended.
func (s *Service) Watchers(ctx context.Context, owner string, all bool) ([]Watcher, error) {
	q := `SELECT ` + watcherCols + ` FROM dot_watchers w JOIN dot_watch_items i ON i.id = w.item_id WHERE i.user_id = ?`
	args := []any{owner}
	if !all {
		q += ` AND i.status = ?`
		args = append(args, StatusActive)
	}
	rows, err := s.d.DB.Query(ctx, q+` ORDER BY i.status = 'active' DESC, i.created_at DESC LIMIT 500`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Watcher{}
	for rows.Next() {
		w, err := scanWatcher(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// WatcherFirings is a watcher's history, newest first.
func (s *Service) WatcherFirings(ctx context.Context, owner, id string, limit int) ([]Firing, error) {
	if _, err := s.Watcher(ctx, owner, id); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.d.DB.Query(ctx, `SELECT id, key, seq, kind, outcome, reason, detail, created_at FROM dot_watcher_firings
		WHERE item_id = ? ORDER BY created_at DESC, id DESC LIMIT ?`, id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Firing{}
	for rows.Next() {
		var f Firing
		var detail string
		if err := rows.Scan(&f.ID, &f.Key, &f.Seq, &f.Kind, &f.Outcome, &f.Reason, &detail, &f.CreatedAt); err != nil {
			return nil, err
		}
		f.Detail = json.RawMessage(detail)
		out = append(out, f)
	}
	return out, rows.Err()
}

// ---- evaluation

// watcherRow is what an evaluation reads of a watcher.
type watcherRow struct {
	id, owner, parent, title string
	spec                     watchspec.Spec
	state                    map[string]any
	fires                    int
	lastDedupe               string
	origin                   WatcherOrigin
	every                    int64
	nextPoll, lastEvent      int64
	brokenAt                 int64
	outageAt                 int64
	outageTries              int
	handoffs                 int
	createdAt                int64
}

func (s *Service) loadWatcherRow(ctx context.Context, q store.Q, id string) (watcherRow, error) {
	var r watcherRow
	var spec, state string
	err := q.QueryRow(ctx, `SELECT i.id, i.user_id, i.parent_id, i.title, i.created_at, w.spec, w.state, w.fires, w.last_dedupe,
		w.origin_chat, w.origin_machine, w.every_ms, w.next_poll_at, w.last_event_at, w.broken_at, w.handoffs,
		COALESCE(w.outage_at, 0), COALESCE(w.outage_tries, 0)
		FROM dot_watchers w JOIN dot_watch_items i ON i.id = w.item_id WHERE i.id = ? AND i.status = ?`, id, StatusActive).Scan(
		&r.id, &r.owner, &r.parent, &r.title, &r.createdAt, &spec, &state, &r.fires, &r.lastDedupe, &r.origin.Chat, &r.origin.Machine,
		&r.every, &r.nextPoll, &r.lastEvent, &r.brokenAt, &r.handoffs, &r.outageAt, &r.outageTries)
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal([]byte(spec), &r.spec); err != nil {
		return r, err
	}
	_ = json.Unmarshal([]byte(state), &r.state)
	return r, nil
}

// compileStored compiles a kept spec. The deadline is checked by the evaluation, not refused here: a watcher whose
// deadline passed must still run its onExpire.
func compileStored(spec watchspec.Spec, created int64) (*watchspec.Compiled, error) {
	return watchspec.Compile(checkLegacyCaseReply(spec), time.UnixMilli(created))
}

func eventMap(e eventbus.Event) watchspec.Event {
	raw, _ := json.Marshal(e)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

// handleWatcherEvent evaluates one event of the queue of expectations for a watcher.
func (s *Service) handleWatcherEvent(ctx context.Context, w expectation, e eventbus.Event) error {
	r, err := s.loadWatcherRow(ctx, s.d.DB, w.id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if r.brokenAt > 0 && r.outageAt == 0 {
		return nil // its events wait for the fix
	}
	c, err := compileStored(r.spec, r.createdAt)
	if err != nil {
		return s.breakWatcher(ctx, r, w, e.Seq, "event", nil, &watchspec.ScriptError{Kind: "expr", Message: err.Error()})
	}
	budget, throttled, err := s.budgetFor(ctx, r.id)
	if err != nil || throttled {
		return err
	}
	content := s.watcherContent(ctx, r.owner, r.id, e)
	in := watchspec.Input{Event: eventMap(e), Content: content, State: r.state, Fires: r.fires, LastDedupe: r.lastDedupe, Now: s.d.Now()}
	if chk := c.Spec.Check; chk != nil && chk.Context > 0 {
		in.Recent = s.threadRecent(ctx, r.owner, r.id, e, chk.Context)
	}
	cctx, cancel := context.WithTimeout(ctx, watcherCallMax)
	res := watchspec.Run(cctx, c, in, budget.wrap(s.watcherDeps(r)))
	cancel()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if over, err := s.saveBudget(ctx, r, budget); err != nil || over {
		return err // the event stays queued for the next hour
	}
	if res.Outcome == watchspec.OutcomeError {
		if waits, err := s.waitOutage(ctx, r, res.Err, pollSlot{}); err != nil || waits {
			return err
		}
		return s.breakWatcher(ctx, r, w, e.Seq, "event", eventInput(e, content), res.Err)
	}
	if err := s.endOutage(ctx, r); err != nil {
		return err
	}
	return s.recordWatcher(ctx, r, c, res, "seq:"+strconv.FormatInt(e.Seq, 10), e.Seq, "event", &w, &e, content)
}

func eventInput(e eventbus.Event, content string) map[string]any {
	return map[string]any{"event": e, "content": clip(content, 4000)}
}

// recordWatcher keeps what an evaluation gave and runs its actions. The firing's key makes it happen once: a second
// replica, a repeated event or a poll of the same slot finds the key taken and only moves on.
func (s *Service) recordWatcher(ctx context.Context, r watcherRow, c *watchspec.Compiled, res watchspec.Result, key string, seq int64,
	kind string, w *expectation, e *eventbus.Event, content string) error {
	now := store.Ms(s.d.Now())
	state, _ := json.Marshal(nonNilMap(res.State))
	record := res.Outcome != watchspec.OutcomeSkip
	fires := r.fires
	dedupe := r.lastDedupe
	if res.Outcome == watchspec.OutcomeFire {
		fires++
		dedupe = res.Dedupe
	}
	inserted := false
	err := s.d.DB.Tx(ctx, func(tx store.Store) error {
		q := tx.Q()
		if record {
			detail, _ := json.Marshal(map[string]any{"actions": res.Actions, "p": res.P, "model": res.Model, "trace": res.Trace,
				"dedupe": res.Dedupe, "content": clip(content, 500)})
			ins, err := q.Exec(ctx, `INSERT INTO dot_watcher_firings (id, item_id, key, seq, kind, outcome, reason, detail, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, newID("wf"), r.id, key, seq, kind, res.Outcome,
				clip(res.Reason, 500), string(detail), now)
			if err != nil {
				return err
			}
			n, _ := ins.RowsAffected()
			inserted = n > 0
			if !inserted {
				// Already done by someone: only the queue moves on.
				return advanceExpectation(ctx, q, w, seq)
			}
		}
		lastEvent := r.lastEvent
		if kind == "event" {
			lastEvent = now
		}
		if _, err := q.Exec(ctx, `UPDATE dot_watchers SET state = ?, fires = ?, last_dedupe = ?, last_event_at = ?, updated_at = ?
			WHERE item_id = ?`, string(state), fires, dedupe, lastEvent, now, r.id); err != nil {
			return err
		}
		if err := advanceExpectation(ctx, q, w, seq); err != nil {
			return err
		}
		if res.Ends {
			status := StatusDone
			if _, err := q.Exec(ctx, `UPDATE dot_watch_items SET status = ?, updated_at = ? WHERE id = ? AND status = ?`,
				status, now, r.id, StatusActive); err != nil {
				return err
			}
			_, err := q.Exec(ctx, `DELETE FROM dot_expectation_events WHERE item_id = ?`, r.id)
			return err
		}
		return nil
	})
	if err != nil || !inserted {
		return err
	}
	if len(res.Actions) > 0 {
		s.runWatcherActions(context.WithoutCancel(ctx), r, c, res, e, content)
	}
	return nil
}

// advanceExpectation moves the queue of a watcher past an event it evaluated.
func advanceExpectation(ctx context.Context, q store.Q, w *expectation, seq int64) error {
	if w == nil || seq <= 0 {
		return nil
	}
	if _, err := q.Exec(ctx, `UPDATE dot_expectations SET last_seq = ? WHERE item_id = ? AND last_seq < ?`, seq, w.id, seq); err != nil {
		return err
	}
	_, err := q.Exec(ctx, `DELETE FROM dot_expectation_events WHERE item_id = ? AND seq <= ?`, w.id, seq)
	return err
}

// breakWatcher keeps a watcher's broken script with its input and gives it to the chat that made it. The event stays
// in the queue: the fixed watcher evaluates it again.
func (s *Service) breakWatcher(ctx context.Context, r watcherRow, w expectation, seq int64, kind string, input any, scriptErr *watchspec.ScriptError) error {
	now := store.Ms(s.d.Now())
	msg := scriptErr.Error()
	detail, _ := json.Marshal(map[string]any{"error": scriptErr, "input": input})
	key := "broken:" + strconv.FormatInt(now, 10)
	_, err := s.d.DB.Exec(ctx, `UPDATE dot_watchers SET broken_at = ?, broken_error = ?, outage_at = 0, outage_tries = 0, updated_at = ?
		WHERE item_id = ? AND (broken_at = 0 OR outage_at > 0)`,
		now, clip(msg, 1000), now, r.id)
	if err != nil {
		return err
	}
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO dot_watcher_firings (id, item_id, key, seq, kind, outcome, reason, detail, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, newID("wf"), r.id, key, seq, kind, watchspec.OutcomeError,
		clip(msg, 500), clip(string(detail), 16000), now); err != nil {
		return err
	}
	s.handoffBroken(context.WithoutCancel(ctx), r, msg, detail)
	return nil
}

// ---- polls and expiry

// pollWatchers runs the polls that are due. Each poll claims its slot first (next_poll_at moves on in one statement),
// so two replicas never run the same poll, and a crash only loses one period.
func (s *Service) pollWatchers(ctx context.Context) error {
	if s.d.Bus == nil {
		return nil
	}
	now := store.Ms(s.d.Now())
	rows, err := s.d.DB.Query(ctx, `SELECT w.item_id, w.next_poll_at FROM dot_watchers w JOIN dot_watch_items i ON i.id = w.item_id
		WHERE i.status = ? AND w.every_ms > 0 AND w.next_poll_at > 0 AND w.next_poll_at <= ? AND (w.broken_at = 0 OR w.outage_at > 0) AND w.throttled_until <= ?
		AND (i.expires_at = 0 OR i.expires_at > ?)
		AND (i.parent_id='' OR NOT EXISTS (SELECT 1 FROM dot_settings d WHERE d.user_id = i.user_id AND d.paused = 1))
		ORDER BY w.next_poll_at LIMIT ?`, StatusActive, now, now, now, watcherPollBatch)
	if err != nil {
		return err
	}
	type due struct {
		id   string
		slot int64
	}
	var work []due
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.id, &d.slot); err != nil {
			rows.Close()
			return err
		}
		work = append(work, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, d := range work {
		if err := s.pollWatcher(ctx, d.id, d.slot); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.d.Log.Warn("dot watcher poll failed", "watcher", d.id, "error", err)
		}
	}
	return nil
}

func (s *Service) pollWatcher(ctx context.Context, id string, slot int64) error {
	r, err := s.loadWatcherRow(ctx, s.d.DB, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !s.explicitEnabled(ctx, r.owner) || r.parent != "" && !s.isEnabledForUser(ctx, r.owner) {
		return nil
	}
	now := store.Ms(s.d.Now())
	next := max(slot, now-r.every) + r.every
	res, err := s.d.DB.Exec(ctx, `UPDATE dot_watchers SET next_poll_at = ? WHERE item_id = ? AND next_poll_at = ?`, next, id, slot)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil // another replica took this slot
	}
	c, err := compileStored(r.spec, r.createdAt)
	if err != nil {
		return s.breakWatcher(ctx, r, expectation{id: id}, 0, "poll", nil, &watchspec.ScriptError{Kind: "expr", Message: err.Error()})
	}
	if c.Spec.Poll != nil && c.Spec.Poll.OnlyIfQuiet && r.lastEvent > 0 && now-r.lastEvent < r.every {
		return nil // an event came this period: no fallback needed
	}
	budget, throttled, err := s.budgetFor(ctx, r.id)
	if err != nil || throttled {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, watcherCallMax)
	out := watchspec.Run(cctx, c, watchspec.Input{State: r.state, Fires: r.fires, LastDedupe: r.lastDedupe, Now: s.d.Now()}, budget.wrap(s.watcherDeps(r)))
	cancel()
	if over, err := s.saveBudget(ctx, r, budget); err != nil || over {
		return err // this slot is skipped
	}
	if out.Outcome == watchspec.OutcomeError {
		if waits, err := s.waitOutage(ctx, r, out.Err, pollSlot{at: slot, next: next}); err != nil || waits {
			return err
		}
		return s.breakWatcher(ctx, r, expectation{id: id}, 0, "poll", map[string]any{"poll": true, "state": r.state}, out.Err)
	}
	if err := s.endOutage(ctx, r); err != nil {
		return err
	}
	return s.recordWatcher(ctx, r, c, out, "poll:"+strconv.FormatInt(slot, 10), 0, "poll", nil, nil, "")
}

// expireWatchers ends the watchers whose deadline came and runs their onExpire, before the general sweep of
// expectations marks them done.
func (s *Service) expireWatchers(ctx context.Context) error {
	now := store.Ms(s.d.Now())
	rows, err := s.d.DB.Query(ctx, `SELECT w.item_id FROM dot_watchers w JOIN dot_watch_items i ON i.id = w.item_id
		WHERE i.status = ? AND i.expires_at > 0 AND i.expires_at <= ? LIMIT 50`, StatusActive, now)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		r, err := s.loadWatcherRow(ctx, s.d.DB, id)
		if err != nil {
			continue
		}
		c, err := compileStored(r.spec, r.createdAt)
		if err != nil {
			s.noted(s.d.DB.Exec(ctx, `UPDATE dot_watch_items SET status = ?, updated_at = ? WHERE id = ?`, StatusDone, now, id))
			continue
		}
		out := watchspec.Run(ctx, c, watchspec.Input{State: r.state, Fires: r.fires, Now: s.d.Now()}, watchspec.Deps{})
		if out.Outcome != watchspec.OutcomeExpired {
			out = watchspec.Result{Outcome: watchspec.OutcomeExpired, Ends: true, Reason: "срок вышел", State: r.state}
		}
		if err := s.recordWatcher(ctx, r, c, out, "expired", 0, "expiry", nil, nil, ""); err != nil {
			return err
		}
	}
	return nil
}

// ---- reaching outside

// watcherDeps are the connection reads and the model checks of a watcher, through the hub: reads only of the
// connections its steps name, read-only tools and GETs, keys kept in the hub.
func (s *Service) watcherDeps(r watcherRow) watchspec.Deps {
	d := watchspec.Deps{Check: s.watcherChecker(r)}
	if s.d.Sources != nil {
		c, err := compileStored(r.spec, r.createdAt)
		if err == nil {
			broker := s.d.Sources.WatchBroker(r.owner, r.id, watcherConnections(c))
			d.Call = brokerCaller(broker)
		}
	}
	if s.d.WatcherCall != nil {
		d.Call = s.d.WatcherCall
	}
	if s.d.WatcherCheck != nil {
		d.Check = s.d.WatcherCheck
	}
	return d
}
