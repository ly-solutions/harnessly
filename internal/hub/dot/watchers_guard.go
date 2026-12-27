package dot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/textcut"
	"github.com/ly-solutions/harnessly/internal/watchspec"
)

// The guards of watchers (the roast of 06.12, section C): what keeps a watcher cheap and a mistake bounded.
//
//   - Keys first, in SQL: the exact types and threads of a watcher are columns, and an event of another chat never
//     reaches its script (ingestExpectations).
//   - A queue ceiling per watcher (the dropped are counted), and an hourly budget of connection calls, model checks and
//     agent wakeups: past it the watcher waits for the next hour and the person is told once.
//   - Limits per person: active watchers, new ones a day; a chain «watcher → agent → chat → watcher» at most
//     maxWatcherDepth deep; agent wakeups of all watchers of a person per hour; events Metis caused itself
//     (facts.sent_by=metis) do not wake watchers unless a watcher asks for them by that fact.
//   - A pulse: a watcher that hears nothing for longer than its pulse says so once; a throttled or broken one too.
//   - One evaluator: Dot runs under the hub's leader lease (api.go, h.lead.Lead("dot")); within it, watchers are
//     evaluated by a bounded pool, so a slow model check of one does not hold the others.
//   - A journal of effects: a draft, a task, a note, an agent's wakeup happen once per case, action and event.
const (
	maxWatcherQueue        = 200
	maxWatcherCreatesDay   = 50
	maxWatcherDepth        = 3
	watcherCallsPerHour    = 60
	watcherChecksPerHour   = 120
	watcherAgentsPerHour   = 6
	ownerWatcherAgentsHour = 20
	watcherPool            = 4
	watcherDepthWindow     = time.Hour
)

// errWatcherBudget stops an evaluation that went past its hour's budget; the event stays queued.
var errWatcherBudget = errors.New("the watcher's budget of this hour is spent")

// exactList is ",a,b," of a selector's list when every item is exact; "" when it is empty or has a mask.
func exactList(items []string) string {
	if len(items) == 0 {
		return ""
	}
	for _, it := range items {
		if it == "" || strings.ContainsAny(it, "*|,") {
			return ""
		}
	}
	return "," + strings.Join(items, ",") + ","
}

func listenLists(c *watchspec.Compiled) (types, threads string) {
	if l := c.Spec.Listen; l != nil {
		return exactList(l.Types), exactList(l.Threads)
	}
	return "", ""
}

// selfCaused says an event is Metis's own doing, which wakes a watcher only when it asks for it.
func selfCaused(e eventbus.Event, l *watchspec.Select) bool {
	if e.Facts["sent_by"] != "metis" && e.Facts["caused_by"] != "metis" {
		return false
	}
	if l != nil {
		if _, ok := l.Facts["sent_by"]; ok {
			return false
		}
		if _, ok := l.Facts["caused_by"]; ok {
			return false
		}
	}
	return true
}

// checkWatcherLimits refuses a new watcher past the person's limits, and gives its depth in a chain.
func (s *Service) checkWatcherLimits(ctx context.Context, owner string, origin WatcherOrigin) (int, error) {
	now := s.d.Now()
	var made int
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_watchers w JOIN dot_watch_items i ON i.id = w.item_id
		WHERE i.user_id = ? AND w.created_at > ?`, owner, store.Ms(now.Add(-24*time.Hour))).Scan(&made); err != nil {
		return 0, err
	}
	if made >= maxWatcherCreatesDay {
		return 0, httpx.New(http.StatusTooManyRequests, "too_many", fmt.Sprintf("За сутки создано %d наблюдателей — это предел; "+
			"измените существующий (harnessly dot watch update)", made))
	}
	if origin.Chat == "" {
		return 0, nil
	}
	var depth int
	if err := s.d.DB.QueryRow(ctx, `SELECT COALESCE(MAX(w.depth) + 1, 0) FROM dot_watchers w JOIN dot_watch_items i ON i.id = w.item_id
		WHERE i.user_id = ? AND w.agent_chat = ? AND w.agent_at > ?`, owner, origin.Chat, store.Ms(now.Add(-watcherDepthWindow))).Scan(&depth); err != nil {
		return 0, err
	}
	if depth > maxWatcherDepth {
		return 0, httpx.New(http.StatusTooManyRequests, "too_deep", fmt.Sprintf("Этот чат разбудил наблюдатель, и цепочка "+
			"«наблюдатель → агент → наблюдатель» уже %d в глубину: новый наблюдатель отсюда не создаётся", depth))
	}
	return depth, nil
}

// ---- the hour's budget

type watcherBudget struct {
	mu                   sync.Mutex
	calls, checks        int
	over                 bool
	callsMax, checksMax  int
	windowStart, started int64
}

// budgetFor reads a watcher's budget of the current hour; throttled says it must wait.
func (s *Service) budgetFor(ctx context.Context, id string) (*watcherBudget, bool, error) {
	now := store.Ms(s.d.Now())
	var at, throttled int64
	var calls, checks int
	if err := s.d.DB.QueryRow(ctx, `SELECT budget_at, calls, checks, throttled_until FROM dot_watchers WHERE item_id = ?`, id).
		Scan(&at, &calls, &checks, &throttled); err != nil {
		return nil, false, err
	}
	if throttled > now {
		return nil, true, nil
	}
	hour := now - now%int64(time.Hour/time.Millisecond)
	if at != hour {
		at, calls, checks = hour, 0, 0
	}
	return &watcherBudget{calls: calls, checks: checks, callsMax: watcherCallsPerHour, checksMax: watcherChecksPerHour,
		windowStart: at, started: now}, false, nil
}

func (b *watcherBudget) wrap(d watchspec.Deps) watchspec.Deps {
	if call := d.Call; call != nil {
		d.Call = func(ctx context.Context, c watchspec.Call) (any, error) {
			b.mu.Lock()
			if b.calls >= b.callsMax {
				b.over = true
				b.mu.Unlock()
				return nil, errWatcherBudget
			}
			b.calls++
			b.mu.Unlock()
			return call(ctx, c)
		}
	}
	if check := d.Check; check != nil {
		d.Check = func(ctx context.Context, model, question, text string) (float64, error) {
			b.mu.Lock()
			if b.checks >= b.checksMax {
				b.over = true
				b.mu.Unlock()
				return 0, errWatcherBudget
			}
			b.checks++
			b.mu.Unlock()
			return check(ctx, model, question, text)
		}
	}
	return d
}

// saveBudget keeps what an evaluation spent; a spent budget throttles the watcher to the next hour and says so once.
func (s *Service) saveBudget(ctx context.Context, r watcherRow, b *watcherBudget) (throttled bool, err error) {
	if b == nil {
		return false, nil
	}
	until := int64(0)
	if b.over {
		until = b.windowStart + int64(time.Hour/time.Millisecond)
	}
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_watchers SET budget_at = ?, calls = ?, checks = ?, throttled_until = ? WHERE item_id = ?`,
		b.windowStart, b.calls, b.checks, until, r.id); err != nil {
		return false, err
	}
	if b.over {
		s.tellWatcher(ctx, r, "throttled:"+fmt.Sprint(b.windowStart), fmt.Sprintf("Наблюдатель «%s» за час исчерпал бюджет "+
			"(%d вызовов подключений, %d проверок моделью) и ждёт следующего часа; события не теряются. Если это не ошибка "+
			"скрипта — сузьте ключи или реже опрашивайте.", clip(r.title, 100), b.calls, b.checks))
	}
	return b.over, nil
}

// tellWatcher says something about a watcher once per key: to the chat that made it, else in the feed.
func (s *Service) tellWatcher(ctx context.Context, r watcherRow, key, text string) {
	first, err := s.effectOnce(ctx, r.owner, "tell|"+r.id+"|"+key, r.id)
	if err != nil {
		s.d.Log.Warn("dot watcher: an effect not recorded", "watcher", r.id, "error", err)
	}
	if !first {
		return
	}
	if r.origin.Chat != "" && r.origin.Machine != "" && s.deliverToChat(ctx, r, text) == nil {
		return
	}
	s.noted(s.AppendMessage(ctx, Message{UserID: r.owner, Role: RoleDot, SourceKind: SourceOwn, Body: text, WatchItemID: r.id,
		Importance: 2, ImportanceWhy: "состояние наблюдателя"}))
}

// ---- the journal of effects

// shortKey is an effect's key as it is kept: a long one by its start and its hash.
func shortKey(key string) string {
	if len(key) <= 200 {
		return key
	}
	sum := sha256.Sum256([]byte(key))
	return textcut.Bytes(key, 120) + "#" + hex.EncodeToString(sum[:12])
}

// effectOnce records an effect by its key and says whether it is the first time.
func (s *Service) effectOnce(ctx context.Context, owner, key, item string) (bool, error) {
	key = shortKey(key)
	res, err := s.d.DB.Exec(ctx, `INSERT INTO dot_watcher_effects (user_id, key, item_id, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT DO NOTHING`, owner, key, item, store.Ms(s.d.Now()))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// effectKey is the key of an action's effect: its case (or the watcher), the action and the event it answers.
func effectKey(r watcherRow, a watchspec.Action, text string, res watchspec.Result, e *eventbus.Event) string {
	target := r.id
	if r.parent != "" {
		target = r.parent
	}
	var on string
	switch {
	case e != nil && e.ID != "":
		on = "e:" + e.ID
	case e != nil:
		on = fmt.Sprintf("s:%d", e.Seq)
	case res.Dedupe != "":
		on = "d:" + res.Dedupe
	default:
		return ""
	}
	sum := sha256.Sum256([]byte(a.Kind + "\x00" + a.To + "\x00" + text))
	return a.Kind + "|" + target + "|" + on + "|" + hex.EncodeToString(sum[:8])
}

// agentAllowed bounds the agent wakeups of a watcher and of all of a person's watchers in the last hour.
func (s *Service) agentAllowed(ctx context.Context, r watcherRow) (bool, error) {
	since := store.Ms(s.d.Now().Add(-time.Hour))
	var mine, all int
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_watcher_effects WHERE user_id = ? AND item_id = ? AND key LIKE 'agent|%'
		AND created_at > ?`, r.owner, r.id, since).Scan(&mine); err != nil {
		return false, err
	}
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_watcher_effects WHERE user_id = ? AND key LIKE 'agent|%' AND created_at > ?`,
		r.owner, since).Scan(&all); err != nil {
		return false, err
	}
	return mine < watcherAgentsPerHour && all < ownerWatcherAgentsHour, nil
}

// ---- the pulse

// pulseWatchers tells, once per silence, about the watchers that heard nothing for longer than their pulse.
func (s *Service) pulseWatchers(ctx context.Context) error {
	now := store.Ms(s.d.Now())
	rows, err := s.d.DB.Query(ctx, `SELECT w.item_id FROM dot_watchers w JOIN dot_watch_items i ON i.id = w.item_id
		WHERE i.status = ? AND w.pulse_ms > 0 AND (w.broken_at = 0 OR w.outage_at > 0)
		AND CASE WHEN w.last_event_at > w.created_at THEN w.last_event_at ELSE w.created_at END + w.pulse_ms < ?
		AND w.pulse_told_at < CASE WHEN w.last_event_at > w.created_at THEN w.last_event_at ELSE w.created_at END
		LIMIT 20`, StatusActive, now)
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
		if _, err := s.d.DB.Exec(ctx, `UPDATE dot_watchers SET pulse_told_at = ? WHERE item_id = ?`, now, id); err != nil {
			return err
		}
		since := max(r.lastEvent, r.createdAt)
		s.tellWatcher(ctx, r, fmt.Sprintf("pulse:%d", since), fmt.Sprintf("Наблюдатель «%s» молчит с %s: ни одного события по его "+
			"ключам. Проверьте, жив ли источник и верны ли ключи: harnessly dot watch show %s.", clip(r.title, 100),
			time.UnixMilli(since).In(watchspec.Moscow).Format("02.01 15:04"), id))
	}
	return nil
}

// ---- the pool

// runWatcherPool evaluates watchers' queued events at most watcherPool at a time: one event per watcher per pass, so
// two goroutines never hold the same watcher.
func runWatcherPool(ctx context.Context, jobs []func(context.Context) error) error {
	if len(jobs) == 0 {
		return nil
	}
	sem := make(chan struct{}, watcherPool)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var first error
	for _, job := range jobs {
		if ctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(job func(context.Context) error) {
			defer func() { <-sem; wg.Done() }()
			if err := job(ctx); err != nil {
				mu.Lock()
				if first == nil {
					first = err
				}
				mu.Unlock()
			}
		}(job)
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return first
}

// likeEscape makes a value literal in a LIKE pattern (no wildcards of its own). Keys never hold a comma (exactList).
func likeEscape(v string) string {
	return strings.NewReplacer("%", "", "_", "", ",", "").Replace(v)
}
