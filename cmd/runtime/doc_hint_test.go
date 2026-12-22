package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/docsreader"
)

func TestDocHint(t *testing.T) {
	noDocs(t)
	t.Setenv(docsreader.EnvReader, "https://hub.example.com/agents/docs/")
	t.Setenv("RUNTIME_LOCALE", "en")
	out, repo := t.TempDir(), t.TempDir()
	write := func(path string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("# x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	git := func(args ...string) {
		t.Helper()
		if o, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, o)
		}
	}
	git("init", "-q")
	tracked := write(filepath.Join(repo, "notes.md"))
	git("add", "notes.md")
	for path, want := range map[string]bool{
		write(filepath.Join(out, "it's a report.md")):        true,
		write(filepath.Join(out, "summary.html")):            true,
		write(filepath.Join(repo, "review.md")):              true,
		write(filepath.Join(out, "security-review.md")):      true,
		write(filepath.Join(out, "memory-leak-analysis.md")): true,
		write(filepath.Join(out, "claude-vs-codex.md")):      true,
		write(filepath.Join(out, "agents comparison.md")):    true,
		write(filepath.Join(out, "README.ru.md")):            false,
		write(filepath.Join(out, "README_ru.md")):            false,
		write(filepath.Join(out, "CLAUDE.local.md")):         false,
		write(filepath.Join(out, "index.html")):              false,
		tracked:                                              false,
		write(filepath.Join(repo, "README.md")):              false,
		write(filepath.Join(repo, "docs", "new-page.md")):    false,
		write(filepath.Join(repo, "dist", "page.html")):      false,
		write(filepath.Join(out, "table.csv")):               false,
		write(filepath.Join(out, "CLAUDE.md")):               false,
		filepath.Join(out, "none.md"):                        false,
		filepath.Dir(write(filepath.Join(out, "d", "a.b"))):  false,
	} {
		hint := docHint(path)
		if (hint != "") != want {
			t.Errorf("%s: %q", path, hint)
		}
		if strings.Contains(hint, "\n") {
			t.Errorf("%s: more than a line: %q", path, hint)
		}
	}
	if hint := docHint(filepath.Join(out, "it's a report.md")); !strings.Contains(hint, `harnessly docs publish '`+out+`/it'\''s a report.md' --title`) {
		t.Errorf("the command does not run as printed: %q", hint)
	}
	t.Setenv(docsreader.EnvReader, docsreader.None)
	if hint := docHint(filepath.Join(out, "summary.html")); hint != "" {
		t.Errorf("no documents, and yet: %q", hint)
	}
}
