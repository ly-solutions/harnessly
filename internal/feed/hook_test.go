package feed

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// hookTurn is a turn of Claude Code with these lines after the person's message, as its transcript has them.
func hookTurn(t *testing.T, lines ...string) *Feed {
	t.Helper()
	body := []string{`{"uuid":"00000000-0000-4000-8000-000000000001","timestamp":"2026-12-20T10:00:00.000Z","type":"user","message":{"role":"user","content":"go on"}}`}
	for i, line := range lines {
		body = append(body, fmt.Sprintf(`{"uuid":"00000000-0000-4000-8000-0000000001%02d","timestamp":"2026-12-20T10:00:%02d.000Z",%s}`, i, i+1, line))
	}
	path := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(body, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := New("c1", wire.ProviderClaude, &ClaudeSource{Path: path})
	f.Load()
	return f
}

// hookFailedLine is the attachment Claude Code writes for a hook that failed without stopping the agent
// (github.com/anthropics/claude-code/issues/62246 has one whole).
func hookFailedLine(hook, command, stderr string) string {
	return fmt.Sprintf(`"type":"attachment","attachment":{"type":"hook_non_blocking_error","hookName":%q,"hookEvent":"PreToolUse","toolUseID":"toolu_1","stderr":%q,"stdout":"","exitCode":1,"command":%q,"durationMs":12}`,
		hook, stderr, command)
}

func hookNotices(f *Feed) []string {
	var out []string
	for _, e := range f.b.entries {
		if e.T == wire.EntryNotice && e.Code == hookFailedCode {
			out = append(out, string(e.Level)+" "+*e.Detail)
		}
	}
	return out
}

func TestAFailedHookIsToldOnceATurn(t *testing.T) {
	f := hookTurn(t,
		hookFailedLine("PreToolUse:Bash", "./check.sh", "check.sh: not found\n"),
		hookFailedLine("PreToolUse:Bash", "./check.sh", "check.sh: not found again\n"),
		hookFailedLine("PostToolUse:Edit", "./format.sh", ""))
	want := []string{"warn PreToolUse:Bash\ncheck.sh: not found", "warn PostToolUse:Edit\nexit 1"}
	if got := hookNotices(f); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("notices: %q", got)
	}
	if _, ok := f.ErrorEnd(""); ok {
		t.Fatal("a failed hook is not a failed turn")
	}
}

// The runtime's own hooks fail while it restarts and catch up later: nothing for the person to fix.
func TestTheRuntimesOwnHooksAreNotTold(t *testing.T) {
	f := hookTurn(t,
		hookFailedLine("Stop", `[ ! -f "/home/agent/data/status-hook.sh" ] || sh "/home/agent/data/status-hook.sh" stop`, "refused"),
		hookFailedLine("UserPromptSubmit", `'/home/agent/bin/tool' hook app-context --live`, "refused"),
		hookFailedLine("PreToolUse:Bash", `'/home/agent/bin/tool' hook app-guard`, "refused"),
		hookFailedLine("PreToolUse:Read", `'/home/agent/bin/tool' hook read-guard`, "refused"))
	if got := hookNotices(f); len(got) != 0 {
		t.Fatalf("notices: %q", got)
	}
}

func TestAFailedStopHookDoesNotHideTheRefusal(t *testing.T) {
	f := hookTurn(t,
		`"type":"assistant","isApiErrorMessage":true,"error":"authentication_failed","message":{"role":"assistant","model":"<synthetic>","content":[{"type":"text","text":"Login expired · Please run /login"}]}`,
		hookFailedLine("Stop", "./report.sh", "no route"))
	if detail, ok := f.ErrorEnd(""); !ok || detail != "Login expired · Please run /login" {
		t.Fatalf("error end: %q %v", detail, ok)
	}
}
