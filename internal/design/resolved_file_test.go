package design

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolvedFileRejectsReplacement(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "asset")
	writeFile(t, file, "one")
	st, err := resolvedInfo(file)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(file, file+".old"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, file, "two")
	if _, err := readResolvedAsset(file, st); err == nil {
		t.Fatal("read replacement as old version")
	}
	if err = os.Symlink(file, file+".link"); err != nil {
		t.Skip(err)
	}
	if _, err := readResolvedAsset(file+".link", nil); err == nil {
		t.Fatal("followed a substituted link")
	}
}
