package files

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Links in the uploads folder are never followed.
func TestUploadsDoNotFollowLinks(t *testing.T) {
	root := t.TempDir()
	dir, outside := filepath.Join(root, "uploads"), filepath.Join(root, "outside")
	for _, d := range []string{filepath.Join(dir, "ws"), filepath.Join(outside, "tab")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Symlink(outside, filepath.Join(dir, "linked"))
	_ = os.Symlink(filepath.Join(outside, "tab"), filepath.Join(dir, "ws", "tab"))
	u := &Uploads{Dir: dir}
	if err := os.MkdirAll(filepath.Join(dir, "ws", "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ws", "real", "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	old := time.Now().Add(-48 * time.Hour)
	victim := filepath.Join(outside, "tab", "keep.png")
	_ = os.WriteFile(victim, []byte("keep"), 0o644)
	_ = os.Chtimes(victim, old, old)
	_ = os.MkdirAll(filepath.Join(dir, "ws2", "tab"), 0o755)
	_ = os.Symlink(victim, filepath.Join(dir, "ws2", "tab", "link.png"))
	res := u.Clean(true)
	if _, err := os.Stat(victim); err != nil {
		t.Fatal("the clean-up removed a file outside the uploads folder")
	}
	if _, err := os.Lstat(filepath.Join(dir, "ws2", "tab", "link.png")); err != nil {
		t.Fatal("the clean-up removed a link")
	}
	if res.Deleted != 1 || res.FreedBytes != 1 {
		t.Fatalf("clean-up %+v", res)
	}
}
