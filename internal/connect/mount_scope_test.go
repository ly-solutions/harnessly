package connect

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDeviceMountScope(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	d := new(Device)
	file := filepath.Join(base, "data")
	if got := d.fsOp(&FSReq{Root: base, Path: file, Op: "create", Mode: 0600}); got.Errno != "" {
		t.Fatal(got.Errno)
	}
	if got := d.fsOp(&FSReq{Root: base, Path: file, Op: "rename", To: filepath.Join(outside, "data")}); got.Errno == "" {
		t.Fatal("rename left mount")
	}
	if got := d.fsOp(&FSReq{Root: base, Path: file, Op: "read", Size: -1}); got.Errno != "EINVAL" {
		t.Fatal(got.Errno)
	}
	if err := os.Symlink(outside, filepath.Join(base, "link")); err != nil {
		t.Skip(err)
	}
	if got := d.fsOp(&FSReq{Root: base, Path: filepath.Join(base, "link", "data"), Op: "create"}); got.Errno == "" {
		t.Fatal("write left mount")
	}
}

func TestMirrorScope(t *testing.T) {
	d := &Device{tmp: t.TempDir()}
	for _, name := range []string{"abc", TmpToken + "/../snapshot-a.sh", TmpToken + "/dir/claude-abc-cwd"} {
		if d.writeMirror(File{Path: name}) == nil {
			t.Fatal(name)
		}
	}
	name := TmpToken + "/snapshot-a.sh"
	if err := d.writeMirror(File{Path: name, Data: []byte("ok")}); err != nil {
		t.Fatal(err)
	}
	if b, err := d.readMirror(name); err != nil || string(b) != "ok" {
		t.Fatalf("mirror %s %v", b, err)
	}
}
