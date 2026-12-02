package mcprecipe

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// The managed path (HRN-1822 stage 1, docs/hub/sources.md): the recipe's memo rides in the frame with its cursor, so a
// frame the hub did not take is polled again from the hub's state and its events are told again; a frame it took is
// never told twice.

type frameHub struct {
	mu      sync.Mutex
	down    bool
	refuse  bool // answer the next frame with events as a conflict at the last state taken
	refused int
	last    hubproto.SourceState
	ext     []string
}

func (h *frameHub) Send(_ context.Context, b hubproto.SourcesBatch) (hubproto.SourcesAnswer, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.down {
		return hubproto.SourcesAnswer{}, errors.New("away")
	}
	var ans hubproto.SourcesAnswer
	for _, c := range b.Commits {
		if c.BaseSeq != h.last.Seq || (h.refuse && len(c.Events) > 0) {
			if h.refuse && len(c.Events) > 0 {
				h.refused++
			}
			h.refuse = false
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

func (h *frameHub) told() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.ext...)
}

func waitTrue(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestManagedFrameNotTakenIsToldAgainTakenOnceOnly(t *testing.T) {
	f := &srcMCP{jobs: []map[string]any{{"id": "j1"}}}
	Service = f
	defer func() { Service = nil }()
	raw, _ := json.Marshal(Recipe{Trigger: "job.new", Tool: "list_jobs", Items: "jobs", ID: "id"})
	hub := &frameHub{}
	svc := connectors.New(t.TempDir(), nil, nil)
	m := svc.Managed()
	m.Hub, m.Every, m.SendEvery, m.Caps = hub, 10*time.Millisecond, time.Hour, []string{}
	ctx, cancel := context.WithCancel(context.Background())
	defer func() { cancel(); m.Wait() }()
	m.Start(ctx)
	m.Bind(hubproto.Binding{Connection: "c1", Epoch: 1, Kind: "connector", SourceClass: hubproto.ClassCursor,
		Config:  map[string]string{"connector": ID, "server": "gen", "recipe": string(raw)},
		Sources: []hubproto.BoundSource{{ID: "s1", Version: "v1", Spec: json.RawMessage(`{}`)}}})
	send := func() {
		for range 4 {
			if _, err := m.SendOnce(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
	}
	waitTrue(t, "the first poll", func() bool { return m.Polls("s1") > 0 })
	send()
	f2 := map[string]any{"id": "j2"}
	hub.mu.Lock()
	hub.refuse = true
	hub.mu.Unlock()
	f.mu.Lock()
	f.jobs = append(f.jobs, f2)
	f.mu.Unlock()
	// The frame with j2 is refused; the source starts again from the hub's state and tells j2 again; that one is taken.
	waitTrue(t, "j2 taken", func() bool { send(); return len(hub.told()) > 0 })
	polls := m.Polls("s1")
	waitTrue(t, "more polls", func() bool { return m.Polls("s1") > polls+3 })
	send()
	hub.mu.Lock()
	refused := hub.refused
	hub.mu.Unlock()
	if refused != 1 {
		t.Fatalf("the hub refused %d frames with j2, want 1", refused)
	}
	if got := hub.told(); len(got) != 1 {
		t.Fatalf("told %v, want j2 once", got)
	}
}
