package connectors

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStateScope(t *testing.T) {
	dir := t.TempDir()
	m := &Managed{dir: filepath.Join(dir, "managed")}
	s := &Service{dir: dir}
	for _, bad := range []string{"", "..", ".", "../other", "a/b", "a\\b"} {
		if m.saveChain(chain{Source: bad}) == nil || s.writeState(bad, ".memo.json", nil) == nil || s.removeMemo(bad) == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	if err := m.saveChain(chain{Source: "test", Seq: 7}); err != nil {
		t.Fatal(err)
	}
	if got, ok := m.loadChain("test"); !ok || got.Seq != 7 {
		t.Fatal("state not restored")
	}
	if err := os.Rename(filepath.Join(m.dir, "test.json"), filepath.Join(m.dir, "other.json")); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.loadChain("other"); ok {
		t.Fatal("wrong source restored")
	}
}
