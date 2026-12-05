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

// ReadOnlyNamedCall is whether a call only reads, judged by the tool's name and its arguments alone, where its server's
// tool list is not at hand (the read-only role's PreToolUse hook). tool is the agent's name of it,
// mcp__<server>__<tool>. It lets through the reads of harnessly-hub (connections, search_tools, tool_schema, a call of a
// read, a GET of api_request), a gateway's call of a read (execute_tool with a find_…/get_… inside, exec of PostHog with
// tools, schema, info or call of a read), and a tool whose name reads with no SQL or GraphQL that writes; nothing else.
func ReadOnlyNamedCall(tool string, args json.RawMessage) bool {
	rest, ok := strings.CutPrefix(tool, "mcp__")
	if !ok {
		return false
	}
	server, name, ok := strings.Cut(rest, "__")
	if !ok || name == "" {
		return false
	}
	var m map[string]any
	if len(args) > 0 && string(args) != "null" && json.Unmarshal(args, &m) != nil {
		return false
	}
	if server == "harnessly-hub" {
		switch name {
		case "connections", "search_tools", "tool_schema":
			return true
		case "api_request":
			method, _ := m["method"].(string)
			return method == "" || strings.EqualFold(method, "GET")
		case "call":
			inner, _ := m["tool"].(string)
			innerArgs, _ := json.Marshal(m["arguments"])
			return inner != "" && ReadOnlyNamedCall("mcp__x__"+inner, innerArgs)
		}
		return false
	}
	if slices.Contains(gatewayCalls, strings.ToLower(name)) {
		for _, key := range nameArgs {
			if inner, _ := m[key].(string); inner != "" {
				var innerArgs json.RawMessage
				for _, a := range argsArgs {
					if v, ok := m[a]; ok {
						innerArgs, _ = json.Marshal(v)
						break
					}
				}
				return readName(inner) && !classify(ToolSpec{Name: inner}).Excluded && readArgs(innerArgs)
			}
		}
		return false
	}
	switch name {
	case "exec":
		cmd, _ := m["command"].(string)
		return readExecCommand(cmd)
	}
	return readName(name) && !classify(ToolSpec{Name: name}).Excluded && readArgs(args)
}

// readExecCommand: a gateway's command line (PostHog's exec) that lists, describes or calls a tool whose name reads.
func readExecCommand(cmd string) bool {
	cmd = strings.TrimSpace(cmd)
	if strings.ContainsAny(cmd, ";|&`\n") {
		return false
	}
	switch {
	case cmd == "tools":
		return true
	case strings.HasPrefix(cmd, "schema ") || strings.HasPrefix(cmd, "info "):
		return !strings.Contains(strings.TrimSpace(cmd[strings.IndexByte(cmd, ' '):]), " ")
	}
	rest, ok := strings.CutPrefix(cmd, "call ")
	if !ok {
		return false
	}
	rest = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), "--json"))
	name, raw, _ := strings.Cut(rest, " ")
	if n := strings.ReplaceAll(name, "-", "_"); !readName(n) && n != "execute_sql" && n != "query" {
		return false // a SQL tool goes on: readArgs lets only a reading statement through
	}
	raw = strings.TrimSpace(raw)
	return raw == "" || readArgs(json.RawMessage(raw))
}
