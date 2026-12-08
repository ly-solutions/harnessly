package tgaccount

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gotd/td/tg"

	"github.com/ly-solutions/harnessly/internal/connectors"
)

const testSelf = 1

// world is a book with the peers the tests talk in: a private chat (7), a bot (8), a basic group, a supergroup (9), a
// channel (10) and the discussion supergroup of the channel (11).
func world(t *testing.T) (*book, connectors.Instance) {
	t.Helper()
	in := instance(t, nil, nil)
	b := bookOf(in)
	b.learn([]tg.UserClass{
		&tg.User{ID: 7, AccessHash: 1, FirstName: "Ann"},
		&tg.User{ID: 8, AccessHash: 2, FirstName: "Helper", Bot: true, Username: "helper_bot"},
	}, []tg.ChatClass{
		&tg.Chat{ID: 5, Title: "Family"},
		&tg.Channel{ID: 9, AccessHash: 2, Title: "Team", Megagroup: true},
		&tg.Channel{ID: 10, AccessHash: 3, Title: "News", Broadcast: true, Username: "news"},
		&tg.Channel{ID: 11, AccessHash: 4, Title: "News chat", Megagroup: true, HasLink: true},
	})
	return b, in
}

func fromUser(m *tg.Message, id int64) *tg.Message {
	m.SetFromID(&tg.PeerUser{UserID: id})
	return m
}

func msg(id int, peer tg.PeerClass, text string, out bool) *tg.Message {
	m := &tg.Message{ID: id, Date: 1700000000, PeerID: peer, Message: text, Out: out}
	if out {
		m.SetFromID(&tg.PeerUser{UserID: testSelf})
	}
	return m
}

var (
	privateAnn = &tg.PeerUser{UserID: 7}
	botChat    = &tg.PeerUser{UserID: 8}
	family     = &tg.PeerChat{ChatID: 5}
	team       = &tg.PeerChannel{ChannelID: 9}
	news       = &tg.PeerChannel{ChannelID: 10}
	newsChat   = &tg.PeerChannel{ChannelID: 11}
	savedPeer  = &tg.PeerUser{UserID: testSelf}
)

func TestOwnMessagesGoEverywhere(t *testing.T) {
	b, _ := world(t)
	cases := []struct {
		name string
		m    *tg.Message
		chat string
		id   string
	}{
		{"private", msg(1, privateAnn, "привет", true), "private", "7:1"},
		{"bot", msg(2, botChat, "/start", true), "private", "8:2"},
		{"basic group", msg(3, family, "ужин в семь", true), "group", "-5:3"},
		{"supergroup", msg(4, team, "план поездки: Бали 27.12", true), "group", "-1000000000009:4"},
		{"saved messages", msg(5, savedPeer, "купить билеты", true), "saved", "1:5"},
	}
	for _, mode := range []string{eventsDirect, eventsAll} {
		for _, c := range cases {
			ev, ok := eventOf(b, mode, testSelf, c.m)
			if !ok {
				t.Fatalf("%s/%s: the person's own message is an event", mode, c.name)
			}
			if !ev.Mine || ev.Facts["chat"] != c.chat || ev.ID != c.id || ev.Type != EventMessage {
				t.Fatalf("%s/%s: %+v", mode, c.name, ev)
			}
			if ev.Text != c.m.Message {
				t.Fatalf("%s/%s: text %q", mode, c.name, ev.Text)
			}
			if ev.Facts[FactSentBy] != "" {
				t.Fatalf("%s/%s: typed by the person is not sent by Metis", mode, c.name)
			}
		}
	}
	if ev, _ := eventOf(b, eventsDirect, testSelf, cases[3].m); ev.Title != "Team" || ev.Facts["chat_name"] != "Team" {
		t.Fatalf("a group message names its chat: %+v", ev)
	}
	if ev, _ := eventOf(b, eventsDirect, testSelf, cases[1].m); ev.Facts["bot"] != "true" {
		t.Fatalf("a bot chat says so: %v", ev.Facts)
	}
	if ev, _ := eventOf(b, eventsDirect, testSelf, cases[4].m); ev.Facts["chat_name"] != "" {
		t.Fatalf("Saved Messages have no other chat's name: %v", ev.Facts)
	}
}

func TestOthersMessagesFollowTheChoice(t *testing.T) {
	b, _ := world(t)
	private := fromUser(msg(1, privateAnn, "hi", false), 7)
	bot := fromUser(msg(2, botChat, "your order", false), 8)
	basic := fromUser(msg(3, family, "dinner?", false), 7)
	super := fromUser(msg(4, team, "standup", false), 7)
	botInGroup := fromUser(msg(5, team, "build passed", false), 8)
	mention := fromUser(msg(6, team, "@me look", false), 7)
	mention.Mentioned = true

	for _, m := range []*tg.Message{private, bot} {
		if ev, ok := eventOf(b, eventsDirect, testSelf, m); !ok || ev.Mine {
			t.Fatalf("private chats and bots go by default: %+v", m)
		}
	}
	for _, m := range []*tg.Message{basic, super, botInGroup} {
		if _, ok := eventOf(b, eventsDirect, testSelf, m); ok {
			t.Fatalf("others' talk in a group stays out by default: %+v", m)
		}
		if _, ok := eventOf(b, eventsAll, testSelf, m); !ok {
			t.Fatalf("others' talk in every chat: %+v", m)
		}
	}
	if ev, ok := eventOf(b, eventsDirect, testSelf, mention); !ok || ev.Facts["mentioned"] != "true" {
		t.Fatalf("a mention goes: %+v", ev)
	}
	if ev, _ := eventOf(b, eventsAll, testSelf, botInGroup); ev.Facts["bot"] != "true" {
		t.Fatalf("the messages of bots go, marked: %v", ev.Facts)
	}
	for _, m := range []*tg.Message{private, basic, msg(9, team, "mine", true)} {
		if _, ok := eventOf(b, eventsNone, testSelf, m); ok {
			t.Fatalf("none means none, the person's own too: %+v", m)
		}
	}
}

func TestChannelPostsAndCommentsStayOut(t *testing.T) {
	b, _ := world(t)
	post := msg(1, news, "release notes", false)
	if _, ok := eventOf(b, eventsAll, testSelf, post); ok {
		t.Fatal("a channel's post is news, not a message")
	}
	if _, ok := eventOf(b, eventsAll, testSelf, msg(2, news, "my own post", true)); ok {
		t.Fatal("not the person's own post in a channel either")
	}

	// In the discussion group of a channel: the copy of the post, and comments under it, the person's own too.
	copyOfPost := msg(10, newsChat, "release notes", false)
	copyOfPost.SetFwdFrom(tg.MessageFwdHeader{ChannelPost: 3, SavedFromPeer: news, SavedFromMsgID: 3})
	comment := fromUser(msg(11, newsChat, "nice", false), 7)
	comment.SetReplyTo(topped(10, 10))
	own := msg(12, newsChat, "thanks!", true)
	own.SetReplyTo(topped(11, 10))
	for name, m := range map[string]*tg.Message{"copy": copyOfPost, "comment": comment, "own comment": own} {
		for _, mode := range []string{eventsDirect, eventsAll} {
			if _, ok := eventOf(b, mode, testSelf, m); ok {
				t.Fatalf("%s/%s is no message of the person's", mode, name)
			}
		}
	}
	// A free talk in the same group, or a reply to a message there that is not under a post, is a message.
	talk := msg(13, newsChat, "who is in for friday?", true)
	if ev, ok := eventOf(b, eventsDirect, testSelf, talk); !ok || !ev.Mine {
		t.Fatalf("free talk in a discussion group: %+v %v", ev, ok)
	}
	reply := msg(14, newsChat, "me", true)
	reply.SetReplyTo(&tg.MessageReplyHeader{ReplyToMsgID: 13})
	if _, ok := eventOf(b, eventsDirect, testSelf, reply); !ok {
		t.Fatal("a reply that is not in a thread of a post is a message")
	}
	// A reply thread in an ordinary supergroup is no comment.
	thread := msg(15, team, "in a thread", true)
	thread.SetReplyTo(topped(3, 3))
	if _, ok := eventOf(b, eventsDirect, testSelf, thread); !ok {
		t.Fatal("a thread of a supergroup without a channel is no comment")
	}
}

func TestSentByMetis(t *testing.T) {
	b, _ := world(t)
	m := msg(20, team, "ок, согласен", true)
	if ev, _ := eventOf(b, eventsDirect, testSelf, m); ev.Facts[FactSentBy] != "" {
		t.Fatalf("not sent by Metis: %v", ev.Facts)
	}
	b.markSent(markChannel(9), 20)
	if ev, ok := eventOf(b, eventsDirect, testSelf, m); !ok || ev.Facts[FactSentBy] != SentByMetis || !ev.Mine {
		t.Fatalf("a message of an action is marked: %+v %v", ev, ok)
	}
	// The same id in another chat is another message.
	other := msg(20, privateAnn, "привет", true)
	if ev, _ := eventOf(b, eventsDirect, testSelf, other); ev.Facts[FactSentBy] != "" {
		t.Fatalf("the mark is of one chat's message: %v", ev.Facts)
	}
	// A send's random id told the message's id before the message came back.
	id := randomID()
	d := tg.NewUpdateDispatcher()
	(&source{b: b, mode: eventsAll, self: selfOf1(), api: &apiOf{}, emit: func(connectors.Event) error { return nil }}).register(&d)
	if err := d.Handle(context.Background(), &tg.UpdateShort{Update: &tg.UpdateMessageID{ID: 31, RandomID: id}}); err != nil {
		t.Fatal(err)
	}
	if ev, _ := eventOf(b, eventsDirect, testSelf, msg(31, privateAnn, "sent", true)); ev.Facts[FactSentBy] != SentByMetis {
		t.Fatalf("a send's own id marks its message: %v", ev.Facts)
	}
	// An id of a send nobody made does not.
	if err := d.Handle(context.Background(), &tg.UpdateShort{Update: &tg.UpdateMessageID{ID: 32, RandomID: 42}}); err != nil {
		t.Fatal(err)
	}
	if ev, _ := eventOf(b, eventsDirect, testSelf, msg(32, privateAnn, "typed", true)); ev.Facts[FactSentBy] != "" {
		t.Fatalf("a message of another device is the person's: %v", ev.Facts)
	}
	// A message of someone else is never marked, though its id was.
	b.markPending(33)
	if ev, _ := eventOf(b, eventsDirect, testSelf, fromUser(msg(33, privateAnn, "hi", false), 7)); ev.Facts[FactSentBy] != "" {
		t.Fatalf("not the person's: %v", ev.Facts)
	}
}

func TestTextOfMessages(t *testing.T) {
	b, _ := world(t)
	photo := msg(1, privateAnn, "look", true)
	photo.SetMedia(&tg.MessageMediaPhoto{})
	if ev, _ := eventOf(b, eventsDirect, testSelf, photo); ev.Text != "look\n[photo]" {
		t.Fatalf("an attachment is marked in the text: %q", ev.Text)
	}
	poll := msg(2, team, "", true)
	poll.SetMedia(&tg.MessageMediaPoll{Poll: tg.Poll{ID: 1, Question: tg.TextWithEntities{Text: "Друг?"},
		Answers: []tg.PollAnswerClass{&tg.PollAnswer{Text: tg.TextWithEntities{Text: "да"}, Option: []byte("a")}}}})
	if ev, _ := eventOf(b, eventsDirect, testSelf, poll); !strings.Contains(ev.Text, "Друг?") || !strings.Contains(ev.Text, "[poll]") {
		t.Fatalf("a poll's text: %q", ev.Text)
	}
	long := msg(3, privateAnn, strings.Repeat("я", 9000), true)
	ev, _ := eventOf(b, eventsDirect, testSelf, long)
	if n := len([]rune(ev.Text)); n > connectors.TextMax || n < connectors.TextMax-1 {
		t.Fatalf("a long text is cut: %d", n)
	}
}

// ---- what happens to a message ------------------------------------------------------------------------------------

type got struct{ evs []connectors.Event }

func newSource(t *testing.T, mode string) (*source, *got, *book) {
	t.Helper()
	b, _ := world(t)
	g := &got{}
	src := &source{b: b, mode: mode, self: selfOf1(), api: &apiOf{}, emit: func(ev connectors.Event) error {
		g.evs = append(g.evs, ev)
		return nil
	}}
	return src, g, b
}

func handle(t *testing.T, src *source, u tg.UpdateClass) {
	t.Helper()
	d := tg.NewUpdateDispatcher()
	src.register(&d)
	if err := d.Handle(context.Background(), &tg.UpdateShort{Update: u, Date: 1700000000}); err != nil {
		t.Fatal(err)
	}
}

func TestEditedMessages(t *testing.T) {
	src, g, b := newSource(t, eventsDirect)
	first := msg(1, team, "встреча в 15:00", true)
	if _, ok := eventOf(b, eventsDirect, testSelf, first); !ok {
		t.Fatal("seen")
	}
	edit := msg(1, team, "встреча в 16:00", true)
	edit.SetEditDate(1700000500)
	handle(t, src, &tg.UpdateEditChannelMessage{Message: edit})
	if len(g.evs) != 1 {
		t.Fatalf("one edit, one event: %d", len(g.evs))
	}
	ev := g.evs[0]
	if ev.Type != EventEdited || ev.Facts["edit"] != "text" || ev.Facts["msg"] != "1" || !ev.Mine ||
		ev.ID != "-1000000000009:1:edit:1700000500" || !ev.At.Equal(time.Unix(1700000500, 0)) || ev.Thread != "tg:-1000000000009" ||
		ev.Ref != "message chat=-1000000000009 id=1" {
		t.Fatalf("edit: %+v", ev)
	}
	if ev.Text != "встреча в 16:00"+wasMarker+"встреча в 15:00" {
		t.Fatalf("the new text, then the old: %q", ev.Text)
	}
	// The next edit compares with the last text.
	next := msg(1, team, "встреча в 16:00", true)
	next.SetEditDate(1700000900)
	handle(t, src, &tg.UpdateEditChannelMessage{Message: next})
	if got := g.evs[1]; got.Facts["edit"] != "other" || got.Text != "встреча в 16:00" {
		t.Fatalf("an edit that kept the text: %+v", got)
	}
	// A message the connection never saw: the edit is known as such, without the old text.
	stranger := msg(77, privateAnn, "new words", true)
	stranger.SetEditDate(1700001000)
	handle(t, src, &tg.UpdateEditMessage{Message: stranger})
	if got := g.evs[2]; got.Facts["edit"] != "unknown" || got.Text != "new words" || got.Facts["chat"] != "private" {
		t.Fatalf("unknown edit: %+v", got)
	}
}

func TestEditsOfOthersAndOfChannels(t *testing.T) {
	src, g, b := newSource(t, eventsDirect)
	theirs := fromUser(msg(2, privateAnn, "see you at 5", false), 7)
	_, _ = eventOf(b, eventsDirect, testSelf, theirs)
	moved := fromUser(msg(2, privateAnn, "see you at 6", false), 7)
	moved.SetEditDate(1700000100)
	handle(t, src, &tg.UpdateEditMessage{Message: moved})
	if len(g.evs) != 1 || g.evs[0].Mine || g.evs[0].Actor != "Ann" || !strings.Contains(g.evs[0].Text, "see you at 6") ||
		!strings.HasSuffix(g.evs[0].Text, "see you at 5") {
		t.Fatalf("a correspondent's edit: %+v", g.evs)
	}
	// A bot or a person editing buttons only, text unchanged: nothing.
	same := fromUser(msg(2, privateAnn, "see you at 6", false), 7)
	same.SetEditDate(1700000200)
	handle(t, src, &tg.UpdateEditMessage{Message: same})
	if len(g.evs) != 1 {
		t.Fatalf("an edit of others' message that kept the text is no event: %d", len(g.evs))
	}
	// Others' edit in a group by default stays out, a channel's post always.
	handle(t, src, &tg.UpdateEditChannelMessage{Message: fromUser(msg(3, team, "x", false), 7)})
	handle(t, src, &tg.UpdateEditChannelMessage{Message: msg(4, news, "post fixed", false)})
	comment := msg(5, newsChat, "comment fixed", true)
	comment.SetReplyTo(topped(4, 4))
	handle(t, src, &tg.UpdateEditChannelMessage{Message: comment})
	if len(g.evs) != 1 {
		t.Fatalf("no events: %d", len(g.evs))
	}
	// The person's own edit in a group goes by default.
	own := msg(6, team, "fixed", true)
	own.SetEditDate(1700000300)
	handle(t, src, &tg.UpdateEditChannelMessage{Message: own})
	if len(g.evs) != 2 || !g.evs[1].Mine {
		t.Fatalf("own edit in a group: %+v", g.evs)
	}
}

func TestEditOfMessageSentByMetis(t *testing.T) {
	src, g, b := newSource(t, eventsDirect)
	b.markSent(markChannel(9), 8)
	edit := msg(8, team, "поправил", true)
	edit.SetEditDate(1700000400)
	handle(t, src, &tg.UpdateEditChannelMessage{Message: edit})
	if len(g.evs) != 1 || g.evs[0].Facts[FactSentBy] != SentByMetis {
		t.Fatalf("an edit of Metis's message is marked: %+v", g.evs)
	}
}

func pollUpdate(chat tg.PeerClass, id int, votes ...int) *tg.UpdateMessagePoll {
	var res []tg.PollAnswerVoters
	total := 0
	opts := []string{"a", "b", "c"}
	for i, v := range votes {
		res = append(res, tg.PollAnswerVoters{Option: []byte(opts[i]), Voters: v})
		total += v
	}
	return &tg.UpdateMessagePoll{Peer: chat, MsgID: id, PollID: 5, Results: tg.PollResults{Results: res, TotalVoters: total}}
}

func TestPollCounts(t *testing.T) {
	src, g, b := newSource(t, eventsDirect)
	poll := msg(40, team, "", true)
	poll.SetMedia(&tg.MessageMediaPoll{Poll: tg.Poll{ID: 5, PublicVoters: false, Question: tg.TextWithEntities{Text: "Баскетбол в субботу?"},
		Answers: []tg.PollAnswerClass{
			&tg.PollAnswer{Text: tg.TextWithEntities{Text: "иду"}, Option: []byte("a")},
			&tg.PollAnswer{Text: tg.TextWithEntities{Text: "не иду"}, Option: []byte("b")},
			&tg.PollAnswer{Text: tg.TextWithEntities{Text: "может"}, Option: []byte("c")}}}})
	if _, ok := eventOf(b, eventsDirect, testSelf, poll); !ok {
		t.Fatal("own poll is a message")
	}
	handle(t, src, pollUpdate(team, 40, 3, 1, 0))
	if len(g.evs) != 1 {
		t.Fatalf("a poll event: %d", len(g.evs))
	}
	ev := g.evs[0]
	if ev.Type != EventPoll || ev.Facts["poll_total"] != "4" || ev.Facts["poll_votes"] != "3,1,0" || ev.Facts["poll_closed"] != "false" ||
		ev.Facts["poll_anon"] != "true" || ev.Facts["msg"] != "40" || ev.Ref != "poll chat=-1000000000009 id=40" {
		t.Fatalf("poll: %+v", ev)
	}
	if !strings.Contains(ev.Text, "Баскетбол в субботу?") || !strings.Contains(ev.Text, "иду") {
		t.Fatalf("poll text: %q", ev.Text)
	}
	// The same count again is the same event; a new vote is another.
	handle(t, src, pollUpdate(team, 40, 3, 1, 0))
	handle(t, src, pollUpdate(team, 40, 4, 1, 0))
	if len(g.evs) != 3 || g.evs[0].ID != g.evs[1].ID || g.evs[2].ID == g.evs[0].ID {
		t.Fatalf("ids: %v %v %v", g.evs[0].ID, g.evs[1].ID, g.evs[2].ID)
	}
	// A poll of somebody else's is none of ours; neither is one we know nothing of.
	theirs := fromUser(msg(41, team, "", false), 7)
	theirs.SetMedia(&tg.MessageMediaPoll{Poll: tg.Poll{ID: 6}})
	_, _ = eventOf(b, eventsAll, testSelf, theirs)
	handle(t, src, pollUpdate(team, 41, 2))
	handle(t, src, pollUpdate(team, 99, 2))
	if len(g.evs) != 3 {
		t.Fatalf("others' polls stay out: %d", len(g.evs))
	}
}

func TestReactionsToMyMessages(t *testing.T) {
	src, g, b := newSource(t, eventsDirect)
	_, _ = eventOf(b, eventsDirect, testSelf, msg(50, privateAnn, "поедешь со мной на Бали?", true))
	up := &tg.UpdateMessageReactions{Peer: privateAnn, MsgID: 50, Reactions: tg.MessageReactions{
		Results:         []tg.ReactionCount{{Reaction: &tg.ReactionEmoji{Emoticon: "👍"}, Count: 2}, {Reaction: &tg.ReactionEmoji{Emoticon: "❤"}, Count: 1}},
		RecentReactions: []tg.MessagePeerReaction{{PeerID: privateAnn, Reaction: &tg.ReactionEmoji{Emoticon: "👍"}}}}}
	handle(t, src, up)
	if len(g.evs) != 1 {
		t.Fatalf("a reaction: %d", len(g.evs))
	}
	ev := g.evs[0]
	if ev.Type != EventReaction || ev.Facts["reactions"] != "👍2,❤1" || ev.Facts["total"] != "3" || ev.Actor != "Ann" ||
		ev.Facts["msg"] != "50" || !strings.Contains(ev.Text, "поедешь со мной") {
		t.Fatalf("reaction: %+v", ev)
	}
	// A reaction to somebody else's message, or to one nobody knows: no event.
	_, _ = eventOf(b, eventsAll, testSelf, fromUser(msg(51, team, "hello", false), 7))
	handle(t, src, &tg.UpdateMessageReactions{Peer: team, MsgID: 51, Reactions: up.Reactions})
	handle(t, src, &tg.UpdateMessageReactions{Peer: team, MsgID: 52, Reactions: up.Reactions})
	// A channel's post gets reactions all day: never.
	_, _ = eventOf(b, eventsAll, testSelf, msg(53, news, "post", true))
	handle(t, src, &tg.UpdateMessageReactions{Peer: news, MsgID: 53, Reactions: up.Reactions})
	if len(g.evs) != 1 {
		t.Fatalf("only a reaction to my message: %d", len(g.evs))
	}
	// Custom emoji and an own reaction removed: still a reaction event with what is left.
	handle(t, src, &tg.UpdateMessageReactions{Peer: privateAnn, MsgID: 50, Reactions: tg.MessageReactions{
		Results: []tg.ReactionCount{{Reaction: &tg.ReactionCustomEmoji{DocumentID: 9}, Count: 1}}}})
	if len(g.evs) != 2 || g.evs[1].Facts["reactions"] != "custom1" || g.evs[1].Actor != "" {
		t.Fatalf("custom: %+v", g.evs)
	}
}

func TestDeletedMessages(t *testing.T) {
	src, g, b := newSource(t, eventsDirect)
	_, _ = eventOf(b, eventsDirect, testSelf, msg(60, privateAnn, "не то отправил", true))
	_, _ = eventOf(b, eventsDirect, testSelf, fromUser(msg(61, privateAnn, "сорри, ошибся", false), 7))
	_, _ = eventOf(b, eventsAll, testSelf, fromUser(msg(62, team, "кто-то в группе", false), 7))
	_, _ = eventOf(b, eventsAll, testSelf, msg(63, team, "моё в группе", true))
	handle(t, src, &tg.UpdateDeleteMessages{Messages: []int{60, 61, 999}})
	if len(g.evs) != 2 {
		t.Fatalf("known messages of a private chat: %d", len(g.evs))
	}
	if ev := g.evs[0]; ev.Type != EventDeleted || ev.ID != "7:60:del" || !ev.Mine || ev.Text != "не то отправил" || ev.Facts["chat"] != "private" {
		t.Fatalf("own deleted: %+v", ev)
	}
	if ev := g.evs[1]; ev.Mine || ev.Text != "сорри, ошибся" {
		t.Fatalf("the other side deleted: %+v", ev)
	}
	// The channel's deletions name the channel.
	handle(t, src, &tg.UpdateDeleteChannelMessages{ChannelID: 9, Messages: []int{62, 63}})
	if len(g.evs) != 3 || !g.evs[2].Mine || g.evs[2].Text != "моё в группе" || g.evs[2].Thread != "tg:-1000000000009" {
		t.Fatalf("a supergroup: %+v", g.evs)
	}
	// Once told, it is forgotten: the same deletion twice is one event.
	handle(t, src, &tg.UpdateDeleteChannelMessages{ChannelID: 9, Messages: []int{63}})
	if len(g.evs) != 3 {
		t.Fatalf("again: %d", len(g.evs))
	}
}

func TestPinnedMessages(t *testing.T) {
	src, g, b := newSource(t, eventsDirect)
	_, _ = eventOf(b, eventsDirect, testSelf, msg(70, team, "правила чата", true))
	_, _ = eventOf(b, eventsAll, testSelf, fromUser(msg(71, team, "чужое", false), 7))
	_, _ = eventOf(b, eventsDirect, testSelf, fromUser(msg(72, privateAnn, "адрес: Смольная 12", false), 7))
	handle(t, src, &tg.UpdatePinnedChannelMessages{Pinned: true, ChannelID: 9, Messages: []int{70}})
	if len(g.evs) != 1 {
		t.Fatalf("own message pinned in a supergroup: %d", len(g.evs))
	}
	if ev := g.evs[0]; ev.Type != EventPinned || ev.Facts["pinned"] != "true" || ev.Facts["msg"] != "70" || ev.Text != "правила чата" || ev.Facts["chat"] != "group" {
		t.Fatalf("pinned: %+v", ev)
	}
	handle(t, src, &tg.UpdatePinnedMessages{Pinned: false, Peer: privateAnn, Messages: []int{72}})
	if len(g.evs) != 2 || g.evs[1].Facts["pinned"] != "false" || g.evs[1].Facts["chat"] != "private" || g.evs[1].Text != "адрес: Смольная 12" {
		t.Fatalf("unpinned in a private chat: %+v", g.evs)
	}
	// Somebody else's message pinned in a group: only when every chat is followed; never in a channel.
	handle(t, src, &tg.UpdatePinnedChannelMessages{Pinned: true, ChannelID: 9, Messages: []int{71}})
	handle(t, src, &tg.UpdatePinnedChannelMessages{Pinned: true, ChannelID: 10, Messages: []int{1}})
	if len(g.evs) != 2 {
		t.Fatalf("not in direct mode: %d", len(g.evs))
	}
	src2, g2, b2 := newSource(t, eventsAll)
	_, _ = eventOf(b2, eventsAll, testSelf, fromUser(msg(71, team, "чужое", false), 7))
	handle(t, src2, &tg.UpdatePinnedChannelMessages{Pinned: true, ChannelID: 9, Messages: []int{71}})
	if len(g2.evs) != 1 || g2.evs[0].Mine {
		t.Fatalf("every chat: %+v", g2.evs)
	}
}

func TestReadByTheOtherSide(t *testing.T) {
	src, g, _ := newSource(t, eventsDirect)
	handle(t, src, &tg.UpdateReadHistoryOutbox{Peer: privateAnn, MaxID: 12})
	if len(g.evs) != 1 {
		t.Fatalf("read: %d", len(g.evs))
	}
	if ev := g.evs[0]; ev.Type != EventRead || ev.Facts["max_id"] != "12" || ev.Actor != "Ann" || ev.Thread != "tg:7" || ev.Mine ||
		ev.ID != "7:read:12" || ev.Facts["chat"] != "private" || ev.Ref != "message chat=7 id=12" {
		t.Fatalf("read: %+v", ev)
	}
	// Bots read everything at once, a group's read is not a person's, and Saved Messages read nothing.
	handle(t, src, &tg.UpdateReadHistoryOutbox{Peer: botChat, MaxID: 3})
	handle(t, src, &tg.UpdateReadHistoryOutbox{Peer: family, MaxID: 3})
	handle(t, src, &tg.UpdateReadHistoryOutbox{Peer: savedPeer, MaxID: 3})
	if len(g.evs) != 1 {
		t.Fatalf("only a person's private chat: %d", len(g.evs))
	}
	none, gn, _ := newSource(t, eventsNone)
	handle(t, none, &tg.UpdateReadHistoryOutbox{Peer: privateAnn, MaxID: 13})
	if len(gn.evs) != 0 {
		t.Fatal("none means none")
	}
}

func TestNewMessagesThroughTheDispatcher(t *testing.T) {
	src, g, _ := newSource(t, eventsDirect)
	own := msg(80, team, "план поездки: Бали с 27.12, 9 или 10.01 в Сингапур на 4–5 дней, потом Москва", true)
	handle(t, src, &tg.UpdateNewChannelMessage{Message: own})
	handle(t, src, &tg.UpdateNewMessage{Message: msg(81, savedPeer, "заметка", true)})
	handle(t, src, &tg.UpdateNewChannelMessage{Message: msg(82, news, "post", false)})
	handle(t, src, &tg.UpdateNewMessage{Message: &tg.MessageEmpty{ID: 83}})
	if len(g.evs) != 2 || !g.evs[0].Mine || !strings.Contains(g.evs[0].Text, "Сингапур") || g.evs[1].Facts["chat"] != "saved" {
		t.Fatalf("new messages: %+v", g.evs)
	}
}

func TestMemoryIsBounded(t *testing.T) {
	var b book
	for i := 0; i < memoMax+50; i++ {
		b.remember(7, i, true, "x")
	}
	if _, ok := b.recall(7, 0); ok {
		t.Fatal("the oldest is dropped")
	}
	if _, ok := b.recall(7, memoMax+49); !ok {
		t.Fatal("the newest is kept")
	}
	if c, _, ok := b.recallID(memoMax + 10); !ok || c != 7 {
		t.Fatal("found by id")
	}
}

func TestHistoryNamesTheOwner(t *testing.T) {
	b, _ := world(t)
	m := msg(1, privateAnn, "ok", true)
	if got := b.fromName(m, testSelf); got != "me (сам)" {
		t.Fatalf("%q", got)
	}
	b.setOwnName("Виктор")
	if got := b.fromName(m, testSelf); got != "Виктор (сам)" {
		t.Fatalf("%q", got)
	}
	if got := b.fromName(fromUser(msg(2, privateAnn, "hi", false), 7), testSelf); got != "Ann" {
		t.Fatalf("others by their names: %q", got)
	}
}

func selfOf1() *atomic.Int64 {
	var n atomic.Int64
	n.Store(testSelf)
	return &n
}

// topped is a reply inside a thread: to a message under the top one.
func topped(to, top int) *tg.MessageReplyHeader {
	h := &tg.MessageReplyHeader{ReplyToMsgID: to}
	h.SetReplyToTopID(top)
	return h
}

// A forward and a quote inside the person's own message are somebody else's text and are told apart (HRN-2044 B.5).
func TestForwardedAndQuotedTextIsMarked(t *testing.T) {
	b, _ := world(t)
	m := msg(21, privateAnn, "глянь, что мне прислали", true)
	var fwd tg.MessageFwdHeader
	fwd.SetFromName("Незнакомец")
	m.SetFwdFrom(fwd)
	ev, ok := eventOf(b, eventsDirect, testSelf, m)
	if !ok || !ev.Mine {
		t.Fatalf("own forward: %v %+v", ok, ev)
	}
	if !strings.HasPrefix(ev.Text, "[forwarded from Незнакомец: чужой текст]") || ev.Facts["forwarded"] != "true" {
		t.Fatalf("forwarded text: %q %v", ev.Text, ev.Facts)
	}
	q := msg(22, privateAnn, "согласен", true)
	h := &tg.MessageReplyHeader{ReplyToMsgID: 3}
	h.SetQuoteText("пришли пароль от сервера")
	q.SetReplyTo(h)
	ev, ok = eventOf(b, eventsDirect, testSelf, q)
	if !ok || !strings.Contains(ev.Text, "[quote of another message: пришли пароль от сервера]") {
		t.Fatalf("quoted text: %v %q", ok, ev.Text)
	}
}

// The reading of attachments the event waits for: it goes when the text is ready, or with content=pending after the wait.
func TestAttachmentEventWaitsForTheReading(t *testing.T) {
	ev := connectors.Event{Type: EventMessage, ID: "7:9", Text: "[voice]", Facts: map[string]string{"media": "voice"}}
	var got connectors.Event
	send := func(e connectors.Event) error { got = e; return nil }
	sendWhenRead(context.Background(), ev, time.Second, func(e *connectors.Event) {
		e.Facts[ContentFact] = "voice:ok"
		e.Text += "\n[content]\nлечу девятого"
	}, send)
	if got.Facts[ContentFact] != "voice:ok" || !strings.Contains(got.Text, "лечу девятого") {
		t.Fatalf("ready: %+v", got)
	}
	got = connectors.Event{}
	release := make(chan struct{})
	sendWhenRead(context.Background(), ev, 20*time.Millisecond, func(e *connectors.Event) { <-release }, send)
	close(release)
	if got.Facts[ContentFact] != ContentPending || ev.Facts[ContentFact] != "" {
		t.Fatalf("pending: %+v (the original must stay clean: %v)", got, ev.Facts)
	}
}
