package mcpconn

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestHubGuidesExactNativeReadsWithoutExecutingThem(t *testing.T) {
	for _, strict := range []bool{false, true} {
		h := &Hub{S: New(t.TempDir(), nil, nil), StrictAccounts: strict, ReadOnly: true, NativeReads: func() []NativeRead {
			return []NativeRead{
				{ID: "cx-telegram", Connector: "telegram-account", Title: "Telegram", Tool: "messages-by-id", Description: "messages by number", Args: []NativeArgument{{"chat", "room", true}, {"ids", "list", true}, {"topic", "topic", false}}},
				{ID: "cx-telegram", Connector: "telegram-account", Title: "Telegram", Tool: "search", Description: "search archive", Args: []NativeArgument{{"q", "query", true}}},
				{ID: "cx-untrusted --extra", Connector: "telegram-account", Tool: "untrusted"},
				{ID: "cx-telegram", Connector: "telegram-account", Tool: "invalid", Args: []NativeArgument{{"bad key", "", true}}},
			}
		}}
		call := func(tool, line string) (string, bool) {
			r := h.tool(context.Background(), tool, json.RawMessage(line))
			b, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			return string(b), r["isError"] == true
		}
		for _, tool := range []string{"connections", "search_tools"} {
			text, failed := call(tool, `{"query":"telegram messages by id"}`)
			if failed || !strings.Contains(text, "harnessly connector read cx-telegram messages-by-id chat=… ids=…") || strings.Contains(text, "Nothing is connected yet") || strings.Contains(text, "untrusted") || strings.Contains(text, "bad key") {
				t.Fatal(text)
			}
			text, failed = call(tool, `{"query":"unlistedprovider"}`)
			if failed || !strings.Contains(text, "No direct MCP match") || !strings.Contains(text, "harnessly dot search") || !strings.Contains(text, "cx-telegram search q=…") {
				t.Fatal(text)
			}
		}
		input := `{"connection":"cx-telegram","tool":"messages-by-id","arguments":{"q":"do-not-echo"}}`
		schema, bad := call("tool_schema", input)
		if bad || !strings.Contains(schema, "inputSchema") || !strings.Contains(schema, "topic") || !strings.Contains(schema, "via") || !strings.Contains(schema, "harnessly connector read") || strings.Contains(schema, "do-not-echo") {
			t.Fatal(schema)
		}
		denied, err := call("call", input)
		if !err || !strings.Contains(denied, "No read was performed") || strings.Contains(denied, "do-not-echo") {
			t.Fatal(denied)
		}
		for _, wrong := range []string{`{"connection":"cx-other","tool":"search"}`, `{"connection":"cx-telegram","tool":"send"}`} {
			if out, e := call("tool_schema", wrong); !e || strings.Contains(out, "harnessly connector read") {
				t.Fatal(out)
			}
		}
		if out, e := call("tool_schema", `{"connection":"cx-telegram","tool":"read"}`); !e || !strings.Contains(out, "messages-by-id") || strings.Contains(out, "no connection") || strings.Contains(out, "invalid") {
			t.Fatal("the read verb obscured the local tool name", out)
		}
		if out, e := call("tool_schema", `{"connection":"cx-other","tool":"read"}`); !e || strings.Contains(out, "messages-by-id") {
			t.Fatal("unrelated connection disclosed its tools", out)
		}
	}
}
