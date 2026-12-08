package agent

import (
	"strings"
	"testing"
)

func TestAgyExecScriptRunsInReadOnlyPlanSandbox(t *testing.T) {
	script := agyExecScript("", "/tmp/d", "gemini-4-carbon-low", "/tmp/d/p it.txt", "/tmp/d/a.txt", "/tmp/d/e.txt")
	for _, want := range []string{"cd '/tmp/d' && 'agy' '--sandbox' '--mode' 'plan' '--output-format' 'text'",
		"'--model' 'gemini-4-carbon-low'", "<'/tmp/d/p it.txt'", ">'/tmp/d/a.txt'", "2>'/tmp/d/e.txt'"} {
		if !strings.Contains(script, want) {
			t.Fatalf("script lacks %q: %s", want, script)
		}
	}
	for _, bad := range []string{"dangerously-skip-permissions", "accept-edits", "--mode' 'auto"} {
		if strings.Contains(script, bad) {
			t.Fatalf("script contains %q: %s", bad, script)
		}
	}
}

func TestAgyFailureCode(t *testing.T) {
	cases := map[string][2]any{
		"timeout":    {"", true},
		"rate_limit": {"RESOURCE_EXHAUSTED: quota exceeded", false},
		"no_login":   {"unauthenticated: login required", false},
		"agy_failed": {"unexpected error", false},
	}
	for want, in := range cases {
		if got := agyFailureCode(in[0].(string), in[1].(bool)); got != want {
			t.Errorf("%v: got %q want %q", in, got, want)
		}
	}
}
