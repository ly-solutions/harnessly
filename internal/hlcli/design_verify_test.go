package hlcli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDesignHooksBriefOnceAndAskForTheCheck(t *testing.T) {
	root, data := t.TempDir(), t.TempDir()
	dir := filepath.Join(root, "site", "project")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "site", "artifact.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	board := filepath.Join(dir, "Мой экран.dc.html")
	at := time.Now().Add(-time.Hour)
	change := func() {
		at = at.Add(time.Minute)
		if err := os.WriteFile(board, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(board, at, at); err != nil {
			t.Fatal(err)
		}
	}
	change()
	env := map[string]string{"HARNESSLY_SESSION": "s-1", "HARNESSLY_DATA_DIR": data}
	e := func(in any, out *bytes.Buffer) Env {
		raw, _ := json.Marshal(in)
		return Env{Getenv: func(k string) string { return env[k] }, Stdin: bytes.NewReader(raw), Stdout: out, Cwd: root}
	}
	run := func(name string, in any) string {
		var out bytes.Buffer
		if code := Run([]string{"hook", name}, e(in, &out)); code != 0 {
			t.Fatalf("%s: %d", name, code)
		}
		return out.String()
	}
	edit := map[string]any{"tool_name": "Edit", "session_id": "a", "tool_input": map[string]any{"file_path": board}}
	if out := run("design-work", map[string]any{"tool_name": "Edit", "session_id": "a", "tool_input": map[string]any{"file_path": "/x/a.go"}}); out != "" {
		t.Fatalf("not a board: %q", out)
	}
	if out := run("design-work", edit); !strings.Contains(out, "additionalContext") || !strings.Contains(out, "design guide check") || strings.Contains(out, "permissionDecision") {
		t.Fatalf("the brief: %q", out)
	}
	if out := run("design-work", edit); out != "" {
		t.Fatalf("the brief is told once: %q", out)
	}
	if out := run("design-verify", map[string]any{}); out != "" {
		t.Fatalf("an unchanged board: %q", out)
	}
	run("design-work", edit)
	change()
	if out := run("design-verify", map[string]any{}); !strings.Contains(out, `"block"`) || !strings.Contains(out, "design check site --board") {
		t.Fatalf("a changed board: %q", out)
	}
	if out := run("design-verify", map[string]any{"stop_hook_active": true}); out != "" {
		t.Fatalf("asked twice: %q", out)
	}
	// A shell command names the project, not the board; the check after the change settles it.
	run("design-work", map[string]any{"tool_name": "Bash", "cwd": dir, "tool_input": map[string]any{"command": "sed -i s/a/b/ 'Мой экран.dc.html'"}})
	change()
	c := &cli{env: e(nil, &bytes.Buffer{})}
	c.boardsChecked("site", []string{"Мой экран"})
	if out := run("design-verify", map[string]any{}); out != "" {
		t.Fatalf("a checked board: %q", out)
	}
}

func TestDesignGuide(t *testing.T) {
	for _, loc := range []string{"en", "ru"} {
		t.Setenv("RUNTIME_LOCALE", loc)
		for _, topic := range []string{"", "brief", "format", "mobile", "settings", "check"} {
			var out bytes.Buffer
			args := []string{"design", "guide"}
			if topic != "" {
				args = append(args, topic)
			}
			code := Run(args, Env{Getenv: func(string) string { return "" }, Stdout: &out})
			if code != 0 || out.Len() < 400 || strings.Contains(out.String(), "{{cli}}") {
				t.Errorf("%s %q: %d\n%.200s", loc, topic, code, out.String())
			}
		}
	}
}
