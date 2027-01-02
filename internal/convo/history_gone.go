package convo

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/ly-solutions/harnessly/internal/timescale"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// An agent goes on from its own record of the session, and Claude Code erases the ones untouched for
// cleanupPeriodDays (30 by default). Such a chat keeps its title and its place in the list, but its agent has nothing
// to go on from. A chat like that is never opened again by itself, so nothing notices the file went: this sweep looks,
// and the record says it (wire.Conversation.HistoryGone). It is what the disk says now, not a mark somebody made: a
// file that comes back, or an agent that starts anew, takes it away.

// HistoryEvery is how often the runtime looks whether the transcripts of the chats at rest are still there.
const HistoryEvery = time.Hour

// HistoryQuiet is how long a chat stands untouched before a missing transcript says anything: a chat that was just
// started, moved or switched has one that is not written yet.
const HistoryQuiet = 24 * time.Hour

// historyGone says the agent of this record cannot go on: nothing runs it, it had a session with an answer in it, and
// the transcript is neither where it was nor anywhere the agent's CLI keeps it.
func (r *Runtime) historyGone(v *recView, now time.Time) bool {
	c := v.rec
	touched := max(c.LastActivityAt, c.LastPromptAt)
	switch {
	case c.State.K == wire.StateStopped || c.State.K == wire.StateGone || c.State.K == wire.StateLaunchFailed:
	case c.State.K == wire.StateUnknown && c.Session == "":
		// A chat brought from another machine and never written to here: no terminal, so no look ever said it is
		// stopped. Its activity is the other machine's; the state is since it came.
		touched = max(touched, c.State.Since)
	default:
		return false
	}
	if c.LastTurn == nil || c.TranscriptPath == "" || c.AgentSessionID == "" ||
		ms(now)-touched < HistoryQuiet.Milliseconds() || !missing(c.TranscriptPath) {
		return false
	}
	for _, l := range v.past.legs {
		if path, _ := l.file(); path != "" {
			return false // the part before a switch of the agent is there: the next one starts from it
		}
	}
	// A sweep after a CLI cleanup can see thousands of newly missing
	// files. Check one shared name index, including on later sweeps so a
	// moved transcript can also clear the mark while its chat is parked.
	if c.State.K == wire.StateStopped && c.Provider == wire.ProviderClaude && r.d.AgentSessionForPoll != nil {
		_, found := r.d.AgentSessionForPoll(c.Provider, c.AgentSessionID)
		return !found
	}
	if c.HistoryGone {
		return true // looked for once already; only the file itself coming back says otherwise
	}
	if r.d.AgentSession == nil {
		return true
	}
	// Claude moves a session's file when its folder changes; the chat follows it when it is opened (relocateTranscript).
	_, found := r.d.AgentSession(c.Provider, c.AgentSessionID)
	return !found
}

// missing says there is no such file; a disk that fails to answer says nothing.
func missing(path string) bool {
	_, err := os.Stat(path)
	return errors.Is(err, os.ErrNotExist)
}

// LookForHistory is one sweep: it returns the ids of the conversations whose record changed. Only they are asked for;
// the rest, the parked ones too, are looked at by the record they left.
func (r *Runtime) LookForHistory() []string {
	var out []string
	for _, v := range r.views() {
		if r.stopping() {
			break
		}
		if v.deleted {
			continue
		}
		gone := r.historyGone(v, r.d.Clock.Now())
		if gone == v.rec.HistoryGone {
			continue
		}
		// A maintenance write is not a user visit. In particular it must
		// not reset the idle clock of all the chats a cleanup just affected.
		a := r.loaded(v.rec.ID)
		if a == nil {
			a = r.revive(v.rec.ID, sweptActor)
		}
		ctx, cancel := context.WithTimeout(context.Background(), reapAsk)
		changed := make(chan bool, 1)
		err := r.callOn(ctx, a, func(c *conv, now time.Time) { changed <- c.setHistoryGone(gone, v.rec, now) })
		cancel()
		if err == nil && <-changed {
			out = append(out, v.rec.ID)
		}
	}
	if len(out) > 0 {
		r.d.Log.Info("chats whose transcript is gone looked over", "changed", len(out))
	}
	return out
}

// setHistoryGone takes the sweep's word when the conversation is still the one it looked at.
func (c *conv) setHistoryGone(gone bool, was wire.Conversation, now time.Time) bool {
	if c.rec.HistoryGone == gone || c.rec.State.K != was.State.K || c.rec.TranscriptPath != was.TranscriptPath ||
		c.rec.AgentSessionID != was.AgentSessionID || c.deletedAt != 0 {
		return false
	}
	c.rec.HistoryGone = gone
	c.touch()
	c.flush(now, true)
	return true
}

// historyLook runs the sweep when one is due; the reaper asks every ReapEvery.
func (r *Runtime) historyLook(last time.Time) time.Time {
	now := r.d.Clock.Now()
	if !last.IsZero() && now.Sub(last) < timescale.Real(HistoryEvery) {
		return last
	}
	r.LookForHistory()
	return now
}
