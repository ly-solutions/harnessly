package state

import (
	"os"
	"path/filepath"
	"testing"
)

func TestApplyTabBatchSingleWriteAndNoOp(t *testing.T) {
	r := newRig(t)
	wsID := "ws-batch"
	layoutDir := filepath.Join(r.data, "workspaces", wsID)
	if err := os.MkdirAll(layoutDir, 0o700); err != nil {
		t.Fatal(err)
	}
	raw := `{"root":{"type":"pane","id":"pane-1","tabs":[` +
		`{"id":"tab-1","sessionName":"tk-ws-batch-pane-1-tab-1","panelType":"claude-code","cliState":"busy"},` +
		`{"id":"tab-2","sessionName":"tk-ws-batch-pane-1-tab-2","panelType":"claude-code","cliState":"busy"},` +
		`{"id":"tab-3","sessionName":"tk-ws-batch-pane-1-tab-3","panelType":"codex-cli","cliState":"idle"}` +
		`],"activeTabId":"tab-1"},"activePaneId":"pane-1"}`
	if err := os.WriteFile(filepath.Join(layoutDir, "layout.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	r.rec.events = nil
	ops := []TabBatchOp{
		{SessionName: "tk-ws-batch-pane-1-tab-1", Kind: TabBatchCliStatus, CliState: "idle", LastEventName: "Stop"},
		{SessionName: "tk-ws-batch-pane-1-tab-2", Kind: TabBatchCliStatus, CliState: "ready-for-review", LastEventName: "Stop"},
		{SessionName: "tk-ws-batch-pane-1-tab-1", Kind: TabBatchAgentState, Provider: Claude, AgentState: AgentState{Summary: Value("done")}},
		{SessionName: "tk-ws-batch-pane-1-tab-3", Kind: TabBatchCliStatus, CliState: "idle", LastEventName: nil},
	}
	if err := r.s.ApplyTabBatch(ops); err != nil {
		t.Fatalf("ApplyTabBatch: %v", err)
	}

	layoutBroadcasts := 0
	for _, ev := range r.rec.events {
		if m, ok := ev.(map[string]any); ok && m["type"] == "layout" && m["workspaceId"] == wsID {
			layoutBroadcasts++
		}
	}
	if layoutBroadcasts != 1 {
		t.Fatalf("expected exactly 1 layout broadcast for workspace batch, got %d (events=%v)", layoutBroadcasts, r.rec.events)
	}

	layout := r.s.Layout(wsID)
	if layout == nil {
		t.Fatal("layout missing after batch")
	}
	t1 := tabBySession(layout, "tk-ws-batch-pane-1-tab-1")
	t2 := tabBySession(layout, "tk-ws-batch-pane-1-tab-2")
	if t1.String("cliState") != "idle" || t1.String("lastEventName") != "Stop" || t1.String("claudeSummary") != "done" {
		t.Fatalf("unexpected tab-1 after batch: %v", t1)
	}
	if t2.String("cliState") != "ready-for-review" {
		t.Fatalf("unexpected tab-2 after batch: %v", t2)
	}

	// Re-applying identical state must be a complete no-op (no write, no broadcast).
	r.rec.events = nil
	if err := r.s.ApplyTabBatch(ops); err != nil {
		t.Fatalf("no-op ApplyTabBatch: %v", err)
	}
	if len(r.rec.events) != 0 {
		t.Fatalf("expected 0 broadcasts for no-op batch, got %v", r.rec.events)
	}
}
