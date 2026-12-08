package tgaccount

import (
	"context"
	"hash/fnv"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gotd/td/tg"

	"github.com/ly-solutions/harnessly/internal/connectors"
)

// What happens to a message besides its arrival. Every event keeps the thread and the ref of the message
// it is about, so a reader finds the message and the events of one conversation together.
const (
	// EventEdited is a message edited: its new text, and the old one when the connection had seen it.
	EventEdited = "chat.edited"
	// EventPoll is the count of a poll of the person's: the votes per option; who voted comes by the poll tool.
	EventPoll = "chat.poll"
	// EventReaction is a reaction to a message of the person's.
	EventReaction = "chat.reaction"
	// EventDeleted is a message deleted, with its text when the connection had seen it.
	EventDeleted = "chat.deleted"
	// EventPinned is a message pinned or unpinned.
	EventPinned = "chat.pinned"
	// EventRead is the other side of a private chat reading the person's messages.
	EventRead = "chat.read"
)

const (
	// FactSentBy says who made a message of the person's: SentByMetis is a message the agent sent in their name after
	// their yes. A message typed by the person has no such fact.
	FactSentBy  = "sent_by"
	SentByMetis = "metis"
)

// wasMarker separates the new text of an edit from the old one in the text of the event.
const wasMarker = "\n\n[was]\n"

// ---- what the connection remembers of messages ----------------------------------------------------------------------

type memoKey struct {
	chat int64
	id   int
}

type seenMsg struct {
	out  bool
	text string
	poll *tg.Poll
	at   time.Time
}

const (
	memoMax    = 4000
	memoTextAt = 2000
	sentTTL    = 7 * 24 * time.Hour
	randomTTL  = 10 * time.Minute
	pendingTTL = 2 * time.Minute
)

// msgMemo holds the latest messages by chat and id (their text, whether they are the person's), the ones the agent sent,
// and the ids Telegram has just given to its sends. It lives as long as the process: a message seen before a restart
// is looked up again when an update needs it.
type msgMemo struct {
	mu      sync.Mutex
	seen    map[memoKey]*seenMsg
	order   []memoKey
	sent    map[memoKey]time.Time
	pending map[int]time.Time
}

func (m *msgMemo) init() {
	if m.seen == nil {
		m.seen = map[memoKey]*seenMsg{}
		m.sent = map[memoKey]time.Time{}
		m.pending = map[int]time.Time{}
	}
}

// remember keeps a message as it is now.
func (b *book) remember(chat int64, id int, out bool, text string) {
	b.rememberMsg(chat, id, &seenMsg{out: out, text: text})
}

func (b *book) rememberMsg(chat int64, id int, s *seenMsg) {
	m := &b.msgs
	m.mu.Lock()
	defer m.mu.Unlock()
	m.init()
	k := memoKey{chat, id}
	s.at = time.Now()
	s.text = connectors.ClipText(s.text, memoTextAt)
	if _, ok := m.seen[k]; !ok {
		m.order = append(m.order, k)
		if len(m.order) > memoMax {
			drop := m.order[:len(m.order)-memoMax]
			for _, d := range drop {
				delete(m.seen, d)
			}
			m.order = slices.Clone(m.order[len(drop):])
		}
	}
	m.seen[k] = s
}

func (b *book) recall(chat int64, id int) (seenMsg, bool) {
	m := &b.msgs
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.seen[memoKey{chat, id}]
	if !ok {
		return seenMsg{}, false
	}
	return *s, true
}

// recallID finds a message by its id alone, among the chats whose ids are not their own (a private chat, a basic
// group): Telegram tells their deletions without the chat.
func (b *book) recallID(id int) (int64, seenMsg, bool) {
	m := &b.msgs
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, s := range m.seen {
		if k.id != id {
			continue
		}
		if kind, _ := unmark(k.chat); kind != kindChannel {
			return k.chat, *s, true
		}
	}
	return 0, seenMsg{}, false
}

func (b *book) forget(chat int64, id int) {
	m := &b.msgs
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.seen, memoKey{chat, id})
}

// markSent notes a message the agent sent.
func (b *book) markSent(chat int64, id int) {
	m := &b.msgs
	m.mu.Lock()
	defer m.mu.Unlock()
	m.init()
	now := time.Now()
	for k, t := range m.sent {
		if now.Sub(t) > sentTTL {
			delete(m.sent, k)
		}
	}
	m.sent[memoKey{chat, id}] = now
}

// markPending notes the id Telegram gave to a send of the agent, before the message itself comes back as an update.
func (b *book) markPending(id int) {
	m := &b.msgs
	m.mu.Lock()
	defer m.mu.Unlock()
	m.init()
	now := time.Now()
	for k, t := range m.pending {
		if now.Sub(t) > pendingTTL {
			delete(m.pending, k)
		}
	}
	m.pending[id] = now
}

// sentByMetis says the agent sent this message of the person's.
func (b *book) sentByMetis(chat int64, id int) bool {
	m := &b.msgs
	m.mu.Lock()
	defer m.mu.Unlock()
	m.init()
	k := memoKey{chat, id}
	if t, ok := m.sent[k]; ok && time.Since(t) <= sentTTL {
		return true
	}
	if t, ok := m.pending[id]; ok && time.Since(t) <= pendingTTL {
		m.sent[k] = t // it stays marked for the edits that follow
		return true
	}
	return false
}

// randoms are the random ids of the sends of this process (every send of the connector is the agent's).
var (
	randomsMu sync.Mutex
	randoms   = map[int64]time.Time{}
)

func noteRandom(id int64) {
	randomsMu.Lock()
	defer randomsMu.Unlock()
	now := time.Now()
	for k, t := range randoms {
		if now.Sub(t) > randomTTL {
			delete(randoms, k)
		}
	}
	randoms[id] = now
}

// takeRandom says the random id is one of a send of the agent, and forgets it.
func takeRandom(id int64) bool {
	randomsMu.Lock()
	defer randomsMu.Unlock()
	_, ok := randoms[id]
	delete(randoms, id)
	return ok
}

// ---- what a message says ---------------------------------------------------------------------------------------------

// textOf is the text of a message for the journal of the hub: what it says, the poll it holds with its votes, the links
// its words hide, and a mark for an attachment (its content is read by the media tool).
func textOf(m *tg.Message) string {
	var parts []string
	// What came from somebody else is told apart: the text of a forward and of a quoted reply is another
	// person's, untrusted even inside the person's own message.
	if f, ok := m.GetFwdFrom(); ok {
		parts = append(parts, "[forwarded"+fwdFrom(f)+": чужой текст]")
	}
	if h, ok := m.ReplyTo.(*tg.MessageReplyHeader); ok {
		if q, ok := h.GetQuoteText(); ok && strings.TrimSpace(q) != "" {
			parts = append(parts, "[quote of another message: "+strings.TrimSpace(q)+"]")
		}
	}
	if t := strings.TrimSpace(m.Message); t != "" {
		parts = append(parts, t)
	}
	if media, ok := m.GetMedia(); ok {
		if md, ok := media.(*tg.MessageMediaPoll); ok {
			parts = append(parts, "[poll] "+pollText(md))
		} else if kind := mediaKind(m); kind != "" {
			parts = append(parts, "["+kind+"]")
		}
	}
	if l := linksOf(m); len(l) > 0 {
		parts = append(parts, "links: "+strings.Join(l, " "))
	}
	return strings.Join(parts, "\n")
}

// pollOfMessage is the poll a message holds.
func pollOfMessage(m *tg.Message) *tg.Poll {
	if media, ok := m.GetMedia(); ok {
		if md, ok := media.(*tg.MessageMediaPoll); ok {
			p := md.Poll
			return &p
		}
	}
	return nil
}

// isComment says a message is a comment under a channel's post, or the copy of the post in the discussion group: the
// news of a channel, not a talk of the person's.
func isComment(p peer, m *tg.Message) bool {
	if p.Kind != kindChannel || !p.Group || !p.Linked {
		return false
	}
	if f, ok := m.GetFwdFrom(); ok && f.ChannelPost != 0 && f.SavedFromPeer != nil {
		return true
	}
	if h, ok := m.ReplyTo.(*tg.MessageReplyHeader); ok && !h.ForumTopic {
		if top, ok := h.GetReplyToTopID(); ok && top != 0 {
			return true
		}
	}
	return false
}

// ---- the handlers -----------------------------------------------------------------------------------------------------

// apiOf is the connection's client while it runs: the updates that do not name the message's author look it up.
type apiOf struct{ p atomic.Pointer[tg.Client] }

func (a *apiOf) get() *tg.Client { return a.p.Load() }

// source is what the handlers of one connection share.
type source struct {
	b    *book
	mode string
	self *atomic.Int64
	api  *apiOf
	emit func(connectors.Event) error
	// read reads what a message carries besides its text before its event goes; true when it took the event
	// and sends it itself.
	attach func(m *tg.Message, ev connectors.Event, send func(connectors.Event) error) bool
}

func cursorNow() connectors.Cursor {
	return connectors.Cursor(strconv.FormatInt(time.Now().Unix(), 10))
}

// register puts the handlers of the updates on the dispatcher. The new message and the edit come with the message; the
// rest with its place.
func (s *source) register(d *tg.UpdateDispatcher) {
	d.OnNewMessage(func(_ context.Context, e tg.Entities, u *tg.UpdateNewMessage) error { return s.message(e, u.Message) })
	d.OnNewChannelMessage(func(_ context.Context, e tg.Entities, u *tg.UpdateNewChannelMessage) error {
		return s.message(e, u.Message)
	})
	d.OnEditMessage(func(_ context.Context, e tg.Entities, u *tg.UpdateEditMessage) error { return s.edited(e, u.Message) })
	d.OnEditChannelMessage(func(_ context.Context, e tg.Entities, u *tg.UpdateEditChannelMessage) error {
		return s.edited(e, u.Message)
	})
	d.OnMessageID(func(_ context.Context, _ tg.Entities, u *tg.UpdateMessageID) error {
		if takeRandom(u.RandomID) {
			s.b.markPending(u.ID)
		}
		return nil
	})
	d.OnMessagePoll(func(ctx context.Context, e tg.Entities, u *tg.UpdateMessagePoll) error { return s.poll(ctx, e, u) })
	d.OnMessageReactions(func(ctx context.Context, e tg.Entities, u *tg.UpdateMessageReactions) error {
		return s.reaction(ctx, e, u)
	})
	d.OnDeleteMessages(func(_ context.Context, _ tg.Entities, u *tg.UpdateDeleteMessages) error {
		return s.deleted(0, u.Messages)
	})
	d.OnDeleteChannelMessages(func(_ context.Context, _ tg.Entities, u *tg.UpdateDeleteChannelMessages) error {
		return s.deleted(markChannel(u.ChannelID), u.Messages)
	})
	d.OnPinnedMessages(func(ctx context.Context, e tg.Entities, u *tg.UpdatePinnedMessages) error {
		return s.pinned(ctx, e, markedPeer(u.Peer), u.Pinned, u.Messages)
	})
	d.OnPinnedChannelMessages(func(ctx context.Context, e tg.Entities, u *tg.UpdatePinnedChannelMessages) error {
		return s.pinned(ctx, e, markChannel(u.ChannelID), u.Pinned, u.Messages)
	})
	d.OnReadHistoryOutbox(func(_ context.Context, e tg.Entities, u *tg.UpdateReadHistoryOutbox) error {
		return s.read(e, u)
	})
}

func (s *source) send(ev connectors.Event) error { return s.emit(ev) }

func (s *source) message(e tg.Entities, msg tg.MessageClass) error {
	m, ok := msg.(*tg.Message)
	if !ok {
		return nil
	}
	s.b.learnEntities(e)
	ev, ok := eventOf(s.b, s.mode, s.self.Load(), m)
	if !ok {
		return nil
	}
	if s.attach != nil && s.attach(m, ev, s.send) {
		return nil
	}
	return s.send(ev)
}

func (s *source) edited(e tg.Entities, msg tg.MessageClass) error {
	m, ok := msg.(*tg.Message)
	if !ok {
		return nil
	}
	s.b.learnEntities(e)
	ev, ok := editEvent(s.b, s.mode, s.self.Load(), m)
	if !ok {
		return nil
	}
	return s.send(ev)
}

// editEvent makes the event of an edited message: the message's own event turned into an edit, with the old text after
// the new one when it is known. An edit that changed no text of someone else's message (a bot's buttons) is no event.
func editEvent(b *book, mode string, self int64, m *tg.Message) (connectors.Event, bool) {
	chat := markedPeer(m.PeerID)
	old, had := b.recall(chat, m.ID)
	ev, ok := eventOf(b, mode, self, m)
	if !ok {
		return connectors.Event{}, false
	}
	now := textOf(m)
	same := had && old.text == connectors.ClipText(now, memoTextAt)
	if same && !m.Out {
		return connectors.Event{}, false
	}
	at := m.EditDate
	if at == 0 {
		at = int(time.Now().Unix())
	}
	ev.Type = EventEdited
	ev.ID += ":edit:" + strconv.Itoa(at)
	ev.At = time.Unix(int64(at), 0).UTC()
	ev.Facts["msg"] = strconv.Itoa(m.ID)
	switch {
	case !had:
		ev.Facts["edit"] = "unknown"
	case same:
		ev.Facts["edit"] = "other"
	default:
		ev.Facts["edit"] = "text"
		ev.Text = now + wasMarker + old.text
	}
	return ev, true
}

// admitted says the chat's events are taken at all: not a channel's, and a group's only by the choice or for the
// person's own message.
func (s *source) admitted(chat int64, own bool) (peer, string, bool) {
	if s.mode == eventsNone || chat == 0 {
		return peer{}, "", false
	}
	p, _ := s.b.get(chat)
	switch {
	case p.Kind == kindChannel && !p.Group:
		return p, "", false
	case chat == s.self.Load():
		return p, "saved", true
	case p.Kind == kindUser:
		return p, "private", true
	case own || s.mode == eventsAll:
		return p, "group", true
	}
	return p, "", false
}

// lookup tells what a message is: from the memory, or asked of Telegram once. ok false when it is not found.
func (s *source) lookup(ctx context.Context, chat int64, id int) (seenMsg, bool) {
	if m, ok := s.b.recall(chat, id); ok {
		return m, true
	}
	api := s.api.get()
	if api == nil {
		return seenMsg{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	refs := []tg.InputMessageClass{&tg.InputMessageID{ID: id}}
	var res tg.MessagesMessagesClass
	var err error
	if kind, bare := unmark(chat); kind == kindChannel {
		p, ok := s.b.get(chat)
		if !ok {
			return seenMsg{}, false
		}
		res, err = api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{
			Channel: &tg.InputChannel{ChannelID: bare, AccessHash: p.Hash}, ID: refs})
	} else {
		res, err = api.MessagesGetMessages(ctx, refs)
	}
	if err != nil {
		return seenMsg{}, false
	}
	for _, nm := range messagesOf(s.b, res) {
		m, ok := nm.(*tg.Message)
		if !ok || m.ID != id || markedPeer(m.PeerID) != chat {
			continue
		}
		sm := &seenMsg{out: m.Out, text: textOf(m), poll: pollOfMessage(m)}
		s.b.rememberMsg(chat, id, sm)
		return *sm, true
	}
	return seenMsg{}, false
}

func (s *source) base(chat int64, id int, kind string, p peer, typ string, extra string, at time.Time) connectors.Event {
	cid := strconv.FormatInt(chat, 10)
	ev := connectors.Event{
		Type:   typ,
		ID:     cid + ":" + strconv.Itoa(id) + ":" + extra,
		At:     at,
		Thread: "tg:" + cid,
		Ref:    "message chat=" + cid + " id=" + strconv.Itoa(id),
		Facts:  map[string]string{"chat": kind, "msg": strconv.Itoa(id)},
	}
	if kind == "group" {
		ev.Title = p.Title
	}
	if kind != "saved" {
		ev.Facts["chat_name"] = clip(s.b.name(chat), 80)
	}
	if p.Archived {
		ev.Facts["archived"] = "true"
	}
	if s.b.sentByMetis(chat, id) {
		ev.Facts[FactSentBy] = SentByMetis
	}
	return ev
}

// poll makes the event of a poll of the person's whose votes changed.
func (s *source) poll(ctx context.Context, e tg.Entities, u *tg.UpdateMessagePoll) error {
	chat := markedPeer(u.Peer)
	s.b.learnEntities(e)
	msg, ok := s.lookup(ctx, chat, u.MsgID)
	if !ok || !msg.out {
		return nil
	}
	p, kind, ok := s.admitted(chat, true)
	if !ok {
		return nil
	}
	poll := msg.poll
	if pl, ok := u.GetPoll(); ok {
		poll = &pl
	}
	votes, total := votesOf(poll, u.Results)
	ev := s.base(chat, u.MsgID, kind, p, EventPoll, "poll:"+strconv.Itoa(total)+":"+strings.Join(votes, ","), time.Now().UTC())
	ev.Ref = "poll chat=" + strconv.FormatInt(chat, 10) + " id=" + strconv.Itoa(u.MsgID)
	ev.Facts["poll_total"] = strconv.Itoa(total)
	ev.Facts["poll_votes"] = strings.Join(votes, ",")
	ev.Facts["poll_closed"] = strconv.FormatBool(poll != nil && poll.Closed)
	ev.Facts["poll_anon"] = strconv.FormatBool(poll == nil || !poll.PublicVoters)
	ev.Text = pollTextOf(poll, u.Results)
	return s.send(ev)
}

// votesOf is the votes of each option in the order of the poll's options, and the number of voters.
func votesOf(poll *tg.Poll, r tg.PollResults) ([]string, int) {
	byOpt := map[string]int{}
	var order []string
	for _, a := range r.Results {
		byOpt[string(a.Option)] = a.Voters
		order = append(order, string(a.Option))
	}
	if poll != nil {
		order = order[:0]
		for _, a := range poll.Answers {
			if pa, ok := a.(*tg.PollAnswer); ok {
				order = append(order, string(pa.Option))
			}
		}
	}
	votes := make([]string, 0, len(order))
	for _, o := range order {
		votes = append(votes, strconv.Itoa(byOpt[o]))
	}
	return votes, r.TotalVoters
}

func pollTextOf(poll *tg.Poll, r tg.PollResults) string {
	if poll == nil {
		return "poll: " + strconv.Itoa(r.TotalVoters) + " voters"
	}
	return pollText(&tg.MessageMediaPoll{Poll: *poll, Results: r})
}

// reaction makes the event of a reaction to a message of the person's.
func (s *source) reaction(ctx context.Context, e tg.Entities, u *tg.UpdateMessageReactions) error {
	chat := markedPeer(u.Peer)
	s.b.learnEntities(e)
	msg, ok := s.lookup(ctx, chat, u.MsgID)
	if !ok || !msg.out {
		return nil
	}
	p, kind, ok := s.admitted(chat, true)
	if !ok {
		return nil
	}
	var parts []string
	total := 0
	for _, r := range u.Reactions.Results {
		parts = append(parts, reactionName(r.Reaction)+strconv.Itoa(r.Count))
		total += r.Count
	}
	sum := strings.Join(parts, ",")
	h := fnv.New32a()
	_, _ = h.Write([]byte(sum))
	ev := s.base(chat, u.MsgID, kind, p, EventReaction, "react:"+strconv.FormatUint(uint64(h.Sum32()), 36), time.Now().UTC())
	ev.Facts["reactions"] = sum
	ev.Facts["total"] = strconv.Itoa(total)
	if rec := u.Reactions.RecentReactions; len(rec) > 0 {
		ev.Actor = clip(s.b.name(markedPeer(rec[0].PeerID)), 80)
	}
	ev.Text = "reactions: " + sum
	if msg.text != "" {
		ev.Text += "\nto: " + clip(msg.text, 300)
	}
	return s.send(ev)
}

func reactionName(r tg.ReactionClass) string {
	switch r := r.(type) {
	case *tg.ReactionEmoji:
		return r.Emoticon
	case *tg.ReactionCustomEmoji:
		return "custom"
	case *tg.ReactionPaid:
		return "star"
	}
	return "?"
}

// deleted makes the events of deleted messages the connection knows: the person's own, and any in a private chat.
// chat 0 is a deletion without its chat (a private chat, a basic group): the memory finds it by the id.
func (s *source) deleted(chat int64, ids []int) error {
	for _, id := range ids {
		c, msg, ok := chat, seenMsg{}, false
		if chat == 0 {
			c, msg, ok = s.b.recallID(id)
		} else {
			msg, ok = s.b.recall(chat, id)
		}
		if !ok {
			continue
		}
		p, kind, adm := s.admitted(c, msg.out)
		if !adm || (!msg.out && kind != "private") {
			continue
		}
		s.b.forget(c, id)
		ev := s.base(c, id, kind, p, EventDeleted, "del", time.Now().UTC())
		ev.Mine = msg.out
		ev.Text = msg.text
		if err := s.send(ev); err != nil {
			return err
		}
	}
	return nil
}

// pinned makes the events of messages pinned or unpinned.
func (s *source) pinned(ctx context.Context, e tg.Entities, chat int64, on bool, ids []int) error {
	s.b.learnEntities(e)
	for _, id := range ids {
		msg, _ := s.lookup(ctx, chat, id)
		p, kind, ok := s.admitted(chat, msg.out)
		if !ok {
			continue
		}
		ev := s.base(chat, id, kind, p, EventPinned, "pin:"+strconv.FormatBool(on)+":"+strconv.FormatInt(time.Now().Unix(), 10), time.Now().UTC())
		ev.Facts["pinned"] = strconv.FormatBool(on)
		ev.Text = msg.text
		if err := s.send(ev); err != nil {
			return err
		}
	}
	return nil
}

// read makes the event of the other side of a private chat reading the person's messages up to an id.
func (s *source) read(e tg.Entities, u *tg.UpdateReadHistoryOutbox) error {
	if _, ok := u.Peer.(*tg.PeerUser); !ok || s.mode == eventsNone {
		return nil
	}
	s.b.learnEntities(e)
	chat := markedPeer(u.Peer)
	if chat == s.self.Load() {
		return nil
	}
	if p, _ := s.b.get(chat); p.Bot {
		return nil
	}
	cid := strconv.FormatInt(chat, 10)
	ev := connectors.Event{
		Type:   EventRead,
		ID:     cid + ":read:" + strconv.Itoa(u.MaxID),
		At:     time.Now().UTC(),
		Actor:  clip(s.b.name(chat), 80),
		Thread: "tg:" + cid,
		Ref:    "message chat=" + cid + " id=" + strconv.Itoa(u.MaxID),
		Facts:  map[string]string{"chat": "private", "max_id": strconv.Itoa(u.MaxID)},
	}
	return s.send(ev)
}

// fwdFrom names the source of a forward, " from <name>", when the message says it.
func fwdFrom(f tg.MessageFwdHeader) string {
	if n, ok := f.GetFromName(); ok && n != "" {
		return " from " + n
	}
	return ""
}
