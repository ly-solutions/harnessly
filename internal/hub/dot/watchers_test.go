package dot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/routinetools"
	"github.com/ly-solutions/harnessly/internal/watchspec"
)

// The watchers of the bus: every branch of the hub's engine — keys in SQL, events, polls, expiry, a broken
// script handed to its chat and replayed after the fix, idempotence, budgets, limits, the pulse, the journal of effects.

type watcherRig struct {
	t         *testing.T
	s         *Service
	now       *time.Time
	ctx       context.Context
	mu        sync.Mutex
	clock     sync.Mutex // guards *now: the hub's async dispatch reads the time while a test moves it
	calls     []watchspec.Call
	callErr   error
	callOut   any
	checks    []string
	p         map[string]float64
	delivered []string
}

func newWatcherRig(t *testing.T) *watcherRig {
	t.Helper()
	s, _, now, _ := setupDot(t)
	s.d.Bus = eventbus.New(s.d.DB, s.d.Log, s.d.Now)
	r := &watcherRig{t: t, s: s, now: now, ctx: context.Background(), p: map[string]float64{}}
	s.d.Now = func() time.Time {
		r.clock.Lock()
		defer r.clock.Unlock()
		return *now
	}
	s.d.WatcherCall = func(_ context.Context, c watchspec.Call) (any, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.calls = append(r.calls, c)
		return r.callOut, r.callErr
	}
	s.d.WatcherCheck = func(_ context.Context, model, _, _ string) (float64, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.checks = append(r.checks, model)
		return r.p[model], nil
	}
	s.d.DeliverToChat = func(_ context.Context, _, machine, chat, text string) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.delivered = append(r.delivered, machine+"/"+chat+": "+text)
		return nil
	}
	return r
}

func (r *watcherRig) spec(raw string) watchspec.Spec {
	r.t.Helper()
	var s watchspec.Spec
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		r.t.Fatal(err)
	}
	return s
}

func (r *watcherRig) create(raw string, origin WatcherOrigin, parent string) Watcher {
	r.t.Helper()
	w, err := r.s.CreateWatcher(r.ctx, "u1", r.spec(raw), origin, parent)
	if err != nil {
		r.t.Fatal(err)
	}
	return w
}

// event journals an event and offers it to the watchers, as the bus consumer does.
func (r *watcherRig) event(e eventbus.Event) eventbus.Event {
	r.t.Helper()
	r.advance(time.Second)
	if e.Owner == "" {
		e.Owner = "u1"
	}
	if e.Source == "" {
		e.Source = "telegram-account"
	}
	if e.Type == "" {
		e.Type = "chat.message"
	}
	if len(e.Via) == 0 {
		e.Via = []string{eventbus.ViaConnector}
	}
	if e.Ext == "" {
		e.Ext = fmt.Sprintf("x%d", r.s.d.Now().UnixNano())
	}
	out, _, err := r.s.d.Bus.Append(r.ctx, e)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := r.s.ingestExpectations(r.ctx, out); err != nil {
		r.t.Fatal(err)
	}
	return out
}

func (r *watcherRig) evaluate() {
	r.t.Helper()
	if err := r.s.evaluateQueuedExpectations(r.ctx); err != nil {
		r.t.Fatal(err)
	}
}

func (r *watcherRig) count(query string, args ...any) int {
	r.t.Helper()
	var n int
	if err := r.s.d.DB.QueryRow(r.ctx, query, args...).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

func (r *watcherRig) firings(id, outcome string) int {
	return r.count(`SELECT COUNT(*) FROM dot_watcher_firings WHERE item_id = ? AND outcome = ?`, id, outcome)
}

func (r *watcherRig) messages(substr string) int {
	r.t.Helper()
	msgs, err := r.s.ListMessages(r.ctx, "u1", 200)
	if err != nil {
		r.t.Fatal(err)
	}
	n := 0
	for _, m := range msgs {
		if strings.Contains(m.Body, substr) {
			n++
		}
	}
	return n
}

func msgEvent(thread string, facts map[string]string) eventbus.Event {
	return eventbus.Event{Thread: thread, Actor: "Рома", Facts: facts}
}

const yesSpec = `{"title": "Да в чате", "listen": {"types": ["chat.message"], "threads": ["tg:1"]},
  "when": "facts.text contains \"да\"", "actions": [{"kind": "notify", "text": "ответили: {{facts.text}}"}], "until": {"fires": 1, "at": "2099-01-01"}}`

func TestWatcherFiresOnceAndEnds(t *testing.T) {
	r := newWatcherRig(t)
	w := r.create(yesSpec, WatcherOrigin{}, "")
	r.event(msgEvent("tg:1", map[string]string{"text": "нет"}))
	r.evaluate()
	if r.firings(w.ID, watchspec.OutcomeFire) != 0 || r.messages("ответили") != 0 {
		t.Fatal("fired on a non-match")
	}
	e := r.event(msgEvent("tg:1", map[string]string{"text": "да, беру"}))
	r.event(msgEvent("tg:1", map[string]string{"text": "да ещё раз"}))
	r.evaluate()
	r.evaluate()
	if r.firings(w.ID, watchspec.OutcomeFire) != 1 || r.messages("ответили: да, беру") != 1 || r.messages("ещё раз") != 0 {
		t.Fatalf("firings %d", r.firings(w.ID, watchspec.OutcomeFire))
	}
	got, err := r.s.Watcher(r.ctx, "u1", w.ID)
	if err != nil || got.Status != StatusDone {
		t.Fatalf("status %+v %v", got, err)
	}
	// The same event offered again (a replay of the bus) changes nothing.
	_ = r.s.ingestExpectations(r.ctx, e)
	r.evaluate()
	if r.messages("ответили") != 1 {
		t.Fatal("a replayed event fired again")
	}
}

func TestWatcherKeysDropOtherEventsInSQL(t *testing.T) {
	r := newWatcherRig(t)
	w := r.create(yesSpec, WatcherOrigin{}, "")
	var exact, other struct{ types, threads string }
	_ = r.s.d.DB.QueryRow(r.ctx, `SELECT listen_types, listen_threads FROM dot_watchers WHERE item_id = ?`, w.ID).Scan(&exact.types, &exact.threads)
	if exact.types != ",chat.message," || exact.threads != ",tg:1," {
		t.Fatalf("columns %+v", exact)
	}
	_ = other
	r.event(msgEvent("tg:2", map[string]string{"text": "да"}))
	r.event(eventbus.Event{Type: "chat.reaction", Thread: "tg:1", Facts: map[string]string{"text": "да"}})
	// A thread with a LIKE wildcard of its own must not pass either.
	r.event(msgEvent("tg:%", map[string]string{"text": "да"}))
	if n := r.count(`SELECT COUNT(*) FROM dot_expectation_events WHERE item_id = ?`, w.ID); n != 0 {
		t.Fatalf("queued %d events of other keys", n)
	}
	// A mask keeps the column empty, and the Go selector decides.
	m := r.create(`{"title": "Любой tg", "listen": {"types": ["chat.message"], "threads": ["tg:*"]}, "when": "true",
		"actions": [{"kind": "notify", "text": "x"}], "until": {"forever": true, "at": "2099-01-01"}}`, WatcherOrigin{}, "")
	r.event(msgEvent("tg:9", nil))
	r.event(msgEvent("mail:9", nil))
	if n := r.count(`SELECT COUNT(*) FROM dot_expectation_events WHERE item_id = ?`, m.ID); n != 1 {
		t.Fatalf("mask queued %d", n)
	}
}

func TestWatcherIgnoresMetisOwnEvents(t *testing.T) {
	r := newWatcherRig(t)
	w := r.create(yesSpec, WatcherOrigin{}, "")
	r.event(msgEvent("tg:1", map[string]string{"text": "да", "sent_by": "metis"}))
	if n := r.count(`SELECT COUNT(*) FROM dot_expectation_events WHERE item_id = ?`, w.ID); n != 0 {
		t.Fatal("Metis's own message woke a watcher")
	}
	asks := r.create(`{"title": "Мои отправки", "listen": {"types": ["chat.message"], "facts": {"sent_by": "metis"}}, "when": "true",
		"actions": [{"kind": "notify", "text": "отправлено"}], "until": {"fires": 1, "at": "2099-01-01"}}`, WatcherOrigin{}, "")
	r.event(msgEvent("tg:1", map[string]string{"text": "x", "sent_by": "metis"}))
	if n := r.count(`SELECT COUNT(*) FROM dot_expectation_events WHERE item_id = ?`, asks.ID); n != 1 {
		t.Fatal("a watcher that asks for Metis's events did not get them")
	}
}

const callSpec = `{"title": "Статус задачи", "listen": {"types": ["issue.updated"], "sources": ["mcp:youtrack"]},
  "steps": [{"id": "issue", "call": {"connection": "c-yt", "tool": "get_issue", "args": {"id": "{{ext}}"}}}],
  "when": "steps.issue.state == \"Done\"", "actions": [{"kind": "notify", "text": "{{ext}} готова"}], "until": {"fires": 1, "at": "2099-01-01"}}`

func TestWatcherBrokenGoesToItsChatAndReplaysAfterFix(t *testing.T) {
	r := newWatcherRig(t)
	w := r.create(callSpec, WatcherOrigin{Chat: "tab-1", Machine: "m1"}, "")
	r.callErr = errors.New("tool get_issue: unknown argument id")
	r.event(eventbus.Event{Type: "issue.updated", Source: "mcp:youtrack", Ext: "HRN-1"})
	r.evaluate()
	got, _ := r.s.Watcher(r.ctx, "u1", w.ID)
	if got.BrokenAt == 0 || r.firings(w.ID, watchspec.OutcomeError) != 1 {
		t.Fatalf("not broken: %+v", got)
	}
	if len(r.delivered) != 1 || !strings.HasPrefix(r.delivered[0], "m1/tab-1: ") || !strings.Contains(r.delivered[0], "unknown argument id") ||
		!strings.Contains(r.delivered[0], "HRN-1") || !strings.Contains(r.delivered[0], "harnessly dot watch update") {
		t.Fatalf("handoff %q", r.delivered)
	}
	// While broken, its events wait and nothing else is handed.
	r.event(eventbus.Event{Type: "issue.updated", Source: "mcp:youtrack", Ext: "HRN-2"})
	r.evaluate()
	if len(r.delivered) != 1 || r.count(`SELECT COUNT(*) FROM dot_expectation_events WHERE item_id = ?`, w.ID) != 2 {
		t.Fatalf("broken watcher went on: %d handoffs", len(r.delivered))
	}
	// The chat fixes it: the waiting events are evaluated by the new version.
	r.callErr, r.callOut = nil, map[string]any{"structuredContent": map[string]any{"state": "Done"}}
	fixed := strings.Replace(callSpec, `"id": "{{ext}}"`, `"issueId": "{{ext}}"`, 1)
	if _, err := r.s.UpdateWatcher(r.ctx, "u1", w.ID, r.spec(fixed)); err != nil {
		t.Fatal(err)
	}
	r.evaluate()
	if r.messages("HRN-1 готова") != 1 {
		t.Fatal("the event that broke it was not replayed by the fix")
	}
	if last := r.calls[len(r.calls)-1]; last.Args["issueId"] != "HRN-1" {
		t.Fatalf("call %+v", last)
	}
}

func TestWatcherBrokenWithoutChatGoesToHiddenRunner(t *testing.T) {
	r := newWatcherRig(t)
	w := r.create(callSpec, WatcherOrigin{}, "")
	r.callErr = errors.New("boom")
	r.event(eventbus.Event{Type: "issue.updated", Source: "mcp:youtrack", Ext: "HRN-1"})
	r.evaluate()
	if n := r.count(`SELECT COUNT(*) FROM dot_worker_runs WHERE trigger_kind = ?`, triggerWatcherFix); n != 1 {
		t.Fatalf("fix runs %d", n)
	}
	if r.messages("boom") != 0 {
		t.Fatal("a technical error went to the person")
	}
	_ = w
}

const pollSpec = `{"title": "Опрос", "poll": {"every": "10m"},
  "steps": [{"id": "n", "call": {"connection": "c-ph", "tool": "count"}}],
  "when": "num(steps.n.count) > 5", "dedupe": "steps.n.count", "actions": [{"kind": "notify", "text": "ошибок {{steps.n.count}}"}],
  "until": {"forever": true, "at": "2099-01-01"}}`

func TestWatcherPollRunsEachSlotOnce(t *testing.T) {
	r := newWatcherRig(t)
	r.callOut = map[string]any{"count": 7}
	w := r.create(pollSpec, WatcherOrigin{}, "")
	for range 3 {
		if err := r.s.pollWatchers(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.calls) != 1 || r.messages("ошибок 7") != 1 {
		h, _ := r.s.WatcherFirings(r.ctx, "u1", w.ID, 10)
		t.Fatalf("calls %d firings %+v", len(r.calls), h)
	}
	// Next slot, the same count: dedupe keeps quiet; a new count fires.
	r.advance(10 * time.Minute)
	_ = r.s.pollWatchers(r.ctx)
	r.callOut = map[string]any{"count": 9}
	r.advance(10 * time.Minute)
	_ = r.s.pollWatchers(r.ctx)
	if len(r.calls) != 3 || r.messages("ошибок 7") != 1 || r.messages("ошибок 9") != 1 {
		t.Fatalf("calls %d", len(r.calls))
	}
	_ = w
}

func TestWatcherExpiryRunsOnExpireOnce(t *testing.T) {
	r := newWatcherRig(t)
	deadline := r.now.Add(time.Hour).UnixMilli()
	w := r.create(fmt.Sprintf(`{"title": "Ответ", "listen": {"types": ["chat.message"], "threads": ["tg:1"]}, "when": "true",
		"actions": [{"kind": "notify", "text": "ответ"}],
		"until": {"fires": 1, "at": "%d", "onExpire": [{"kind": "notify", "text": "так и не ответили"}]}}`, deadline), WatcherOrigin{}, "")
	r.advance(2 * time.Hour)
	for range 2 {
		if err := r.s.expireWatchers(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	if r.messages("так и не ответили") != 1 {
		t.Fatal("onExpire not once")
	}
	got, _ := r.s.Watcher(r.ctx, "u1", w.ID)
	if got.Status != StatusDone {
		t.Fatalf("status %s", got.Status)
	}
}

func TestWatcherSameEventTwiceIsOneFiring(t *testing.T) {
	r := newWatcherRig(t)
	w := r.create(strings.Replace(yesSpec, `"fires": 1`, `"forever": true`, 1), WatcherOrigin{}, "")
	e := r.event(msgEvent("tg:1", map[string]string{"text": "да"}))
	x, err := scanExpectation(r.s.d.DB.QueryRow(r.ctx, `SELECT `+watchSelect+watchJoin+` WHERE i.id = ?`, w.ID))
	if err != nil {
		t.Fatal(err)
	}
	// Two evaluators with the same stale view (a second replica, a retry after a crash): the firing's key wins once.
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); _ = r.s.handleWatcherEvent(r.ctx, x, e) }()
	}
	wg.Wait()
	if r.firings(w.ID, watchspec.OutcomeFire) != 1 || r.messages("ответили") != 1 {
		t.Fatalf("firings %d, messages %d", r.firings(w.ID, watchspec.OutcomeFire), r.messages("ответили"))
	}
}

func TestWatcherQueueCeilingCountsDropped(t *testing.T) {
	r := newWatcherRig(t)
	w := r.create(yesSpec, WatcherOrigin{}, "")
	if _, err := r.s.d.DB.Exec(r.ctx, `UPDATE dot_watchers SET broken_at = 1 WHERE item_id = ?`, w.ID); err != nil {
		t.Fatal(err)
	}
	for i := range maxWatcherQueue + 5 {
		r.event(msgEvent("tg:1", map[string]string{"text": fmt.Sprint(i)}))
	}
	if q := r.count(`SELECT COUNT(*) FROM dot_expectation_events WHERE item_id = ?`, w.ID); q != maxWatcherQueue {
		t.Fatalf("queue %d", q)
	}
	if d := r.count(`SELECT dropped FROM dot_watchers WHERE item_id = ?`, w.ID); d != 5 {
		t.Fatalf("dropped %d", d)
	}
}

func TestWatcherBudgetThrottlesAndKeepsEvents(t *testing.T) {
	r := newWatcherRig(t)
	r.callOut = map[string]any{"state": "Open"}
	w := r.create(strings.Replace(callSpec, `"fires": 1`, `"forever": true`, 1), WatcherOrigin{}, "")
	hour := r.now.UnixMilli() - r.now.UnixMilli()%int64(time.Hour/time.Millisecond)
	if _, err := r.s.d.DB.Exec(r.ctx, `UPDATE dot_watchers SET budget_at = ?, calls = ? WHERE item_id = ?`, hour, watcherCallsPerHour-1, w.ID); err != nil {
		t.Fatal(err)
	}
	r.event(eventbus.Event{Type: "issue.updated", Source: "mcp:youtrack", Ext: "A-1"})
	r.event(eventbus.Event{Type: "issue.updated", Source: "mcp:youtrack", Ext: "A-2"})
	r.evaluate()
	r.evaluate()
	r.evaluate()
	if len(r.calls) != 1 {
		t.Fatalf("calls past the budget: %d", len(r.calls))
	}
	if q := r.count(`SELECT COUNT(*) FROM dot_expectation_events WHERE item_id = ?`, w.ID); q != 1 {
		t.Fatalf("the throttled event was lost: queue %d", q)
	}
	if r.messages("исчерпал бюджет") != 1 || r.firings(w.ID, watchspec.OutcomeError) != 0 {
		t.Fatal("throttle not told once, or taken for a broken script")
	}
	// The next hour it goes on.
	r.advance(time.Hour)
	r.evaluate()
	if len(r.calls) != 2 || r.count(`SELECT COUNT(*) FROM dot_expectation_events WHERE item_id = ?`, w.ID) != 0 {
		t.Fatalf("after the hour: calls %d", len(r.calls))
	}
}

func TestWatcherEffectsHappenOncePerCase(t *testing.T) {
	r := newWatcherRig(t)
	parent, err := r.s.CreateWatchItem(r.ctx, "u1", WatchItem{Kind: KindCase, Title: "Бронь зала"})
	if err != nil {
		t.Fatal(err)
	}
	spec := `{"title": "Четыре голоса", "listen": {"types": ["chat.poll"], "threads": ["tg:1"]}, "when": "num(facts.poll_total) >= 4",
		"actions": [{"kind": "draft", "to": "tg:777", "text": "Бронирую зал на субботу"}], "until": {"forever": true, "at": "2099-01-01"}}`
	a := r.create(spec, WatcherOrigin{}, parent.ID)
	b := r.create(spec, WatcherOrigin{}, parent.ID)
	r.event(eventbus.Event{Type: "chat.poll", Thread: "tg:1", Facts: map[string]string{"poll_total": "4"}})
	r.evaluate()
	if r.firings(a.ID, watchspec.OutcomeFire) != 1 || r.firings(b.ID, watchspec.OutcomeFire) != 1 {
		t.Fatal("both watchers should fire")
	}
	msgs, _ := r.s.ListMessages(r.ctx, "u1", 50)
	drafts := 0
	for _, m := range msgs {
		if m.Attachment != nil && m.Attachment.Kind == "draft" {
			drafts++
			if m.Attachment.Meta["telegramChat"] != "777" || len(m.Actions) == 0 || m.Actions[0].Kind != "send_tg" {
				t.Fatalf("draft %+v", m)
			}
		}
	}
	if drafts != 1 {
		t.Fatalf("drafts %d: one booking per case and event", drafts)
	}
}

func TestWatcherAgentWakeupsAreCapped(t *testing.T) {
	r := newWatcherRig(t)
	r.create(`{"title": "Будить", "listen": {"types": ["chat.message"], "threads": ["tg:1"]}, "when": "true",
		"actions": [{"kind": "agent", "to": "dot", "text": "разберись"}], "until": {"forever": true, "at": "2099-01-01"}}`, WatcherOrigin{}, "")
	for i := range watcherAgentsPerHour + 3 {
		r.event(msgEvent("tg:1", map[string]string{"n": fmt.Sprint(i)}))
		r.evaluate()
	}
	if n := r.count(`SELECT COUNT(*) FROM dot_worker_runs WHERE trigger_kind = ? AND status <> 'quota_wait'`, TriggerWake); n != watcherAgentsPerHour {
		t.Fatalf("wakeups %d", n)
	}
	if n := r.count("SELECT COUNT(*) FROM dot_worker_runs WHERE status='quota_wait' AND safety_mode='read_only_draft'"); n != 3 {
		t.Fatalf("waiting %d", n)
	}
	r.advance(61 * time.Minute)
	for range 2 {
		if err := r.s.releaseWatcherWait(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := r.count("SELECT COUNT(*) FROM dot_worker_runs WHERE status='quota_wait'"); n != 0 {
		t.Fatalf("still waiting %d", n)
	}
	if n := r.count("SELECT COUNT(*) FROM dot_worker_runs WHERE trigger_kind='wake'"); n != 9 {
		t.Fatalf("lost or duplicated %d", n)
	}
	if r.messages("будит агента слишком часто") != 1 {
		t.Fatal("the cap was not told once")
	}
}

func TestWatcherChainDepthIsBounded(t *testing.T) {
	r := newWatcherRig(t)
	w := r.create(yesSpec, WatcherOrigin{Chat: "tab-1", Machine: "m1"}, "")
	if _, err := r.s.d.DB.Exec(r.ctx, `UPDATE dot_watchers SET depth = ?, agent_chat = 'tab-2', agent_at = ? WHERE item_id = ?`,
		maxWatcherDepth, r.now.UnixMilli(), w.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.CreateWatcher(r.ctx, "u1", r.spec(yesSpec), WatcherOrigin{Chat: "tab-2", Machine: "m1"}, ""); err == nil ||
		!strings.Contains(err.Error(), "цепочка") {
		t.Fatalf("a too deep chain was allowed: %v", err)
	}
	// An hour later the chat is free again.
	r.advance(2 * time.Hour)
	if _, err := r.s.CreateWatcher(r.ctx, "u1", r.spec(yesSpec), WatcherOrigin{Chat: "tab-2", Machine: "m1"}, ""); err != nil {
		t.Fatal(err)
	}
}

func TestWatcherCreatesPerDayAreLimited(t *testing.T) {
	r := newWatcherRig(t)
	for range maxWatcherCreatesDay {
		w := r.create(yesSpec, WatcherOrigin{}, "")
		_ = r.s.StopWatcher(r.ctx, "u1", w.ID)
	}
	if _, err := r.s.CreateWatcher(r.ctx, "u1", r.spec(yesSpec), WatcherOrigin{}, ""); err == nil {
		t.Fatal("no daily limit")
	}
}

func TestWatcherPulseTellsSilenceOnce(t *testing.T) {
	r := newWatcherRig(t)
	w := r.create(strings.Replace(yesSpec, `"title": "Да в чате",`, `"title": "Да в чате", "pulse": "1h",`, 1), WatcherOrigin{}, "")
	_ = r.s.pulseWatchers(r.ctx)
	if r.messages("молчит") != 0 {
		t.Fatal("told before the pulse")
	}
	r.advance(2 * time.Hour)
	_ = r.s.pulseWatchers(r.ctx)
	_ = r.s.pulseWatchers(r.ctx)
	if r.messages("молчит") != 1 {
		t.Fatalf("silence told %d times", r.messages("молчит"))
	}
	// An event ends the silence; a new silence is told again.
	r.event(msgEvent("tg:1", map[string]string{"text": "нет"}))
	r.evaluate()
	r.advance(2 * time.Hour)
	_ = r.s.pulseWatchers(r.ctx)
	if r.messages("молчит") != 2 {
		t.Fatalf("second silence told %d", r.messages("молчит"))
	}
	_ = w
}

func TestWatcherModelCheckConfirmAndMaybe(t *testing.T) {
	r := newWatcherRig(t)
	w := r.create(`{"title": "Ответ", "listen": {"types": ["chat.message"], "threads": ["tg:1"], "mine": false},
		"check": {"model": "jev", "confirm": "deepseek", "maybe": 0.3, "question": "Это ответ?", "text": "{{facts.text}}",
		  "onMaybe": [{"kind": "notify", "text": "возможно ответили"}]},
		"actions": [{"kind": "notify", "text": "ответили точно"}], "until": {"fires": 1, "at": "2099-01-01"}}`, WatcherOrigin{}, "")
	r.p[watchspec.CheckModels["jev"]], r.p[watchspec.CheckModels["deepseek"]] = 0.9, 0.2
	r.event(msgEvent("tg:1", map[string]string{"text": "ну может"}))
	r.event(msgEvent("tg:1", map[string]string{"text": "ну может ещё"}))
	r.evaluate()
	r.evaluate()
	if r.messages("возможно ответили") != 1 || r.messages("ответили точно") != 0 {
		t.Fatal("maybe not noted once, or closed on a disagreement")
	}
	r.p[watchspec.CheckModels["deepseek"]] = 0.8
	r.event(msgEvent("tg:1", map[string]string{"text": "да, беру"}))
	r.evaluate()
	got, _ := r.s.Watcher(r.ctx, "u1", w.ID)
	if r.messages("ответили точно") != 1 || got.Status != StatusDone {
		t.Fatalf("status %s", got.Status)
	}
}

func TestWatchersStayOutOfCaseLists(t *testing.T) {
	r := newWatcherRig(t)
	r.create(yesSpec, WatcherOrigin{}, "")
	if _, err := r.s.CreateWatchItem(r.ctx, "u1", WatchItem{Kind: KindCase, Title: "Настоящее дело"}); err != nil {
		t.Fatal(err)
	}
	items, err := r.s.ListWatchItems(r.ctx, "u1")
	if err != nil || len(items) != 1 || items[0].Title != "Настоящее дело" {
		t.Fatalf("items %+v %v", items, err)
	}
	if list := r.s.formatActiveWatchList(WorkerRun{UserID: "u1"}); strings.Contains(list, "Да в чате") {
		t.Fatalf("watcher in «На контроле»: %s", list)
	}
}

func TestWatchForCaseReplyMustAnswerTheQuestion(t *testing.T) {
	r := newWatcherRig(t)
	c, err := r.s.CreateWatchItem(r.ctx, "u1", WatchItem{Kind: KindCase, Title: "Релиз в пятницу"})
	if err != nil {
		t.Fatal(err)
	}
	var marked []string
	old := caseMarkFulfilled
	caseMarkFulfilled = func(_ context.Context, _ *Service, owner, mark, evidence string) error {
		marked = append(marked, owner+":"+mark)
		return nil
	}
	t.Cleanup(func() { caseMarkFulfilled = old })
	id, err := r.s.WatchForCase(r.ctx, "u1", c.ID, CaseWatchSpec{Kind: "reply", Thread: "tg:1", NotMine: true, AfterMsg: "10",
		Question: "Это ответ, кто берёт релиз?", MarkID: "mk1"})
	if err != nil {
		t.Fatal(err)
	}
	r.event(eventbus.Event{Thread: "tg:1", Actor: "Рома", Facts: map[string]string{"msg": "9", "reply_to": "10"}})
	r.evaluate()
	if len(r.checks) != 0 || len(marked) != 0 {
		t.Fatal("an earlier message counted")
	}
	// An unsure answer is kept in the case, and the wait goes on; nothing of it is posted to the person.
	r.p[watchspec.CheckModels["jev"]], r.p[watchspec.CheckModels["deepseek"]] = 0.99, 0.2
	r.event(eventbus.Event{Thread: "tg:1", Actor: "Бот", Facts: map[string]string{"msg": "11"}})
	r.evaluate()
	if it, err := r.s.GetWatchItem(r.ctx, "u1", c.ID); err != nil || len(r.checks) != 2 || len(marked) != 0 || !strings.Contains(it.Notes, "Возможно, это ответ (Бот)") {
		t.Fatalf("unsure: checks %v marked %v notes %q %v", r.checks, marked, it.Notes, err)
	}
	r.checks = nil
	r.p[watchspec.CheckModels["jev"]] = 0.02
	r.event(eventbus.Event{Thread: "tg:1", Actor: "Рома", Facts: map[string]string{"msg": "12", "reply_to": "10", "content": "На обед буду позже"}})
	r.evaluate()
	if len(r.checks) == 0 || len(marked) != 0 {
		t.Fatal("direct reply bypassed the question check")
	}
	r.checks = nil
	r.p[watchspec.CheckModels["jev"]], r.p[watchspec.CheckModels["deepseek"]] = 0.99, 0.99
	r.event(eventbus.Event{Thread: "tg:1", Actor: "Рома", Facts: map[string]string{"msg": "13", "reply_to": "10", "content": "Релиз беру я"}})
	r.evaluate()
	if len(r.checks) != 2 || len(marked) != 1 || marked[0] != "u1:mk1" {
		t.Fatalf("checks %v marked %v", r.checks, marked)
	}
	if n := r.count(`SELECT COUNT(*) FROM dot_messages WHERE watch_item_id = ? AND importance_why = ?`, c.ID, "дело обновлено наблюдателем"); n != 0 {
		t.Fatalf("raw watcher notes in the feed: %d", n)
	}
	if n := r.count(`SELECT COUNT(*) FROM dot_worker_runs WHERE trigger_kind = ? AND watch_item_id = ?`, TriggerWake, c.ID); n != 1 {
		t.Fatalf("case wakeups %d", n)
	}
	got, _ := r.s.Watcher(r.ctx, "u1", id)
	if got.Status != StatusDone {
		t.Fatalf("status %s", got.Status)
	}
}

func TestWatcherCallOps(t *testing.T) {
	r := newWatcherRig(t)
	if _, err := r.s.WatcherCall(r.ctx, "u1", "m1", "watcher.check", WatcherRequest{Spec: &watchspec.Spec{Title: "x"}}); err == nil {
		t.Fatal("an empty spec passed")
	}
	sp := r.spec(yesSpec)
	out, err := r.s.WatcherCall(r.ctx, "u1", "m1", "watcher.create", WatcherRequest{Spec: &sp, Chat: "tab-9"})
	if err != nil {
		t.Fatal(err)
	}
	w := out.(Watcher)
	if w.Origin.Chat != "tab-9" || w.Origin.Machine != "m1" {
		t.Fatalf("origin %+v", w.Origin)
	}
	runs, err := r.s.WatcherCall(r.ctx, "u1", "m1", "watcher.test", WatcherRequest{Spec: &sp,
		Event: json.RawMessage(`{"type":"chat.message","thread":"tg:1","facts":{"text":"да"}}`)})
	if err != nil || runs.([]TestRun)[0].Result.Outcome != watchspec.OutcomeFire {
		t.Fatalf("test %+v %v", runs, err)
	}
	if r.messages("ответили") != 0 {
		t.Fatal("a test ran its actions")
	}
	ref, err := r.s.WatcherCall(r.ctx, "u1", "m1", "events.reference", WatcherRequest{})
	if err != nil || !strings.Contains(ref.(map[string]string)["markdown"], "chat.poll") {
		t.Fatalf("reference %v", err)
	}
	for _, op := range WatcherOps {
		if _, err := r.s.WatcherCall(r.ctx, "u1", "m1", op, WatcherRequest{}); err != nil && strings.Contains(err.Error(), "Неизвестная операция") {
			t.Fatalf("op %s is not served", op)
		}
	}
}

func TestBuiltinCardsAreValid(t *testing.T) {
	for _, c := range BuiltinCards {
		if err := validCard(c); err != nil {
			t.Fatalf("%s: %v", c.Source, err)
		}
	}
}

func TestEveryWatcherOpHasAnMCPTool(t *testing.T) {
	tools := map[string]bool{}
	for _, w := range routinetools.WatcherTools {
		tools[w.Op] = true
		if !slices.Contains(WatcherOps, w.Op) {
			t.Errorf("tool %s calls an unknown op %s", w.Name, w.Op)
		}
	}
	for _, op := range WatcherOps {
		if !tools[op] {
			t.Errorf("op %s has no MCP tool", op)
		}
	}
}

func TestWatcherCheckSeesTheThreadsEarlierMessages(t *testing.T) {
	r := newWatcherRig(t)
	texts := map[string]string{}
	r.s.d.EventContent = func(_ context.Context, _, id string) (string, error) { return texts[id], nil }
	var seen string
	r.s.d.WatcherCheck = func(_ context.Context, _, _, text string) (float64, error) { seen = text; return 0.2, nil }
	r.create(`{"title": "Ответ", "listen": {"types": ["chat.message"], "threads": ["tg:1"], "mine": false},
		"check": {"model": "jev", "question": "Это ответ?", "context": 2},
		"actions": [{"kind": "notify", "text": "x"}], "until": {"fires": 1, "at": "2099-01-01"}}`, WatcherOrigin{}, "")
	say := func(thread, actor, text string, mine bool, facts map[string]string) {
		e := r.event(eventbus.Event{Thread: thread, Actor: actor, Mine: mine, Facts: facts})
		texts[e.ID] = text
	}
	say("tg:1", "Рома", "кто за пиццей?", false, nil)
	say("tg:2", "Чужой", "из другого чата", false, nil)
	say("tg:1", "Алексей", "кто берёт релиз?", true, nil)
	say("tg:1", "Метис", "отправлено Метисом", true, map[string]string{"sent_by": "metis"})
	say("tg:1", "Ира", "а когда релиз?", false, nil)
	r.evaluate()
	r.evaluate()
	r.evaluate()
	if !strings.Contains(seen, "- Рома: кто за пиццей?\n- Я: кто берёт релиз?\n\nНовое сообщение") {
		t.Fatalf("context %q", seen)
	}
	if strings.Contains(seen, "другого чата") || strings.Contains(seen, "Метисом") || !strings.HasSuffix(seen, "Новое сообщение: а когда релиз?") {
		t.Fatalf("context %q", seen)
	}
}

func TestCaseMarkGetsAWatcherOnTheBusThread(t *testing.T) {
	if busThread("telegram:-100401") != "tg:-100401" || busThread(" tg:5 ") != "tg:5" {
		t.Fatal("bus thread")
	}
	if caseWatchHook == nil || caseMarkFulfilled == nil {
		t.Fatal("the seam with the cases is not wired")
	}
}

// advance moves the rig's clock.
func (r *watcherRig) advance(d time.Duration) {
	r.clock.Lock()
	defer r.clock.Unlock()
	*r.now = r.now.Add(d)
}

func TestWatcherIncomingReadResult(t *testing.T) {
	r := newWatcherRig(t)
	links := r.s.d.Links.(*fakeLinks)
	r.s.d.Links = nil // drive the dispatcher explicitly
	w := r.create(`{"title":"Requests","listen":{"types":["chat.message"],"threads":["tg:1"]},"when":"true","actions":[{"kind":"agent","to":"dot","text":"Review and draft only"}],"until":{"forever":true,"at":"2099-01-01"}}`, WatcherOrigin{Machine: "m1", Chat: "tab-origin"}, "")
	e := msgEvent("tg:1", map[string]string{"msg": "123"})
	e.URL = "https://chat.example.com/123"
	e = r.event(e)
	r.evaluate()
	if err := r.s.ingestExpectations(r.ctx, e); err != nil {
		t.Fatal(err)
	}
	r.evaluate()
	if r.count("SELECT COUNT(*) FROM dot_worker_runs WHERE watch_item_id=? AND safety_mode='read_only_draft'", w.ID) != 1 || len(r.delivered) > 0 {
		t.Fatal("expected one isolated read")
	}
	links.online["m1"] = true
	links.agyExec = map[string]bool{"m1": true}
	r.s.d.Links = links
	if err := r.s.DispatchQueued(r.ctx); err != nil || len(links.calls) != 1 {
		t.Fatalf("dispatch %v starts %d", err, len(links.calls))
	}
	p := links.calls[0]
	if p["safetyMode"] != SafetyReadOnlyDraft || p["provider"] != "antigravity" {
		t.Fatalf("wrong route %v / %v", p["safetyMode"], p["provider"])
	}
	rep := WorkerReport{RunID: p["runId"].(string), ResultToken: p["resultToken"].(string), Body: "Поступил запрос на изменение даты.", Importance: 3, RoutineArtifacts: []map[string]any{
		{"kind": "dot_feed", "action": "Проверь доступные даты"},
		{"kind": "area", "value": "work"},
		{"kind": "dot_result", "result": map[string]any{"type": "alert", "version": float64(1), "props": map[string]any{"title": "Изменение даты"}}},
	}}
	applyReportArtifacts(&rep, rep.RoutineArtifacts, r.s.d.Now())
	msg, err := r.s.HandleReport(r.ctx, rep)
	if err != nil || msg == nil {
		t.Fatalf("report: %v, nil=%v", err, msg == nil)
	}
	if r.count("SELECT COUNT(*) FROM dot_worker_runs WHERE status='done' AND report_outcome=?", "card:"+msg.ID) != 1 {
		t.Fatal("missing receipt")
	}
	if _, err = r.s.HandleReport(r.ctx, rep); err == nil {
		t.Fatal("accepted duplicate report")
	}
}
