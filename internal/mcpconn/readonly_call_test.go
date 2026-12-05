package mcpconn

import (
	"encoding/json"
	"testing"
)

// what a read-only Dot worker may call to check a foreign event.
func TestReadOnlyCall(t *testing.T) {
	no := false
	yes := true
	lake := []ToolSpec{{Name: "query"}, {Name: "tables"}, {Name: "drop_table"}, {Name: "update_row", Annotations: &ToolAnnotations{ReadOnlyHint: &yes}}}
	crm := []ToolSpec{
		{Name: "get_tool_catalog", Annotations: &ToolAnnotations{ReadOnlyHint: &yes}},
		{Name: "learn_tools", Annotations: &ToolAnnotations{ReadOnlyHint: &yes}},
		{Name: "execute_tool", Annotations: &ToolAnnotations{ReadOnlyHint: &no}, InputSchema: json.RawMessage(`{"type":"object","properties":{"toolName":{"type":"string"},"arguments":{"type":"object"}}}`)},
	}
	posthog := []ToolSpec{{Name: "exec", Description: "PostHog: run CLI-style commands", InputSchema: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"},"context":{"type":"string"}}}`)}}
	marked := []ToolSpec{{Name: "search", Annotations: &ToolAnnotations{ReadOnlyHint: &no}}}
	for _, c := range []struct {
		name  string
		specs []ToolSpec
		tool  string
		args  string
		want  bool
	}{
		{"lakehouse select", lake, "query", `{"sql":"SELECT count(*) FROM lake.orders"}`, true},
		{"lakehouse with", lake, "query", `{"sql":"with o as (select 1) select * from o;"}`, true},
		{"lakehouse insert", lake, "query", `{"sql":"INSERT INTO t VALUES (1)"}`, false},
		{"lakehouse two statements", lake, "query", `{"sql":"SELECT 1; DROP TABLE t"}`, false},
		{"lakehouse tables", lake, "tables", `{}`, true},
		{"a write name", lake, "drop_table", `{}`, false},
		{"a marked tool with a write name", lake, "update_row", `{}`, false},
		{"crm find", crm, "execute_tool", `{"toolName":"find_many_tasks","arguments":{"filter":{}}}`, true},
		{"crm update", crm, "execute_tool", `{"toolName":"update_one_task","arguments":{"id":"1"}}`, false},
		{"crm send", crm, "execute_tool", `{"toolName":"send_email","arguments":{}}`, false},
		{"posthog sql", posthog, "exec", `{"command":"call --json execute-sql {\"query\":\"SELECT count() FROM events\"}","context":"x"}`, true},
		{"posthog delete", posthog, "exec", `{"command":"call --json dashboard-delete {\"id\":1}","context":"x"}`, false},
		{"posthog tools", posthog, "exec", `{"command":"tools","context":"x"}`, true},
		{"marked not read-only by its server", marked, "search", `{}`, false},
		{"graphql mutation", []ToolSpec{{Name: "query"}}, "query", `{"query":"mutation { deleteAll }"}`, false},
		{"unknown tool", lake, "nope", `{}`, false},
	} {
		if got := ReadOnlyCall(c.specs, c.tool, json.RawMessage(c.args)); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestReadOnlyNamedCall(t *testing.T) {
	cases := []struct {
		tool, args string
		want       bool
	}{
		{"mcp__harnessly-hub__connections", `{}`, true},
		{"mcp__harnessly-hub__call", `{"connection":"crm","tool":"find_many_tasks","arguments":{"limit":5}}`, true},
		{"mcp__harnessly-hub__call", `{"connection":"crm","tool":"create_one_task","arguments":{}}`, false},
		{"mcp__harnessly-hub__api_request", `{"method":"POST","path":"/x"}`, false},
		{"mcp__harnessly-hub__api_request", `{"method":"GET","path":"/x"}`, true},
		{"mcp__harnessly-hub__trigger_add", `{}`, false},
		{"mcp__plugin_team-infra_crm__execute_tool", `{"toolName":"find_many_tasks","arguments":{"filter":{}}}`, true},
		{"mcp__plugin_team-infra_crm__execute_tool", `{"toolName":"update_one_task","arguments":{}}`, false},
		{"mcp__plugin_team-infra_lakehouse__query", `{"sql":"SELECT count(*) FROM lake.orders"}`, true},
		{"mcp__plugin_team-infra_lakehouse__query", `{"sql":"DELETE FROM x"}`, false},
		{"mcp__plugin_team-infra_posthog__exec", `{"command":"call --json execute-sql {\"query\":\"SELECT 1\"}"}`, true},
		{"mcp__plugin_team-infra_posthog__exec", `{"command":"call --json feature-flag-update {}"}`, false},
		{"mcp__plugin_team-infra_grafana__get_annotations", `{"limit":5}`, true},
		{"mcp__plugin_team-infra_grafana__create_annotation", `{}`, false},
		{"mcp__harnessly-preview__send_to_conversation", `{}`, false},
		{"mcp__harnessly-preview__chrome_navigate", `{"url":"https://example.com"}`, false},
		{"mcp__harnessly-preview__read_conversation", `{}`, true},
		{"Bash", `{}`, false},
	}
	for _, c := range cases {
		if got := ReadOnlyNamedCall(c.tool, json.RawMessage(c.args)); got != c.want {
			t.Errorf("ReadOnlyNamedCall(%s, %s) = %v, want %v", c.tool, c.args, got, c.want)
		}
	}
}
