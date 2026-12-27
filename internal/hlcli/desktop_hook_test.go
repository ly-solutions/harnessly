package hlcli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/desktoporigin"
)

func TestDesktopHooks(t *testing.T) {
	data := t.TempDir()
	env := map[string]string{"HARNESSLY_DATA_DIR": data, "HARNESSLY_SESSION": "hs-tab-1"}
	run := func(stdin string, args ...string) string {
		var out bytes.Buffer
		code := Run(append([]string{"hook"}, args...), Env{Getenv: func(k string) string { return env[k] },
			Home: t.TempDir(), Stdin: strings.NewReader(stdin), Stdout: &out})
		if code != 0 {
			t.Fatalf("%v: exit %d", args, code)
		}
		return out.String()
	}
	prompt := `{"hook_event_name":"UserPromptSubmit","prompt":"hi"}`
	serverBrowser := `{"tool_name":"mcp__harnessly__chrome_snapshot","tool_input":{}}`
	// A chat written from a browser: nothing is said, nothing is refused.
	if got := run(prompt, "desktop-context"); got != "" {
		t.Fatalf("unmarked context: %q", got)
	}
	if got := run(serverBrowser, "voice-guard"); got != "" {
		t.Fatalf("unmarked guard: %q", got)
	}
	if err := desktoporigin.Mark(filepath.Join(data, desktoporigin.Dir), "hs-tab-1", &desktoporigin.Origin{Device: "dv_example1"}); err != nil {
		t.Fatal(err)
	}
	got := run(prompt, "desktop-context")
	if !strings.Contains(got, `"additionalContext":"This chat is written from Harnessly Desktop, device \"dv_example1\"`) ||
		!strings.Contains(got, `"hookEventName":"UserPromptSubmit"`) {
		t.Fatalf("context: %q", got)
	}
	if got := run(prompt, "desktop-context"); got != "" {
		t.Fatalf("told twice: %q", got)
	}
	if got := run(`{"hook_event_name":"SessionStart","source":"compact"}`, "desktop-context"); !strings.Contains(got, "dv_example1") {
		t.Fatalf("not told after a compaction: %q", got)
	}
	for _, args := range [][]string{{"voice-guard"}, {"role-guard"}} {
		if got := run(serverBrowser, args...); !strings.Contains(got, `"permissionDecision":"deny"`) || !strings.Contains(got, "mac_browser_snapshot") {
			t.Fatalf("%v server browser: %q", args, got)
		}
		if got := run(`{"tool_name":"mcp__harnessly__mac_browser_snapshot","tool_input":{"device":"dv_example1"}}`, args...); got != "" {
			t.Fatalf("%v own browser refused: %q", args, got)
		}
	}
}
