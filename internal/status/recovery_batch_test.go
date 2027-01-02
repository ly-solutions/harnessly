package status

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
)

type recoveryLayouts struct {
	fakeLayouts
	recover func([]Tab, func(string, string) bool) map[string]string
}

func (l *recoveryLayouts) RecoverSessions(_ context.Context, tabs []Tab, current func(string, string) bool) map[string]string {
	return l.recover(tabs, current)
}

func TestMissingSessionsRespectNewBindingsAndReplacedTabs(t *testing.T) {
	l := &recoveryLayouts{}
	m := New(Deps{Layouts: l, Tmux: &fakeTmux{}}, &recorder{})
	var heal []sessionRecovery
	for _, id := range []string{"old", "new", "deleted", "live", "found"} {
		e := &Entry{TmuxSession: id, PanelType: Some(agents.ClaudePanel)}
		m.set(id, e)
		heal = append(heal, recoveryFor(Tab{ID: id, SessionName: id}, e))
	}
	l.recover = func(tabs []Tab, current func(string, string) bool) map[string]string {
		if len(tabs) != len(heal) {
			t.Fatal("startup lookup did not receive the whole scan")
		}
		m.AdoptSession("old", "now-live")
		if current("old", "history") || !current("found", "history") {
			t.Fatal("stale candidate before commit")
		}
		// During the write, one tab is removed, another replaced, a
		// third gets the id its live process just announced.
		m.del("deleted")
		m.set("new", &Entry{TmuxSession: "new", PanelType: Some(agents.ClaudePanel)})
		m.AdoptSession("live", "live-id")
		return map[string]string{"new": "history", "deleted": "history", "live": "history", "found": "history"}
	}
	m.recoverMissingSessions(t.Context(), heal)
	if !m.acceptRecovery(heal[4], "history") {
		t.Fatal("queue and startup recovered the same id but the queue lost it")
	}
	if len(m.tabs) != 4 || m.tabs["new"].AgentSessionID.Has() || m.tabs["live"].AgentSessionID.Value() != "live-id" ||
		m.tabs["found"].AgentSessionID.Value() != "history" || m.tabs["old"].AgentSessionID.Value() != "now-live" {
		t.Fatal("late recovery replaced a live or removed tab")
	}
}

func TestMirrorOnlyPersistsCLIChangesAndDrainsAtStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &batchFakeLayouts{}
		m := New(Deps{Layouts: l, Tmux: &fakeTmux{}, ChatSession: func(string) bool { return true }}, &recorder{})
		m.set("tab", &Entry{TmuxSession: "s", CliState: Idle})
		ctx, cancel := context.WithCancel(t.Context())
		go m.persistLoop(ctx)
		m.MirrorChat("s", ChatState{Transcript: "path", AgentSessionID: "sid"})
		if len(m.drainPersist()) != 0 || m.tabs["tab"].AgentSessionID.Value() != "sid" {
			t.Fatal("metadata-only refresh queued a CLI write or failed to update the live tab")
		}
		m.MirrorChat("s", ChatState{CliState: Busy})
		synctest.Wait()
		m.MirrorChat("s", ChatState{CliState: Idle})
		time.Sleep(persistWindow + time.Millisecond)
		synctest.Wait()
		if len(l.batches) != 1 || len(l.batches[0]) != 1 || l.batches[0][0].CliState != Idle {
			t.Fatalf("burst: %+v", l.batches)
		}
		m.MirrorChat("s", ChatState{CliState: Busy})
		cancel()
		synctest.Wait()
		if len(l.batches) != 2 || l.batches[1][0].CliState != Busy {
			t.Fatalf("shutdown: %+v", l.batches)
		}
	})
}
