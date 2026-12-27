package state

import (
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"testing"
)

func TestReplaceAgentKeepsTabAndFencesLogin(t *testing.T) {
	r := newRig(t)
	session := "tk-ws-a1-pane-b2-tab-c3"
	r.writeLayout("ws-a1", `{"root":{"type":"pane","id":"pane-b2","activeTabId":"tab-c3","tabs":[{"id":"tab-c3","sessionName":"`+session+`","name":"Saved","order":0,"panelType":"claude-code","meta":{"launch":{"model":"old","profile":"first"},"mode":"automation"}}]},"activePaneId":"pane-b2","updatedAt":"2026-09-25T00:00:00.000Z"}`)
	launch := jsvalue.NewObject("model", "new", "effort", "high")
	if err := r.s.ReplaceAgent(session, "claude-code", "other", "codex-cli", launch, true); err == nil {
		t.Fatal("accepted changed account")
	}
	if err := r.s.ReplaceAgent(session, "claude-code", "first", "codex-cli", launch, true); err != nil {
		t.Fatal(err)
	}
	got := root(r.readFile("workspaces/ws-a1/layout.json"))
	list := tabsOf(got)
	if got.String("activeTabId") != "tab-c3" || len(list) != 1 || list[0].String("panelType") != "codex-cli" || list[0].String("name") != "Saved" || list[0].String("sessionName") != session {
		t.Fatalf("original tab lost: %s", jsvalue.Stringify(got, ""))
	}
	meta := list[0].Object("meta")
	if meta.String("mode") != "automation" || meta.Object("launch").String("effort") != "high" || meta.Object("launch").Has("profile") {
		t.Fatal("stale login or lost metadata")
	}
	if err := r.s.ReplaceAgent(session, "claude-code", "first", "codex-cli", launch, true); err == nil {
		t.Fatal("stale session allowed")
	}
}
