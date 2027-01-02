package main

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents/antigravity"
	"github.com/ly-solutions/harnessly/internal/safego"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// A chat finds its agent's transcript itself: every hook of its agent names the agent's session, and the session's
// file is found by that id (a Codex hook names the file too). The tab keeper's view (syncOnce) is the way only while
// the chats' sessions are left to the tabs' keepers (LegacyLife).

// findRetries are the pauses between the looks for a session's transcript that is not written yet (about 20 s in all).
var findRetries = []time.Duration{300 * time.Millisecond, 700 * time.Millisecond, time.Second, 2 * time.Second, 3 * time.Second,
	4 * time.Second, 4 * time.Second, 5 * time.Second}

// followSession is follow for a hook that names its tmux session only.
func (v *v2Live) followSession(session, agentSession, transcript string) {
	if !v.ready.Load() {
		return
	}
	if id := v.rt.ConvOfSession(session); id != "" {
		v.follow(id, session, agentSession, transcript)
		return
	}
	if session != "" && (agentSession != "" || transcript != "") && v.starter != nil && v.starter.starting.Load() > 0 {
		v.earlyMu.Lock()
		if id := v.rt.ConvOfSession(session); id != "" {
			v.earlyMu.Unlock()
			v.follow(id, session, agentSession, transcript)
			return
		}
		v.holdEarlyMetaLocked(session, agentSession, transcript, time.Now())
		v.earlyMu.Unlock()
	}
}

type transcriptLookup struct {
	session, sid string
	cancel       context.CancelFunc
}

// One search per chat. A new native session supersedes a search for the
// previous one, whose deferred cleanup must not remove the new search.
func (v *v2Live) beginLookup(ctx context.Context, conv, session, sid string) (context.Context, func(), bool) {
	ctx, cancel := context.WithCancel(ctx)
	next := &transcriptLookup{session: session, sid: sid, cancel: cancel}
	for {
		prev, loaded := v.finding.LoadOrStore(conv, next)
		if !loaded {
			break
		}
		current := prev.(*transcriptLookup)
		if current.session == session && current.sid == sid {
			cancel()
			return nil, nil, false
		}
		if v.finding.CompareAndSwap(conv, current, next) {
			current.cancel()
			break
		}
	}
	return ctx, func() { v.finding.CompareAndDelete(conv, next); cancel() }, true
}

// follow attaches the conversation to the agent session a hook of its own agent named, when that is not the one it
// reads already: with the transcript the hook gave, or the one found by the session's id. The search reads a
// directory, so it runs beside the hook. Claude writes a new session's file after its prompt-submit hook has fired, so
// a file not there yet is looked for again for a while (findRetries) instead of waiting for the next hook: the chat
// shows the message and confirms it by its entry as soon as the file appears.
func (v *v2Live) follow(conv, session, agentSession, transcript string) {
	if agentSession == "" || !v.rt.OwnsSession(session) || v.rt.ConvOfSession(session) != conv {
		return
	}
	rec, ok := v.rt.Record(conv)
	if !ok || followed(rec, agentSession, transcript) {
		return
	}
	ctx := v.findCtx
	if ctx == nil {
		ctx = context.Background()
	}
	// The launch binding precedes publication of its actor's next view.
	rec.Session = session
	if transcript != "" {
		if old, ok := v.finding.LoadAndDelete(conv); ok {
			old.(*transcriptLookup).cancel()
		}
		_ = v.rt.FollowTranscript(ctx, rec, transcript, agentSession)
		return
	}
	if v.ses == nil {
		return
	}
	ctx, finish, start := v.beginLookup(ctx, conv, session, agentSession)
	if !start {
		return
	}
	safego.Go("chat transcript", func() {
		defer finish()
		find := func() (string, bool) {
			if v.rt.ConvOfSession(session) != conv || !v.rt.OwnsSession(session) {
				finish()
				return "", false
			}
			found, ok := v.ses.Find(rec.Provider, agentSession)
			return found.TranscriptPath, ok && found.TranscriptPath != ""
		}
		if path, ok := lookFor(ctx, find, findRetries, nil); ok {
			_ = v.rt.FollowTranscript(ctx, rec, path, agentSession)
		}
	})
}

// lookFor asks find until it finds, sleeping the pauses between the looks; false when the last look found nothing.
func lookFor(ctx context.Context, find func() (string, bool), pauses []time.Duration, sleep func(time.Duration)) (string, bool) {
	for i := 0; ; i++ {
		if ctx.Err() != nil {
			return "", false
		}
		if path, ok := find(); ok && ctx.Err() == nil {
			return path, true
		}
		if i >= len(pauses) {
			return "", false
		}
		if sleep != nil {
			sleep(pauses[i])
			continue
		}
		select {
		case <-ctx.Done():
			return "", false
		case <-time.After(pauses[i]):
		}
	}
}

// transcriptsOf are the transcripts of every agent a chat has had, the one it has now last. read is the runtime's
// (convo.Runtime.TranscriptsOf); without it only the transcript on the record is known.
func transcriptsOf(read func(conv string) []string, rec wire.Conversation) []string {
	if read != nil {
		if all := read(rec.ID); len(all) > 0 {
			return all
		}
	}
	if rec.TranscriptPath == "" {
		return nil
	}
	return []string{rec.TranscriptPath}
}

// followed says the conversation already reads the transcript of that agent session: the file the hook named, or,
// when it named none, a file called by the session's id (Claude and Codex name their transcripts so) or one in the
// session's own folder (Antigravity keeps transcript.jsonl and transcript_full.jsonl under brain/<id>). Without the
// last, every look of an Antigravity chat found its session anew, and a look that caught transcript_full.jsonl
// written a moment before transcript.jsonl moved the chat to the other file mid-turn: the turn's first lines, the
// person's message among them, never reached the page.
func followed(rec wire.Conversation, agentSession, transcript string) bool {
	if rec.AgentSessionID != agentSession || rec.TranscriptPath == "" {
		return false
	}
	if transcript != "" {
		return rec.TranscriptPath == transcript
	}
	return strings.Contains(filepath.Base(rec.TranscriptPath), agentSession) ||
		antigravity.SessionIDFromPath(rec.TranscriptPath) == agentSession
}
