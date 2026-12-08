package transcript

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

// Antigravity's native tools are told in the words of Claude Code's, so the feed draws the same steps for both: a
// command with its description and exit code, a Read with its lines, an Edit with what it changed, an MCP call by its
// server and tool, the plan as the chat's task list.

// antigravityUseID names a call by the native step that holds its result.
func antigravityUseID(step int64) string { return "agy-" + strconv.FormatInt(step, 10) }

// antigravityArgs decodes a call's arguments. The CLI writes each value JSON-encoded once more ("\"ls\"", "300",
// "[{...}]"); a value that does not decode again is kept as it is.
func antigravityArgs(raw json.RawMessage) *jsvalue.Object {
	out := jsvalue.NewObject()
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return out
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	// The order the CLI wrote them in is lost with the map: keep the record stable.
	sort.Strings(keys)
	for _, k := range keys {
		v, err := jsvalue.Parse(fields[k])
		if err != nil {
			continue
		}
		if s, ok := v.(string); ok {
			if again, err := jsvalue.Parse([]byte(s)); err == nil {
				v = again
			}
		}
		out.Set(k, v)
	}
	return out
}

func agyString(o *jsvalue.Object, k string) string {
	v, _ := o.Get(k)
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return ""
}

func agyNumber(o *jsvalue.Object, k string) (float64, bool) {
	v, _ := o.Get(k)
	switch x := v.(type) {
	case float64:
		return x, true
	case string:
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil
	}
	return 0, false
}

// antigravityTool is a native call as the Claude Code tool it does the work of, with that tool's input; a tool
// without a counterpart keeps its name and its own input (an MCP tool named mcp_<server>_<tool> becomes
// mcp__<server>__<tool>).
func antigravityTool(name string, args *jsvalue.Object) (string, *jsvalue.Object) {
	switch name {
	case "run_command":
		in := obj("command", agyString(args, "CommandLine"))
		if d := agyString(args, "toolSummary"); d != "" {
			in.Set("description", d)
		}
		return "Bash", in
	case "read_file":
		in := obj("file_path", agyString(args, "Path"))
		if from, ok := agyNumber(args, "StartLine"); ok && from > 0 {
			in.Set("offset", from)
			if to, ok := agyNumber(args, "EndLine"); ok && to >= from {
				in.Set("limit", to-from+1)
			}
		}
		return "Read", in
	case "edit_file":
		oldStr, newStr := agyString(args, "Target"), agyString(args, "Replacement")
		if oldStr == "" && newStr == "" {
			if rawEdits, ok := args.Get("Edits"); ok {
				if list, ok := rawEdits.([]any); ok {
					var olds, news []string
					for _, item := range list {
						if eo, ok := item.(*jsvalue.Object); ok {
							olds = append(olds, agyString(eo, "Target"))
							news = append(news, agyString(eo, "Replacement"))
						}
					}
					oldStr = strings.Join(olds, "\n---\n")
					newStr = strings.Join(news, "\n---\n")
				}
			}
		}
		return "Edit", obj("file_path", agyString(args, "Path"), "old_string", oldStr, "new_string", newStr)
	case "write_file":
		return "Write", obj("file_path", agyString(args, "Path"), "content", agyString(args, "Content"))
	case "search_web":
		in := obj("query", agyString(args, "query"))
		if d := agyString(args, "domain"); d != "" {
			in.Set("allowed_domains", []any{d})
		}
		return "WebSearch", in
	case "invoke_subagent":
		in := obj("subagent_type", agyString(args, "TypeName"), "description", agyString(args, "Role"),
			"prompt", agyString(args, "Prompt"), "run_in_background", true)
		if m := agyString(args, "Model"); m != "" && m != "inherit" {
			in.Set("model", m)
		}
		return "Agent", in
	case "call_mcp_tool":
		in, _ := args.Get("Arguments")
		o, ok := in.(*jsvalue.Object)
		if !ok {
			o = jsvalue.NewObject()
		}
		return "mcp__" + agyString(args, "ServerName") + "__" + agyString(args, "ToolName"), o
	}
	if rest, ok := strings.CutPrefix(name, "mcp_"); ok {
		if server, tool, ok := strings.Cut(rest, "_"); ok && server != "" && tool != "" {
			name = "mcp__" + server + "__" + tool
		}
	}
	return name, args
}

// antigravityCall is the entries of one native call: a tool step like Claude Code's, or the plan (update_steps) as
// task-progress entries, the way Codex's whole plan is sent each time.
func antigravityCall(name string, raw json.RawMessage, use string) []*jsvalue.Object {
	args := antigravityArgs(raw)
	if name == "update_steps" {
		v, _ := args.Get("steps")
		steps, _ := v.([]any)
		out := []*jsvalue.Object{}
		for _, it := range steps {
			st, ok := it.(*jsvalue.Object)
			if !ok {
				continue
			}
			title := strings.TrimSpace(agyString(st, "title"))
			if title == "" {
				continue
			}
			status := agyString(st, "status")
			if status == "done" {
				status = "completed"
			}
			entry := obj("id", unsetID, "type", "task-progress", "action", "update", "taskId", title,
				"subject", title, "status", taskStatus(status))
			if len(out) == 0 {
				entry.Set("reset", true)
			}
			out = append(out, entry)
		}
		if len(out) == 0 {
			out = append(out, obj("id", unsetID, "type", "task-progress", "action", "clear"))
		}
		return out
	}
	if name == "ask_question" {
		if q := antigravityQuestion(args, use); q != nil {
			return []*jsvalue.Object{q}
		}
	}
	tool, input := antigravityTool(name, args)
	summary := summarizeToolCall(tool, input)
	if tool == name {
		// A tool of its own: the agent's own words for the call read better than its first argument.
		switch d := agyString(args, "toolSummary"); {
		case d != "":
			summary = tool + " " + d
		case name == "schedule":
			// The agent waits and wakes itself with a prompt.
			summary = "schedule " + agyString(args, "DurationSeconds") + " s: " + firstLine(strings.TrimSpace(agyString(args, "Prompt")))
		case name == "manage_task":
			id := agyString(args, "TaskId")
			if i := strings.LastIndexByte(id, '/'); i >= 0 {
				id = id[i+1:]
			}
			summary = strings.TrimSpace("manage_task " + agyString(args, "Action") + " " + id)
		}
	}
	filePath, diff := extractDiff(tool, input)
	e := obj("id", unsetID, "type", "tool-call", "toolUseId", use, "toolName", tool, "summary", summary,
		"filePath", filePath, "diff", diff, "status", "pending")
	if call := callDetail(tool, input); call != nil {
		e.Set("call", call)
	}
	if tool == "Agent" {
		e.Set("agent", subagentCall(input))
	}
	if name == "generate_image" {
		e.Set("imageGen", obj("count", float64(1), "prompt", agyString(args, "Prompt"), "shape", ""))
	}
	return []*jsvalue.Object{e}
}

var (
	agyStampLine = regexp.MustCompile(`^(Created|Completed) At: \S+$`)
	agyExitLine  = regexp.MustCompile(`^Command exited with code (-?\d+)\.?$`)
)

// antigravityResultText is a native result without the CLI's own frame: the «Created At / Completed At» stamps and
// the «Command exited with code N. Command output:» head, whose code is returned apart; line ends are \n.
func antigravityResultText(content string) (string, *int64) {
	text := strings.ReplaceAll(content, "\r\n", "\n")
	for {
		line, rest, found := strings.Cut(text, "\n")
		if !agyStampLine.MatchString(line) {
			break
		}
		text = rest
		if !found {
			text = ""
			break
		}
	}
	var exit *int64
	if line, rest, _ := strings.Cut(text, "\n"); agyExitLine.MatchString(line) {
		if n, err := strconv.ParseInt(agyExitLine.FindStringSubmatch(line)[1], 10, 64); err == nil {
			exit = &n
		}
		text = strings.TrimLeft(rest, "\n")
		text = strings.TrimPrefix(text, "Command output:\n")
	}
	text = strings.TrimPrefix(text, "Encountered error in step execution: ")
	return text, exit
}

// antigravityQuestion parses Antigravity's ask_question tool call into an ask-user-question entry.
func antigravityQuestion(args *jsvalue.Object, use string) *jsvalue.Object {
	if args == nil {
		return nil
	}
	raw, _ := args.Get("questions")
	list, ok := raw.([]any)
	if !ok || len(list) == 0 {
		return nil
	}
	var qs []any
	for _, item := range list {
		o, ok := item.(*jsvalue.Object)
		if !ok {
			continue
		}
		qText := strings.TrimSpace(agyString(o, "question"))
		if qText == "" {
			continue
		}
		header := strings.TrimSpace(agyString(o, "header"))
		multi := false
		for _, k := range []string{"is_multi_select", "multiSelect", "multi_select"} {
			if v, ok := o.Get(k); ok {
				if b, ok := v.(bool); ok && b {
					multi = true
				}
			}
		}
		var opts []any
		if rawOpts, ok := o.Get("options"); ok {
			if ol, ok := rawOpts.([]any); ok {
				for _, opt := range ol {
					switch ov := opt.(type) {
					case string:
						if strings.TrimSpace(ov) != "" {
							opts = append(opts, obj("label", ov, "description", ""))
						}
					case *jsvalue.Object:
						label := strings.TrimSpace(agyString(ov, "label"))
						if label == "" {
							label = strings.TrimSpace(agyString(ov, "title"))
						}
						if label != "" {
							opts = append(opts, obj("label", label, "description", strings.TrimSpace(agyString(ov, "description"))))
						}
					}
				}
			}
		}
		if opts == nil {
			opts = []any{}
		}
		qs = append(qs, obj("question", qText, "header", header, "options", opts, "multiSelect", multi, "preview", false))
	}
	if len(qs) == 0 {
		return nil
	}
	e := obj("id", unsetID, "type", "ask-user-question", "toolUseId", use, "questions", qs, "status", "pending")
	return e
}
