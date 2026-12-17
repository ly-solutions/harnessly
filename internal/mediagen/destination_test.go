package mediagen

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMediaCopyDestination(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "a", "b")
	allow := func(p string) bool { return p == dest }
	root, err := copyDestination(dest, allow)
	if err != nil {
		t.Fatal(err)
	}
	root.Close()
	if err := os.Rename(filepath.Join(dir, "a"), filepath.Join(dir, "old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "a")); err != nil {
		t.Skip(err)
	}
	if other, err := copyDestination(dest, allow); err == nil {
		other.Close()
		t.Fatal("destination changed")
	}
}
