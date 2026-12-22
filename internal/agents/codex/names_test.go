package codex

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNamesTakesTheLastNameOfASession(t *testing.T) {
	home := t.TempDir()
	index := filepath.Join(home, "session_index.jsonl")
	write := func(body string) {
		t.Helper()
		f, err := os.OpenFile(index, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(body); err != nil {
			t.Fatal(err)
		}
	}
	var n Names
	if got := n.Name(home, "s1"); got != "" {
		t.Fatalf("no index: %q", got)
	}
	write(`{"id":"s1","thread_name":"First","updated_at":"2026-12-01T10:00:00Z"}` + "\nnot json\n" +
		`{"id":"s2","thread_name":"Other","updated_at":"2026-12-01T10:00:00Z"}` + "\n")
	if got := n.Name(home, "s1"); got != "First" {
		t.Fatalf("%q", got)
	}
	write(`{"id":"s1","thread_name":"Second","updated_at":"2026-12-01T11:00:00Z"}` + "\n" + `{"id":"s2","thread_name":"","updated_at":"2026-12-01T11:00:00Z"}` + "\n")
	if a, b := n.Name(home, "s1"), n.Name(home, "s2"); a != "Second" || b != "" {
		t.Fatalf("%q %q", a, b)
	}
}

func TestHomeOfARollout(t *testing.T) {
	for path, want := range map[string]string{
		"/home/x/.codex/sessions/2026/12/01/rollout-1.jsonl": "/home/x/.codex",
		"/srv/codex-b/sessions/2026/12/01/rollout-1.jsonl":   "/srv/codex-b",
		"/tmp/rollout.jsonl": "",
		"":                   "",
	} {
		if got := HomeOf(path); got != want {
			t.Errorf("%q: %q", path, got)
		}
	}
}
