package desktoporigin

import (
	"encoding/json"
	"strings"
	"testing"
)

const dev = "dv_hvwgql7purahg4zmg32v"

func call(t *testing.T, o *Origin, tool string, input map[string]any) string {
	t.Helper()
	raw, _ := json.Marshal(input)
	return Verdict(o, "harnessly", tool, raw)
}

func TestVerdictHoldsTheBrowserToTheDesktop(t *testing.T) {
	o := &Origin{Device: dev}
	cases := []struct {
		tool  string
		input map[string]any
		deny  string
	}{
		{"mcp__harnessly__mac_browser_snapshot", map[string]any{"device": dev}, ""},
		{"mcp__harnessly__mac_browser_click", map[string]any{"device": dev, "ref": "e1"}, ""},
		{"mcp__harnessly__mac_browser_snapshot", map[string]any{}, `device="` + dev + `"`},
		{"mcp__harnessly__mac_browser_snapshot", map[string]any{"device": "dv_fxhpimn5yazslchcyzfx"}, "that device only"},
		{"mcp__harnessly__mac_browser_screenshot", map[string]any{"device": dev}, "not allowed"},
		{"mcp__harnessly__chrome_snapshot", map[string]any{}, "mac_browser_snapshot"},
		{"mcp__harnessly__chrome_evaluate", map[string]any{"device": dev}, "mac_browser_evaluate"},
		// An older runtime's chrome_* with the desktop's device is the person's browser.
		{"mcp__harnessly__chrome_navigate", map[string]any{"device": dev}, ""},
		{"mcp__harnessly__computer_task", map[string]any{"device": dev}, "Control of the person's computer is off"},
		// Other tools and other servers are not looked at.
		{"Bash", map[string]any{"command": "ls"}, ""},
		{"mcp__other__chrome_snapshot", map[string]any{}, ""},
		{"mcp__harnessly__delegate_task", map[string]any{}, ""},
	}
	for _, c := range cases {
		got := call(t, o, c.tool, c.input)
		if c.deny == "" && got != "" || c.deny != "" && !strings.Contains(got, c.deny) {
			t.Errorf("%s %v: %q, want refusal containing %q", c.tool, c.input, got, c.deny)
		}
	}
}

func TestVerdictComputer(t *testing.T) {
	o := &Origin{Device: dev, Computer: true}
	if got := call(t, o, "mcp__harnessly__computer_task", map[string]any{"device": dev, "goal": "x"}); got != "" {
		t.Fatalf("own device refused: %q", got)
	}
	if got := call(t, o, "mcp__harnessly__computer_task", map[string]any{"goal": "x"}); !strings.Contains(got, dev) {
		t.Fatalf("no device: %q", got)
	}
}

func TestNoMarkLetsEverythingGo(t *testing.T) {
	if got := call(t, nil, "mcp__harnessly__chrome_snapshot", map[string]any{}); got != "" {
		t.Fatal(got)
	}
	if Answer([]byte(`{"tool_name":"mcp__harnessly__chrome_snapshot","tool_input":{}}`), nil, "harnessly") != nil {
		t.Fatal("answered without a mark")
	}
}

func TestAnswerIsAHookRefusal(t *testing.T) {
	out := Answer([]byte(`{"tool_name":"mcp__harnessly__chrome_open","tool_input":{"url":"https://x"}}`), &Origin{Device: dev}, "harnessly")
	var m map[string]map[string]string
	if json.Unmarshal(out, &m) != nil || m["hookSpecificOutput"]["permissionDecision"] != "deny" ||
		!strings.Contains(m["hookSpecificOutput"]["permissionDecisionReason"], "mac_browser_open") {
		t.Fatalf("answer: %s", out)
	}
}

func TestMarkAndTell(t *testing.T) {
	dir := t.TempDir()
	s := "hs-ws-A-pane-B-tab-C"
	if Tell(dir, s, false) != "" {
		t.Fatal("a chat never marked is told something")
	}
	if err := Mark(dir, s, &Origin{Device: dev}); err != nil {
		t.Fatal(err)
	}
	first := Tell(dir, s, false)
	if !strings.Contains(first, dev) || strings.Contains(first, "computer_task") || strings.Count(first, "\n") != 0 {
		t.Fatalf("first line: %q", first)
	}
	if Tell(dir, s, false) != "" {
		t.Fatal("told twice without a change")
	}
	if Tell(dir, s, true) != first {
		t.Fatal("not told again after a compaction")
	}
	_ = Mark(dir, s, &Origin{Device: "dv_fxhpimn5yazslchcyzfx", Computer: true})
	if got := Tell(dir, s, false); !strings.Contains(got, "dv_fxhpimn5yazslchcyzfx") || !strings.Contains(got, "computer_task") {
		t.Fatalf("new device: %q", got)
	}
	_ = Mark(dir, s, nil)
	if got := Tell(dir, s, false); !strings.Contains(got, "no longer") {
		t.Fatalf("unmarked: %q", got)
	}
	if Tell(dir, s, false) != "" || Tell(dir, s, true) != "" {
		t.Fatal("told again after it no longer applies")
	}
}

func TestMarkRefusesBadNames(t *testing.T) {
	dir := t.TempDir()
	if Mark(dir, "../x", &Origin{Device: dev}) == nil || Mark(dir, "s", &Origin{Device: "dv_../x"}) == nil {
		t.Fatal("bad name accepted")
	}
	if Of(dir, "../x") != nil {
		t.Fatal("read outside")
	}
}

func TestDesktopTabActionsAreNotServerAliases(t *testing.T) {
	origin := &Origin{Device: dev}
	for _, action := range []string{"scroll", "request_login"} {
		name := "mcp__harnessly__mac_browser_" + action
		args := map[string]any{"device": dev, "tab": "2bf04802-872e-447f-9ea1-a8841a70536b"}
		if action == "scroll" {
			args["direction"] = "down"
		}
		if why := call(t, origin, name, args); why != "" {
			t.Fatal(why)
		}
		if why := call(t, origin, "mcp__harnessly__chrome_"+action, args); why == "" {
			t.Fatal("server alias allowed", action)
		}
		args["device"] = "dv_other001"
		if why := call(t, origin, name, args); why == "" {
			t.Fatal("other Desktop allowed", action)
		}
		delete(args, "device")
		if why := call(t, origin, name, args); why == "" {
			t.Fatal("implicit device allowed", action)
		}
	}
}

func TestSameDeviceControlChangeRefreshesHint(t *testing.T) {
	dir := t.TempDir()
	for _, enabled := range []bool{false, true, false} {
		if err := Mark(dir, "chat", &Origin{Device: dev, Computer: enabled}); err != nil {
			t.Fatal(err)
		}
		line := Tell(dir, "chat", false)
		if !strings.Contains(line, dev) || strings.Contains(line, "computer_task") != enabled || strings.Contains(line, "browser only") == enabled {
			t.Fatalf("control %v, hint %q", enabled, line)
		}
	}
}

func TestDesktopHintReusesTheCurrentSiteAndWaitsForLogin(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		line := Line(&Origin{Device: dev, Computer: enabled})
		for _, required := range []string{"mac_browser_tabs", "reuse the matching tab in this chat", "mac_browser_snapshot", "mac_browser_open only", "private document", "Wait for manual sign-in", "Never switch to either as a fallback", "free server tabs"} {
			if !strings.Contains(line, required) {
				t.Errorf("computer=%t, missing desktop guidance %q", enabled, required)
			}
		}
	}
}
