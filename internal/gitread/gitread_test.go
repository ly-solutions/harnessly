package gitread

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestJSHelpers(t *testing.T) {
	if got := jsTrim("\u0085x\ufeff \u2028"); got != "\u0085x" {
		t.Errorf("trim %q", got)
	}
	if jsLength("a😀") != 3 || jsPrefix("a😀b", 3) != "a😀" || jsPrefix("a😀b", 2) != "a\ufffd" || jsPrefix("abc", 7) != "abc" {
		t.Errorf("utf16 slicing")
	}
	if i := jsLastIndexOf("😀\ndiff --git a\ndiff --git b", "\ndiff --git", 10); i != 2 {
		t.Errorf("lastIndexOf %d", i)
	}
	if jsLastIndexOf("abc", "\ndiff", 2) != -1 {
		t.Errorf("lastIndexOf absent")
	}
	// Node's decoder: one replacement per maximal invalid subsequence.
	got := decodeUTF8([]byte{0x61, 0xe2, 0x82, 0x62, 0xff, 0xf0, 0x9f, 0x98, 0x63, 0xed, 0xa0, 0x80})
	if got != "a\ufffdb\ufffd\ufffdc\ufffd\ufffd\ufffd" {
		t.Errorf("decode %q", got)
	}
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@x")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestCommitChanges(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	_ = os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644)
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "first")
	head := gitIn(t, dir, "rev-parse", "HEAD")

	q := func(kv ...string) url.Values {
		v := url.Values{}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	if st, v := CommitChanges(q("root", dir, "sha", head)); st != 200 || !strings.Contains(v.(Changes).Diff, "+one") {
		t.Fatalf("changes %d %+v", st, v)
	}
	if st, _ := CommitChanges(q("root", filepath.Join(dir, "sub"), "sha", head)); st != 404 {
		t.Fatalf("changes outside the root %d", st)
	}
	if st, _ := CommitChanges(url.Values{"root": {dir, dir}, "sha": {head}}); st != 404 {
		t.Fatalf("repeated root %d", st)
	}
}

func TestChangesTruncation(t *testing.T) {
	// The cut keeps whole files: up to the last file header that starts before the limit.
	d := "diff --git a\n" + strings.Repeat("x", maxChangesDiff-100) + "\ndiff --git b\n" + strings.Repeat("y", 200)
	cut := jsLastIndexOf(d, "\ndiff --git", maxChangesDiff) + 1
	if got := jsPrefix(d, cut); !strings.HasSuffix(got, "x\n") || strings.Contains(got, "diff --git b") {
		t.Fatalf("cut at %d", cut)
	}
}
