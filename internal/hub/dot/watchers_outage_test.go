package dot

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/watchspec"
)

func (r *watcherRig) poll() {
	r.t.Helper()
	if err := r.s.pollWatchers(r.ctx); err != nil {
		r.t.Fatal(err)
	}
}

func (r *watcherRig) fixRuns() int {
	return r.count(`SELECT COUNT(*) FROM dot_worker_runs WHERE trigger_kind = ?`, triggerWatcherFix)
}

// errOffline is what the connections' broker answers while the holder's machine is away.
var errOffline = fmt.Errorf("c-yt.get_issue: watch filter: %w", watchspec.ErrOffline)

func TestWatcherShortOutageIsRetriedAndNotBroken(t *testing.T) {
	r := newWatcherRig(t)
	w := r.create(callSpec, WatcherOrigin{Chat: "tab-1", Machine: "m1"}, "")
	r.callErr = errOffline
	r.event(eventbus.Event{Type: "issue.updated", Source: "mcp:youtrack", Ext: "A-1"})
	var gaps []time.Duration
	last := r.s.d.Now()
	for range 10 * 60 / 5 { // ten minutes, looked at every five seconds
		before := len(r.calls)
		r.evaluate()
		if len(r.calls) > before {
			gaps = append(gaps, r.s.d.Now().Sub(last))
			last = r.s.d.Now()
		}
		r.advance(5 * time.Second)
	}
	if len(gaps) < 4 || len(gaps) > 7 {
		t.Fatalf("tries %v", gaps)
	}
	for i := 2; i < len(gaps); i++ {
		if gaps[i] < gaps[i-1] {
			t.Fatalf("the pauses do not grow: %v", gaps)
		}
	}
	got, _ := r.s.Watcher(r.ctx, "u1", w.ID)
	if got.BrokenAt != 0 || got.OutageAt == 0 || len(r.delivered) != 0 || r.fixRuns() != 0 || r.firings(w.ID, watchspec.OutcomeError) != 0 {
		t.Fatalf("a short outage was taken for a broken script: %+v, handed %q", got, r.delivered)
	}
	// The machine is back: the event that waited is evaluated, nothing was lost.
	r.callErr, r.callOut = nil, map[string]any{"structuredContent": map[string]any{"state": "Done"}}
	r.advance(5 * time.Minute)
	r.evaluate()
	got, _ = r.s.Watcher(r.ctx, "u1", w.ID)
	if r.messages("A-1 готова") != 1 || got.OutageAt != 0 {
		t.Fatalf("the waiting event was not evaluated: %+v", got)
	}
}

func TestWatcherLastingOutageShowsBrokenAndHealsByItself(t *testing.T) {
	r := newWatcherRig(t)
	w := r.create(strings.Replace(callSpec, `"fires": 1`, `"forever": true`, 1), WatcherOrigin{}, "")
	r.callErr = errOffline
	r.event(eventbus.Event{Type: "issue.updated", Source: "mcp:youtrack", Ext: "A-1"})
	for range 13 * 60 / 5 { // a night with the machine off
		r.evaluate()
		r.advance(5 * time.Minute)
	}
	got, _ := r.s.Watcher(r.ctx, "u1", w.ID)
	if got.BrokenAt == 0 || !strings.Contains(got.BrokenError, "offline") || r.firings(w.ID, watchspec.OutcomeOutage) != 1 {
		t.Fatalf("a lasting outage is not shown: %+v", got)
	}
	if r.fixRuns() != 0 || len(r.delivered) != 0 {
		t.Fatal("an agent was asked to repair a machine that is off")
	}
	r.callErr, r.callOut = nil, map[string]any{"structuredContent": map[string]any{"state": "Done"}}
	r.advance(5 * time.Minute)
	r.evaluate()
	got, _ = r.s.Watcher(r.ctx, "u1", w.ID)
	if got.BrokenAt != 0 || got.BrokenError != "" || got.OutageAt != 0 || got.Status != StatusActive || r.messages("A-1 готова") != 1 {
		t.Fatalf("did not heal: %+v", got)
	}
	// A real failure of the script after it is broken at once, as before.
	r.callErr = errors.New("unknown argument id")
	r.event(eventbus.Event{Type: "issue.updated", Source: "mcp:youtrack", Ext: "A-2"})
	r.evaluate()
	if got, _ = r.s.Watcher(r.ctx, "u1", w.ID); got.BrokenAt == 0 || r.fixRuns() != 1 {
		t.Fatalf("a broken script was not handed over: %+v", got)
	}
}

// A script error that comes when the machine is back takes the place of the outage and goes to an agent.
func TestWatcherScriptErrorAfterOutageIsHandedOver(t *testing.T) {
	r := newWatcherRig(t)
	w := r.create(callSpec, WatcherOrigin{}, "")
	r.callErr = errOffline
	r.event(eventbus.Event{Type: "issue.updated", Source: "mcp:youtrack", Ext: "A-1"})
	for range 20 {
		r.evaluate()
		r.advance(5 * time.Minute)
	}
	r.callErr = errors.New("unknown argument id")
	r.evaluate()
	got, _ := r.s.Watcher(r.ctx, "u1", w.ID)
	if got.OutageAt != 0 || !strings.Contains(got.BrokenError, "unknown argument") || r.fixRuns() != 1 {
		t.Fatalf("%+v, fix runs %d", got, r.fixRuns())
	}
	calls := len(r.calls)
	r.advance(time.Hour)
	r.evaluate()
	if len(r.calls) != calls {
		t.Fatal("a broken script is retried")
	}
}

// A machine that is online and never answers may be the script's own heavy call: after an hour an agent looks.
func TestWatcherTimeoutsForAnHourAreHandedOver(t *testing.T) {
	r := newWatcherRig(t)
	r.create(callSpec, WatcherOrigin{}, "")
	r.callErr = fmt.Errorf("x: %w", watchspec.ErrNoAnswer)
	r.event(eventbus.Event{Type: "issue.updated", Source: "mcp:youtrack", Ext: "A-1"})
	for range 11 {
		r.evaluate()
		r.advance(5 * time.Minute)
	}
	if r.fixRuns() != 0 {
		t.Fatal("handed over within the hour")
	}
	for range 3 {
		r.evaluate()
		r.advance(5 * time.Minute)
	}
	if r.fixRuns() != 1 {
		t.Fatalf("fix runs %d", r.fixRuns())
	}
}

func TestWatcherPollKeepsItsSlotThroughAnOutage(t *testing.T) {
	r := newWatcherRig(t)
	w := r.create(strings.Replace(pollSpec, `"every": "10m"`, `"every": "1d"`, 1), WatcherOrigin{}, "")
	first := r.now.UnixMilli()
	r.callErr = errOffline
	r.poll()
	r.poll()
	if len(r.calls) != 1 {
		t.Fatalf("polled without a pause: %d", len(r.calls))
	}
	r.callErr, r.callOut = nil, map[string]any{"count": 7}
	r.advance(time.Minute)
	r.poll()
	got, _ := r.s.Watcher(r.ctx, "u1", w.ID)
	if r.messages("ошибок 7") != 1 || got.OutageAt != 0 {
		t.Fatalf("the day's poll was lost: %+v", got)
	}
	if want := first + 24*time.Hour.Milliseconds(); got.NextPollAt != want {
		t.Fatalf("the schedule moved by %d ms", got.NextPollAt-want)
	}
}

func TestLinkOutage(t *testing.T) {
	if !errors.Is(linkOutage(httpx.ErrMachineOffline), watchspec.ErrOffline) || !errors.Is(linkOutage(httpx.ErrMachineTimeout), watchspec.ErrNoAnswer) {
		t.Fatal("an outage of the link is not told")
	}
	if err := linkOutage(httpx.New(403, "machine_policy", "no")); errors.Is(err, watchspec.ErrOffline) || errors.Is(err, watchspec.ErrNoAnswer) {
		t.Fatal("a refusal is taken for an outage")
	}
}
