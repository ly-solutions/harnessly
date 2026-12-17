package sources_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// bound places a fresh connection on the first machine that can take it and waits until that machine runs it.
func (r *rig) bound(c sources.Connection, want *machine) sources.BindingRow {
	r.t.Helper()
	r.tick()
	b := r.binding(c.ID)
	if b.Machine != want.ag.MachineID {
		r.t.Fatalf("bound to %q, want %q (%+v)", b.Machine, want.ag.MachineID, b)
	}
	r.eventually("the machine runs the binding", func() bool { return want.m.Running()[c.ID] == b.Epoch })
	r.eventually("the binding is acknowledged", func() bool { return r.binding(c.ID).AckedAt != 0 })
	return r.binding(c.ID)
}

func TestBindPollCommit(t *testing.T) {
	r := newRig(t)
	name, f := newFeed(t)
	c, src := r.connection(name)
	a := r.machine("")
	r.bound(c, a)
	f.add(3)
	r.eventually("three events journaled", func() bool { return len(r.events(c.ID)) == 3 })
	for _, e := range r.events(c.ID) {
		if e.Owner != r.owner.ID || e.Machine != a.ag.MachineID || e.Source != "testfeed" {
			t.Fatalf("event %+v: owner, machine and source come from the binding", e)
		}
	}
	if st := r.state(src.ID); st.Cursor != "3" {
		t.Fatalf("hub cursor %q, want 3", st.Cursor)
	}
}

// Scenario: the answer to a commit is lost — the same frame goes again unchanged, and is a duplicate.
func TestLostCommitAnswerSendsTheSameFrameAgain(t *testing.T) {
	r := newRig(t)
	name, f := newFeed(t)
	c, src := r.connection(name)
	a := r.machine("")
	r.bound(c, a)
	a.hub.mu.Lock()
	a.hub.loseSource = src.ID
	a.hub.mu.Unlock()
	f.add(2)
	r.eventually("the event frame retried and acknowledged", func() bool {
		attempts := 0
		for _, cm := range a.hub.commits() {
			if cm.Source == src.ID && len(cm.Events) > 0 {
				attempts++
			}
		}
		if attempts < 2 {
			return false
		}
		n, _, _ := a.m.Chain(src.ID)
		return n == 0 && r.state(src.ID).Cursor == "2"
	})
	cs := a.hub.commits()
	var ids []string
	for _, cm := range cs {
		if len(cm.Events) > 0 {
			ids = append(ids, cm.CommitID)
		}
	}
	if len(ids) < 2 || ids[0] != ids[1] {
		t.Fatalf("the frame should go again with the same id, got %v", ids)
	}
	if got := exts(r.events(c.ID)); len(got) != 2 || got["item-1"] != 1 || got["item-2"] != 1 {
		t.Fatalf("events %v, want each once", got)
	}
}

// offline drops a machine's link and waits until the hub sees it gone.
func (mc *machine) offline() {
	mc.r.t.Helper()
	// The clock moves a second first: the touch of the disconnect is then told from the connect's.
	mc.r.s.Clock.Advance(time.Second)
	at := mc.r.s.Clock.Now()
	mc.ag.Close()
	mc.r.eventually("the hub sees the link gone", func() bool {
		if mc.r.s.Hub.Registry.Get(mc.ag.MachineID) != nil {
			return false
		}
		m, err := mc.r.s.DB.S().MachineByID(context.Background(), mc.ag.MachineID)
		return err == nil && m.LastSeenAt != nil && !m.LastSeenAt.Before(at)
	})
}

// commit sends one crafted commit of a machine and gives the hub's result.
func (mc *machine) commit(c hubproto.Commit) hubproto.CommitResult {
	mc.r.t.Helper()
	c.CommitID = hubproto.CommitID(c.BaseSeq, c.Events, c.State)
	ans, status, err := mc.hub.post(context.Background(), hubproto.SourcesBatch{Commits: []hubproto.Commit{c}})
	if err != nil || status != 200 || len(ans.Commits) != 1 {
		mc.r.t.Fatalf("commit: %d %v %+v", status, err, ans)
	}
	return ans.Commits[0]
}

// Scenario: the executor dies in the middle of a poll — the connection moves within grace + 30 s and the event is
// journaled exactly once.
func TestExecutorDiesMidPollMovesWithinGrace(t *testing.T) {
	r := newRig(t)
	name, f := newFeed(t)
	c, _ := r.connection(name)
	a := r.machine("")
	r.bound(c, a)
	f.add(1)
	r.eventually("the first event", func() bool { return len(r.events(c.ID)) == 1 })
	b := r.machine("")
	block := make(chan struct{})
	for len(f.started) > 0 {
		<-f.started
	}
	f.set(func(f *feed) { f.block = block; f.items++ })
	<-f.started // a poll began and holds item-2
	died := r.s.Clock.Now()
	a.crash()
	a.offline()
	r.s.Clock.Advance(sources.Grace + time.Second)
	r.tick()
	got := r.binding(c.ID)
	if got.Machine != b.ag.MachineID || got.Reason != sources.ReasonLinkDead {
		t.Fatalf("binding %+v, want moved to b for a dead link", got)
	}
	if took := time.UnixMilli(got.BoundAt).Sub(died); took > sources.Grace+30*time.Second {
		t.Fatalf("moved after %s, want at most grace + 30 s", took)
	}
	f.set(func(f *feed) { f.block = nil })
	close(block)
	r.eventually("item-2 journaled", func() bool { return exts(r.events(c.ID))["item-2"] == 1 })
	if got := exts(r.events(c.ID)); len(got) != 2 || got["item-1"] != 1 || got["item-2"] != 1 {
		t.Fatalf("events %v, want each exactly once", got)
	}
}

// Scenario: the executor crashes between the poll and the hub's answer — after the restart the frame goes from disk.
func TestCrashBetweenPollAndAnswerSendsTheFrameFromDisk(t *testing.T) {
	r := newRig(t)
	name, f := newFeed(t)
	c, src := r.connection(name)
	a := r.machine("")
	r.bound(c, a)
	a.hub.setDown(true)
	f.add(2)
	var raw []byte
	r.eventually("a frame with both items on disk", func() bool {
		raw, _ = os.ReadFile(a.dir + "/managed/" + src.ID + ".json")
		return strings.Contains(string(raw), "item-2")
	})
	a.crash()
	polls := f.polls.Load()
	a.hub.setDown(false)
	a.start(a.dir)
	a.beat() // the list of bindings comes with the answer to the beat
	r.eventually("the events journaled", func() bool { return len(r.events(c.ID)) == 2 })
	var onDisk struct {
		Frames []struct{ CommitID string }
	}
	_ = jsonUnmarshal(raw, &onDisk)
	found := false
	for _, cm := range a.hub.commits() {
		if len(onDisk.Frames) > 0 && cm.CommitID == onDisk.Frames[0].CommitID {
			found = true
		}
	}
	if !found {
		t.Fatalf("the frame kept on disk (%s) never went to the hub", raw)
	}
	if got := exts(r.events(c.ID)); got["item-1"] != 1 || got["item-2"] != 1 {
		t.Fatalf("events %v", got)
	}
	_ = polls
}

// Scenario: a batch with an event whose trigger is off and an invalid one — the cursor moves, the batch is not rolled
// back, each event has its outcome.
func TestOffAndInvalidEventsStillMoveTheCursor(t *testing.T) {
	r := newRig(t)
	name, _ := newFeed(t)
	c, src := r.connection(name)
	a := r.machine("")
	b := r.bound(c, a)
	if err := r.s.Hub.Bus.SetMode(context.Background(), r.owner.ID, eventbus.Trigger{Source: "testfeed", Connection: c.ID, Type: "feed.off", Mode: eventbus.ModeOff}); err != nil {
		t.Fatal(err)
	}
	base := r.state(src.ID).Seq
	res := a.commit(hubproto.Commit{Connection: c.ID, Epoch: b.Epoch, Source: src.ID, BaseSeq: base, State: hubproto.FrameState{Cursor: "c-after"},
		Events: []hubproto.SourceEvent{{Type: "feed.off", Ext: "x1"}, {Type: "Bad Type", Ext: "x2"}, {Type: "feed.item", Ext: "x3"}}})
	if res.Result != hubproto.CommitOK || len(res.Outcomes) != 3 || res.Outcomes[0] != hubproto.EventOff || res.Outcomes[1] != hubproto.EventInvalid || res.Outcomes[2] != hubproto.EventOK {
		t.Fatalf("result %+v", res)
	}
	if st := r.state(src.ID); st.Cursor != "c-after" || st.Seq != base+1 {
		t.Fatalf("state %+v: the cursor moves past the batch", st)
	}
	if got := exts(r.events(c.ID)); len(got) != 1 || got["x3"] != 1 {
		t.Fatalf("events %v, want only x3", got)
	}
	var skips int
	_ = r.s.DB.QueryRow(context.Background(), `SELECT skips FROM source_state WHERE source_id = ?`, src.ID).Scan(&skips)
	if skips != 1 {
		t.Fatalf("skips %d, want 1", skips)
	}
}

// Scenario: a frame that names another owner, connection, source and machine — the hub sets them from the binding.
func TestForgedOwnerInAFrameIsIgnored(t *testing.T) {
	r := newRig(t)
	name, _ := newFeed(t)
	c, src := r.connection(name)
	a := r.machine("")
	b := r.bound(c, a)
	res := a.commit(hubproto.Commit{Connection: c.ID, Epoch: b.Epoch, Source: src.ID, BaseSeq: r.state(src.ID).Seq, State: hubproto.FrameState{Cursor: "1"},
		Events: []hubproto.SourceEvent{{Type: "feed.item", Ext: "forged", Owner: "intruder", Org: "org-x", Space: "space-x", Connection: "conn-x", Source: "evil:x", Machine: "m-x"}}})
	if res.Result != hubproto.CommitOK {
		t.Fatalf("result %+v", res)
	}
	evs := r.events(c.ID)
	if len(evs) != 1 {
		t.Fatalf("events %+v", evs)
	}
	e := evs[0]
	if e.Owner != r.owner.ID || e.Connection != c.ID || e.Source != "testfeed" || e.Machine != a.ag.MachineID || e.Org == "org-x" || e.Space == "space-x" {
		t.Fatalf("event %+v: the binding's owner, connection, source and machine, not the frame's", e)
	}
	if got, _ := r.s.Hub.Bus.List(context.Background(), eventbus.Query{Owner: "intruder", Limit: 10}); len(got) != 0 {
		t.Fatalf("the intruder got %d events", len(got))
	}
}

// Scenario: a commit of the old epoch after the connection moved — not_holder.
func TestOldEpochCommitAfterRebindIsNotHolder(t *testing.T) {
	r := newRig(t)
	name, _ := newFeed(t)
	c, src := r.connection(name)
	a := r.machine("")
	old := r.bound(c, a)
	b := r.machine("")
	if _, err := r.svc.Bind(context.Background(), c.ID, b.ag.MachineID, "test"); err != nil {
		t.Fatal(err)
	}
	res := a.commit(hubproto.Commit{Connection: c.ID, Epoch: old.Epoch, Source: src.ID, BaseSeq: r.state(src.ID).Seq, State: hubproto.FrameState{Cursor: "9"},
		Events: []hubproto.SourceEvent{{Type: "feed.item", Ext: "late"}}})
	if res.Result != hubproto.CommitNotHolder {
		t.Fatalf("result %+v, want not_holder", res)
	}
	if len(r.events(c.ID)) != 0 {
		t.Fatal("a commit of the old epoch reached the journal")
	}
}

func TestCommitRejectsStaleSignInWithoutLosingAnAppliedFrame(t *testing.T) {
	r := newRig(t)
	name, _ := newFeed(t)
	c, src := r.connection(name)
	a := r.machine("")
	b := r.bound(c, a)
	before := r.state(src.ID)
	old := hubproto.Commit{Connection: c.ID, Epoch: b.Epoch, ConnectionVersion: c.Version, Source: src.ID,
		BaseSeq: before.Seq, State: hubproto.FrameState{Cursor: "applied", Memo: []byte(`{"kept":true}`)},
		Events: []hubproto.SourceEvent{{Type: "feed.item", Ext: "applied"}}}
	if res := a.commit(old); res.Result != hubproto.CommitOK {
		t.Fatalf("initial commit: %+v", res)
	}
	ctx := context.Background()
	if err := r.svc.SetAuth(ctx, c.ID, sources.Auth{Kind: hubproto.AuthBearer, Secret: "rotated"}); err != nil {
		t.Fatal(err)
	}
	if res := a.commit(old); res.Result != hubproto.CommitDuplicate || res.Seq != before.Seq+1 {
		t.Fatalf("lost acknowledgement after rotation: %+v", res)
	}
	late := old
	late.BaseSeq++
	late.State = hubproto.FrameState{Cursor: "stale", Memo: []byte(`{"stale":true}`)}
	late.Events = []hubproto.SourceEvent{{Type: "feed.item", Ext: "stale"}}
	late.CommitID = hubproto.CommitID(late.BaseSeq, late.Events, late.State)
	ans, status, err := a.hub.post(ctx, hubproto.SourcesBatch{Commits: []hubproto.Commit{late}})
	if err != nil || status != http.StatusOK || len(ans.Commits) != 1 || ans.Commits[0].Result != hubproto.CommitChanged {
		t.Fatalf("stale commit: status %d, answer %+v, error %v", status, ans, err)
	}
	if ans.Bindings == nil || len(ans.Bindings.Bindings) != 1 {
		t.Fatalf("holder did not receive the refreshed binding: %+v", ans.Bindings)
	}
	fresh := ans.Bindings.Bindings[0]
	if fresh.Epoch != b.Epoch || fresh.Version != c.Version+1 {
		t.Fatalf("expected a new sign-in on the same holder: %+v", fresh)
	}
	if st := r.state(src.ID); st.Seq != before.Seq+1 || st.Cursor != old.State.Cursor || string(st.Memo) != string(old.State.Memo) {
		t.Fatalf("stale commit moved source state: %+v", st)
	}
	if got := exts(r.events(c.ID)); len(got) != 1 || got["applied"] != 1 {
		t.Fatalf("stale commit reached journal: %v", got)
	}
	late.ConnectionVersion = fresh.Version
	late.State.Cursor = "fresh"
	late.Events = []hubproto.SourceEvent{{Type: "feed.item", Ext: "fresh"}}
	if res := a.commit(late); res.Result != hubproto.CommitOK || res.Seq != before.Seq+2 {
		t.Fatalf("new sign-in cannot resume: %+v", res)
	}
}

// Scenario: a «zombie» holder with empty polls stops on the answer to its beat.
func TestZombieWithEmptyPollsStopsOnTheBeatAnswer(t *testing.T) {
	r := newRig(t)
	name, f := newFeed(t)
	f.set(func(f *feed) { f.bumpCursor = true })
	c, _ := r.connection(name)
	a := r.machine("")
	r.bound(c, a)
	b := r.machine("")
	if _, err := r.svc.Bind(context.Background(), c.ID, b.ag.MachineID, "test"); err != nil {
		t.Fatal(err)
	}
	// conn.sync is not sent to a: only its beat can tell it.
	r.eventually("b runs it", func() bool { _, ok := b.m.Running()[c.ID]; return ok })
	if _, ok := a.m.Running()[c.ID]; !ok {
		t.Fatal("a stopped before its beat")
	}
	a.beat()
	r.eventually("a stops on the beat's answer", func() bool { _, ok := a.m.Running()[c.ID]; return !ok })
}

// Scenario: the worker hangs while the link lives — the connection moves.
func TestStalledWorkerWithALiveLinkMoves(t *testing.T) {
	r := newRig(t)
	name, f := newFeed(t)
	c, _ := r.connection(name)
	a := r.machine("")
	r.bound(c, a)
	b := r.machine("")
	block := make(chan struct{})
	defer close(block)
	for len(f.started) > 0 {
		<-f.started
	}
	f.set(func(f *feed) { f.block = block })
	<-f.started
	r.s.Clock.Advance(4 * time.Minute)
	a.beat()
	r.tick()
	if got := r.binding(c.ID); got.Machine != b.ag.MachineID || got.Reason != sources.ReasonStalled {
		t.Fatalf("binding %+v, want moved to b as stalled", got)
	}
}

// Scenario: the service fails — no move, an alert.
func TestServiceDownDoesNotMoveButAlerts(t *testing.T) {
	r := newRig(t)
	name, f := newFeed(t)
	c, src := r.connection(name)
	a := r.machine("")
	before := r.bound(c, a)
	_ = r.machine("")
	f.set(func(f *feed) { f.fail = errors.New("503 from the service") })
	r.s.Clock.Advance(4 * time.Minute)
	// The hub must hold a beat with an attempt on the new clock: the worker tries, the service fails.
	r.freshBeat(a, src.ID, r.s.Clock.Now())
	r.tick()
	if got := r.binding(c.ID); got.Machine != a.ag.MachineID || got.Epoch != before.Epoch {
		t.Fatalf("binding %+v, want it kept on a", got)
	}
	found := false
	for _, al := range r.svc.Alerts() {
		found = found || (al.Kind == sources.AlertServiceDown && al.Connection == c.ID)
	}
	if !found {
		t.Fatalf("alerts %+v, want service_down", r.svc.Alerts())
	}
}

// Scenario: a burst of 200 commits — the beat goes through, nothing is refused.
func TestBurstOf200CommitsLetsTheBeatThrough(t *testing.T) {
	r := newRig(t)
	name, f := newFeed(t)
	f.set(func(f *feed) { f.perPoll = 1 })
	c, src := r.connection(name)
	a := r.machine("")
	// 200 polls go fast: the burst is of commits, not of the wait between polls.
	a.crash()
	a.every = time.Millisecond
	a.start(a.dir)
	r.bound(c, a)
	a.hub.setDown(true)
	r.eventually("200 frames wait", func() bool { n, _, _ := a.m.Chain(src.ID); return n >= 200 })
	f.set(func(f *feed) { f.perPoll = 0 })
	var beatAt int64
	_ = r.s.DB.QueryRow(context.Background(), `SELECT at FROM executor_beats WHERE machine_id = ?`, a.ag.MachineID).Scan(&beatAt)
	r.s.Clock.Advance(2 * time.Minute)
	a.hub.setDown(false)
	// 200 frames, one in flight: 200 requests in a row, slow on a loaded Postgres.
	r.eventuallyFor(5*time.Minute, "the chain drained", func() bool { n, _, _ := a.m.Chain(src.ID); return n == 0 })
	a.beat()
	var after int64
	_ = r.s.DB.QueryRow(context.Background(), `SELECT at FROM executor_beats WHERE machine_id = ?`, a.ag.MachineID).Scan(&after)
	if after <= beatAt {
		t.Fatal("the beat did not go through")
	}
	a.hub.mu.Lock()
	errs := append([]string(nil), a.hub.errs...)
	a.hub.mu.Unlock()
	if len(errs) != 0 {
		t.Fatalf("the hub refused requests: %v", errs)
	}
	if n := len(exts(r.events(c.ID))); n < 200 {
		t.Fatalf("%d events journaled, want at least 200", n)
	}
}

// Scenario: the hub was down longer than grace — no mass move, the frames that piled up arrive.
func TestHubDownLongerThanGraceMovesNothing(t *testing.T) {
	r := newRig(t)
	name, f := newFeed(t)
	c, src := r.connection(name)
	a := r.machine("")
	before := r.bound(c, a)
	_ = r.machine("")
	a.hub.setDown(true)
	a.offline()
	f.add(3)
	r.eventually("frames pile up", func() bool { n, _, _ := a.m.Chain(src.ID); return n > 0 })
	r.s.Clock.Advance(10 * time.Minute)
	r.svc.LeadSince(r.s.Clock.Now()) // the hub came back
	r.tick()
	a.ag.Connect()
	a.hub.setDown(false)
	r.eventually("the frames arrive", func() bool { return len(r.events(c.ID)) == 3 })
	r.s.Clock.Advance(time.Minute)
	r.tick()
	if got := r.binding(c.ID); got.Machine != a.ag.MachineID || got.Epoch != before.Epoch {
		t.Fatalf("binding %+v, want it kept on a", got)
	}
}

// Scenario: a laptop slept 10 minutes — the connection moved, and on waking the laptop polls nothing before the list.
func TestLaptopThatSlept10MinutesPollsNothingBeforeTheList(t *testing.T) {
	r := newRig(t)
	name, f := newFeed(t)
	c, src := r.connection(name)
	a := r.machine("")
	r.bound(c, a)
	b := r.machine("")
	// The laptop sleeps: no link, no network.
	a.offline()
	a.hub.setDown(true)
	r.s.Clock.Advance(10 * time.Minute)
	r.tick()
	if got := r.binding(c.ID); got.Machine != b.ag.MachineID {
		t.Fatalf("binding %+v, want moved to b", got)
	}
	// It wakes before its network does: a poll begun before the wake ends, and then none begins.
	a.m.Woke()
	time.Sleep(60 * time.Millisecond)
	n0 := a.m.Polls(src.ID)
	time.Sleep(150 * time.Millisecond)
	if n := a.m.Polls(src.ID); n != n0 {
		t.Fatalf("the laptop polled %d times before it knew its bindings", n-n0)
	}
	a.hub.setDown(false)
	a.ag.Connect()
	r.eventually("the laptop stops the moved connection", func() bool { _, ok := a.m.Running()[c.ID]; return !ok })
	f.add(1)
	r.eventually("b journals it", func() bool { return len(r.events(c.ID)) == 1 })
}

// Scenario (Postgres in CI): commits and a new binding at once — every commit is ok, not_holder or conflict, nothing
// deadlocks.
func TestConcurrentCommitAndBind(t *testing.T) {
	r := newRig(t)
	name, _ := newFeed(t)
	c, src := r.connection(name)
	a := r.machine("")
	first := r.bound(c, a)
	b := r.machine("")
	ctx := context.Background()
	var wg sync.WaitGroup
	errs := make(chan error, 100)
	for i := range 20 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			st, _ := r.svc.State(ctx, src.ID)
			cm := hubproto.Commit{Connection: c.ID, Epoch: first.Epoch, Source: src.ID, BaseSeq: st.Seq, State: hubproto.FrameState{Cursor: strconv.Itoa(i)},
				Events: []hubproto.SourceEvent{{Type: "feed.item", Ext: "p" + strconv.Itoa(i)}}}
			cm.CommitID = hubproto.CommitID(cm.BaseSeq, cm.Events, cm.State)
			res, err := r.svc.Commit(ctx, a.ag.MachineID, cm)
			if err != nil {
				errs <- err
				return
			}
			switch res.Result {
			case hubproto.CommitOK, hubproto.CommitNotHolder, hubproto.CommitConflict, hubproto.CommitDuplicate:
			default:
				errs <- errors.New("result " + res.Result)
			}
		}()
		go func() {
			defer wg.Done()
			target := b.ag.MachineID
			if i%2 == 1 {
				target = a.ag.MachineID
			}
			if _, err := r.svc.Bind(ctx, c.ID, target, "test"); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if got := r.binding(c.ID); got.Epoch != first.Epoch+20 {
		t.Fatalf("epoch %d, want %d: every binding counts it on", got.Epoch, first.Epoch+20)
	}
}

// Scenario: the connection moves while the old holder has a chain — its tail gets not_holder, no event is lost.
func TestRebindWithALiveChainLosesNothing(t *testing.T) {
	r := newRig(t)
	name, f := newFeed(t)
	c, src := r.connection(name)
	a := r.machine("")
	r.bound(c, a)
	a.hub.setDown(true)
	f.add(3)
	r.eventually("a holds a frame", func() bool { n, _, _ := a.m.Chain(src.ID); return n >= 1 })
	f.add(2)
	r.eventually("a holds both", func() bool { _, _, _ = a.m.Chain(src.ID); return a.m.Polls(src.ID) > 3 })
	b := r.machine("")
	if _, err := r.svc.Bind(context.Background(), c.ID, b.ag.MachineID, "test"); err != nil {
		t.Fatal(err)
	}
	r.eventually("b journals all five", func() bool { return len(r.events(c.ID)) == 5 })
	a.hub.setDown(false)
	r.eventually("a's tail refused and dropped", func() bool { _, ok := a.m.Running()[c.ID]; return !ok })
	if got := exts(r.events(c.ID)); len(got) != 5 {
		t.Fatalf("events %v, want five, each once", got)
	}
	for _, n := range exts(r.events(c.ID)) {
		if n != 1 {
			t.Fatalf("events %v, want each once", exts(r.events(c.ID)))
		}
	}
}

// Scenario: an old frame comes again after a newer one was applied — the hub changes nothing and says where it is.
func TestOldFrameAgainAfterANewerOneChangesNothing(t *testing.T) {
	r := newRig(t)
	name, f := newFeed(t)
	c, src := r.connection(name)
	a := r.machine("")
	r.bound(c, a)
	f.add(1)
	r.eventually("frame 1", func() bool { return r.state(src.ID).Seq == 1 })
	f.add(1)
	r.eventually("frame 2", func() bool { return r.state(src.ID).Seq == 2 })
	var first hubproto.Commit
	for _, cm := range a.hub.commits() {
		if cm.BaseSeq == 0 {
			first = cm
		}
	}
	ans, _, err := a.hub.post(context.Background(), hubproto.SourcesBatch{Commits: []hubproto.Commit{first}})
	if err != nil || len(ans.Commits) != 1 {
		t.Fatal(err)
	}
	if res := ans.Commits[0]; res.Seq != 2 || res.Result == hubproto.CommitOK {
		t.Fatalf("result %+v, want the hub's seq 2 and nothing applied", res)
	}
	if st := r.state(src.ID); st.Seq != 2 || st.Cursor != "2" {
		t.Fatalf("state %+v", st)
	}
	if got := exts(r.events(c.ID)); len(got) != 2 {
		t.Fatalf("events %v", got)
	}
}

// Scenario: the chain at its ceiling — the poll stands, nothing is dropped, and the hub is told (paused, no move).
func TestChainCeilingPausesThePoll(t *testing.T) {
	r := newRig(t)
	name, f := newFeed(t)
	f.set(func(f *feed) { f.perPoll = 50 })
	c, src := r.connection(name)
	a := r.machine("")
	r.bound(c, a)
	a.hub.setDown(true)
	r.eventually("paused at the ceiling", func() bool { _, _, p := a.m.Chain(src.ID); return p })
	frames, _, _ := a.m.Chain(src.ID)
	polls := f.polls.Load()
	time.Sleep(150 * time.Millisecond)
	if f.polls.Load() != polls {
		t.Fatal("the poll went on at the ceiling")
	}
	if frames*hubproto.CommitEventsMax < hubproto.ChainEventsMax {
		t.Fatalf("%d frames at the ceiling", frames)
	}
	f.set(func(f *feed) { f.perPoll = 0 })
	a.m.Woke() // the next batch carries the beat with the paused source
	a.hub.setDown(false)
	r.eventually("the beat said paused", func() bool {
		a.hub.mu.Lock()
		defer a.hub.mu.Unlock()
		for _, bt := range a.hub.sent {
			if bt.Beat != nil {
				for _, s := range bt.Beat.Sources {
					if s.Status == hubproto.SourcePaused {
						return true
					}
				}
			}
		}
		return false
	})
	r.eventually("every item journaled", func() bool {
		f.mu.Lock()
		items := f.items
		f.mu.Unlock()
		return len(r.events(c.ID)) == items && items >= hubproto.ChainEventsMax
	})
}

// Scenario: a hundred empty polls — one folded frame.
func TestHundredEmptyPollsAreOneFrame(t *testing.T) {
	r := newRig(t)
	name, f := newFeed(t)
	f.set(func(f *feed) { f.bumpCursor = true })
	c, src := r.connection(name)
	a := r.machine("")
	r.bound(c, a)
	r.eventually("a hundred polls", func() bool { return a.m.Polls(src.ID) >= 100 })
	if n, _, _ := a.m.Chain(src.ID); n != 1 {
		t.Fatalf("%d frames, want one", n)
	}
	for _, cm := range a.hub.commits() {
		if cm.Source == src.ID {
			t.Fatalf("an empty frame went before %s", hubproto.EmptyCommitEvery)
		}
	}
	r.s.Clock.Advance(hubproto.EmptyCommitEvery)
	count := func() int {
		n := 0
		for _, cm := range a.hub.commits() {
			if cm.Source == src.ID {
				n++
			}
		}
		return n
	}
	r.eventually("the folded frame went", func() bool { return r.state(src.ID).Seq == 1 && count() >= 1 })
	if n := count(); n != 1 {
		t.Fatalf("%d commits, want one", n)
	}
	_ = c
}

func jsonUnmarshal(raw []byte, v any) error { return json.Unmarshal(raw, v) }
