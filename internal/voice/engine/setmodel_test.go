package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSetModelSendsAReadyEngineBackToIdle(t *testing.T) {
	e := New(Config{Dir: t.TempDir(), Model: "base"})
	e.st = Status{State: "ready"}
	if e.SetModel("base") {
		t.Fatal("the same model changed something")
	}
	if !e.SetModel("tiny") {
		t.Fatal("a new model changed nothing")
	}
	if st := e.Status(); st.State != "idle" {
		t.Fatalf("state %q", st.State)
	}
	if m := e.pick(); m.File != Models["tiny"].File {
		t.Fatalf("pick %s", m.File)
	}
}

// A restarted runtime has not touched its engine yet: what is on the disk says whether it can recognize without a
// download, a half-fetched model does not count.
func TestInPlace(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "whisper-server")
	model := filepath.Join(dir, "models", Models["tiny"].File)
	if err := os.MkdirAll(filepath.Dir(model), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{bin, model} {
		if err := os.WriteFile(p, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e := New(Config{Dir: dir, Bin: bin, Model: "tiny"})
	if e.InPlace() {
		t.Fatal("a part of the model is enough")
	}
	if err := os.Truncate(model, Models["tiny"].Size); err != nil {
		t.Fatal(err)
	}
	if !e.InPlace() || e.Ready() {
		t.Fatalf("in place %v, ready %v", e.InPlace(), e.Ready())
	}
	e.st = Status{State: "failed"}
	if e.InPlace() {
		t.Fatal("a failed engine is offered")
	}
	none := New(Config{Dir: dir, Model: "tiny", LookPath: func(string) (string, error) { return "", os.ErrNotExist }})
	if none.localBinary() == "" && none.InPlace() {
		t.Fatal("no binary, and in place")
	}
}
