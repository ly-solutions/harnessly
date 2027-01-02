package convo

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/attach"
	"github.com/ly-solutions/harnessly/internal/feed"
	"github.com/ly-solutions/harnessly/internal/handoff"
	"github.com/ly-solutions/harnessly/internal/msgindex"
	"github.com/ly-solutions/harnessly/internal/peers"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// Search over the messages of the conversations. The index (internal/msgindex) is fed two ways: the conversation's own
// feed puts the entries it reads as they come, and a scan reads whole the transcripts the index has not seen at their
// present size, a few at a time and unhurried, so the runtime is not slowed by thousands of old chats.

const (
	// indexFirst is how long after the start the first scan begins; indexEvery, the pause between scans.
	indexFirst = 15 * time.Second
	indexEvery = time.Minute
	// indexBudget is how long one scan reads; indexPause, the rest between two transcripts.
	indexBudget = 20 * time.Second
	indexPause  = 40 * time.Millisecond
	// indexQuiet: a transcript written to within this is the live feed's, not the scan's.
	indexQuiet = 20 * time.Second
	// indexWholeMax is the largest transcript read whole; a larger one gives the window the feed opens with.
	indexWholeMax = 64 << 20
)

// messageDoc is the entry as a message of the index; false for an entry that is not one.
func messageDoc(conv string, e wire.Entry) (msgindex.Doc, bool) {
	var role, text string
	switch e.T {
	case wire.EntryUser:
		if handoff.IsTakeover(e.Text) {
			return msgindex.Doc{}, false // the runtime's word to the chat's next agent, no message of anybody's
		}
		// The block of places under the person's words (another chat's excerpt among them) is not what they wrote.
		role, text = msgindex.RoleUser, peers.Plain(attach.Strip(e.Text))
	case wire.EntrySay:
		role, text = msgindex.RoleAgent, e.MD
	default:
		return msgindex.Doc{}, false
	}
	if strings.TrimSpace(text) == "" {
		return msgindex.Doc{}, false
	}
	d := msgindex.Doc{Conv: conv, Entry: e.ID, At: e.At, Role: role, Text: text}
	if e.TurnID != nil {
		d.Turn = *e.TurnID
	}
	return d, true
}

// indexUpdate puts what a read of the feed gained into the index. The index is marked as read up to the transcript's
// size only while it followed the feed without a gap: the mark it had was the size the feed stood at before.
func (c *conv) indexUpdate(u feed.Update) {
	ix := c.d.Index
	// While the index is read at the start, the feed does not wait for it: the transcript grew past the index's mark, so
	// the next scan reads the conversation whole.
	if ix == nil || ix.Loading() || c.deletedAt != 0 || c.fd == nil {
		return
	}
	var docs []msgindex.Doc
	for _, st := range u.Steps {
		if d, ok := messageDoc(c.rec.ID, st.Entry); ok {
			docs = append(docs, d)
		}
	}
	for _, e := range u.Updated {
		if d, ok := messageDoc(c.rec.ID, e); ok {
			docs = append(docs, d)
		}
	}
	ix.Put(docs...)
	size := c.fd.Size()
	if mark, ok := ix.Size(c.rec.ID); ok && mark == c.indexSeen {
		ix.Mark(c.rec.ID, size)
	}
	c.indexSeen = size
}

// indexed is a conversation as the scan reads it: its record, where the rest of its history is, how many bytes there
// are of it by the feed's count, and when the agent last wrote.
type indexed struct {
	rec  wire.Conversation
	past history
	size int64
	at   time.Time
}

// toIndex is what there is of a conversation to read; false for one with nothing on the disk.
func toIndex(rec wire.Conversation, past history) (indexed, bool) {
	in := indexed{rec: rec, past: past, size: past.bytes()}
	if rec.TranscriptPath != "" {
		st, err := os.Stat(rec.TranscriptPath)
		if err != nil || !st.Mode().IsRegular() {
			return in, false
		}
		in.size, in.at = past.at(st.Size()), st.ModTime()
	}
	return in, in.size > 0 || rec.TranscriptPath != ""
}

// indexChat reads a conversation whole and gives its messages to the index.
func (r *Runtime) indexChat(rec wire.Conversation, past history) {
	in, ok := toIndex(rec, past)
	if !ok {
		return
	}
	var fd *feed.Feed
	if in.size <= indexWholeMax {
		fd = feed.Everything(rec.ID, rec.Provider, r.d.source(rec, past), in.size)
		fd.LoadAll()
	} else {
		fd = feed.New(rec.ID, rec.Provider, r.d.source(rec, past))
		fd.Load()
	}
	var docs []msgindex.Doc
	fd.Messages(func(e wire.Entry) {
		if d, ok := messageDoc(rec.ID, e); ok {
			docs = append(docs, d)
		}
	})
	r.d.Index.Replace(rec.ID, in.size, docs)
}

// indexScan reads the transcripts the index has not seen at their present size, within the budget; it reports whether
// every conversation is read.
func (r *Runtime) indexScan() (complete bool) {
	start := time.Now()
	complete = true
	var chats []*recView
	for _, v := range r.views() {
		switch {
		case v.deleted:
			r.d.Index.Remove(v.rec.ID)
		case v.past.spoken(v.rec):
			chats = append(chats, v)
		}
	}
	// The newest chats first: they are the ones searched for.
	slices.SortFunc(chats, func(a, b *recView) int { return int(b.rec.LastActivityAt - a.rec.LastActivityAt) })
	for _, v := range chats {
		select {
		case <-r.stop:
			return false
		default:
		}
		in, ok := toIndex(v.rec, v.past)
		if !ok {
			continue
		}
		if size, ok := r.d.Index.Size(v.rec.ID); ok && size == in.size {
			continue
		}
		if r.d.Index.Read(v.rec.ID) && time.Since(in.at) < indexQuiet {
			continue
		}
		if time.Since(start) > indexBudget {
			return false
		}
		r.indexChat(v.rec, v.past)
		time.Sleep(indexPause)
	}
	return complete
}

// indexer keeps the index up to date for as long as the runtime runs.
func (r *Runtime) indexer() {
	wait := indexFirst
	for {
		select {
		case <-r.stop:
			return
		case <-r.d.Clock.After(wait):
		}
		r.indexed.Store(r.indexScan())
		wait = indexEvery
	}
}

// Indexing reports whether the scan has not yet read every conversation.
func (r *Runtime) Indexing() bool { return r.d.Index != nil && !r.indexed.Load() }

// liveIDs are the conversations that are not deleted.
func (r *Runtime) liveIDs() map[string]*recView {
	out := map[string]*recView{}
	for _, v := range r.views() {
		if !v.deleted {
			out[v.rec.ID] = v
		}
	}
	return out
}

// SearchMessages finds the messages that hold the words of the query, in the conversations that are not deleted.
func (r *Runtime) SearchMessages(_ context.Context, query string, limit int) (wire.MessageSearch, error) {
	out := wire.MessageSearch{Hits: []wire.MessageHit{}, Indexing: r.Indexing()}
	if r.d.Index == nil || len([]rune(strings.TrimSpace(query))) < 2 {
		return out, nil
	}
	alive := r.liveIDs()
	// Deleted chats take some of the room; ask for more and keep what is left.
	for _, h := range r.d.Index.Search(query, msgindex.Options{Limit: limit * 2}) {
		if _, ok := alive[h.Conv]; !ok {
			continue
		}
		hit := wire.MessageHit{ConvID: h.Conv, EntryID: h.Entry, At: h.At, Role: wire.MessageUser, Snippet: peers.Plain(h.Snippet)}
		if h.Role == msgindex.RoleAgent {
			hit.Role = wire.MessageAgent
		}
		if h.Turn != "" {
			turn := h.Turn
			hit.TurnID = &turn
		}
		out.Hits = append(out.Hits, hit)
		if len(out.Hits) >= limit {
			break
		}
	}
	return out, nil
}

// Digest limits of one message in the cut text, in characters.
const (
	digestFirstMax = 2500
	digestUserMax  = 1500
	digestAgentMax = 2500
)

func cut(text string, max int) string {
	text = strings.TrimSpace(text)
	rs := []rune(text)
	if len(rs) <= max {
		return text
	}
	return string(rs[:max]) + "…"
}

func speaker(role string) string {
	if role == msgindex.RoleUser {
		return "Person"
	}
	return "Agent"
}

// ChatDigest cuts a conversation to about budget characters: its title, the first request, and the latest messages
// that fit, the last answer among them; the whole of it is written as Markdown to a file the agent may read.
func (r *Runtime) ChatDigest(ctx context.Context, id string, budget int) (wire.ChatDigest, error) {
	rec, past, ok := r.recordOf(id)
	if !ok {
		return wire.ChatDigest{}, ErrNotFound
	}
	if r.d.Index == nil || r.d.ExportDir == "" {
		return wire.ChatDigest{}, fmt.Errorf("convo: no digest on this runtime")
	}
	if !r.d.Index.Read(id) && past.spoken(rec) {
		r.indexChat(rec, past)
	}
	if err := ctx.Err(); err != nil {
		return wire.ChatDigest{}, err
	}
	msgs := r.d.Index.Messages(id)
	path := filepath.Join(r.d.ExportDir, id+".md")
	if err := writeExport(path, rec, msgs); err != nil {
		return wire.ChatDigest{}, err
	}
	text, truncated := digestText(rec, msgs, budget)
	return wire.ChatDigest{ConvID: id, Title: rec.Title, Text: text, Path: path, Truncated: truncated}, nil
}

// The longest text of a message in a glance, in characters.
const (
	glanceUserMax  = 600
	glanceAgentMax = 1200
)

// ChatGlance gives the newest message of each side of a conversation, cut short, and how many messages the index holds
// for it. Unlike ChatDigest it writes nothing.
func (r *Runtime) ChatGlance(ctx context.Context, id string) (wire.ChatGlance, error) {
	rec, past, ok := r.recordOf(id)
	if !ok {
		return wire.ChatGlance{}, ErrNotFound
	}
	if r.d.Index == nil {
		return wire.ChatGlance{}, fmt.Errorf("convo: no glance on this runtime")
	}
	if !r.d.Index.Read(id) && past.spoken(rec) {
		r.indexChat(rec, past)
	}
	if err := ctx.Err(); err != nil {
		return wire.ChatGlance{}, err
	}
	msgs := r.d.Index.Messages(id)
	out := wire.ChatGlance{ConvID: id, Messages: len(msgs)}
	var user, agent *msgindex.Doc
	for i := range msgs {
		m := &msgs[i]
		switch {
		case m.Role == msgindex.RoleUser && (user == nil || m.At >= user.At):
			user = m
		case m.Role != msgindex.RoleUser && (agent == nil || m.At >= agent.At):
			agent = m
		}
	}
	if user != nil {
		out.LastUser = &wire.GlanceMessage{At: user.At, Text: cut(peers.Plain(user.Text), glanceUserMax)}
	}
	if agent != nil {
		out.LastAgent = &wire.GlanceMessage{At: agent.At, Text: cut(agent.Text, glanceAgentMax)}
	}
	return out, nil
}

func writeExport(path string, rec wire.Conversation, msgs []msgindex.Doc) error {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", rec.Title)
	if rec.Cwd != "" {
		fmt.Fprintf(&b, "Folder: %s\n\n", rec.Cwd)
	}
	for _, m := range msgs {
		fmt.Fprintf(&b, "## %s, %s\n\n%s\n\n", speaker(m.Role), time.UnixMilli(m.At).UTC().Format("2006-01-02 15:04"), strings.TrimSpace(m.Text))
	}
	if old, err := os.ReadFile(path); err == nil && string(old) == b.String() {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func digestText(rec wire.Conversation, msgs []msgindex.Doc, budget int) (string, bool) {
	var head strings.Builder
	fmt.Fprintf(&head, "Chat «%s»", rec.Title)
	if rec.Cwd != "" {
		fmt.Fprintf(&head, " (folder %s)", rec.Cwd)
	}
	head.WriteString("\n")
	if len(msgs) == 0 {
		head.WriteString("\nNo messages yet.\n")
		return head.String(), false
	}
	first := -1
	for i, m := range msgs {
		if m.Role == msgindex.RoleUser {
			first = i
			break
		}
	}
	room := budget - len([]rune(head.String()))
	var firstText string
	if first >= 0 {
		firstText = "\nOriginal request:\n" + cut(msgs[first].Text, digestFirstMax) + "\n"
		room -= len([]rune(firstText))
	}
	// The latest messages that fit, newest first; the first request is not told twice.
	var tail []string
	truncated := false
	taken := 0
	for i := len(msgs) - 1; i >= 0; i-- {
		if i == first {
			continue
		}
		limit := digestUserMax
		if msgs[i].Role == msgindex.RoleAgent {
			limit = digestAgentMax
		}
		part := fmt.Sprintf("%s: %s\n", speaker(msgs[i].Role), cut(msgs[i].Text, limit))
		if n := len([]rune(part)); n > room {
			truncated = true
			break
		} else {
			room -= n
		}
		tail = append(tail, part)
		taken++
	}
	left := len(msgs) - taken
	if first >= 0 {
		left--
	}
	if left > 0 {
		truncated = true
	}
	slices.Reverse(tail)
	head.WriteString(firstText)
	if len(tail) > 0 {
		head.WriteString("\nLatest messages:\n")
		if left > 0 {
			fmt.Fprintf(&head, "(%d earlier messages are left out)\n", left)
		}
		for _, p := range tail {
			head.WriteString(p)
			head.WriteString("\n")
		}
	}
	return strings.TrimRight(head.String(), "\n") + "\n", truncated
}

// Index is the search index the runtime keeps (nil without one).
func (r *Runtime) Index() *msgindex.Index { return r.d.Index }
