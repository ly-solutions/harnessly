package main

import (
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/tmux"
	"github.com/ly-solutions/harnessly/internal/wire"
)

func TestUnloadUsesOnlyConfirmedAbsentSessions(t *testing.T) {
	// No live tmux or process calls. The snapshot is shared by the sweep.
	m := &v2Tmux{snap: paneSnap{at: time.Now().Add(time.Minute), ok: true, panes: map[string]tmux.PaneInfo{"present": {}}}}
	s := &v2Stopper{v: &v2Live{tm: m, c: &core{}, hub: wire.NewHub(nil)}}
	if watched, known := s.WatchedForUnload("tab-a", "absent"); watched || !known {
		t.Fatal("only a missing session may take the cheap path")
	}
	if _, known := s.WatchedForUnload("tab-b", "present"); known {
		t.Fatal("the snapshot is not proof no one is watching an existing session")
	}
	m.snap.ok = false
	if _, known := s.WatchedForUnload("tab-a", "absent"); known {
		t.Fatal("an unavailable snapshot was read as an empty one")
	}
}
