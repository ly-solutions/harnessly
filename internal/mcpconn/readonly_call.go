package mcpconn

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// ReadOnlyCall is whether one call only reads: the tool is marked read-only (ReadOnlyTool), or the call itself
// shows it reads though its tool is not marked. A Dot worker on a foreign event could not check a sale in
// the lakehouse (its query is not annotated), a task in the CRM (Twenty's execute_tool is marked as not read-only, for
// it runs writes too) or an error in PostHog (its exec runs any command); the thread of the same message, an ordinary
// chat, found the numbers at once. It lets through:
//   - a gateway's call of a tool behind it whose name reads (find_many_tasks, get_…, list_…), never a write;
//   - PostHog's exec with the commands a poll may run (tools, schema, info, call of a read: postHogPollTools);
//   - a tool with no read-only mark at all (not one marked false) whose name reads (query, search, describe…),
//     when every SQL it is given is one SELECT (WITH, SHOW, DESCRIBE, EXPLAIN) and no GraphQL mutation.
func ReadOnlyCall(specs []ToolSpec, tool string, args json.RawMessage) bool {
	i := slices.IndexFunc(specs, func(t ToolSpec) bool { return t.Name == tool })
	if i < 0 {
		return false
	}
	spec := specs[i]
	if ReadOnlyTool(spec) {
		return true
	}
	if classify(spec).Excluded && !slices.Contains(gatewayCalls, strings.ToLower(tool)) && tool != "exec" {
		return false
	}
	var m map[string]any
	if len(args) > 0 && json.Unmarshal(args, &m) != nil {
		return false
	}
	if g, ok := DetectGateway(specs); ok && g.Call == tool {
		if g.Command != "" {
			return readOnlyCommand(g, m)
		}
		inner, _ := m[g.NameArg].(string)
		if inner == "" || !readName(inner) || classify(ToolSpec{Name: inner}).Excluded {
			return false
		}
		innerArgs, _ := json.Marshal(m[g.ArgsArg])
		return readArgs(innerArgs)
	}
	a := spec.Annotations
	if a != nil && a.ReadOnlyHint != nil {
		return false // marked as not read-only by its server: it knows best
	}
	if tool == "exec" || slices.Contains(gatewayCalls, strings.ToLower(tool)) || tool == "api_request" || !readName(tool) {
		return false
	}
	return readArgs(args)
}

// readVerbs open the name of a tool that reads.
var readVerbs = []string{"find", "get", "list", "search", "query", "read", "describe", "fetch", "show", "count",
	"lookup", "group", "tables", "freshness", "schema", "explain", "select", "aggregate", "retrieve", "view", "browse"}

func readName(name string) bool {
	ws := nameWords(name)
	if len(ws) == 0 || !slices.Contains(readVerbs, ws[0]) {
		return false
	}
	for _, w := range ws {
		if slices.Contains(writeVerbs, w) && w != "order" && w != "schedule" {
			return false
		}
	}
	return true
}

var (
	sqlStart    = regexp.MustCompile(`(?is)^\s*(select|insert|update|delete|merge|create|drop|alter|truncate|grant|revoke|call|copy|with|show|describe|desc|explain|values|replace|upsert)\b`)
	sqlRead     = regexp.MustCompile(`(?is)^\s*(select|with|show|describe|desc|explain|values)\b`)
	sqlWrite    = regexp.MustCompile(`(?is)\b(insert\s+into|update\s+\S+\s+set|delete\s+from|merge\s+into|create\s+(table|view|schema|or)|drop\s+|alter\s+|truncate\s+|grant\s+|revoke\s+)`)
	gqlMutation = regexp.MustCompile(`(?is)^\s*mutation\b`)
)

// readArgs: every string argument that is SQL is one reading statement, and none is a GraphQL mutation.
func readArgs(args json.RawMessage) bool {
	var v any
	if len(args) == 0 || string(args) == "null" {
		return true
	}
	if json.Unmarshal(args, &v) != nil {
		return false
	}
	ok := true
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			if gqlMutation.MatchString(v) {
				ok = false
			}
			if sqlStart.MatchString(v) {
				body := strings.TrimRight(strings.TrimSpace(v), "; \n\t")
				if !sqlRead.MatchString(body) || strings.Contains(body, ";") || sqlWrite.MatchString(body) {
					ok = false
				}
			}
		case map[string]any:
			for _, c := range v {
				walk(c)
			}
		case []any:
			for _, c := range v {
				walk(c)
			}
		}
	}
	walk(v)
	return ok
}

// readOnlyCommand: PostHog's exec with a command a poll may run.
func readOnlyCommand(g Gateway, m map[string]any) bool {
	cmd, _ := m["command"].(string)
	cmd = strings.TrimSpace(cmd)
	switch {
	case cmd == "tools":
		return true
	case strings.HasPrefix(cmd, "schema ") || strings.HasPrefix(cmd, "info "):
		return !strings.ContainsAny(strings.TrimSpace(cmd[strings.IndexByte(cmd, ' '):]), " ;|&")
	}
	rest, ok := strings.CutPrefix(cmd, "call ")
	if !ok {
		return false
	}
	rest = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), "--json"))
	name, raw, _ := strings.Cut(strings.TrimSpace(rest), " ")
	if strings.TrimSpace(raw) == "" {
		raw = "{}"
	}
	_, err := g.commandArgs(name, json.RawMessage(raw))
	return err == nil
}
