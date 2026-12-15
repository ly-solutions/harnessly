package privatefile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateReplacement(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := Write(root, "../bad", nil); err == nil {
		t.Fatal("accepted a non-local name")
	}
	old := filepath.Join(dir, "old")
	if err := os.WriteFile(old, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := root.Symlink("old", "settings"); err != nil {
		t.Skip(err)
	}
	if err := Write(root, "settings", []byte("new")); err != nil {
		t.Fatal(err)
	}
	if b, err := root.ReadFile("old"); err != nil || string(b) != "original" {
		t.Fatal("changed link target")
	}
	if b, err := root.ReadFile("settings"); err != nil || string(b) != "new" {
		t.Fatal("missing replacement")
	}
}
