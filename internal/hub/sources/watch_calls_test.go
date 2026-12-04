package sources

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/scriptbox"
)

func TestWatchToolAuthorization(t *testing.T) {
	read := json.RawMessage(`{"readOnlyHint":true}`)
	tools := []hubproto.ConnTool{
		{Name: "list_records", Annotations: read},
		{Name: "update_record", Annotations: read},
		{Name: "unknown_tool"},
		{Name: "call_tool", Annotations: read},
		{Name: "list_api_example", Description: "GET /records", Annotations: read},
	}
	for _, tc := range []struct {
		name, kind string
		op, target string
		args, want string
	}{
		{"read", "mcp", "call", "list_records", "{}", "list_records"},
		{"write", "mcp", "call", "update_record", "{}", ""},
		{"unannotated", "mcp", "call", "unknown_tool", "{}", ""},
		{"dispatcher", "mcp", "call", "call_tool", "{}", ""},
		{"get", "api", "api", "GET", `"/records?since=10"`, "list_api_example"},
		{"post", "api", "api", "POST", `"/records"`, ""},
		{"absolute", "api", "api", "GET", `"https://other.example.com/records"`, ""},
		{"network path", "api", "api", "GET", `"//other.example.com/records"`, ""},
		{"unknown path", "api", "api", "GET", `"/unlisted"`, ""},
		{"api tool as mcp", "api", "call", "list_api_example", "{}", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool, _, err := watchTool(tc.kind, tools, scriptbox.FilterRequest{
				Operation: tc.op, Target: tc.target, Args: json.RawMessage(tc.args),
			})
			if tool != tc.want || tc.want == "" && !errors.Is(err, errWatchRead) || tc.want != "" && err != nil {
				t.Fatalf("tool=%q err=%v", tool, err)
			}
		})
	}
}
