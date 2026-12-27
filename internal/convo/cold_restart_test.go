package convo

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

func TestRestorePreservesIdleAgeOnlyForOldStoppedChats(t *testing.T) {
	r := newUnloadRig(t)
	r.stopAndRest()
	old := r.listedRecord()
	now := r.clock.Now()
	if now.Sub(restoredUse(old, now)) < UnloadAfter {
		t.Fatal("restarting reset the age of an old stopped conversation")
	}
	recent := old
	recent.SeenAt = now.UnixMilli()
	working := old
	working.State.K = wire.StateWorking
	for _, rec := range []wire.Conversation{recent, working, {}} {
		if used := restoredUse(rec, now); !used.Equal(now) {
			t.Fatalf("unsafe early unload of %s: %v", rec.State.K, used)
		}
	}
	r.rt.Stop()
	r.rt = r.unloadRuntime()
	if err := r.rt.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer r.rt.Stop()
	r.tick(ReapEvery)
	if got := r.rt.Unload(); len(got) != 1 || got[0] != r.id || r.rt.Loaded() != 0 {
		t.Fatalf("first sweep: %v, held by %q", got, r.why())
	}
	if list := r.listedRecord(); list.ID != old.ID || r.rt.Loaded() != 0 {
		t.Fatal("parking changed the list or reading the list woke the chat")
	}
	r.snap()
	if r.rt.Loaded() != 1 || len(r.rt.Unload()) != 0 {
		t.Fatal("a real visit did not reset the idle clock")
	}
}

func TestMovedTranscriptPollIsOnlyForStoppedBackgroundReads(t *testing.T) {
	r := newUnloadRig(t)
	r.stopAndRest()
	c := r.rt.loaded(r.id).c
	c.rec.AgentSessionID = "known"
	c.rec.TranscriptPath = filepath.Join(r.dir, "absent.jsonl")
	if _, err := os.Stat(c.rec.TranscriptPath); !os.IsNotExist(err) {
		t.Fatal("expected a missing path")
	}
	var direct, polled int
	c.d.AgentSession = func(wire.Provider, string) (AgentSession, bool) { direct++; return AgentSession{}, false }
	c.d.AgentSessionForPoll = func(wire.Provider, string) (AgentSession, bool) { polled++; return AgentSession{}, false }
	now := r.clock.Now()
	c.relocateTranscript(now, false)
	c.relocateTranscript(now, true)
	c.rec.State.K, c.stoppedAtRestart = wire.StateUnknown, true
	c.relocateTranscript(now.Add(30*time.Second), false)
	c.rec.State.K = wire.StateWorking
	c.relocateTranscript(now.Add(time.Minute), false)
	if polled != 2 || direct != 2 {
		t.Fatalf("polls %d, direct %d", polled, direct)
	}
}

func TestHistorySweepDoesNotKeepAStoppedChatResident(t *testing.T) {
	r := goneRig(t, nowhere)
	defer r.rt.Stop()
	r.tick(2 * HistoryQuiet)
	r.tick(FeedKept + time.Second)
	polls := 0
	r.rt.d.AgentSessionForPoll = func(wire.Provider, string) (AgentSession, bool) {
		polls++
		return AgentSession{}, false
	}
	if err := os.Remove(r.path); err != nil {
		t.Fatal(err)
	}
	// A sweep may have to write a new history flag. That write must
	// neither buy another six hours nor disappear when the chat parks.
	r.rt.historyLook(time.Time{})
	if !r.rec().HistoryGone || polls != 1 {
		t.Fatal("the missing transcript was not marked")
	}
	if got := r.rt.Unload(); len(got) != 1 || got[0] != r.id {
		t.Fatalf("the history check kept the actor alive: %v", got)
	}
	if changed := r.rt.LookForHistory(); len(changed) != 0 || r.rt.Loaded() != 0 || !r.rec().HistoryGone {
		t.Fatalf("a second sweep revived an unchanged chat: %v", changed)
	}
	r.snap()
	if r.rt.Loaded() != 1 || len(r.rt.Unload()) != 0 {
		t.Fatal("the real read did not wake the chat")
	}
}
