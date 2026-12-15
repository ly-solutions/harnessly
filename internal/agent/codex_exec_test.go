package agent

import (
	"strings"
	"testing"
)

func TestCodexReportArgsTakeOnlyKnownOptions(t *testing.T) {
	got, ok := codexReportArgs("Готово:\n```json\n{\"summary\":\"Бэкап не прошёл\",\"importance\":4,\"area\":\"work\"," +
		"\"layers\":{\"signals\":[\"alert\"],\"context\":\"\"},\"ask\":{\"text\":\"Нужно?\",\"subject\":\"backup\"}," +
		"\"answers\":{\"q_1\":\"да\"},\"result\":{\"type\":\"alert\",\"version\":1},\"error\":\"x\",\"unknown\":\"--rm\",\"why\":null}\n```")
	want := []string{
		"dot", "report",
		"--summary=Бэкап не прошёл",
		"--area=work",
		"--importance=4",
		`--layers={"signals":["alert"],"context":""}`,
		`--ask={"text":"Нужно?","subject":"backup"}`,
		`--answers={"q_1":"да"}`,
		`--result={"type":"alert","version":1}`,
	}
	if !ok {
		t.Fatal("report not read")
	}
	// The order is the one of codexReportFlags; "error" and unknown keys never become arguments.
	if len(got) != len(want) {
		t.Fatalf("got %q want %q", got, want)
	}
	seen := map[string]bool{}
	for _, a := range got {
		seen[a] = true
	}
	for _, a := range want {
		if !seen[a] {
			t.Fatalf("missing %q in %q", a, got)
		}
	}
	for _, a := range got {
		if strings.HasPrefix(a, "--error") || strings.Contains(a, "--rm") {
			t.Fatalf("foreign option in %q", got)
		}
	}
	for _, bad := range []string{"", "no json", `{"error":"x"}`, "{broken"} {
		if args, ok := codexReportArgs(bad); ok {
			t.Fatalf("%q read as %q", bad, args)
		}
	}
}

func TestCodexFailureCode(t *testing.T) {
	cases := map[string][2]any{
		"timeout":      {"", true},
		"rate_limit":   {"You've hit your usage limit", false},
		"no_login":     {"Not logged in", false},
		"codex_failed": {"boom", false},
	}
	for want, in := range cases {
		if got := codexFailureCode(in[0].(string), in[1].(bool)); got != want {
			t.Errorf("%v: got %q want %q", in, got, want)
		}
	}
}

func TestAutomationReportArgs(t *testing.T) {
	if args, ok := automationReportArgs(`{"summary":"draft","area":"work","body":{"reply":"answer"}}`); !ok || len(args) != 5 || args[4] != `--body={"reply":"answer"}` {
		t.Fatalf("reply: %v", args)
	}
	for _, f := range []string{"watch-title", "rule-delete", "result", "outcome", "action", "source", "state"} {
		if _, ok := automationReportArgs(`{"summary":"draft","` + f + `":"extra"}`); ok {
			t.Errorf("%s crossed boundary", f)
		}
	}
}
