package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// managedPoller gives one new item per poll while on.
type managedPoller struct{}

var (
	managedMu    sync.Mutex
	managedItems int
)

func init() { Register(managedPoller{}) }

func (managedPoller) Spec() Spec {
	return Spec{ID: "managed-test", Kind: Feed, Title: T("t", "t"), Summary: T("t", "t"), Events: []string{"feed.item"},
		Fields: []Field{{ID: "x", Type: FieldText, Optional: true, Label: T("x", "x")}}}
}
func (managedPoller) Check(context.Context, Instance) (Account, error) { return Account{}, nil }
func (managedPoller) Interval(Instance) time.Duration                  { return time.Minute }
func (managedPoller) Poll(_ context.Context, _ Instance, from Cursor) ([]Event, Cursor, error) {
	managedMu.Lock()
	defer managedMu.Unlock()
	last, _ := strconv.Atoi(string(from))
	var evs []Event
	for i := last + 1; i <= managedItems; i++ {
		evs = append(evs, Event{Type: "feed.item", ID: "i" + strconv.Itoa(i)})
	}
	return evs, Cursor(strconv.Itoa(managedItems)), nil
}

// scriptedHub answers commits by a function and records them.
type scriptedHub struct {
	mu       sync.Mutex
	down     bool
	answer   func(c hubproto.Commit) hubproto.CommitResult
	bindings *hubproto.BindingList
	lose     bool
	got      []hubproto.Commit
}

func (h *scriptedHub) Send(_ context.Context, b hubproto.SourcesBatch) (hubproto.SourcesAnswer, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.down {
		return hubproto.SourcesAnswer{}, errors.New("away")
	}
	ans := hubproto.SourcesAnswer{Bindings: h.bindings}
	for _, c := range b.Commits {
		h.got = append(h.got, c)
		ans.Commits = append(ans.Commits, h.answer(c))
	}
	if h.lose {
		h.lose = false
		return hubproto.SourcesAnswer{}, errors.New("answer lost")
	}
	return ans, nil
}

func managedRig(t *testing.T, hub *scriptedHub) (*Managed, hubproto.Binding) {
	t.Helper()
	svc := New(t.TempDir(), nil, nil)
	m := svc.Managed()
	m.Hub, m.Every, m.SendEvery, m.Caps = hub, 10*time.Millisecond, time.Hour, []string{}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); m.Wait() })
	m.Start(ctx)
	b := hubproto.Binding{Connection: "c1", Epoch: 1, Kind: "connector", Config: map[string]string{"connector": "managed-test"}, SourceClass: hubproto.ClassCursor,
		Sources: []hubproto.BoundSource{{ID: "s1", Version: "v1", Spec: json.RawMessage(`{}`)}}}
	m.Bind(b)
	return m, b
}

// An old frame answered with a newer seq of the hub (the frames after it applied already): the executor drops what is
// applied and goes on with the next frame, without a reset or a poll from the start.
func TestManagedOldFrameAnsweredWithANewerSeqGoesOn(t *testing.T) {
	hub := &scriptedHub{down: true}
	m, _ := managedRig(t, hub)
	for i := 1; i <= 3; i++ {
		managedMu.Lock()
		managedItems = i
		managedMu.Unlock()
		waitFor(t, "frame "+strconv.Itoa(i), func() bool { n, _, _ := m.Chain("s1"); return n == i })
	}
	polls := m.Polls("s1")
	hub.mu.Lock()
	hub.down = false
	hub.answer = func(c hubproto.Commit) hubproto.CommitResult {
		if c.BaseSeq == 0 {
			// frames 0 and 1 were applied while their answers were lost
			return hubproto.CommitResult{Source: c.Source, CommitID: c.CommitID, Result: hubproto.CommitConflict, Seq: 2, State: &hubproto.SourceState{Seq: 2, Cursor: "2"}}
		}
		return hubproto.CommitResult{Source: c.Source, CommitID: c.CommitID, Result: hubproto.CommitOK, Seq: c.BaseSeq + 1}
	}
	hub.mu.Unlock()
	for range 3 {
		if _, err := m.SendOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	n, seq, _ := m.Chain("s1")
	if n != 0 || seq != 3 {
		t.Fatalf("chain %d frames at seq %d, want empty at 3", n, seq)
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if len(hub.got) != 2 || hub.got[1].BaseSeq != 2 {
		t.Fatalf("commits %+v, want frame 0 then frame 2", hub.got)
	}
	if m.Polls("s1") < polls {
		t.Fatal("the source was restarted")
	}
}

func TestManagedCommitResumesFromHubAfterSignInChanges(t *testing.T) {
	// Drive the sender one batch at a time; the real polling loop still writes the chain.
	m := New(t.TempDir(), nil, nil).Managed()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); m.Wait() })
	m.ctx, m.Every = ctx, 10*time.Millisecond
	h := &scriptedHub{}
	m.Hub = h
	b := hubproto.Binding{Connection: "c1", Epoch: 1, Version: 7, Kind: "mcp", Config: map[string]string{"connector": "managed-test"}, SourceClass: hubproto.ClassCursor,
		Sources: []hubproto.BoundSource{{ID: "s1", Version: "v1", Spec: json.RawMessage(`{}`)}}}
	setItems := func(n int) {
		managedMu.Lock()
		managedItems = n
		managedMu.Unlock()
	}
	await := func(frames int, seq int64) {
		t.Helper()
		waitFor(t, "pending frames", func() bool { n, s, _ := m.Chain("s1"); return n == frames && s == seq })
	}
	send := func() {
		t.Helper()
		if sent, err := m.SendOnce(ctx); err != nil || !sent {
			t.Fatalf("expected a commit, sent=%v: %v", sent, err)
		}
	}
	answer := func(result string, seq int64) func(hubproto.Commit) hubproto.CommitResult {
		return func(c hubproto.Commit) hubproto.CommitResult {
			return hubproto.CommitResult{Source: c.Source, CommitID: c.CommitID, Result: result, Seq: seq}
		}
	}
	setItems(1)
	m.Sync(&hubproto.BindingList{Version: "first", Bindings: []hubproto.Binding{b}})
	await(1, 0)
	h.answer, h.lose = answer(hubproto.CommitOK, 1), true
	if _, err := m.SendOnce(ctx); err == nil {
		t.Fatal("the first acknowledgement should be lost")
	}
	h.answer = answer(hubproto.CommitDuplicate, 1)
	send()
	await(0, 1)
	if h.got[0].ConnectionVersion != b.Version || !reflect.DeepEqual(h.got[0], h.got[1]) {
		t.Fatalf("retry changed the persisted frame: %+v then %+v", h.got[0], h.got[1])
	}

	setItems(2)
	await(1, 1)
	fresh := b
	fresh.Version++
	fresh.Sources = []hubproto.BoundSource{{ID: "s1", Version: "v1", Spec: json.RawMessage(`{}`), State: hubproto.SourceState{Seq: 1, Cursor: "1"}}}
	h.answer, h.bindings = answer(hubproto.CommitChanged, 1), &hubproto.BindingList{Version: "new", Bindings: []hubproto.Binding{fresh}}
	send()
	await(1, 1)
	h.answer, h.bindings = answer(hubproto.CommitOK, 2), nil
	send()
	await(0, 2)
	old, next := h.got[2], h.got[3]
	if old.ConnectionVersion != b.Version || next.ConnectionVersion != fresh.Version || next.Epoch != old.Epoch ||
		next.BaseSeq != 1 || next.State.Cursor != "2" || len(next.Events) != 1 || next.Events[0].Ext != "i2" {
		t.Fatalf("did not reread from the hub's committed cursor: old %+v, next %+v", old, next)
	}
}

// A machine whose hub never spoke the protocol sends nothing at all.
func TestManagedSendsNothingBeforeTheHubSpeaks(t *testing.T) {
	hub := &scriptedHub{answer: func(c hubproto.Commit) hubproto.CommitResult { return hubproto.CommitResult{} }}
	svc := New(t.TempDir(), nil, nil)
	m := svc.Managed()
	m.Hub = hub
	ctx, cancel := context.WithCancel(context.Background())
	defer func() { cancel(); m.Wait() }()
	m.Start(ctx)
	if sent, err := m.SendOnce(ctx); sent || err != nil {
		t.Fatalf("sent %v %v", sent, err)
	}
}

func TestDefaultMaterializeMergesTheConfigs(t *testing.T) {
	id, cfg, err := DefaultMaterialize(context.Background(), hubproto.Binding{Config: map[string]string{"connector": "rss", "every": "5"}},
		hubproto.BoundSource{ID: "s", Spec: json.RawMessage(`{"config":{"url":"https://example.com/f"}}`)})
	if err != nil || id != "rss" || cfg["url"] != "https://example.com/f" || cfg["every"] != "5" || cfg["connector"] != "" {
		t.Fatalf("%s %v %v", id, cfg, err)
	}
}

func TestManagedExclusiveOriginDirectoryBeforeFirstSignIn(t *testing.T) {
	svc := New(t.TempDir(), nil, nil)
	m := svc.Managed()
	b := hubproto.Binding{Connection: "c1", Epoch: 1, Kind: "connector", Config: map[string]string{"connector": "managed-test", hubproto.ConfigOriginID: "cx1"}, SourceClass: hubproto.ClassExclusive, OnOrigin: true}
	bs := hubproto.BoundSource{ID: "s1"}
	dir := func() string {
		src, err := m.newSource(context.Background(), b, bs, DefaultMaterialize)
		if err != nil {
			t.Fatal(err)
		}
		return src.in.Dir
	}
	if got := dir(); got != svc.dataDir("cx1") {
		t.Fatal("did not select original directory before first sign-in", got)
	}
	b.OnOrigin = false
	if got := dir(); got != filepath.Join(m.dir, "data", "s1") {
		t.Fatal("used another machine's original directory", got)
	}
}

func TestManagedToolsSupersedePendingCatalog(t *testing.T) {
	m := New(t.TempDir(), nil, nil).Managed()
	b := hubproto.Binding{Connection: "c", Epoch: 1, Version: 2}
	old := &mconn{b: b}
	holder := &mconn{b: b}
	m.conns[b.Connection] = holder
	a := []hubproto.ConnTool{{Name: "current"}}
	holder.tools.sent = hubproto.ToolsHash(a)
	stale := hubproto.ConnTools{Connection: "c", Epoch: 1, Hash: "obsolete"}
	holder.tools.pending = &stale
	m.ListTools = func(context.Context, hubproto.Binding) ([]hubproto.ConnTool, error) { return a, nil }
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	m.refreshTools(ctx, old)
	if holder.tools.pending != &stale || ctx.Err() != nil {
		t.Fatal("a replaced binding published its tools")
	}
	done := make(chan struct{})
	go func() { defer close(done); m.refreshTools(ctx, holder) }()
	select {
	case <-m.kick:
	case <-ctx.Done():
		t.Error("catalog reverted while an earlier list was in flight but no correction was queued")
	}
	cancel()
	<-done
	m.toolsSentLocked([]hubproto.ConnTools{stale})
	if got := m.pendingToolsLocked(); len(got) != 1 || got[0].Hash != hubproto.ToolsHash(a) || got[0].Tools[0].Name != "current" {
		t.Fatalf("wrong pending catalog: %+v", got)
	}
	m.toolsSentLocked(m.pendingToolsLocked())
	if holder.tools.pending != nil {
		t.Fatal("acknowledged tools still pending")
	}
}

func TestManagedCallCannotReusePreviousSignIn(t *testing.T) {
	m := New(t.TempDir(), nil, nil).Managed()
	b := hubproto.Binding{Connection: "c", Epoch: 1, Version: 1}
	m.conns["c"] = &mconn{b: b}
	calls := 0
	m.Caller = func(context.Context, hubproto.Binding, string, json.RawMessage) (json.RawMessage, error) {
		calls++
		return json.RawMessage("{}"), nil
	}
	req := hubproto.ConnCall{Connection: "c", CallID: "single", Tool: "lookup", Version: 1, Epoch: 1}
	for range 2 {
		if got := m.Call(context.Background(), req); got.Outcome != hubproto.CallOK {
			t.Fatalf("first attempt: %v", got.Outcome)
		}
	}
	b.Version++
	req.Version = b.Version
	m.conns["c"] = &mconn{b: b}
	if got := m.Call(context.Background(), req); got.Outcome != hubproto.CallChanged || len(got.Result) != 0 || calls != 1 {
		t.Fatalf("rebound call: %v, dispatched %d times", got.Outcome, calls)
	}
}
