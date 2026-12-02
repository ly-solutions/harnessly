package imap

import (
	"context"
	"errors"
	"maps"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// HRN-1822 stage 5: on the hub's path a mailbox runs IDLE as a watcher, its batches committed as frames; when its holder
// is lost, another machine goes on from the hub's cursor (catching up by UID), each letter told once.

// idleHub is the hub of one source: it applies frames on its seq (CAS) and keeps the events' ids.
type idleHub struct {
	mu   sync.Mutex
	last hubproto.SourceState
	ext  []string
}

func (h *idleHub) Send(_ context.Context, b hubproto.SourcesBatch) (hubproto.SourcesAnswer, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var ans hubproto.SourcesAnswer
	for _, c := range b.Commits {
		if c.BaseSeq != h.last.Seq {
			st := h.last
			ans.Commits = append(ans.Commits, hubproto.CommitResult{Source: c.Source, CommitID: c.CommitID, Result: hubproto.CommitConflict, Seq: st.Seq, State: &st})
			continue
		}
		for _, e := range c.Events {
			h.ext = append(h.ext, e.Ext)
		}
		h.last = hubproto.SourceState{Seq: c.BaseSeq + 1, Cursor: c.State.Cursor, Memo: c.State.Memo}
		ans.Commits = append(ans.Commits, hubproto.CommitResult{Source: c.Source, CommitID: c.CommitID, Result: hubproto.CommitOK, Seq: c.BaseSeq + 1})
	}
	return ans, nil
}

func (h *idleHub) state() (hubproto.SourceState, []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.last, append([]string(nil), h.ext...)
}

func count(list []string, v string) int {
	n := 0
	for _, x := range list {
		if x == v {
			n++
		}
	}
	return n
}

func TestManagedMailboxRunsIdleAndMovesWithoutLoss(t *testing.T) {
	debugf = func(string, ...any) {}
	prev := recheck
	recheck = time.Hour // a letter arrives by IDLE, not by a recheck
	t.Cleanup(func() { recheck, debugf = prev, nil })
	f := newFake(t)
	hub := &idleHub{}
	cfg := maps.Clone(f.instance("c1").Config)
	cfg["connector"] = ID
	holder := func(epoch int64) (*connectors.Managed, context.CancelFunc) {
		svc := connectors.New(t.TempDir(), nil, nil)
		m := svc.Managed()
		m.Hub, m.SendEvery, m.EmptyEvery, m.Caps = hub, 10*time.Millisecond, 10*time.Millisecond, []string{}
		m.ConnField = func(_ context.Context, _, field string) (string, error) {
			if field == "password" {
				return "password", nil
			}
			return "", errors.New("no such field")
		}
		ctx, cancel := context.WithCancel(context.Background())
		m.Start(ctx)
		st, _ := hub.state()
		m.Bind(hubproto.Binding{Connection: "c1", Epoch: epoch, Kind: "connector", Config: cfg, SourceClass: hubproto.ClassCursor,
			Secrets: []string{"password"}, Sources: []hubproto.BoundSource{{ID: "s1", Version: "v1", Spec: []byte(`{}`), State: st}}})
		return m, func() { cancel(); m.Wait() }
	}
	wait := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	m1, stop1 := holder(1)
	wait("the mailbox learned", func() bool { st, _ := hub.state(); return st.Cursor != "" })
	runs := m1.Polls("s1")
	f.deliver("INBOX", letterRaw("a@example.org", "Ann <ann@example.org>", "A", "", "a"))
	wait("letter A", func() bool { _, ext := hub.state(); return count(ext, "a@example.org") == 1 })
	if got := m1.Polls("s1"); got != runs {
		t.Fatalf("the watcher ran %d times more: the letter came by a new run, not by IDLE", got-runs)
	}
	// The holder is lost; another machine takes the binding with the hub's state.
	stop1()
	f.deliver("INBOX", letterRaw("b@example.org", "Bob <bob@example.org>", "B", "", "b"))
	_, stop2 := holder(2)
	defer stop2()
	wait("letter B on the new holder", func() bool { _, ext := hub.state(); return count(ext, "b@example.org") == 1 })
	f.deliver("INBOX", letterRaw("c@example.org", "Cid <cid@example.org>", "C", "", "c"))
	wait("letter C by IDLE on the new holder", func() bool { _, ext := hub.state(); return count(ext, "c@example.org") == 1 })
	_, ext := hub.state()
	for _, id := range []string{"a@example.org", "b@example.org", "c@example.org"} {
		if count(ext, id) != 1 {
			t.Fatalf("letter %s told %d times: %v", id, count(ext, id), ext)
		}
	}
}
