package handoff

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// canonicalHistory writes provider-neutral semantic JSONL one source record at a time. It deliberately omits raw
// transcript envelopes: those identify the CLI, account/session, model and machine even when their obvious fields are
// removed. One decoded record is the memory bound; a whole transcript is never retained. A line that is no record (an
// agent killed in the middle of a write leaves one) is passed over: one lost line is no reason to lose the history.
func canonicalHistory(dst io.Writer, src io.Reader) (int, error) {
	in := bufio.NewReaderSize(src, artifactBuffer)
	c := historyCanonicalizer{out: dst}
	for {
		line, err := in.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			dec := json.NewDecoder(bytes.NewReader(line))
			dec.UseNumber()
			var raw map[string]any
			if dec.Decode(&raw) == nil {
				if err := c.take(raw); err != nil {
					return c.records, err
				}
			}
		}
		if err == io.EOF {
			return c.records, nil
		}
		if err != nil {
			return c.records, err
		}
	}
}

type countWriter struct {
	w io.Writer
	n int64
}

func (w *countWriter) Write(p []byte) (int, error) {
	n, err := w.w.Write(p)
	w.n += int64(n)
	return n, err
}

type historyCanonicalizer struct {
	out     io.Writer
	records int
	last    struct{ role, text, source string }
}

func (c *historyCanonicalizer) take(raw map[string]any) error {
	typ := textField(raw, "type")
	// Native Antigravity steps. System prompts, private reasoning and retry
	// messages belong to the source process, never to the portable conversation.
	source, content := textField(raw, "source"), textField(raw, "content")
	stepID := func(delta int64) string {
		step, ok := raw["step_index"].(json.Number)
		if !ok {
			return ""
		}
		n, err := step.Int64()
		if err != nil {
			return ""
		}
		return "step-" + strconv.FormatInt(n+delta, 10)
	}
	switch {
	case source == "USER_EXPLICIT" && typ == "USER_INPUT":
		if _, tail, wrapped := strings.Cut(content, "<USER_REQUEST>"); wrapped {
			var closed bool
			content, _, closed = strings.Cut(tail, "</USER_REQUEST>")
			if !closed {
				return nil
			}
		} else {
			content, _, _ = strings.Cut(content, "<ADDITIONAL_METADATA>")
			content, _, _ = strings.Cut(content, "<USER_SETTINGS_CHANGE>")
		}
		content = strings.TrimSpace(content)
		if strings.HasPrefix(content, "<harnessly-retry/>") {
			return nil
		}
		return c.textMessage("user", content, "antigravity")
	case source == "MODEL" && typ == "PLANNER_RESPONSE":
		if err := c.textMessage("assistant", content, "antigravity"); err != nil {
			return err
		}
		calls, _ := raw["tool_calls"].([]any)
		for i, v := range calls {
			call, _ := v.(map[string]any)
			if name := textField(call, "name"); name != "" {
				if err := c.tool(name, decodedJSON(call["args"]), stepID(int64(i)+1)); err != nil {
					return err
				}
			}
		}
		return nil
	case source == "MODEL" && typ == "GENERIC":
		msg := textField(raw, "error")
		if content == "" {
			content = msg
		}
		return c.toolResult(content, stepID(0), textField(raw, "status") == "ERROR" || msg != "")
	}
	if typ == "user" || typ == "assistant" { // Claude transcript message.
		message, _ := raw["message"].(map[string]any)
		role := textField(message, "role")
		if role != "user" && role != "assistant" {
			role = typ
		}
		return c.message(role, message["content"], "claude")
	}
	// System records describe the source CLI/runtime rather than the person's
	// conversation, so they are intentionally not part of portable history.
	if typ == "system" {
		return nil
	}
	payload, _ := raw["payload"].(map[string]any)
	ptype := textField(payload, "type")
	switch typ {
	case "event_msg":
		switch ptype {
		case "user_message":
			text := textField(payload, "message")
			if privateCodexContext(text) {
				return nil
			}
			return c.message("user", text, "event")
		case "agent_message":
			return c.message("assistant", textField(payload, "message"), "event")
		case "exec_command_begin":
			return c.tool("shell", payload["command"], textField(payload, "call_id"))
		case "exec_command_end":
			return c.toolResult(payload["aggregated_output"], textField(payload, "call_id"), false)
		}
	case "response_item":
		switch ptype {
		case "message":
			role := textField(payload, "role")
			if role == "user" || role == "assistant" {
				return c.message(role, payload["content"], "response")
			}
		case "function_call", "custom_tool_call":
			input := payload["arguments"]
			if input == nil {
				input = payload["input"]
			}
			return c.tool(textField(payload, "name"), decodedJSON(input), textField(payload, "call_id"))
		case "function_call_output", "custom_tool_call_output":
			return c.toolResult(decodedJSON(payload["output"]), textField(payload, "call_id"), false)
		case "web_search_call":
			return c.tool("web_search", payload["query"], textField(payload, "call_id"))
		}
	}
	return nil
}

func (c *historyCanonicalizer) message(role string, content any, source string) error {
	if role != "user" && role != "assistant" {
		return nil
	}
	if text, ok := content.(string); ok {
		return c.textMessage(role, text, source)
	}
	parts, ok := content.([]any)
	if !ok {
		return nil
	}
	var text strings.Builder
	flush := func() error {
		if text.Len() == 0 {
			return nil
		}
		err := c.textMessage(role, text.String(), source)
		text.Reset()
		return err
	}
	for _, part := range parts {
		p, _ := part.(map[string]any)
		switch textField(p, "type") {
		case "text", "input_text", "output_text":
			text.WriteString(textField(p, "text"))
		case "tool_use":
			if err := flush(); err != nil {
				return err
			}
			if err := c.tool(textField(p, "name"), p["input"], textField(p, "id")); err != nil {
				return err
			}
		case "tool_result":
			if err := flush(); err != nil {
				return err
			}
			isError, _ := p["is_error"].(bool)
			if err := c.toolResult(p["content"], textField(p, "tool_use_id"), isError); err != nil {
				return err
			}
		}
	}
	return flush()
}

func (c *historyCanonicalizer) textMessage(role, text, source string) error {
	if strings.TrimSpace(text) == "" || role == "user" && (privateCodexContext(text) || IsTakeover(text)) {
		return nil
	}
	// Codex commonly writes the same message in event_msg and response_item. Keep the first semantic occurrence only.
	if c.last.role == role && c.last.text == text && c.last.source != source {
		c.last = struct{ role, text, source string }{}
		return nil
	}
	c.last.role, c.last.text, c.last.source = role, text, source
	return c.write(map[string]any{"kind": "message", "role": role, "content": text})
}

func (c *historyCanonicalizer) tool(name string, input any, callID string) error {
	record := map[string]any{"kind": "tool", "name": name, "input": sanitizeHistory(input)}
	if callID != "" {
		record["callId"] = callID
	}
	return c.write(record)
}

func (c *historyCanonicalizer) toolResult(output any, callID string, isError bool) error {
	record := map[string]any{"kind": "tool_result", "output": sanitizeHistory(output)}
	if callID != "" {
		record["callId"] = callID
	}
	if isError {
		record["error"] = true
	}
	return c.write(record)
}

func (c *historyCanonicalizer) write(record map[string]any) error {
	if err := writeRecord(c.out, sanitizeHistory(record)); err != nil {
		return err
	}
	c.records++
	return nil
}

func writeRecord(out io.Writer, record any) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	_, err = out.Write(append(raw, '\n'))
	return err
}

func textField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func decodedJSON(value any) any {
	s, ok := value.(string)
	if !ok {
		return value
	}
	var decoded any
	if json.Unmarshal([]byte(s), &decoded) == nil {
		return decoded
	}
	return s
}

func privateCodexContext(text string) bool {
	trimmed := strings.TrimSpace(text)
	return strings.HasPrefix(trimmed, "# AGENTS.md instructions") ||
		strings.Contains(trimmed, "<environment_context>") || strings.Contains(trimmed, "<user_instructions>")
}

var privateHistoryKeys = map[string]bool{
	"account": true, "accountid": true, "cli": true, "cliversion": true, "cwd": true, "entrypoint": true,
	"host": true, "hostname": true, "machine": true, "machineid": true, "model": true, "modelprovider": true,
	"organization": true, "organizationid": true, "orgid": true, "provider": true, "session": true,
	"sessionid": true, "usertype": true, "version": true,
}

func sanitizeHistory(value any) any {
	switch v := value.(type) {
	case map[string]any:
		if picture(v) {
			return "[picture omitted]"
		}
		for key, child := range v {
			normalized := strings.ToLower(strings.NewReplacer("_", "", "-", "", ".", "").Replace(key))
			if privateHistoryKeys[normalized] {
				delete(v, key)
				continue
			}
			v[key] = sanitizeHistory(child)
		}
		return v
	case []any:
		for i := range v {
			v[i] = sanitizeHistory(v[i])
		}
		return v
	case string:
		return withoutBinary(v)
	default:
		return value
	}
}

// picture: a part of a message or of a tool's result that is an image's bytes. An agent cannot look at them in a text
// file, and one screenshot is as long as a day of talk.
func picture(v map[string]any) bool {
	switch textField(v, "type") {
	case "image", "input_image", "image_url", "output_image":
		return true
	case "base64":
		return textField(v, "data") != ""
	}
	return false
}

var dataURL = regexp.MustCompile(`data:[a-zA-Z0-9.+-]+/[a-zA-Z0-9.+-]+(?:;[a-zA-Z0-9=.+-]+)*;base64,[A-Za-z0-9+/=_-]{64,}`)

// binaryRun is how long a text with nothing but base64 letters in it is taken for a file's bytes.
const binaryRun = 4096

func withoutBinary(s string) string {
	if len(s) < 64 {
		return s
	}
	if strings.Contains(s, ";base64,") {
		s = dataURL.ReplaceAllString(s, "[file contents omitted]")
	}
	if len(s) >= binaryRun && base64Letters(s) {
		return "[" + strconv.Itoa(len(s)) + " bytes of file contents omitted]"
	}
	return s
}

// base64Letters: nothing in the text but the letters of base64, with all its kinds of them.
func base64Letters(s string) bool {
	var lower, upper, digit bool
	for _, r := range strings.TrimSpace(s) {
		switch {
		case r >= 'a' && r <= 'z':
			lower = true
		case r >= 'A' && r <= 'Z':
			upper = true
		case r >= '0' && r <= '9':
			digit = true
		case strings.ContainsRune("+/=-_\r\n", r):
		default:
			return false
		}
	}
	return lower && upper && digit
}
