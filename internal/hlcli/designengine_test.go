package hlcli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeClaude is a Claude Code whose session ends with the script's words.
func fakeClaude(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// A script reads the check's stdout: it is JSON whatever happened, and a plan with no usage left is not a broken engine.
func TestDesignEngineCheckAnswersJSONOnFailure(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	for name, c := range map[string]struct{ script, reason, window string }{
		"weekly limit in the session's answer": {`echo '{"is_error":true,"result":"You'"'"'ve hit your weekly limit · resets Oct 7, 5am (UTC)"}'; exit 1`, "plan-limit", "weekly"},
		"weekly limit in plain words":          {`echo "You've hit your weekly limit · resets Oct 7, 5am (UTC)"; echo "a warning" >&2; exit 1`, "plan-limit", "weekly"},
		"session limit, exit code 0":           {`echo '{"is_error":true,"result":"5-hour limit reached ∙ resets 6pm"}'`, "plan-limit", "session"},
		"the session's own budget":             {`echo '{"is_error":true,"result":"Budget limit reached"}'; exit 1`, "failed", ""},
		"not logged in":                        {`echo '{"is_error":true,"result":"Invalid API key · Please run /login"}'; exit 1`, "failed", ""},
		"nothing said":                         {`exit 1`, "failed", ""},
		"the tool failed":                      {`echo '{"result":"ERROR no such type"}'`, "failed", ""},
	} {
		t.Run(name, func(t *testing.T) {
			for _, sub := range [][]string{{"check"}, {"fetch", "--dir", t.TempDir()}} {
				args := append([]string{"--json", "design", "engine"}, append(sub, "--claude", fakeClaude(t, c.script))...)
				r := runWith(t, t.TempDir(), nil, "", args...)
				var got struct {
					Error, Message, Window string
					ResetsAt               int64
				}
				if err := json.Unmarshal([]byte(r.out), &got); err != nil {
					t.Fatalf("%v: stdout is not JSON: %q (%v)", sub, r.out, err)
				}
				if r.code != 1 || got.Error != c.reason || got.Window != c.window || got.Message == "" || r.errs == "" {
					t.Errorf("%v: code %d, %+v, stderr %q", sub, r.code, got, r.errs)
				}
				if c.reason == "plan-limit" && got.ResetsAt == 0 {
					t.Errorf("%v: no reset: %+v", sub, got)
				}
			}
		})
	}
	if r := runWith(t, t.TempDir(), nil, "", "design", "engine", "check", "--claude", fakeClaude(t, "exit 1")); r.code != 1 || r.out != "" {
		t.Errorf("without --json nothing is on stdout: %d %q", r.code, r.out)
	}
}

// The watcher ends quietly on a used up plan and names the reason of any other failure.
func TestDesignEngineWatchTellsALimitFromAFailure(t *testing.T) {
	for _, tool := range []string{"bash", "node"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	for name, c := range map[string]struct {
		answer, want string
		code         int
	}{
		"limit":    {`{"error":"plan-limit","message":"weekly limit"}`, "not checked: weekly limit", 0},
		"broken":   {`{"error":"failed","message":"no such type"}`, "failed (failed): no such type", 1},
		"no words": {``, "failed (unknown): no answer", 1},
	} {
		t.Run(name, func(t *testing.T) {
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "harnessly"), []byte("#!/bin/sh\nprintf '%s' '"+c.answer+"'\nexit 1\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("bash", "../../scripts/design-engine-watch.sh")
			cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "DESIGN_ENGINE_WATCH_CORPUS="+bin, "DESIGN_ENGINE_WATCH_OUT="+t.TempDir())
			out, _ := cmd.CombinedOutput()
			if cmd.ProcessState.ExitCode() != c.code || !strings.Contains(string(out), c.want) || strings.Contains(string(out), "SyntaxError") {
				t.Errorf("exit %d: %s", cmd.ProcessState.ExitCode(), out)
			}
		})
	}
}
