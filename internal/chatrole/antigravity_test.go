package chatrole

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMetisStructuredReadsAndInlineChecks(t *testing.T) {
	for _, tc := range []struct {
		command string
		allow   bool
	}{
		{"harnessly --json connector read source message chat=1 id=2", true},
		{"harnessly --json dot chat-search project --scope mine", true},
		{"harnessly --json dot search PRJ-17", true},
		{"harnessly widget catalog alert", true},
		{`harnessly widget check '{"type":"card","props":{"title":"Service status"}}'`, true},
		{"harnessly widget check @local", false},
		{`harnessly widget check '{}' --render`, false},
		{`harnessly widget check '{}' --shots /tmp/x`, false},
		{"harnessly widget catalog alert --render", false},
		{"harnessly --json connector act source send", false},
		{"harnessly --json issue update PRJ-17", false},
		{"harnessly --json dot report --summary ok", false},
		{"harnessly widget catalog alert; rm file", false},
		{"harnessly widget check --html @template", false},
	} {
		if ReadAllowed("Bash", tc.command, nil) != tc.allow || readLine(tc.command, antigravityStep) != tc.allow {
			t.Errorf("guard mismatch for %q", tc.command)
		}
	}
}

func TestAntigravityReadsAndNothingElse(t *testing.T) {
	ask := func(name string, args map[string]any) bool {
		raw, _ := json.Marshal(map[string]any{"toolCall": map[string]any{"name": name, "args": args}, "lastUserInput": "harnessly issues"})
		return strings.Contains(string(AnswerAntigravity(raw, "/h")), `"allow"`)
	}
	for _, c := range []string{"harnessly issue ABC-1", "harnessly issues --open pay 2>/dev/null | head -20", "harnessly connector read tg thread id=1 2>&1 | grep -i pay",
		"harnessly page X-1 | tail -n 5"} {
		if !ask("run_command", map[string]any{"CommandLine": c}) {
			t.Errorf("refused %q", c)
		}
	}
	for _, c := range []string{"", "id", "ls", "harnessly", "harnessly issue create --title x", "harnessly connector act tg send", "harnessly dot report --x",
		"harnessly secret list", "harnessly issues > f", "harnessly issues &> f", "harnessly issues 1> f", "harnessly issues & id", "harnessly issues; id",
		"harnessly issue $(id)", "harnessly issues | sh", "grep -r x", "grep x .agents/mcp_config.json", "head .agents/mcp_config.json", "V=1 harnessly issues"} {
		if ask("run_command", map[string]any{"CommandLine": c}) {
			t.Errorf("let %q go", c)
		}
	}
	if !ask("call_mcp_tool", map[string]any{"ServerName": AntigravityHub, "ToolName": "call"}) || ask("call_mcp_tool", map[string]any{"ServerName": "crm"}) {
		t.Error("the read-only hub is its one server")
	}
	if !ask("read_file", map[string]any{"Path": "/h/.gemini/antigravity-cli/mcp/harnessly-hub/call.json"}) ||
		ask("read_file", map[string]any{"Path": "/h/.gemini/antigravity-cli/mcp/harnessly-hub/../../x"}) || ask("read_file", map[string]any{"Path": "/h/.ssh/id"}) ||
		ask("write_file", map[string]any{"Path": "/x"}) || ask("search_web", map[string]any{"query": "x"}) {
		t.Error("files and other tools")
	}
	if !strings.Contains(string(AnswerAntigravity([]byte("junk"), "/h")), "deny") {
		t.Error("junk is refused")
	}
}

func TestReadLineSeesEveryRedirectionAndBackgroundCommand(t *testing.T) {
	for _, c := range []string{"ls &> f", "ls 1> f", "ls 2>f", "ls & touch f", "ls >f"} {
		if readOnly(c) {
			t.Errorf("%q is not a look", c)
		}
	}
	for _, c := range []string{"ls 2>&1", "ls 2>/dev/null | head", "ls &>/dev/null", "ls >/dev/null 2>&1"} {
		if !readOnly(c) {
			t.Errorf("%q is a look", c)
		}
	}
}

func TestDotSearchReadSteps(t *testing.T) {
	for op, allowed := range map[string]bool{"search": true, "chat-search": true, "graph": false, "feedback": false, "case": false, "watch": false, "search-write": false} {
		words := []string{"harnessly", "dot", op, "query"}
		if antigravityStep(words) != allowed || readStep(words) != allowed {
			t.Errorf("%s should be allowed=%t", op, allowed)
		}
	}
}
