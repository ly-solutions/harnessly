package convo

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// realSync is what the runtime writes its store with. Only a power cut tells a synced file from another one, and no test
// here cuts the power, so the package's tests go without it: a few thousand waits for the disk were minutes on a busy
// runner. TestWritesAreSynced holds what is left out.
var realSync = syncFile

func TestMain(m *testing.M) {
	syncFile = func(*os.File) error { return nil }
	os.Exit(m.Run())
}

// A write syncs the new file before it takes the old one's place, and the folder after; a file that could not be synced
// never replaces the old one.
func TestWritesAreSynced(t *testing.T) {
	if reflect.ValueOf(realSync).Pointer() != reflect.ValueOf((*os.File).Sync).Pointer() {
		t.Fatal("the store does not write with fsync")
	}
	quick := syncFile
	t.Cleanup(func() { syncFile = quick })
	dir := t.TempDir()
	path := filepath.Join(dir, "v.json")
	if err := writeRaw(path, []byte("old")); err != nil {
		t.Fatal(err)
	}
	now := func() string {
		raw, _ := os.ReadFile(path)
		return string(raw)
	}
	var steps []string
	syncFile = func(f *os.File) error {
		what := "file"
		if f.Name() == dir {
			what = "folder"
		}
		steps = append(steps, what+" over "+now())
		return realSync(f)
	}
	if err := writeRaw(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if want := []string{"file over old", "folder over new"}; !reflect.DeepEqual(steps, want) {
		t.Fatalf("synced %q, want %q", steps, want)
	}
	syncFile = func(*os.File) error { return errors.New("no space") }
	if err := writeRaw(path, []byte("lost")); err == nil || now() != "new" {
		t.Fatalf("a failed sync: %v, the file is %q", err, now())
	}
}
