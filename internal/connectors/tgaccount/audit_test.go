package tgaccount

// the dialogs of both folders page after page, supergroups addressed by their -100… id, the messages as a
// whole (service ones, topics, links of entities, files), search pages, events of archived chats and topics, waits
// of FLOOD_WAIT, and send — all against a fake Telegram behind gotd's tg.Client.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"github.com/ly-solutions/harnessly/internal/connectors"
)

// fakeTG answers the requests of a tg.Client with handle's answer.
type fakeTG struct {
	handle func(req bin.Encoder) (bin.Encoder, error)
	calls  []bin.Encoder
}

func (f *fakeTG) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	f.calls = append(f.calls, input)
	res, err := f.handle(input)
	if err != nil {
		return err
	}
	var buf bin.Buffer
	if err := res.Encode(&buf); err != nil {
		return err
	}
	return output.Decode(&buf)
}

// fakeChat is one dialog of the fake account.
type fakeChat struct {
	id, hash int64
	title    string
	top      int
	date     int
}

// fakeAccount is an account with main chats and archived ones, its dialogs given in pages of at most 100.
type fakeAccount struct {
	main, archive []fakeChat
	pages         int
	badOffset     string
}

func (a *fakeAccount) dialogs(req *tg.MessagesGetDialogsRequest) (bin.Encoder, error) {
	a.pages++
	list := a.main
	if req.FolderID == folderArchive {
		list = a.archive
	}
	start := 0
	if p, ok := req.OffsetPeer.(*tg.InputPeerChannel); ok {
		start = -1
		for i, c := range list {
			if c.id == p.ChannelID {
				if p.AccessHash != c.hash || req.OffsetID != c.top || req.OffsetDate != c.date {
					a.badOffset = fmt.Sprintf("offset of %d: %+v", c.id, req)
				}
				start = i + 1
			}
		}
		if start < 0 {
			return nil, errors.New("unknown offset peer")
		}
	}
	end := min(start+min(req.Limit, 100), len(list))
	res := &tg.MessagesDialogsSlice{Count: len(list)}
	for _, c := range list[start:end] {
		d := &tg.Dialog{Peer: &tg.PeerChannel{ChannelID: c.id}, TopMessage: c.top, UnreadCount: 1}
		if req.FolderID == folderArchive {
			d.SetFolderID(folderArchive)
		}
		res.Dialogs = append(res.Dialogs, d)
		res.Messages = append(res.Messages, &tg.Message{ID: c.top, Date: c.date, PeerID: &tg.PeerChannel{ChannelID: c.id}})
		res.Chats = append(res.Chats, &tg.Channel{ID: c.id, AccessHash: c.hash, Title: c.title, Megagroup: true, Photo: &tg.ChatPhotoEmpty{}})
	}
	return res, nil
}

// sergeysGroups are the groups that must be seen: two in the main folder, the rest in the archive.
var sergeysGroups = []string{"Project x Акме", "Acme x India", "Acme x Juliet", "Acme x Hotel",
	"Acme x Golf", "Acme x Foxtrot", "Acme x Echo", "Acme x Delta"}

func newFakeAccount() *fakeAccount {
	a := &fakeAccount{}
	date := 1_800_000_000
	for i := range 250 {
		title := fmt.Sprintf("chat %d", i)
		if i < 2 {
			title = sergeysGroups[i]
		}
		a.main = append(a.main, fakeChat{id: int64(i + 1), hash: int64(1000 + i), title: title, top: 10 + i, date: date - i*60})
	}
	for i, title := range sergeysGroups[2:] {
		a.archive = append(a.archive, fakeChat{id: int64(500 + i), hash: int64(5000 + i), title: title, top: 7, date: date - 30 - i*60})
	}
	a.archive = append(a.archive, fakeChat{id: 2071509962, hash: 4242, title: "Excursions team", top: 11130, date: date - 10_000})
	return a
}

// live puts a client of the fake into the connection's running source, so reads and actions go through it.
func live(t *testing.T, in connectors.Instance, f *fakeTG) {
	t.Helper()
	livesMu.Lock()
	lives[in.ID] = tg.NewClient(f)
	livesMu.Unlock()
	t.Cleanup(func() {
		livesMu.Lock()
		delete(lives, in.ID)
		livesMu.Unlock()
	})
}

func TestDialogsPageThroughBothFolders(t *testing.T) {
	in := instance(t, nil, nil)
	acc := newFakeAccount()
	f := &fakeTG{handle: func(req bin.Encoder) (bin.Encoder, error) {
		switch r := req.(type) {
		case *tg.MessagesGetDialogsRequest:
			return acc.dialogs(r)
		case *tg.UsersGetUsersRequest:
			return &tg.UserClassVector{Elems: []tg.UserClass{&tg.User{ID: 1, Self: true}}}, nil
		}
		return nil, fmt.Errorf("unexpected %T", req)
	}}
	live(t, in, f)

	res, err := (accountConn{}).Read(context.Background(), in, "chats", map[string]string{"limit": "500"})
	if err != nil {
		t.Fatal(err)
	}
	if acc.badOffset != "" {
		t.Fatal(acc.badOffset)
	}
	if !strings.HasPrefix(res.Text, "257 chats") {
		t.Fatalf("all 250 main and 7 archived chats: %s", res.Text)
	}
	// Three pages of the main folder, one of the archive.
	if acc.pages != 4 {
		t.Fatalf("pages: %d", acc.pages)
	}
	for _, g := range sergeysGroups {
		if !strings.Contains(res.Data, g) {
			t.Fatalf("%q is not among the chats", g)
		}
	}
	if !strings.Contains(res.Data, "Acme x Delta [group] unread 1, archived") {
		t.Fatalf("an archived chat is marked: %s", res.Data)
	}
	if strings.Contains(res.Data, "Project x Акме [group] unread 1, archived") {
		t.Fatal("a chat of the main folder is not archived")
	}
	// The latest first across both folders: the archived Juliet (30 s older than the newest) comes second.
	rows := strings.Split(res.Data, "\n")
	if !strings.Contains(rows[1], "Juliet") {
		t.Fatalf("order: %s / %s", rows[0], rows[1])
	}

	// A limit cuts the merged list, still the latest first.
	acc.pages = 0
	res, err = (accountConn{}).Read(context.Background(), in, "chats", map[string]string{"limit": "5"})
	if err != nil || !strings.HasPrefix(res.Text, "5 chats") {
		t.Fatalf("limit 5: %v %s", err, res.Text)
	}
}

func TestSupergroupByMarkedID(t *testing.T) {
	in := instance(t, nil, nil)
	acc := newFakeAccount()
	var asked *tg.InputPeerChannel
	f := &fakeTG{handle: func(req bin.Encoder) (bin.Encoder, error) {
		switch r := req.(type) {
		case *tg.MessagesGetDialogsRequest:
			return acc.dialogs(r)
		case *tg.MessagesGetHistoryRequest:
			p, ok := r.Peer.(*tg.InputPeerChannel)
			if !ok {
				return nil, tgerr.New(400, "CHAT_ID_INVALID")
			}
			asked = p
			return &tg.MessagesChannelMessages{Messages: []tg.MessageClass{&tg.Message{ID: 11130, Date: 1_800_000_000,
				PeerID: &tg.PeerChannel{ChannelID: p.ChannelID}, Message: "От меня ок"}}}, nil
		case *tg.UsersGetUsersRequest:
			return &tg.UserClassVector{Elems: []tg.UserClass{&tg.User{ID: 1, Self: true}}}, nil
		}
		return nil, fmt.Errorf("unexpected %T", req)
	}}
	live(t, in, f)

	// The book does not know the supergroup yet: it lies in the archive, which the dialogs now read too.
	res, err := (accountConn{}).Read(context.Background(), in, "messages", map[string]string{"chat": "-1002071509962", "limit": "2"})
	if err != nil {
		t.Fatal(err)
	}
	if asked == nil || asked.ChannelID != 2071509962 || asked.AccessHash != 4242 {
		t.Fatalf("addressed as %+v", asked)
	}
	if !strings.Contains(res.Text, "Excursions team") || !strings.Contains(res.Data, "От меня ок") {
		t.Fatalf("read: %s %s", res.Text, res.Data)
	}
	// By its title too.
	if _, err := (accountConn{}).Read(context.Background(), in, "messages", map[string]string{"chat": "Acme x Echo"}); err != nil {
		t.Fatalf("by title: %v", err)
	}
}

func TestStaleHashIsReadAgain(t *testing.T) {
	in := instance(t, nil, nil)
	acc := newFakeAccount()
	b := bookOf(in)
	// The book keeps an old hash of the supergroup.
	b.learn(nil, []tg.ChatClass{&tg.Channel{ID: 2071509962, AccessHash: 1, Title: "Excursions team", Megagroup: true, Photo: &tg.ChatPhotoEmpty{}}})
	tries := 0
	f := &fakeTG{handle: func(req bin.Encoder) (bin.Encoder, error) {
		switch r := req.(type) {
		case *tg.MessagesGetDialogsRequest:
			return acc.dialogs(r)
		case *tg.MessagesGetHistoryRequest:
			tries++
			if r.Peer.(*tg.InputPeerChannel).AccessHash != 4242 {
				return nil, tgerr.New(400, "CHANNEL_INVALID")
			}
			return &tg.MessagesChannelMessages{}, nil
		case *tg.UsersGetUsersRequest:
			return &tg.UserClassVector{Elems: []tg.UserClass{&tg.User{ID: 1, Self: true}}}, nil
		}
		return nil, fmt.Errorf("unexpected %T", req)
	}}
	live(t, in, f)
	res, err := (accountConn{}).Read(context.Background(), in, "messages", map[string]string{"chat": "-1002071509962"})
	if err != nil || tries != 2 || res.Text != ("No messages.") {
		t.Fatalf("%v, %d tries, %q", err, tries, res.Text)
	}
}

func TestSearchLearnsAndPages(t *testing.T) {
	in := instance(t, nil, nil)
	var global *tg.MessagesSearchGlobalRequest
	f := &fakeTG{handle: func(req bin.Encoder) (bin.Encoder, error) {
		switch r := req.(type) {
		case *tg.MessagesSearchGlobalRequest:
			global = r
			res := &tg.MessagesMessagesSlice{Count: 10,
				Chats: []tg.ChatClass{&tg.Channel{ID: 77, AccessHash: 7777, Title: "Found group", Megagroup: true, Photo: &tg.ChatPhotoEmpty{}}}}
			res.SetNextRate(555)
			res.Messages = []tg.MessageClass{
				&tg.Message{ID: 5, Date: 1_800_000_000, PeerID: &tg.PeerChannel{ChannelID: 77}, Message: "grape"},
				&tg.Message{ID: 4, Date: 1_799_999_000, PeerID: &tg.PeerChannel{ChannelID: 77}, Message: "grape again"},
			}
			return res, nil
		case *tg.UsersGetUsersRequest:
			return &tg.UserClassVector{Elems: []tg.UserClass{&tg.User{ID: 1, Self: true}}}, nil
		}
		return nil, fmt.Errorf("unexpected %T", req)
	}}
	live(t, in, f)
	res, err := (accountConn{}).Read(context.Background(), in, "search", map[string]string{"q": "grape", "limit": "2"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "next=555_-1000000000077_4") {
		t.Fatalf("next page: %s", res.Text)
	}
	// The book learned the group of the results: it is addressed by its id now, and the next page names it.
	if p, ok := bookOf(in).input(-1000000000077); !ok || p.(*tg.InputPeerChannel).AccessHash != 7777 {
		t.Fatalf("learned: %v %v", p, ok)
	}
	if _, err := (accountConn{}).Read(context.Background(), in, "search", map[string]string{"q": "grape", "next": "555_-1000000000077_4"}); err != nil {
		t.Fatal(err)
	}
	if global.OffsetRate != 555 || global.OffsetID != 4 || global.OffsetPeer.(*tg.InputPeerChannel).ChannelID != 77 {
		t.Fatalf("offset: %+v", global)
	}
}

func TestLinesTellEverything(t *testing.T) {
	in := instance(t, nil, nil)
	b := bookOf(in)
	b.learn([]tg.UserClass{&tg.User{ID: 7, AccessHash: 1, FirstName: "Ann"}, &tg.User{ID: 8, AccessHash: 1, FirstName: "Bob"}},
		[]tg.ChatClass{&tg.Channel{ID: 9, AccessHash: 9, Title: "Forum", Megagroup: true, Forum: true, Photo: &tg.ChatPhotoEmpty{}}})
	peer := &tg.PeerChannel{ChannelID: 9}
	from := &tg.PeerUser{UserID: 7}
	text := "line one\nline two\n\nline four"
	doc := &tg.Message{ID: 10, Date: 1_700_000_000, PeerID: peer, Message: text,
		Entities: []tg.MessageEntityClass{&tg.MessageEntityTextURL{Offset: 0, Length: 4, URL: "https://example.com/a"}}}
	doc.SetMedia(&tg.MessageMediaDocument{Document: &tg.Document{Size: 3 << 20,
		Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: "plan.pdf"}}}})
	doc.SetEditDate(1_700_000_100)
	inTopic := &tg.Message{ID: 11, Date: 1_700_000_000, PeerID: peer, Message: "in a topic"}
	inTopic.SetReplyTo(&tg.MessageReplyHeader{ForumTopic: true, ReplyToMsgID: 3})
	answer := &tg.Message{ID: 12, Date: 1_700_000_000, PeerID: peer, Message: "an answer"}
	h := &tg.MessageReplyHeader{ForumTopic: true, ReplyToMsgID: 11}
	h.SetReplyToTopID(3)
	answer.SetReplyTo(h)
	fwd := &tg.Message{ID: 13, Date: 1_700_000_000, PeerID: peer, Message: "fwd"}
	fh := tg.MessageFwdHeader{}
	fh.SetFromID(&tg.PeerUser{UserID: 8})
	fwd.SetFwdFrom(fh)
	svc := &tg.MessageService{ID: 14, Date: 1_700_000_000, PeerID: peer,
		Action: &tg.MessageActionChatAddUser{Users: []int64{8}}}
	svc.SetFromID(from)
	for _, m := range []*tg.Message{doc, inTopic, answer, fwd} {
		m.SetFromID(from)
	}

	got := lines(b, 1, []tg.NotEmptyMessage{doc, inTopic, answer, fwd, svc}, false)
	for _, want := range []string{
		"[-1000000000009:10] 2023-11-14T22:13:20Z Ann (edited 2023-11-14T22:15:00Z) [file plan.pdf, 3.0 MB]: line one\n    line two\n    \n    line four\n    links: https://example.com/a\n",
		"[-1000000000009:11] 2023-11-14T22:13:20Z Ann (topic 3): in a topic\n",
		"[-1000000000009:12] 2023-11-14T22:13:20Z Ann (topic 3) (reply to 11): an answer\n",
		"(forwarded from Bob): fwd\n",
		"[-1000000000009:14] 2023-11-14T22:13:20Z Ann [service]: added Bob\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("lines lack %q:\n%s", want, got)
		}
	}
}

func TestEventsOfArchiveAndTopics(t *testing.T) {
	in := instance(t, nil, nil)
	b := bookOf(in)
	b.learn([]tg.UserClass{&tg.User{ID: 7, AccessHash: 1, FirstName: "Ann"}},
		[]tg.ChatClass{&tg.Channel{ID: 9, AccessHash: 9, Title: "Acme x Delta", Megagroup: true, Forum: true, Photo: &tg.ChatPhotoEmpty{}}})
	b.setArchived(-1000000000009, true)
	m := &tg.Message{ID: 12, Date: 1_700_000_000, PeerID: &tg.PeerChannel{ChannelID: 9}}
	m.SetFromID(&tg.PeerUser{UserID: 7})
	h := &tg.MessageReplyHeader{ForumTopic: true, ReplyToMsgID: 11}
	h.SetReplyToTopID(3)
	m.SetReplyTo(h)
	m.SetMedia(&tg.MessageMediaPhoto{}) // a photo without a caption is an event too
	ev, ok := eventOf(b, eventsAll, 1, m)
	if !ok {
		t.Fatal("a message of an archived group is an event")
	}
	if ev.Facts["archived"] != "true" || ev.Facts["topic"] != "3" || ev.Facts["reply"] != "true" || ev.Facts["media"] != "photo" {
		t.Fatalf("facts: %v", ev.Facts)
	}
	if ev.Thread != "tg:-1000000000009:3" || ev.URL != "https://t.me/c/9/12" || ev.Actor != "Ann" || ev.Title != "Acme x Delta" {
		t.Fatalf("event: %+v", ev)
	}
	// The dialogs moving it out of the archive take the mark off; a learned entity keeps the folder's word.
	b.learn(nil, []tg.ChatClass{&tg.Channel{ID: 9, AccessHash: 9, Title: "Acme x Delta", Megagroup: true, Photo: &tg.ChatPhotoEmpty{}}})
	if p, _ := b.get(-1000000000009); !p.Archived {
		t.Fatal("learning the entity again keeps the archive mark")
	}
	b.setArchived(-1000000000009, false)
	if ev, _ := eventOf(b, eventsAll, 1, m); ev.Facts["archived"] != "" {
		t.Fatal("unarchived")
	}
}

func TestFloodWaitIsSatOutOnce(t *testing.T) {
	defer func(d time.Duration) { floodWaitMax = d }(floodWaitMax)
	floodWaitMax = 30 * time.Second
	n := 0
	err := afterFlood(context.Background(), func() error {
		n++
		if n == 1 {
			return tgerr.New(420, "FLOOD_WAIT_0")
		}
		return nil
	})
	if err != nil || n != 2 {
		t.Fatalf("%v after %d", err, n)
	}
	n = 0
	err = afterFlood(context.Background(), func() error { n++; return tgerr.New(420, "FLOOD_WAIT_300") })
	if err == nil || n != 1 {
		t.Fatalf("a long wait is said, not sat out: %v after %d", err, n)
	}
}

func TestSendReachesTheChatAsked(t *testing.T) {
	in := instance(t, nil, nil)
	b := bookOf(in)
	b.learn(nil, []tg.ChatClass{&tg.Channel{ID: 9, AccessHash: 99, Title: "Team", Megagroup: true, Photo: &tg.ChatPhotoEmpty{}}})
	var sent *tg.MessagesSendMessageRequest
	f := &fakeTG{handle: func(req bin.Encoder) (bin.Encoder, error) {
		if r, ok := req.(*tg.MessagesSendMessageRequest); ok {
			sent = r
			return &tg.UpdateShortSentMessage{ID: 321}, nil
		}
		return nil, fmt.Errorf("unexpected %T", req)
	}}
	live(t, in, f)
	res, err := (accountConn{}).Act(context.Background(), in, "send", map[string]string{"chat": "-1000000000009",
		"text": "**hi** [site](https://example.com)", "reply": "5"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "Sent to Team, message 321" {
		t.Fatalf("result: %q", res.Text)
	}
	p, _ := sent.Peer.(*tg.InputPeerChannel)
	if p == nil || p.ChannelID != 9 || p.AccessHash != 99 || sent.Message != "hi site" || len(sent.Entities) != 2 {
		t.Fatalf("sent: %+v", sent)
	}
	if r, _ := sent.ReplyTo.(*tg.InputReplyToMessage); r == nil || r.ReplyToMsgID != 5 {
		t.Fatalf("reply: %+v", sent.ReplyTo)
	}
	// Too long is refused before anything is sent.
	sent = nil
	if _, err := (accountConn{}).Act(context.Background(), in, "send", map[string]string{"chat": "-1000000000009",
		"text": strings.Repeat("a", textMax+1)}); err == nil || sent != nil {
		t.Fatalf("too long: %v %v", err, sent)
	}
	// send waits for the person's yes: it is not a Direct action, and its chat is whom it reaches.
	for _, a := range (accountConn{}).Spec().Actions {
		if a.Name == "send" && (a.Direct || len(a.Recipients) != 1 || a.Recipients[0] != "chat") {
			t.Fatalf("send: %+v", a)
		}
	}
}
