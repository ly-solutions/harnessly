package status

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/tmux"
)

type batchFakeLayouts struct {
	fakeLayouts
	bmu     sync.Mutex
	batches [][]TabUpdate
}

func (b *batchFakeLayouts) ApplyTabUpdates(updates []TabUpdate) error {
	b.bmu.Lock()
	defer b.bmu.Unlock()
	cp := append([]TabUpdate(nil), updates...)
	b.batches = append(b.batches, cp)
	return nil
}

type countingTmux struct {
	fakeTmux
	cmu   sync.Mutex
	reads int
}

func (c *countingTmux) ReadAllPanes() (map[string]tmux.PaneInfo, bool) {
	c.cmu.Lock()
	c.reads++
	c.cmu.Unlock()
	return c.fakeTmux.ReadAllPanes()
}

func TestPersistQueueCoalescesAndBatches(t *testing.T) {
	bl := &batchFakeLayouts{}
	m := New(Deps{Layouts: bl, Tmux: &fakeTmux{}}, &recorder{})

	// Enqueue multiple updates before persistLoop drains them: duplicate CliStatus for tab-1 coalesces.
	m.persistToLayout(&Entry{TmuxSession: "s-1", CliState: Busy})
	m.persistToLayout(&Entry{TmuxSession: "s-2", CliState: Idle})
	m.persistToLayout(&Entry{TmuxSession: "s-1", CliState: ReadyForReview})
	m.storeAgentState("s-1", agents.Claude, Some("sid-1"), Some("/tmp/a.jsonl"), Opt[string]{}, Opt[string]{})

	batch := m.drainPersist()
	if len(batch) != 3 {
		t.Fatalf("expected 3 coalesced ops, got %d: %+v", len(batch), batch)
	}
	if batch[0].Session != "s-1" || batch[0].Kind != TabUpdateCliStatus || batch[0].CliState != ReadyForReview {
		t.Fatalf("expected coalesced CliStatus for s-1 = ready-for-review, got %+v", batch[0])
	}
	if batch[1].Session != "s-2" || batch[1].CliState != Idle {
		t.Fatalf("expected s-2 idle, got %+v", batch[1])
	}
	if batch[2].Session != "s-1" || batch[2].Kind != TabUpdateAgentState || batch[2].SessionID.Value() != "sid-1" {
		t.Fatalf("expected agent state op for s-1, got %+v", batch[2])
	}

	m.flushPersistBatch(batch)
	if len(bl.batches) != 1 || len(bl.batches[0]) != 3 {
		t.Fatalf("expected 1 batch of 3 updates, got %+v", bl.batches)
	}
}

func TestResolveUnknownBatchReadsTmuxOnce(t *testing.T) {
	bl := &batchFakeLayouts{
		fakeLayouts: fakeLayouts{
			ws: []Workspace{{ID: "ws-1"}},
			tabs: map[string][]Tab{
				"ws-1": {
					{ID: "tab-1", SessionName: "tk-ws-1-pane-1-tab-1", PanelType: Some(agents.ClaudePanel), CliState: Busy},
					{ID: "tab-2", SessionName: "tk-ws-1-pane-1-tab-2", PanelType: Some(agents.ClaudePanel), CliState: Busy},
					{ID: "tab-3", SessionName: "tk-ws-1-pane-1-tab-3", PanelType: Some(agents.ClaudePanel), CliState: Busy},
				},
			},
		},
	}
	tm := &countingTmux{fakeTmux: fakeTmux{panes: map[string]tmux.PaneInfo{}}}
	m := New(Deps{
		Layouts: bl,
		Tmux:    tm,
		Procs:   fakeProcs{},
	}, &recorder{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		bl.bmu.Lock()
		total := 0
		for _, b := range bl.batches {
			total += len(b)
		}
		bl.bmu.Unlock()
		if total >= 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	tm.cmu.Lock()
	reads := tm.reads
	tm.cmu.Unlock()
	// 1 ReadAllPanes in scanAll + 1 in resolveUnknownBatch (not 1 + 3).
	if reads > 2 {
		t.Fatalf("expected at most 2 ReadAllPanes calls for 3 unknown tabs, got %d", reads)
	}
}
