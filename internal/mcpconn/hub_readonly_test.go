package mcpconn

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// A read-only hub (a Dot worker on a foreign source) reads and nothing more: it lists no tool that changes
// connections, refuses them by name, calls only a read (a tool marked read-only, or an unmarked one whose name and
// arguments read: HRN-1982) and sends an API only GET.
func TestReadOnlyHubOnlyReads(t *testing.T) {
	ctx := context.Background()
	remote := &managedTestHub{rows: []hubproto.RemoteConn{{ID: "conn_radar", Name: "Radar", Held: true, Online: true, Version: 1,
		Tools: []hubproto.ConnTool{
			{Name: "list_events", Annotations: json.RawMessage(`{"readOnlyHint":true}`)},
			{Name: "restart_pod", Annotations: json.RawMessage(`{"readOnlyHint":true}`)},
			{Name: "get_logs"},
			{Name: "delete_pod"},
		}}}}
	h := &Hub{S: New(t.TempDir(), nil, nil), Remote: remote, StrictAccounts: true, ReadOnly: true}
	for _, tool := range h.tools() {
		if readOnlyRefused(tool["name"].(string)) {
			t.Fatalf("a read-only hub lists %s", tool["name"])
		}
	}
	for _, name := range []string{"manage", "connection_add", "trigger_add"} {
		if got := h.tool(ctx, name, json.RawMessage(`{}`)); got["isError"] != true {
			t.Fatalf("a read-only hub ran %s", name)
		}
	}
	call := func(tool string) map[string]any {
		raw, _ := json.Marshal(map[string]string{"connection": "hub-conn_radar", "tool": tool})
		return h.tool(ctx, "call", raw)
	}
	for i, tool := range []string{"list_events", "get_logs"} {
		if got := call(tool); got["isError"] == true || len(remote.calls) != i+1 {
			t.Fatalf("a read was refused: %s %+v", tool, got)
		}
	}
	for _, tool := range []string{"restart_pod", "delete_pod", "missing"} {
		if got := call(tool); got["isError"] != true || len(remote.calls) != 2 {
			t.Fatalf("%s went through a read-only hub", tool)
		}
	}
	raw, _ := json.Marshal(map[string]string{"connection": "nothing", "method": "POST", "path": "/x"})
	if got := h.tool(ctx, "api_request", raw); got["isError"] != true {
		t.Fatal("a read-only hub sent a POST")
	}
}
