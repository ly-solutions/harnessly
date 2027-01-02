package tgaccount

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gotd/td/telegram/message/entity"
	"github.com/gotd/td/telegram/message/html"
	"github.com/gotd/td/telegram/updates"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/notifybots"
)

func newManager(d tg.UpdateDispatcher, path string) *updates.Manager {
	st := updates.NewFileStorage(path)
	return updates.New(updates.Config{Handler: d, Storage: st, AccessHasher: st})
}

func managerAuth() updates.AuthOptions { return updates.AuthOptions{} }

// ---- reads -------------------------------------------------------------------------------------------------------

func limitOf(args map[string]string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(args["limit"])); err == nil && n > 0 {
		return min(n, limitMax)
	}
	return def
}

func (accountConn) Read(ctx context.Context, in connectors.Instance, tool string, args map[string]string) (connectors.Result, error) {
	switch tool {
	case "folders":
		return folderOperation(ctx, in, args, false)
	case "chats", "messages", "message", "messages-by-id", "search", "me":
	default:
		if !extraReads[tool] {
			return connectors.Result{}, connectors.ErrUnknownTool
		}
	}
	if out, ok, err := evalStand(in, tool, args); ok {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	b := bookOf(in)
	var out connectors.Result
	err := withAPI(ctx, in, func(ctx context.Context, api *tg.Client) error {
		return afterFlood(ctx, func() error { return readOne(ctx, in, api, b, tool, args, &out) })
	})
	return out, err
}

// floodWaitMax is the longest FLOOD_WAIT a read sits out before trying once more; a longer one is said.
var floodWaitMax = 30 * time.Second

// afterFlood runs a read and, when Telegram asks to wait a little (FLOOD_WAIT up to floodWaitMax), waits and runs it
// once more. Only reads: an action is never repeated by itself.
func afterFlood(ctx context.Context, f func() error) error {
	err := f()
	d, ok := tgerr.AsFloodWait(err)
	if !ok || d > floodWaitMax {
		return err
	}
	if !sleep(ctx, d+time.Second) {
		return err
	}
	return f()
}

func readOne(ctx context.Context, in connectors.Instance, api *tg.Client, b *book, tool string, args map[string]string, out *connectors.Result) error {
	if extraReads[tool] {
		return readExtra(ctx, in, api, b, tool, args, out)
	}
	var err error
	switch tool {
	case "chats":
		n := 30
		if v, err := strconv.Atoi(strings.TrimSpace(args["limit"])); err == nil && v > 0 {
			n = min(v, chatsMax)
		}
		*out, err = readChats(ctx, api, b, n, args["unread"] == "true")
	case "messages":
		*out, err = readMessages(ctx, api, b, args)
	case "messages-by-id":
		*out, err = readMessageSet(ctx, api, b, args)
	case "message":
		*out, err = readMessage(ctx, api, b, args)
	case "search":
		*out, err = readSearch(ctx, api, b, args)
	case "me":
		*out, err = readMe(ctx, api)
	}
	return err
}

type dialog struct {
	ID       int64
	Unread   int
	Mentions int
	Pinned   bool
	Muted    bool
	Archived bool
	Last     time.Time
}

// dialogsAPI is what reading the dialogs needs of Telegram (*tg.Client has it; a test fakes it).
type dialogsAPI interface {
	MessagesGetDialogs(ctx context.Context, request *tg.MessagesGetDialogsRequest) (tg.MessagesDialogsClass, error)
}

const (
	// dialogPage is how many dialogs one call asks for (Telegram gives at most 100).
	dialogPage = 100
	// dialogPagesMax bounds one folder's reading.
	dialogPagesMax = 100
	// chatsMax is the most the chats read gives; dialogsAll is how far an unknown id is looked for.
	chatsMax      = 1000
	dialogsAll    = 10000
	folderMain    = 0
	folderArchive = 1
)

// dialogs reads the account's chats of both folders, the main one and the archive, page after page, the
// latest first, at most max, and teaches the book their peers and which are archived.
func dialogs(ctx context.Context, api dialogsAPI, b *book, max int) ([]dialog, error) {
	var out []dialog
	for _, folder := range []int{folderMain, folderArchive} {
		ds, err := folderDialogs(ctx, api, b, folder, max)
		if err != nil {
			return nil, err
		}
		out = append(out, ds...)
	}
	b.save()
	sort.SliceStable(out, func(i, j int) bool { return out[i].Last.After(out[j].Last) })
	if len(out) > max {
		out = out[:max]
	}
	return out, nil
}

// folderDialogs is one folder's dialogs, by offset_date, offset_id and offset_peer of the last one of a page.
func folderDialogs(ctx context.Context, api dialogsAPI, b *book, folder, max int) ([]dialog, error) {
	var out []dialog
	seen := map[int64]bool{}
	req := &tg.MessagesGetDialogsRequest{OffsetPeer: &tg.InputPeerEmpty{}, Limit: dialogPage}
	if folder != folderMain {
		req.SetFolderID(folder)
	}
	for page := 0; page < dialogPagesMax && len(out) < max; page++ {
		res, err := api.MessagesGetDialogs(ctx, req)
		if err != nil {
			return nil, err
		}
		box, ok := res.AsModified()
		if !ok {
			break
		}
		b.learn(box.GetUsers(), box.GetChats())
		type key struct {
			peer int64
			id   int
		}
		dates := map[key]int{}
		for _, m := range box.GetMessages() {
			switch m := m.(type) {
			case *tg.Message:
				dates[key{markedPeer(m.PeerID), m.ID}] = m.Date
			case *tg.MessageService:
				dates[key{markedPeer(m.PeerID), m.ID}] = m.Date
			}
		}
		got := box.GetDialogs()
		var last *tg.Dialog
		fresh := 0
		for _, d := range got {
			d, ok := d.(*tg.Dialog)
			if !ok {
				continue
			}
			last = d
			id := markedPeer(d.Peer)
			if seen[id] {
				continue
			}
			seen[id], fresh = true, fresh+1
			muted := false
			if until, ok := d.NotifySettings.GetMuteUntil(); ok && int64(until) > time.Now().Unix() {
				muted = true
			}
			archived := folder == folderArchive || d.FolderID == folderArchive
			b.setArchived(id, archived)
			b.setKept(id, muted, d.UnreadCount)
			dl := dialog{ID: id, Unread: d.UnreadCount, Mentions: d.UnreadMentionsCount, Pinned: d.Pinned,
				Muted: muted, Archived: archived}
			if at := dates[key{id, d.TopMessage}]; at > 0 {
				dl.Last = time.Unix(int64(at), 0).UTC()
			}
			out = append(out, dl)
		}
		slice, more := res.(*tg.MessagesDialogsSlice)
		if !more || last == nil || fresh == 0 || len(got) < dialogPage || (slice.Count > 0 && len(seen) >= slice.Count) {
			break
		}
		peer, ok := b.input(markedPeer(last.Peer))
		if !ok {
			break
		}
		req.OffsetID = last.TopMessage
		req.OffsetDate = dates[key{markedPeer(last.Peer), last.TopMessage}]
		req.OffsetPeer = peer
	}
	if len(out) > max {
		out = out[:max]
	}
	return out, nil
}

func readChats(ctx context.Context, api *tg.Client, b *book, limit int, unread bool) (connectors.Result, error) {
	// The unread ones are looked for among all the chats, not only among the latest.
	want := limit
	if unread {
		want = chatsMax
	}
	ds, err := dialogs(ctx, api, b, want)
	if err != nil {
		return connectors.Result{}, err
	}
	var sb strings.Builder
	n := 0
	var peers []map[string]any
	for _, d := range ds {
		if unread && d.Unread == 0 {
			continue
		}
		if n >= limit {
			break
		}
		n++
		p, _ := b.get(d.ID)
		kind := p.Kind
		switch {
		case p.Kind == kindChannel && p.Group:
			kind = "group"
		case p.Kind == kindChat:
			kind = "group"
		case p.Bot:
			kind = "bot"
		}
		name := b.name(d.ID)
		peers = append(peers, map[string]any{"id": strconv.FormatInt(d.ID, 10), "name": p.Title, "kind": kind, "username": p.Username})
		fmt.Fprintf(&sb, "%d %s [%s] unread %d", d.ID, name, kind, d.Unread)
		if d.Mentions > 0 {
			fmt.Fprintf(&sb, ", mentions %d", d.Mentions)
		}
		if d.Muted {
			sb.WriteString(", muted")
		}
		if d.Pinned {
			sb.WriteString(", pinned")
		}
		if d.Archived {
			sb.WriteString(", archived")
		}
		if !d.Last.IsZero() {
			sb.WriteString(", last " + d.Last.Format(time.RFC3339))
		}
		sb.WriteString("\n")
	}
	if n == 0 {
		return connectors.Result{Text: "No chats."}, nil
	}
	return connectors.Result{Text: fmt.Sprintf("%d chats (id, title, kind, counts), the archived ones too, the latest first; secret chats are not read", n),
		Data: sb.String(), From: "telegram: chat titles", Structured: map[string]any{"chats": peers}}, nil
}

// history reads a peer's messages older than before (0: the latest).
func history(ctx context.Context, api *tg.Client, b *book, peer tg.InputPeerClass, before, limit int) ([]tg.NotEmptyMessage, error) {
	res, err := api.MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{Peer: peer, OffsetID: before, Limit: limit})
	if err != nil {
		return nil, err
	}
	return messagesOf(b, res), nil
}

// historyOf is history that, when Telegram refuses the peer as the book addresses it, reads the dialogs again and
// tries once more.
func historyOf(ctx context.Context, api *tg.Client, b *book, peer tg.InputPeerClass, id int64, before, limit int) ([]tg.NotEmptyMessage, error) {
	ms, err := history(ctx, api, b, peer, before, limit)
	if !stalePeer(err) || id == 0 {
		return ms, err
	}
	again, ok := refresh(ctx, api, b, id)
	if !ok {
		return nil, err
	}
	return history(ctx, api, b, again, before, limit)
}

// messagesOf is the messages of an answer, the service ones (joins, pins, titles) too, and teaches the book their
// peers.
func messagesOf(b *book, res tg.MessagesMessagesClass) []tg.NotEmptyMessage {
	box, ok := res.AsModified()
	if !ok {
		return nil
	}
	b.learn(box.GetUsers(), box.GetChats())
	var out []tg.NotEmptyMessage
	for _, m := range box.GetMessages() {
		if m, ok := m.AsNotEmpty(); ok {
			out = append(out, m)
		}
	}
	return out
}

func readMessages(ctx context.Context, api *tg.Client, b *book, args map[string]string) (connectors.Result, error) {
	peer, id, err := resolve(ctx, api, b, args["chat"])
	if err != nil {
		return connectors.Result{}, err
	}
	before, err := searchOffset(args)
	if err != nil {
		return connectors.Result{}, err
	}
	ms, err := historyOf(ctx, api, b, peer, id, before, limitOf(args, 20))
	if err != nil {
		return connectors.Result{}, err
	}
	if len(ms) == 0 {
		return connectors.Result{Text: "No messages."}, nil
	}
	slices.Reverse(ms)
	b.ensure(ctx, api, ms)
	self := selfOf(ctx, api)
	where := chatName(b, id)
	return connectors.Result{Text: fmt.Sprintf("%d messages of %s, the oldest first (they stay unread)", len(ms), where),
		Data: lines(b, self, ms, false), From: "telegram: " + where}, nil
}

// An inbox watermark is evidence about this account, not the recipient's outbox receipt.
// A missing, manually unread, or topic-specific dialog is deliberately unknown.
func inboxCovered(m *tg.Message, dialog *tg.Dialog) bool {
	if m == nil || dialog == nil || m.Out || m.ID <= 0 || dialog.UnreadMark || m.PeerID == nil || dialog.Peer == nil || markedPeer(m.PeerID) != markedPeer(dialog.Peer) {
		return false
	}
	if h, ok := m.ReplyTo.(*tg.MessageReplyHeader); ok && h.ForumTopic {
		return false
	}
	return dialog.ReadInboxMaxID >= m.ID
}

func readMessage(ctx context.Context, api *tg.Client, b *book, args map[string]string) (connectors.Result, error) {
	msgID, err := strconv.Atoi(strings.TrimSpace(args["id"]))
	if err != nil || msgID <= 0 {
		return connectors.Result{}, connectors.Sayf("id: the message's number")
	}
	peer, id, err := resolve(ctx, api, b, args["chat"])
	if err != nil {
		return connectors.Result{}, err
	}
	ms, err := historyOf(ctx, api, b, peer, id, msgID+1, 1)
	if err != nil {
		return connectors.Result{}, err
	}
	if len(ms) == 0 || ms[0].GetID() != msgID {
		return connectors.Result{}, connectors.ErrNotFound
	}
	b.ensure(ctx, api, ms)
	where := chatName(b, id)
	result := connectors.Result{Text: "1 message of " + where, Data: lines(b, selfOf(ctx, api), ms, false),
		From: "telegram: " + where}
	if m, ok := ms[0].(*tg.Message); ok {
		result.Structured = map[string]any{"text": m.Message, "hasMedia": attachment(m) != ""}
		if !m.Out {
			probe, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
			dialogs, probeErr := api.MessagesGetPeerDialogs(probe, []tg.InputDialogPeerClass{&tg.InputDialogPeer{Peer: peer}})
			cancel()
			if probeErr == nil && dialogs != nil {
				for _, item := range dialogs.Dialogs {
					if d, ok := item.(*tg.Dialog); ok && inboxCovered(m, d) {
						result.Text += "; the account's inbox read cursor covers this message (not proof the request was answered)"
						result.Structured["inboxRead"] = true
						break
					}
				}
			}
		}
	}
	return result, nil
}

// Do not silently repeat page one when the worker mixes the two Telegram cursors.
func searchOffset(args map[string]string) (int, error) {
	chat := strings.TrimSpace(args["chat"]) != ""
	if chat && strings.TrimSpace(args["next"]) != "" {
		return 0, connectors.Sayf("next: global search only; for one chat use before=<message id>")
	}
	raw := strings.TrimSpace(args["before"])
	if raw == "" {
		return 0, nil
	}
	if !chat {
		return 0, connectors.Sayf("before: requires chat; for global search use next from the previous page")
	}
	id, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || id <= 0 {
		return 0, connectors.Sayf("before: expected a positive message id")
	}
	return int(id), nil
}

// Keep the peer and message IDs separate from untrusted message text.
func searchRows(ms []tg.NotEmptyMessage) map[string]any {
	rows := make([]map[string]any, 0, len(ms))
	for _, nm := range ms {
		if m, ok := nm.(*tg.Message); ok {
			rows = append(rows, map[string]any{"chat": strconv.FormatInt(markedPeer(m.PeerID), 10), "id": m.ID, "at": int64(m.Date) * 1000, "text": clip(m.Message, 800), "out": m.Out})
		}
	}
	return map[string]any{"messages": rows}
}

func readSearch(ctx context.Context, api *tg.Client, b *book, args map[string]string) (connectors.Result, error) {
	q := strings.TrimSpace(args["q"])
	if q == "" {
		return connectors.Result{}, connectors.Sayf("q: required")
	}
	limit := limitOf(args, 20)
	before, err := searchOffset(args)
	if err != nil {
		return connectors.Result{}, err
	}
	var res tg.MessagesMessagesClass
	where := "all chats"
	if strings.TrimSpace(args["chat"]) != "" {
		var peer tg.InputPeerClass
		var id int64
		peer, id, err = resolve(ctx, api, b, args["chat"])
		if err != nil {
			return connectors.Result{}, err
		}
		where = chatName(b, id)
		req := &tg.MessagesSearchRequest{Peer: peer, Q: q, Filter: &tg.InputMessagesFilterEmpty{}, OffsetID: before, Limit: limit}
		res, err = api.MessagesSearch(ctx, req)
		if id != 0 && stalePeer(err) {
			if again, ok := refresh(ctx, api, b, id); ok {
				req.Peer = again
				res, err = api.MessagesSearch(ctx, req)
			}
		}
	} else {
		req := &tg.MessagesSearchGlobalRequest{Q: q, Filter: &tg.InputMessagesFilterEmpty{}, OffsetPeer: &tg.InputPeerEmpty{}, Limit: limit}
		if next := strings.TrimSpace(args["next"]); next != "" {
			if err := b.offsetOf(next, req); err != nil {
				return connectors.Result{}, err
			}
		}
		res, err = api.MessagesSearchGlobal(ctx, req)
	}
	if err != nil {
		return connectors.Result{}, err
	}
	ms := messagesOf(b, res)
	if len(ms) == 0 {
		return connectors.Result{Text: "Nothing found in " + where + ".", Structured: searchRows(nil)}, nil
	}
	b.ensure(ctx, api, ms)
	text := fmt.Sprintf("%d messages found in %s, the latest first", len(ms), where)
	if len(ms) >= limit {
		last := ms[len(ms)-1]
		if where == "all chats" {
			if s, ok := res.(*tg.MessagesMessagesSlice); ok {
				if rate, ok := s.GetNextRate(); ok {
					text += fmt.Sprintf("; more with next=%d_%d_%d", rate, markedPeer(last.GetPeerID()), last.GetID())
				}
			}
		} else {
			text += fmt.Sprintf("; more with before=%d", last.GetID())
		}
	}
	return connectors.Result{Text: text, Data: lines(b, selfOf(ctx, api), ms, where == "all chats"),
		Structured: searchRows(ms), From: "telegram: search in " + where}, nil
}

// offsetOf puts the next page of a global search ("rate_chat_message", as the last page said) into the request.
func (b *book) offsetOf(next string, req *tg.MessagesSearchGlobalRequest) error {
	parts := strings.Split(next, "_")
	if len(parts) != 3 {
		return connectors.Sayf("next: as the last search said, rate_chat_message")
	}
	rate, err1 := strconv.Atoi(parts[0])
	chat, err2 := strconv.ParseInt(parts[1], 10, 64)
	msg, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return connectors.Sayf("next: as the last search said, rate_chat_message")
	}
	peer, ok := b.input(chat)
	if !ok {
		return connectors.Sayf("next: the chat %d is not known, search again from the start", chat)
	}
	req.OffsetRate, req.OffsetPeer, req.OffsetID = rate, peer, msg
	return nil
}

func readMe(ctx context.Context, api *tg.Client) (connectors.Result, error) {
	users, err := api.UsersGetUsers(ctx, []tg.InputUserClass{&tg.InputUserSelf{}})
	if err != nil {
		return connectors.Result{}, err
	}
	for _, u := range users {
		if u, ok := u.(*tg.User); ok {
			return connectors.Result{Text: fmt.Sprintf("Signed in as %s, id %d", userName(u), u.ID)}, nil
		}
	}
	return connectors.Result{}, connectors.ErrNotFound
}

func selfOf(ctx context.Context, api *tg.Client) int64 {
	users, err := api.UsersGetUsers(ctx, []tg.InputUserClass{&tg.InputUserSelf{}})
	if err != nil || len(users) == 0 {
		return 0
	}
	if u, ok := users[0].(*tg.User); ok {
		return u.ID
	}
	return 0
}

func chatName(b *book, id int64) string {
	if id == 0 {
		return "Saved Messages"
	}
	return b.name(id)
}

// lines writes messages one per line: [chat:id] time sender (reply to n) [media]: text.
func lines(b *book, self int64, ms []tg.NotEmptyMessage, withChat bool) string {
	var sb strings.Builder
	for _, nm := range ms {
		chat := markedPeer(nm.GetPeerID())
		fmt.Fprintf(&sb, "[%d:%d] %s %s", chat, nm.GetID(), time.Unix(int64(nm.GetDate()), 0).UTC().Format(time.RFC3339),
			b.fromName(nm, self))
		if withChat {
			sb.WriteString(" in " + b.name(chat))
		}
		m, ok := nm.(*tg.Message)
		if !ok {
			if svc, ok := nm.(*tg.MessageService); ok {
				sb.WriteString(" [service]: " + actionText(b, svc.Action) + "\n")
			}
			continue
		}
		if topic, reply := replyOf(m); topic != 0 || reply != 0 {
			if topic != 0 {
				fmt.Fprintf(&sb, " (topic %d)", topic)
			}
			if reply != 0 {
				fmt.Fprintf(&sb, " (reply to %d", reply)
				if h, ok := m.ReplyTo.(*tg.MessageReplyHeader); ok {
					if p, ok := h.GetReplyToPeerID(); ok && markedPeer(p) != chat {
						sb.WriteString(" in " + clip(b.name(markedPeer(p)), 80))
					}
				}
				sb.WriteString(")")
			}
		}
		if f, ok := m.GetFwdFrom(); ok {
			from := f.FromName
			if p, ok := f.GetFromID(); ok {
				from = b.name(markedPeer(p))
			}
			if from == "" {
				from = "someone"
			}
			sb.WriteString(" (forwarded from " + clip(oneLine(from), 80) + ")")
		}
		if at, ok := m.GetEditDate(); ok && at > 0 {
			sb.WriteString(" (edited " + time.Unix(int64(at), 0).UTC().Format(time.RFC3339) + ")")
		}
		if k := attachment(m); k != "" {
			sb.WriteString(" [" + k + "]")
		}
		// The whole text, every line of it; a caption of a photo or a file is the message's text too.
		text := m.Message
		if md, ok := m.Media.(*tg.MessageMediaPoll); ok {
			if text != "" {
				text += "\n"
			}
			text += pollText(md)
		}
		sb.WriteString(": " + strings.ReplaceAll(text, "\n", "\n    "))
		if links := linksOf(m); len(links) > 0 {
			sb.WriteString("\n    links: " + strings.Join(links, " "))
		}
		// What the attachment and the link say: read on the machine, kept in the owner's cache.
		sb.WriteString(b.contentLines(chat, m.ID, m))
		sb.WriteString("\n")
	}
	return sb.String()
}

// fromName names who wrote a message of any kind.
func (b *book) fromName(m tg.NotEmptyMessage, self int64) string {
	switch m := m.(type) {
	case *tg.Message:
		if name := b.senderName(m, self); name != "me" {
			return name
		}
		return b.ownLabel()
	case *tg.MessageService:
		if m.Out {
			return b.ownLabel()
		}
		from, ok := m.GetFromID()
		if !ok {
			from = m.PeerID
		}
		if id := markedPeer(from); id == self {
			return b.ownLabel()
		} else {
			return clip(b.name(id), 80)
		}
	}
	return ""
}

// replyOf is the forum topic a message is in and the message it answers (0 when none). In a forum a message of a
// topic carries the topic's first message as its reply, which is not an answer to it.
func replyOf(m *tg.Message) (topic, reply int) {
	h, ok := m.ReplyTo.(*tg.MessageReplyHeader)
	if !ok {
		return 0, 0
	}
	if !h.ForumTopic {
		return 0, h.ReplyToMsgID
	}
	if top, ok := h.GetReplyToTopID(); ok && top != 0 {
		return top, h.ReplyToMsgID
	}
	return h.ReplyToMsgID, 0
}

// linksOf is the links a message's entities hold that its text does not show: a word linked to an address, a person
// named by a mention without @username.
func linksOf(m *tg.Message) []string {
	var out []string
	seen := map[string]bool{}
	for _, e := range m.Entities {
		var link string
		switch e := e.(type) {
		case *tg.MessageEntityTextURL:
			link = e.URL
		case *tg.MessageEntityMentionName:
			link = "tg://user?id=" + strconv.FormatInt(e.UserID, 10)
		}
		if link != "" && !seen[link] && len(out) < 20 {
			seen[link] = true
			out = append(out, clip(link, 300))
		}
	}
	return out
}

// attachment names what a message carries besides its text: the kind, a file's name and size.
func attachment(m *tg.Message) string {
	k := mediaKind(m)
	md, ok := m.Media.(*tg.MessageMediaDocument)
	if !ok || k == "" {
		return k
	}
	doc, ok := md.Document.(*tg.Document)
	if !ok {
		return k
	}
	name := ""
	for _, a := range doc.Attributes {
		if a, ok := a.(*tg.DocumentAttributeFilename); ok {
			name = clip(a.FileName, 60)
		}
	}
	if name != "" && !strings.HasPrefix(k, "file ") {
		k += " " + name
	}
	if doc.Size > 0 {
		k += ", " + sizeOf(doc.Size)
	}
	return k
}

func sizeOf(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// actionText says what a service message tells: who joined, left, what was pinned or renamed.
func actionText(b *book, a tg.MessageActionClass) string {
	users := func(ids []int64) string {
		var names []string
		for _, id := range ids {
			names = append(names, b.name(markUser(id)))
		}
		return strings.Join(names, ", ")
	}
	switch a := a.(type) {
	case *tg.MessageActionChatAddUser:
		return "added " + users(a.Users)
	case *tg.MessageActionChatDeleteUser:
		return "removed " + users([]int64{a.UserID})
	case *tg.MessageActionChatJoinedByLink, *tg.MessageActionChatJoinedByRequest:
		return "joined by a link"
	case *tg.MessageActionChatEditTitle:
		return "renamed the chat to «" + oneLine(a.Title) + "»"
	case *tg.MessageActionChatEditPhoto:
		return "changed the chat's photo"
	case *tg.MessageActionPinMessage:
		return "pinned a message"
	case *tg.MessageActionChatCreate:
		return "created the group «" + oneLine(a.Title) + "»"
	case *tg.MessageActionChannelCreate:
		return "created «" + oneLine(a.Title) + "»"
	case *tg.MessageActionChatMigrateTo:
		return "moved the group to the supergroup " + strconv.FormatInt(markChannel(a.ChannelID), 10)
	case *tg.MessageActionChannelMigrateFrom:
		return "the group " + strconv.FormatInt(markChat(a.ChatID), 10) + " became this supergroup"
	case *tg.MessageActionTopicCreate:
		return "created the topic «" + oneLine(a.Title) + "»"
	case *tg.MessageActionTopicEdit:
		return "edited a topic"
	case *tg.MessageActionPhoneCall:
		return "a call"
	case *tg.MessageActionGroupCall:
		return "a group call"
	case *tg.MessageActionHistoryClear:
		return "cleared the history"
	}
	return strings.TrimPrefix(a.TypeName(), "messageAction")
}

// mediaKind names what a message carries besides its text.
func mediaKind(m *tg.Message) string {
	media, ok := m.GetMedia()
	if !ok {
		return ""
	}
	switch md := media.(type) {
	case *tg.MessageMediaPhoto:
		return "photo"
	case *tg.MessageMediaDocument:
		doc, ok := md.Document.(*tg.Document)
		if !ok {
			return "file"
		}
		for _, a := range doc.Attributes {
			switch a := a.(type) {
			case *tg.DocumentAttributeAudio:
				if a.Voice {
					return "voice"
				}
				return "audio"
			case *tg.DocumentAttributeVideo:
				if a.RoundMessage {
					return "video message"
				}
				return "video"
			case *tg.DocumentAttributeSticker:
				return "sticker"
			case *tg.DocumentAttributeAnimated:
				return "gif"
			}
		}
		for _, a := range doc.Attributes {
			if a, ok := a.(*tg.DocumentAttributeFilename); ok {
				return "file " + clip(a.FileName, 60)
			}
		}
		return "file"
	case *tg.MessageMediaGeo, *tg.MessageMediaGeoLive, *tg.MessageMediaVenue:
		return "location"
	case *tg.MessageMediaContact:
		return "contact"
	case *tg.MessageMediaPoll:
		return "poll"
	case *tg.MessageMediaWebPage, *tg.MessageMediaEmpty:
		return ""
	}
	return "media"
}

// ---- actions -----------------------------------------------------------------------------------------------------

func (accountConn) Act(ctx context.Context, in connectors.Instance, action string, args map[string]string) (connectors.Result, error) {
	switch action {
	case "send", "note":
	case "poll":
		return actPoll(ctx, in, args)
	case "delete":
		return actDelete(ctx, in, args)
	default:
		if f, ok := actions[action]; ok {
			return f(ctx, in, args)
		}
		return connectors.Result{}, connectors.ErrUnknownTool
	}
	file, err := mediaOf(args["file"], args["as"])
	if err != nil {
		return connectors.Result{}, err
	}
	if file == nil && strings.TrimSpace(args["as"]) != "" {
		return connectors.Result{}, connectors.Sayf("as: only with file")
	}
	text := strings.TrimSpace(args["text"])
	if text == "" && file == nil {
		return connectors.Result{}, connectors.Sayf("text: required (or a file to send)")
	}
	var entities []tg.MessageEntityClass
	if text != "" {
		if text, entities, err = styled(text, args["format"]); err != nil {
			return connectors.Result{}, err
		}
	}
	switch n := utf8.RuneCountInString(text); {
	case file != nil && n > captionMax:
		return connectors.Result{}, connectors.Sayf("text: at most %d characters in the caption of a file; send the rest as a message of its own", captionMax)
	case n > textMax:
		return connectors.Result{}, connectors.Sayf("text: at most %d characters in one message", textMax)
	}
	if action == "note" {
		if err := countNote(in); err != nil {
			return connectors.Result{}, err
		}
	}
	reply := 0
	if s := strings.TrimSpace(args["reply"]); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n <= 0 {
			return connectors.Result{}, connectors.Sayf("reply: the number of the message to answer")
		}
		reply = n
	}
	at, err := parseAt(args["at"], time.Now())
	if err != nil {
		return connectors.Result{}, err
	}
	if at > 0 && action == "note" {
		return connectors.Result{}, connectors.Sayf("at: only send is scheduled")
	}
	timeout := time.Minute
	if file != nil {
		timeout = mediaTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	b := bookOf(in)
	var out connectors.Result
	err = withAPI(ctx, in, func(ctx context.Context, api *tg.Client) error {
		var peer tg.InputPeerClass = &tg.InputPeerSelf{}
		var id int64
		if action == "send" {
			var err error
			if peer, id, err = resolve(ctx, api, b, args["chat"]); err != nil {
				return err
			}
		}
		var res tg.UpdatesClass
		var err error
		if file != nil {
			res, err = sendMedia(ctx, api, peer, file, text, entities, reply, at)
		} else {
			req := &tg.MessagesSendMessageRequest{Peer: peer, Message: text, RandomID: randomID(), NoWebpage: false}
			if len(entities) > 0 {
				req.SetEntities(entities)
			}
			if reply > 0 {
				req.SetReplyTo(&tg.InputReplyToMessage{ReplyToMsgID: reply})
			}
			if at > 0 {
				req.SetScheduleDate(at)
			}
			res, err = api.MessagesSendMessage(ctx, req)
		}
		if err != nil {
			return err
		}
		where := chatName(b, id)
		what := "Sent"
		if at > 0 {
			what = "Scheduled for " + timeOf(at)
		}
		if file != nil {
			what = "Sent the file " + file.name
			if file.photo {
				what = "Sent the photo " + file.name
			} else if file.video {
				what = "Sent the video " + file.name
			}
		}
		out = connectors.Result{Text: what + " to " + where}
		if n := sentID(res); n != 0 {
			b.markSent(id, n)
			out.Text = fmt.Sprintf("%s to %s, message %d", what, where, n)
		}
		return nil
	})
	return out, err
}

// styled turns the text into what Telegram sends. By default (format "markdown") it is the same markdown-ish text
// the Telegram bot takes (notifybots.ToHTML: **bold**, __italic__, `code`, [links](…), ||spoilers||, "> " quotes,
// ">> " quotes that open on a tap); "html" is Telegram HTML as written; "plain" sends it as it is.
func styled(text, format string) (string, []tg.MessageEntityClass, error) {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "plain", "text":
		return text, nil, nil
	case "", "markdown", "md":
		text = notifybots.ToHTML(text)
	case "html":
	default:
		return "", nil, connectors.Sayf("format: markdown (the default), html or plain")
	}
	var eb entity.Builder
	if err := html.HTML(strings.NewReader(text), &eb, html.Options{}); err != nil {
		return "", nil, connectors.Sayf("text: not Telegram HTML: %v", err)
	}
	plain, ents := eb.Complete()
	return plain, ents, nil
}

// countNote keeps the hourly limit of notes to Saved Messages.
func countNote(in connectors.Instance) error {
	unlock := lock(in.ID)
	defer unlock()
	m := load(in)
	now := time.Now()
	m.Notes = slices.DeleteFunc(m.Notes, func(t time.Time) bool { return now.Sub(t) > time.Hour })
	if len(m.Notes) >= notesPerHour {
		return connectors.Sayf("%d notes in an hour already: wait, or put several things in one note", notesPerHour)
	}
	m.Notes = append(m.Notes, now)
	return keep(in, m)
}

// randomID is the id of one send of this connector. Every send of it is the agent's, made in the person's name after
// their yes, so the id is noted: the message it makes comes back as an update marked sent by Metis (events.go).
func randomID() int64 {
	var b [8]byte
	_, _ = rand.Read(b[:])
	id := int64(binary.LittleEndian.Uint64(b[:]) &^ (1 << 63))
	noteRandom(id)
	return id
}

// sentID finds the id of the message a send made.
func sentID(res tg.UpdatesClass) int {
	switch u := res.(type) {
	case *tg.UpdateShortSentMessage:
		return u.ID
	case *tg.Updates:
		for _, x := range u.Updates {
			if x, ok := x.(*tg.UpdateMessageID); ok {
				return x.ID
			}
		}
	}
	return 0
}

// timeOf writes a Unix time for a reader.
func timeOf(unix int) string { return time.Unix(int64(unix), 0).UTC().Format(time.RFC3339) }
