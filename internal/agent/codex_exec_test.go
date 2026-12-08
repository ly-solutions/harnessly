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

func TestCodexExecScriptRunsInReadOnlySandboxWithNothingAsked(t *testing.T) {
	script := codexExecScript("", "/tmp/d", "gpt-6.2-sol", "/tmp/d/p it.txt", "/tmp/d/a.txt", "/tmp/d/e.txt")
	for _, want := range []string{"'codex' 'exec' '--sandbox' 'read-only'", `'approval_policy="never"'`, "'-m' 'gpt-6.2-sol'", "'-o' '/tmp/d/a.txt'",
		"<'/tmp/d/p it.txt'", "2>'/tmp/d/e.txt'"} {
		if !strings.Contains(script, want) {
			t.Fatalf("script lacks %q: %s", want, script)
		}
	}
	for _, bad := range []string{"danger", "--yolo", "workspace-write", "bypass"} {
		if strings.Contains(script, bad) {
			t.Fatalf("script contains %q: %s", bad, script)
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
