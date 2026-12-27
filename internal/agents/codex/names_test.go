package codex

import (
	"os"
	"path/filepath"
	"strings"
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

func TestSessionIndexOutOfOrderAndAtomicReplacement(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "session_index.jsonl")
	rows := `{"id":"s","thread_name":"Newest","updated_at":"2026-12-25T10:00:00.002Z"}
{"id":"s","thread_name":"Old","updated_at":"2026-12-25T13:00:00.001+03:00"}
{"id":"s","thread_name":"Undated"}
{"id":"s","updated_at":"2026-12-25T14:00:00Z"}
{"id":"other","thread_name":"First"}
{"id":"other","thread_name":"Second"}
`
	if err := os.WriteFile(path, []byte(rows), 0600); err != nil {
		t.Fatal(err)
	}
	var names Names
	if text, at := names.Lookup(home, "s"); text != "Newest" || at.Nanosecond() != 2000000 {
		t.Fatalf("out-of-order index: %q, %v", text, at)
	}
	if text, at := names.Lookup(home, "other"); text != "Second" || !at.IsZero() {
		t.Fatalf("legacy index: %q, %v", text, at)
	}
	// A restored file can have exactly the previous size and modification time.
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	next := path + ".tmp"
	if err := os.WriteFile(next, []byte(strings.Replace(rows, "Newest", "Update", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(next, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, path); err != nil {
		t.Fatal(err)
	}
	if got := names.Name(home, "s"); got != "Update" {
		t.Fatalf("cache survived replacement: %q", got)
	}
}
