package convo

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ly-solutions/harnessly/internal/feed"
	"github.com/ly-solutions/harnessly/internal/handoff"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/transcript"
	"github.com/ly-solutions/harnessly/internal/transcriptindex"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// A conversation can go from one agent to another and back (seat.go). What each of them wrote while it was the chat's
// agent is a leg: a stretch of the transcript its CLI keeps. The legs, oldest first, and the transcript of the agent
// the chat has now are one history: the feed, the search, a fork, a handoff and a move to another machine read all of
// it, and an agent the chat comes back to goes on in its own session and is told only the legs it was not there for.
type leg struct {
	Provider  wire.Provider `json:"provider"`
	Path      string        `json:"path"`
	SessionID string        `json:"sessionId,omitempty"`
	// From is the byte of the file the leg begins at, Size how many bytes it takes: a session the chat came back to
	// holds more than one leg.
	From int64 `json:"from,omitempty"`
	Size int64 `json:"size"`
	// Model is what the agent ran on, its profile among it; nil in a leg written before it was kept, which is only read.
	Model *wire.Model `json:"model,omitempty"`
	// LastTurn is the newest turn of the chat when the leg ended: what its agent knows the chat up to.
	LastTurn string `json:"lastTurn,omitempty"`
	// Kept is the store's own link to the transcript: the CLI erases old sessions (Claude Code after 30 days), and the
	// chat still shows the leg then.
	Kept string `json:"kept,omitempty"`
}

func (l leg) profile() string { return profileOf(l.Model) }

// file is where the leg can be read now: the CLI's own file, else the kept one; "" when neither holds it.
func (l leg) file() (path, root string) {
	if st, err := os.Stat(l.Path); err == nil && st.Size() >= l.From+l.Size {
		return l.Path, ""
	}
	if l.Kept != "" {
		if st, err := os.Stat(l.Kept); err == nil && st.Size() >= l.From+l.Size {
			return l.Kept, filepath.Dir(l.Kept)
		}
	}
	return "", ""
}

func (l leg) span() (feed.Span, bool) {
	path, root := l.file()
	return feed.Span{Provider: l.Provider, Path: path, Root: root, From: l.From, To: l.From + l.Size}, path != ""
}

// history is where a conversation's words are: the legs behind it, and the byte of its agent's transcript the leg it is
// on began at.
type history struct {
	legs []leg
	from int64
}

func (h history) bytes() int64 {
	var total int64
	for _, l := range h.legs {
		total += l.Size
	}
	return total
}

// at is where a byte of the transcript the agent writes now stands in the whole history.
func (h history) at(raw int64) int64 { return h.bytes() + max(raw-h.from, 0) }

// local is the entry of the whole history by the id its own transcript gives it; false for one of an earlier leg.
func (h history) local(entryID string) (string, bool) {
	line, k, ok := strings.Cut(entryID, "#")
	off, byOffset := strings.CutPrefix(line, "x:")
	if !ok || !byOffset {
		return entryID, true
	}
	n, err := strconv.ParseInt(off, 10, 64)
	if err != nil || n < h.bytes() {
		return "", false
	}
	return "x:" + strconv.FormatInt(n-h.bytes()+h.from, 10) + "#" + k, true
}

// source is a reader of the whole history; src reads the transcript of the agent the conversation has now.
func (h history) source(src feed.Source, rec wire.Conversation) feed.Source {
	src = feed.NewFrom(src, feed.Span{Provider: rec.Provider, Path: rec.TranscriptPath, From: h.from})
	if len(h.legs) == 0 {
		return src
	}
	return &continuedSource{Source: src, provider: rec.Provider, past: h, base: h.bytes()}
}

// transcriptSource reads the transcript of the agent a conversation has now.
func (d *Deps) transcriptSource(rec wire.Conversation, index *transcriptindex.Index) feed.Source {
	if rec.TranscriptPath == "" {
		index = nil
	}
	switch {
	case d.Source != nil:
		return d.Source(rec)
	case rec.Provider == wire.ProviderCodex:
		return &feed.CodexSource{Path: rec.TranscriptPath, Index: index}
	case rec.Provider == wire.ProviderAntigravity:
		return &feed.AntigravitySource{Path: rec.TranscriptPath, Index: index}
	}
	return &feed.ClaudeSource{Path: rec.TranscriptPath, Index: index}
}

// continuedSource reads the legs and the live transcript as one, by the byte they stand at in the whole history. Only
// the live one is polled. An entry named by its line's byte (Codex, Antigravity) is named by that byte in the whole
// history: two sessions both have a line at byte 0, and under one name the second was taken for the first and lost.
type continuedSource struct {
	feed.Source
	provider wire.Provider
	past     history
	base     int64
}

// legEnd is the number, among the entries of the byte a leg ends at, of the one that ends its turn.
const legEnd = 999

// placed names the entries of a read by their place in the history and says whose they are.
func placed(entries []*jsvalue.Object, shift int64, provider wire.Provider) {
	for _, e := range entries {
		feed.SetProvider(e, provider)
		if shift == 0 {
			continue
		}
		line, k, ok := strings.Cut(e.String("id"), "#")
		off, byOffset := strings.CutPrefix(line, "x:")
		if !ok || !byOffset {
			continue
		}
		if n, err := strconv.ParseInt(off, 10, 64); err == nil {
			e.Set("id", "x:"+strconv.FormatInt(n+shift, 10)+"#"+k)
		}
	}
}

func (s *continuedSource) shift() int64 { return s.base - s.past.from }

func (s *continuedSource) live(c transcript.Chunk) transcript.Chunk {
	placed(c.Entries, s.shift(), s.provider)
	c.FileSize = max(c.FileSize, s.past.from) + s.shift()
	c.StartByteOffset = max(c.StartByteOffset, s.past.from) + s.shift()
	return c
}

func (s *continuedSource) Tail(n int) transcript.Chunk {
	c := s.live(s.Source.Tail(n))
	if len(c.Entries) == 0 && !c.HasMore {
		// Nothing said to this agent yet: the page shows how the one before it ended.
		past := s.beforeLive(s.base, n)
		past.FileSize = c.FileSize
		return past
	}
	c.HasMore = c.HasMore || s.base > 0
	return c
}

func (s *continuedSource) Before(offset int64, n int) transcript.Chunk {
	if offset > s.base {
		c := s.Source.Before(offset-s.shift(), n)
		if len(c.Entries) > 0 {
			c = s.live(c)
			c.HasMore = c.HasMore || s.base > 0
			return c
		}
		offset = s.base
	}
	return s.beforeLive(offset, n)
}

func (s *continuedSource) beforeLive(offset int64, n int) transcript.Chunk {
	base := s.base
	for i := len(s.past.legs) - 1; i >= 0; i-- {
		l := s.past.legs[i]
		base -= l.Size
		if l.Size == 0 || offset <= base {
			continue
		}
		span, ok := l.span()
		if !ok {
			continue // erased, and not kept: what is before it still shows
		}
		shift := base - l.From
		part := span.Read(offset-shift, n)
		if len(part.Entries) == 0 {
			continue
		}
		if end := base + l.Size; offset >= end {
			last := part.Entries[len(part.Entries)-1]
			at, _ := last.Get("timestamp")
			ts, _ := at.(float64)
			part.Entries = append(part.Entries, feed.EndOfTurn(wire.OffsetEntryID(end-shift, legEnd), ts))
		}
		placed(part.Entries, shift, l.Provider)
		part.StartByteOffset += shift
		part.FileSize += shift
		part.HasMore = part.HasMore || base > 0
		return part
	}
	return transcript.Chunk{}
}

func (s *continuedSource) Since() transcript.Incremental {
	inc := s.Source.Since()
	placed(inc.NewEntries, s.shift(), s.provider)
	inc.NewOffset += s.shift()
	return inc
}

func (s *continuedSource) Close() {
	if closer, ok := s.Source.(interface{ Close() }); ok {
		closer.Close()
	}
}

// seal ends the leg the conversation is on: what its agent wrote of it, kept from the CLI's own cleanup. A last line
// still half written when the agent was stopped is not part of it. false when the agent wrote nothing in it.
func (h history) seal(store *Store, rec wire.Conversation) (leg, bool) {
	l := leg{Provider: rec.Provider, Path: rec.TranscriptPath, SessionID: rec.AgentSessionID, From: h.from, Model: rec.Model}
	if l.SessionID == "" && rec.Provider == wire.ProviderClaude && rec.TranscriptPath != "" {
		l.SessionID = strings.TrimSuffix(filepath.Base(rec.TranscriptPath), ".jsonl") // Claude Code names the file so
	}
	if t := rec.LastTurn; t != nil {
		l.LastTurn = t.ID
	}
	if rec.TranscriptPath == "" {
		return l, l.SessionID != ""
	}
	end := wholeSize(rec.TranscriptPath)
	l.Size = max(end-h.from, 0)
	if l.Size > 0 && store != nil {
		l.Kept = store.keepLeg(rec.ID, rec.TranscriptPath)
	}
	return l, l.Size > 0 || l.SessionID != ""
}

// wholeSize is how many bytes of a transcript are whole lines.
func wholeSize(path string) int64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0
	}
	n, err := handoff.WholeLines(f, st.Size())
	if err != nil {
		return 0
	}
	return n
}

// kept is the session the agent of a seat left in this conversation, the newest one, with the legs since: the seat
// comes back to it. false when it never had one here, or its transcript is gone from the CLI's own folder for good.
func (h history) kept(provider wire.Provider, profile string) (l leg, since []leg, ok bool) {
	for i := len(h.legs) - 1; i >= 0; i-- {
		l = h.legs[i]
		if l.Provider != provider || l.Model == nil || l.profile() != profile {
			continue
		}
		if l.SessionID == "" || l.Path == "" || !comeBack(l) {
			return leg{}, nil, false
		}
		return l, h.legs[i+1:], true
	}
	return leg{}, nil, false
}

// ofPastLeg: the transcript or the session is one an earlier agent of the chat left, and not the one its agent now
// came back to.
func (c *conv) ofPastLeg(path, sessionID string) bool {
	if path != "" && path == c.rec.TranscriptPath || sessionID != "" && sessionID == c.rec.AgentSessionID {
		return false
	}
	return slices.ContainsFunc(c.legs, func(l leg) bool {
		return path != "" && path == l.Path || sessionID != "" && sessionID == l.SessionID
	})
}

// sameSession: the file at path is the one of the session the agent has now, wherever its CLI keeps it.
func (c *conv) sameSession(path, sessionID string) bool {
	if path == "" || c.rec.TranscriptPath == "" {
		return false
	}
	if sessionID != "" && c.rec.AgentSessionID != "" {
		return sessionID == c.rec.AgentSessionID
	}
	return filepath.Base(path) == filepath.Base(c.rec.TranscriptPath)
}

// ofThisLeg: the turn is one of the agent the conversation has now, so its session holds it. A name by the line's byte
// says where the turn stands; Claude's names do not, so the leg is read for it.
func (d *Deps) ofThisLeg(rec wire.Conversation, past history, turnID string) bool {
	if len(past.legs) == 0 {
		return true
	}
	local, ok := past.local(turnID)
	if !ok || rec.TranscriptPath == "" {
		return false
	}
	leg := feed.NewFrom(d.transcriptSource(rec, nil), feed.Span{Provider: rec.Provider, Path: rec.TranscriptPath, From: past.from})
	return slices.ContainsFunc(feed.Whole(rec.ID, rec.Provider, leg), func(t feed.WholeTurn) bool { return t.Turn.ID == local })
}

// forBranch are the legs as a branch of the conversation shows them: kept for it under its own id, and not to come back
// to — the sessions in them are the conversation's it branched off.
func (h history) forBranch(store *Store, id string) []leg {
	out := make([]leg, 0, len(h.legs))
	for _, l := range h.legs {
		l.SessionID = ""
		if path, _ := l.file(); path != "" && store != nil {
			if kept := store.keepLeg(id, path); kept != "" {
				l.Kept = kept
			}
		}
		out = append(out, l)
	}
	return out
}

// comeBack has the leg's transcript where its CLI looks for it: there still, or put back from the kept one.
func comeBack(l leg) bool {
	if st, err := os.Stat(l.Path); err == nil {
		return st.Size() >= l.From+l.Size
	}
	if l.Kept == "" {
		return false
	}
	if err := os.MkdirAll(filepath.Dir(l.Path), 0o700); err != nil {
		return false
	}
	return linkOrCopy(l.Kept, l.Path) == nil
}

// parts are the legs as a handoff reads them: those that are still on the disk. all is false when one is not.
func parts(legs []leg) (out []handoff.Part, all bool) {
	all = true
	for _, l := range legs {
		if l.Size == 0 {
			continue
		}
		path, _ := l.file()
		if path == "" {
			all = false
			continue
		}
		out = append(out, handoff.Part{Path: path, From: l.From, To: l.From + l.Size, Provider: l.Provider})
	}
	return out, all
}

// parts is the whole history as a handoff reads it, the transcript the agent writes now last.
func (h history) parts(rec wire.Conversation) (out []handoff.Part, all bool) {
	out, all = parts(h.legs)
	if rec.TranscriptPath != "" {
		if st, err := os.Stat(rec.TranscriptPath); err == nil && st.Size() > h.from {
			out = append(out, handoff.Part{Path: rec.TranscriptPath, From: h.from, To: -1, Provider: rec.Provider})
		} else if err != nil {
			all = false
		}
	}
	return out, all
}

// --- the store's links to the legs ---

func (s *Store) legsDir(conv string) string { return filepath.Join(s.dir, "legs", conv) }

// keepLeg links a transcript into the store; "" when it cannot, and the leg is then read where the CLI keeps it. The
// link is the same file, so it takes no room and grows with it when the agent comes back to its session.
func (s *Store) keepLeg(conv, path string) string {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return ""
	}
	var ino uint64
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		ino = uint64(sys.Ino)
	}
	sum := sha256.Sum256([]byte(path))
	to := filepath.Join(s.legsDir(conv), hex.EncodeToString(sum[:8])+"-"+strconv.FormatUint(ino, 16)+".jsonl")
	if have, err := os.Stat(to); err == nil && os.SameFile(have, st) {
		return to
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return ""
	}
	if err := linkOrCopy(path, to); err != nil {
		return ""
	}
	return to
}

// linkOrCopy makes to the file from is: a link to it, or a copy where the two are on different disks.
func linkOrCopy(from, to string) error {
	tmp := to + ".tmp"
	_ = os.Remove(tmp)
	if err := os.Link(from, tmp); err != nil {
		if err := copyFile(from, tmp); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	if err := os.Rename(tmp, to); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// sweepLegs lets go of the links of conversations that are gone: not on the disk any more, or deleted past the time
// they can be restored in.
func (s *Store) sweepLegs(files []convFile, now time.Time) {
	names, err := os.ReadDir(filepath.Join(s.dir, "legs"))
	if err != nil {
		return
	}
	held := make(map[string]bool, len(files))
	for _, f := range files {
		held[f.Conv.ID] = f.DeletedAt == 0 || now.Sub(time.UnixMilli(f.DeletedAt)) <= DeletedKept
	}
	for _, n := range names {
		if held[n.Name()] || !n.IsDir() || !wire.ValidConvID(n.Name()) {
			continue
		}
		// A file of the store that could not be read is not a chat that is gone.
		if _, known := held[n.Name()]; !known {
			if _, err := os.Stat(s.convPath(n.Name())); !errors.Is(err, fs.ErrNotExist) {
				continue
			}
		}
		_ = os.RemoveAll(s.legsDir(n.Name()))
	}
}
