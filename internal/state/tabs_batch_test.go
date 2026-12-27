package state

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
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

func TestTabBatchKeepsConcurrentLayoutEdits(t *testing.T) {
	r := newRig(t)
	const session = "tk-ws-x-pane-1-tab-1"
	file := r.writeLayout("ws-x", `{"root":{"type":"pane","id":"pane-1","tabs":[{"id":"tab-1","sessionName":"`+session+`","name":"old","panelType":"claude-code"}]}}`)
	apply := func(state string) {
		t.Helper()
		if err := r.s.ApplyTabBatch([]TabBatchOp{{Kind: TabBatchCliStatus, SessionName: session, CliState: state}}); err != nil {
			t.Fatal(err)
		}
	}
	apply("busy")
	// A same-size edit with the old timestamp must still invalidate the tree.
	before, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	r.writeLayout("ws-x", strings.Replace(string(data), `"old"`, `"new"`, 1))
	if err := os.Chtimes(file, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	apply("idle")
	if got := tabBySession(r.s.Layout("ws-x"), session); got.String("name") != "new" || got.String("cliState") != "idle" {
		t.Fatal("a status update erased an external edit")
	}
	// The status writer and an ordinary writer serialize on the same lock.
	done := make(chan error, 1)
	go func() { done <- r.s.UpdateTabAgentSummary(session, Claude, "new title") }()
	apply("busy")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := tabBySession(r.s.Layout("ws-x"), session); got.String("claudeSummary") != "new title" || got.String("cliState") != "busy" {
		t.Fatal("a concurrent edit was lost")
	}
	apply("busy")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	apply("idle")
	if r.s.Layout("ws-x") != nil {
		t.Fatal("late status recreated a deleted layout")
	}
}

func TestTabBatchRecoveryChecksCurrentTab(t *testing.T) {
	r := newRig(t)
	r.writeLayout("ws-x", `{"root":{"type":"pane","tabs":[
		{"id":"tab-1","sessionName":"tk-ws-x-pane-1-tab-1","panelType":"claude-code","name":"changed","claudeJsonlPath":"old"},
		{"id":"tab-2","sessionName":"tk-ws-x-pane-1-tab-2","panelType":"claude-code","agentState":{"providerId":"claude","sessionId":"live"}},
		{"id":"tab-3","sessionName":"tk-ws-x-pane-1-tab-3","panelType":"codex-cli"},
		{"id":"tab-4","sessionName":"tk-ws-x-pane-1-tab-4","panelType":"claude-code","claudeJsonlPath":"new"}
	]}}`)
	var ops []TabBatchOp
	for i := 1; i <= 5; i++ {
		id := fmt.Sprintf("tab-%d", i)
		repair := &TabRecovery{TabID: id, SessionID: "recovered", JSONLPath: "path"}
		if i == 1 {
			repair.PreviousPath = "old"
		}
		ops = append(ops, TabBatchOp{Kind: TabBatchRecoverSession, SessionName: "tk-ws-x-pane-1-" + id, Recovery: repair})
	}
	if err := r.s.ApplyTabBatch(ops); err != nil {
		t.Fatal(err)
	}
	tabs := AllTabs(r.s.Layout("ws-x"))
	for i, op := range ops {
		if op.Recovery.Matched != (i == 0) {
			t.Fatalf("unexpected recovery of %s: %+v", op.SessionName, op.Recovery)
		}
	}
	if len(tabs) != 4 || tabs[0].String("name") != "changed" || tabs[0].String("claudeSessionId") != "recovered" ||
		tabs[1].Object("agentState").String("sessionId") != "live" || tabs[2].Has("agentState") || tabs[3].String("claudeJsonlPath") != "new" {
		t.Fatal("lost an edit or revived a deleted tab")
	}
}

func TestBatchLayoutLimitsAndIdleRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(Config{})
		check := func(want int, first string) {
			t.Helper()
			// A timer is another writer even inside a virtual clock.
			s.cacheMu.Lock()
			defer s.cacheMu.Unlock()
			if len(s.batchLayouts) != want || (want > 0 && s.batchLayouts[0].wsID != first) {
				t.Fatalf("want %d cached layouts starting with %q, got %v", want, first, s.batchLayouts)
			}
		}
		for i := range maxBatchLayouts + 1 {
			s.keepBatchLayout(&batchLayout{wsID: fmt.Sprint(i), size: 12})
		}
		check(maxBatchLayouts, "1")
		s.keepBatchLayout(&batchLayout{wsID: "big", size: maxBatchLayoutBytes})
		s.keepBatchLayout(&batchLayout{wsID: "huge", size: maxBatchLayoutBytes + 1})
		check(1, "big")
		time.Sleep(batchLayoutIdle)
		synctest.Wait()
		check(0, "")
	})
}

func TestOwnedTabBatchUsesOnlyChangedFields(t *testing.T) {
	r := newRig(t)
	const session = "tk-ws-x-pane-1-tab-1"
	agent := &fakeAgent{answer: func(_ string, body map[string]any) (int, string) {
		if set, ok := body["set"].(map[string]any); ok && set["cliState"] == "idle" {
			return 502, `{"ok":false}`
		}
		return 200, `{"ok":true}`
	}}
	agent.start(t, r.data)
	r.writeLayout("ws-x", `{"stateVersion":7,"root":{"type":"pane","tabs":[{"id":"tab-1","sessionName":"`+session+`","name":"kept","cliState":"idle","lastEventName":null}]}}`)
	ops := []TabBatchOp{{Kind: TabBatchCliStatus, SessionName: session, CliState: "busy"}}
	for range 2 {
		if err := r.s.ApplyTabBatch(ops); err != nil {
			t.Fatal(err)
		}
	}
	if r.s.Layout("ws-x").Has("stateDirty") {
		t.Fatal("accepted patch marked dirty")
	}
	ops[0].CliState = "idle"
	if err := r.s.ApplyTabBatch(ops); err != nil {
		t.Fatal(err)
	}
	stored := r.s.Layout("ws-x")
	if dirty, _ := stored.Get("stateDirty"); dirty != true || tabBySession(stored, session).String("name") != "kept" {
		t.Fatal("refusal lost the dirty marker or another field")
	}
	agent.mu.Lock()
	defer agent.mu.Unlock()
	if len(agent.requests) != 2 {
		t.Fatalf("got %d requests, want one per real change", len(agent.requests))
	}
	for _, req := range agent.requests {
		set, _ := req["set"].(map[string]any)
		if req["_route"] != "/state/patch" || req["sessionName"] != session || len(set) != 1 || set["cliState"] == nil {
			t.Fatal("unexpected patch")
		}
	}
}

func BenchmarkBusyLayoutStatus(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "workspaces", "ws-x")
	if err := os.MkdirAll(path, 0o700); err != nil {
		b.Fatal(err)
	}
	var tabs []any
	for i := range 512 {
		id := fmt.Sprintf("tab-%d", i)
		tabs = append(tabs, jsvalue.NewObject("id", id, "panelType", "claude-code", "sessionName", "tk-ws-x-pane-1-"+id, "name", strings.Repeat("x", 256)))
	}
	layout := jsvalue.NewObject("root", jsvalue.NewObject("type", "pane", "tabs", tabs))
	if err := writeAtomic(filepath.Join(path, "layout.json"), layout); err != nil {
		b.Fatal(err)
	}
	s := New(Config{Tmux: newFakeTmux(dir), DataDir: dir})
	ops := []TabBatchOp{{Kind: TabBatchCliStatus, SessionName: "tk-ws-x-pane-1-tab-1"}}
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		ops[0].CliState = []string{"busy", "idle"}[i%2]
		if err := s.ApplyTabBatch(ops); err != nil {
			b.Fatal(err)
		}
	}
}
