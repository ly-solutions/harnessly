package convo

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// goneRig is a chat with one answered turn whose agent has stopped, a day and more ago. find is what the agent's CLI
// still keeps of its sessions.
func goneRig(t *testing.T, find func() (AgentSession, bool)) *rig {
	t.Helper()
	r := newRig(t)
	r.deps = func(d *Deps) {
		d.AgentSession = func(_ wire.Provider, id string) (AgentSession, bool) {
			if id != "session-1" {
				return AgentSession{}, false
			}
			return find()
		}
	}
	r.rt = r.runtime()
	r.open()
	if err := r.rt.Attach(r.id, "", "", "session-1"); err != nil {
		t.Fatal(err)
	}
	r.tick(time.Second)
	r.user("fix it")
	r.say("fixed")
	r.turnEnd()
	r.tick(time.Second)
	r.stopAgent()
	r.tick(time.Second)
	if k := r.rec().State.K; k != wire.StateStopped {
		t.Fatalf("the chat is %s", k)
	}
	return r
}

func nowhere() (AgentSession, bool) { return AgentSession{}, false }

func TestChatWhoseTranscriptWasErasedSaysSo(t *testing.T) {
	r := goneRig(t, nowhere)
	r.tick(2 * HistoryQuiet)
	if got := r.rt.LookForHistory(); len(got) != 0 || r.rec().HistoryGone {
		t.Fatalf("the transcript is there, and the sweep says %v", got)
	}

	kept, err := os.ReadFile(r.path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(r.path); err != nil {
		t.Fatal(err)
	}
	before := r.rec()
	if got := r.rt.LookForHistory(); len(got) != 1 || got[0] != r.id {
		t.Fatalf("the transcript is erased, and the sweep says %v", got)
	}
	rec := r.rec()
	if !rec.HistoryGone || rec.Rev <= before.Rev {
		t.Fatalf("the record does not say the history is gone: %+v", rec)
	}
	if rec.LastActivityAt != before.LastActivityAt || rec.LastPromptAt != before.LastPromptAt || rec.Title != before.Title {
		t.Fatalf("the sweep moved the chat\n was %+v\n now %+v", before, rec)
	}
	if got := r.rt.LookForHistory(); len(got) != 0 {
		t.Fatalf("a second sweep changed %v again", got)
	}

	// The record keeps it through a restart, and lets go of it once the file is back.
	r.rt.Stop()
	r.restart()
	if !r.rec().HistoryGone {
		t.Fatal("a restart lost it")
	}
	if err := os.WriteFile(r.path, kept, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := r.rt.LookForHistory(); len(got) != 1 || r.rec().HistoryGone {
		t.Fatalf("the file came back, and the sweep says %v", got)
	}
}

func TestHistoryIsNotGoneWhileItMayBeSomewhere(t *testing.T) {
	t.Run("moved with its folder", func(t *testing.T) {
		moved := filepath.Join(t.TempDir(), "session-1.jsonl")
		r := goneRig(t, func() (AgentSession, bool) { return AgentSession{TranscriptPath: moved}, true })
		if err := os.Rename(r.path, moved); err != nil {
			t.Fatal(err)
		}
		r.tick(2 * HistoryQuiet)
		if r.rt.LookForHistory(); r.rec().HistoryGone {
			t.Fatal("the session only moved to another folder")
		}
	})
	t.Run("touched today", func(t *testing.T) {
		r := goneRig(t, nowhere)
		if err := os.Remove(r.path); err != nil {
			t.Fatal(err)
		}
		if r.rt.LookForHistory(); r.rec().HistoryGone {
			t.Fatal("the chat was at work a minute ago")
		}
	})
	t.Run("switched from another agent", func(t *testing.T) {
		r := goneRig(t, nowhere)
		old := filepath.Join(r.dir, "old.jsonl")
		if err := os.WriteFile(old, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		r.poke(func(c *conv) { c.previous = []previousTranscript{{Provider: wire.ProviderCodex, Path: old, Size: 3}} })
		if err := os.Remove(r.path); err != nil {
			t.Fatal(err)
		}
		r.tick(2 * HistoryQuiet)
		if r.rt.LookForHistory(); r.rec().HistoryGone {
			t.Fatal("the part before the switch is still there")
		}
	})
}

// A chat brought from another machine has no terminal here, so nothing ever said its agent is stopped.
func TestHistoryOfAChatThatNeverRanHere(t *testing.T) {
	r := goneRig(t, nowhere)
	r.poke(func(c *conv) {
		c.rec.Session = ""
		c.setState(wire.AgentState{K: wire.StateUnknown, Since: c.rec.LastActivityAt})
	})
	if err := os.Remove(r.path); err != nil {
		t.Fatal(err)
	}
	r.tick(2 * HistoryQuiet)
	if r.rt.LookForHistory(); !r.rec().HistoryGone {
		t.Fatalf("not said of a chat without a terminal: %+v", r.rec().State)
	}
	// The person writes to it: whatever the agent starts from, the chat is no longer one to put away.
	r.poke(func(c *conv) { c.setState(wire.AgentState{K: wire.StateReady, Since: ms(r.clock.Now())}) })
	if r.rec().HistoryGone {
		t.Fatal("the agent starts, and the chat is still said to have nothing to go on from")
	}
}
