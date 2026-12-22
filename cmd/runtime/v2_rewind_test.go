package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ly-solutions/harnessly/internal/wire"
)

func TestTheRewinderCountsTheFilesOfTheFolder(t *testing.T) {
	base := t.TempDir()
	cwd := filepath.Join(base, "work")
	put := func(name, text string) {
		if err := os.WriteFile(filepath.Join(cwd, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	put("kept", "1")
	put("gone", "1")
	put("edited", "1")
	c := &core{}
	c.cfg.DataDir, c.cfg.Home = filepath.Join(base, "data"), filepath.Join(base, "home")
	sc, err := c.checkpointStore().Scope("tab-a", cwd)
	if err != nil {
		t.Fatal(err)
	}
	const at = 1_800_000_000_000
	if _, reason := sc.Take(at); reason != "" {
		t.Fatal(reason)
	}
	put("new", "1")
	put("edited", "2")
	if err := os.Remove(filepath.Join(cwd, "gone")); err != nil {
		t.Fatal(err)
	}

	rw, conv := v2Rewinder{c}, wire.Conversation{ID: "tab-a", Cwd: cwd}
	if _, ok, err := rw.Snapshot(context.Background(), conv, at+snapshotSlackMs+1, at+60_000); ok || err != nil {
		t.Fatalf("a snapshot of another turn: %v %v", ok, err)
	}
	s, ok, err := rw.Snapshot(context.Background(), conv, at+1000, at+60_000)
	if !ok || err != nil || s.At != at {
		t.Fatalf("snapshot %+v %v %v", s, ok, err)
	}
	got, more, err := rw.Changes(context.Background(), s)
	want := []wire.RewindChange{{Path: "edited", Change: wire.FileChanged}, {Path: "gone", Change: wire.FileRestored},
		{Path: "new", Change: wire.FileRemoved}}
	if err != nil || more != 0 || !slices.Equal(got, want) {
		t.Fatalf("changes %v, %d more, %v", got, more, err)
	}
}
