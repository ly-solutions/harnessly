package tgaccount

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/tg"

	"github.com/ly-solutions/harnessly/internal/connectors"
)

// More reads: who is in a chat, a person's profile, a name resolved, a poll with its voters, the pinned
// messages, who reacted, the contacts, a message's attachment saved to a file, the topics of a forum. They change
// nothing, so they need no card; what they print comes from other people and reaches the agent as untrusted data.

// extraReads names the tools of this file.
var extraReads = map[string]bool{"members": true, "user": true, "resolve": true, "poll-info": true, "pinned": true,
	"reactions": true, "contacts": true, "media": true, "topics": true, "understand": true}

const (
	membersMax = 200
	votersMax  = 50
)

func readExtra(ctx context.Context, in connectors.Instance, api *tg.Client, b *book, tool string, args map[string]string,
	out *connectors.Result) error {
	var err error
	switch tool {
	case "members":
		*out, err = readMembers(ctx, api, b, args)
	case "user":
		*out, err = readUser(ctx, api, b, args)
	case "resolve":
		*out, err = readResolve(ctx, api, b, args)
	case "poll-info":
		*out, err = readPoll(ctx, api, b, args)
	case "pinned":
		*out, err = readPinned(ctx, api, b, args)
	case "reactions":
		*out, err = readReactions(ctx, api, b, args)
	case "contacts":
		*out, err = readContacts(ctx, api, b, args)
	case "media":
		*out, err = readMedia(ctx, in, api, b, args)
	case "topics":
		*out, err = readTopics(ctx, api, b, args)
	case "understand":
		*out, err = readUnderstand(ctx, api, b, args)
	}
	return err
}

func personLine(u *tg.User) string {
	s := fmt.Sprintf("%d %s", u.ID, userName(u))
	if u.Bot {
		s += " [bot]"
	}
	return s
}

func readMembers(ctx context.Context, api *tg.Client, b *book, args map[string]string) (connectors.Result, error) {
	peer, id, err := resolve(ctx, api, b, args["chat"])
	if err != nil {
		return connectors.Result{}, err
	}
	limit := min(limitOf(args, 50), membersMax)
	var sb strings.Builder
	n := 0
	switch p := peer.(type) {
	case *tg.InputPeerChannel:
		var filter tg.ChannelParticipantsFilterClass = &tg.ChannelParticipantsRecent{}
		if q := strings.TrimSpace(args["q"]); q != "" {
			filter = &tg.ChannelParticipantsSearch{Q: q}
		}
		res, err := api.ChannelsGetParticipants(ctx, &tg.ChannelsGetParticipantsRequest{Channel: channelOf(p), Filter: filter, Limit: limit})
		if err != nil {
			return connectors.Result{}, err
		}
		box, ok := res.AsModified()
		if !ok {
			return connectors.Result{Text: "No members."}, nil
		}
		b.learn(box.Users, box.Chats)
		users := map[int64]*tg.User{}
		for _, u := range box.Users {
			if u, ok := u.(*tg.User); ok {
				users[u.ID] = u
			}
		}
		for _, part := range box.Participants {
			uid, role := participantOf(part)
			if u := users[uid]; u != nil {
				fmt.Fprintf(&sb, "%s [%s]\n", personLine(u), role)
				n++
			}
		}
	case *tg.InputPeerChat:
		full, err := api.MessagesGetFullChat(ctx, p.ChatID)
		if err != nil {
			return connectors.Result{}, err
		}
		b.learn(full.Users, full.Chats)
		users := map[int64]*tg.User{}
		for _, u := range full.Users {
			if u, ok := u.(*tg.User); ok {
				users[u.ID] = u
			}
		}
		if cf, ok := full.FullChat.(*tg.ChatFull); ok {
			if parts, ok := cf.Participants.(*tg.ChatParticipants); ok {
				for _, part := range parts.Participants {
					role := "member"
					switch part.(type) {
					case *tg.ChatParticipantCreator:
						role = "creator"
					case *tg.ChatParticipantAdmin:
						role = "admin"
					}
					if u := users[part.GetUserID()]; u != nil && n < limit {
						fmt.Fprintf(&sb, "%s [%s]\n", personLine(u), role)
						n++
					}
				}
			}
		}
	default:
		return connectors.Result{}, connectors.Sayf("chat: a group or a channel")
	}
	if n == 0 {
		return connectors.Result{Text: "No members."}, nil
	}
	where := chatName(b, id)
	return connectors.Result{Text: fmt.Sprintf("%d members of %s (id, name, role)", n, where), Data: sb.String(),
		From: "telegram: members of " + where}, nil
}

func participantOf(p tg.ChannelParticipantClass) (int64, string) {
	switch p := p.(type) {
	case *tg.ChannelParticipantCreator:
		return p.UserID, "creator"
	case *tg.ChannelParticipantAdmin:
		return p.UserID, "admin"
	case *tg.ChannelParticipant:
		return p.UserID, "member"
	case *tg.ChannelParticipantSelf:
		return p.UserID, "member"
	case *tg.ChannelParticipantBanned:
		if pu, ok := p.Peer.(*tg.PeerUser); ok {
			return pu.UserID, "banned"
		}
	}
	return 0, ""
}

func readUser(ctx context.Context, api *tg.Client, b *book, args map[string]string) (connectors.Result, error) {
	who := strings.TrimSpace(args["who"])
	if who == "" {
		return connectors.Result{}, connectors.Sayf("who: @username, +phone or id")
	}
	u, err := inputUser(ctx, api, b, who)
	if err != nil {
		return connectors.Result{}, err
	}
	full, err := api.UsersGetFullUser(ctx, u)
	if err != nil {
		return connectors.Result{}, err
	}
	b.learn(full.Users, full.Chats)
	var sb strings.Builder
	for _, x := range full.Users {
		if x, ok := x.(*tg.User); ok && x.ID == full.FullUser.ID {
			sb.WriteString("id: " + personLine(x) + "\n")
			if x.Username != "" {
				sb.WriteString("username: @" + x.Username + "\n")
			}
			if x.Phone != "" {
				sb.WriteString("phone: +" + x.Phone + "\n")
			}
			if x.Contact {
				sb.WriteString("in contacts: yes\n")
			}
			if x.Verified {
				sb.WriteString("verified: yes\n")
			}
			if x.Premium {
				sb.WriteString("premium: yes\n")
			}
			if x.Status != nil {
				sb.WriteString("status: " + statusText(x.Status) + "\n")
			}
		}
	}
	if about, ok := full.FullUser.GetAbout(); ok && about != "" {
		sb.WriteString("about: " + strings.ReplaceAll(about, "\n", "\n    ") + "\n")
	}
	if full.FullUser.Blocked {
		sb.WriteString("blocked: yes\n")
	}
	if n := full.FullUser.CommonChatsCount; n > 0 {
		fmt.Fprintf(&sb, "common chats: %d\n", n)
	}
	return connectors.Result{Text: "Profile of " + who, Data: sb.String(), From: "telegram: profile of " + who}, nil
}

func statusText(s tg.UserStatusClass) string {
	switch s := s.(type) {
	case *tg.UserStatusOnline:
		return "online"
	case *tg.UserStatusOffline:
		return "last seen " + timeOf(s.WasOnline)
	case *tg.UserStatusRecently:
		return "recently"
	case *tg.UserStatusLastWeek:
		return "within a week"
	case *tg.UserStatusLastMonth:
		return "within a month"
	}
	return "hidden"
}

func readResolve(ctx context.Context, api *tg.Client, b *book, args map[string]string) (connectors.Result, error) {
	who := strings.TrimSpace(args["who"])
	if who == "" {
		return connectors.Result{}, connectors.Sayf("who: @username, +phone, t.me link or id")
	}
	_, id, err := resolve(ctx, api, b, who)
	if err != nil {
		return connectors.Result{}, err
	}
	if id == 0 {
		return connectors.Result{Text: "Saved Messages (chat=me)"}, nil
	}
	p, _ := b.get(id)
	kind := p.Kind
	switch {
	case p.Kind == kindChannel && p.Group:
		kind = "supergroup"
	case p.Kind == kindChat:
		kind = "group"
	case p.Bot:
		kind = "bot"
	}
	return connectors.Result{Text: fmt.Sprintf("%s is %s [%s], the id to use as chat= is %d", who, b.name(id), kind, id),
		From: "telegram: " + who}, nil
}

func readPoll(ctx context.Context, api *tg.Client, b *book, args map[string]string) (connectors.Result, error) {
	id, err := oneID(args)
	if err != nil {
		return connectors.Result{}, err
	}
	peer, chat, err := resolve(ctx, api, b, args["chat"])
	if err != nil {
		return connectors.Result{}, err
	}
	_, md, err := pollOf(ctx, api, b, peer, chat, id)
	if err != nil {
		return connectors.Result{}, err
	}
	var sb strings.Builder
	sb.WriteString(pollText(md) + "\n")
	if md.Poll.PublicVoters {
		for i, a := range md.Poll.Answers {
			pa, ok := a.(*tg.PollAnswer)
			if !ok {
				continue
			}
			res, err := api.MessagesGetPollVotes(ctx, &tg.MessagesGetPollVotesRequest{Peer: peer, ID: id, Limit: votersMax,
				Option: pa.Option})
			if err != nil {
				fmt.Fprintf(&sb, "  voters of %d: not read (%s)\n", i+1, said(err))
				continue
			}
			b.learn(res.Users, res.Chats)
			var names []string
			for _, v := range res.Votes {
				if p := votePeer(v); p != nil {
					names = append(names, b.name(markedPeer(p)))
				}
			}
			if len(names) > 0 {
				fmt.Fprintf(&sb, "  voted for %d: %s\n", i+1, strings.Join(names, ", "))
			}
		}
	} else {
		sb.WriteString("  (anonymous poll: who voted is hidden)\n")
	}
	where := chatName(b, chat)
	return connectors.Result{Text: fmt.Sprintf("Poll %d of %s", id, where), Data: sb.String(), From: "telegram: poll in " + where}, nil
}

func votePeer(v tg.MessagePeerVoteClass) tg.PeerClass {
	switch v := v.(type) {
	case *tg.MessagePeerVote:
		return v.Peer
	case *tg.MessagePeerVoteInputOption:
		return v.Peer
	case *tg.MessagePeerVoteMultiple:
		return v.Peer
	}
	return nil
}

func readPinned(ctx context.Context, api *tg.Client, b *book, args map[string]string) (connectors.Result, error) {
	peer, id, err := resolve(ctx, api, b, args["chat"])
	if err != nil {
		return connectors.Result{}, err
	}
	res, err := api.MessagesSearch(ctx, &tg.MessagesSearchRequest{Peer: peer, Filter: &tg.InputMessagesFilterPinned{},
		Limit: limitOf(args, 20)})
	if err != nil {
		return connectors.Result{}, err
	}
	ms := messagesOf(b, res)
	where := chatName(b, id)
	if len(ms) == 0 {
		return connectors.Result{Text: "Nothing is pinned in " + where + "."}, nil
	}
	b.ensure(ctx, api, ms)
	return connectors.Result{Text: fmt.Sprintf("%d pinned messages of %s, the latest first", len(ms), where),
		Data: lines(b, selfOf(ctx, api), ms, false), From: "telegram: " + where}, nil
}

func readReactions(ctx context.Context, api *tg.Client, b *book, args map[string]string) (connectors.Result, error) {
	id, err := oneID(args)
	if err != nil {
		return connectors.Result{}, err
	}
	peer, chat, err := resolve(ctx, api, b, args["chat"])
	if err != nil {
		return connectors.Result{}, err
	}
	res, err := api.MessagesGetMessageReactionsList(ctx, &tg.MessagesGetMessageReactionsListRequest{Peer: peer, ID: id,
		Limit: min(limitOf(args, 50), votersMax)})
	if err != nil {
		return connectors.Result{}, err
	}
	b.learn(res.Users, res.Chats)
	var sb strings.Builder
	for _, r := range res.Reactions {
		e := "reaction"
		switch x := r.Reaction.(type) {
		case *tg.ReactionEmoji:
			e = x.Emoticon
		case *tg.ReactionCustomEmoji:
			e = "custom emoji"
		case *tg.ReactionPaid:
			e = "star"
		}
		fmt.Fprintf(&sb, "%s %s\n", e, b.name(markedPeer(r.PeerID)))
	}
	where := chatName(b, chat)
	if sb.Len() == 0 {
		return connectors.Result{Text: fmt.Sprintf("No reactions on message %d of %s.", id, where)}, nil
	}
	return connectors.Result{Text: fmt.Sprintf("%d reactions on message %d of %s", res.Count, id, where), Data: sb.String(),
		From: "telegram: reactions in " + where}, nil
}

func readContacts(ctx context.Context, api *tg.Client, b *book, args map[string]string) (connectors.Result, error) {
	res, err := api.ContactsGetContacts(ctx, 0)
	if err != nil {
		return connectors.Result{}, err
	}
	box, ok := res.(*tg.ContactsContacts)
	if !ok {
		return connectors.Result{Text: "No contacts."}, nil
	}
	b.learn(box.Users, nil)
	q := strings.ToLower(strings.TrimSpace(args["q"]))
	limit := limitOf(args, 100)
	var sb strings.Builder
	n := 0
	for _, u := range box.Users {
		u, ok := u.(*tg.User)
		if !ok || n >= limit {
			continue
		}
		line := personLine(u)
		if u.Username != "" && !strings.Contains(line, "@"+u.Username) {
			line += " @" + u.Username
		}
		if u.Phone != "" {
			line += " +" + u.Phone
		}
		if q != "" && !strings.Contains(strings.ToLower(line), q) {
			continue
		}
		sb.WriteString(line + "\n")
		n++
	}
	if n == 0 {
		return connectors.Result{Text: "No contacts."}, nil
	}
	return connectors.Result{Text: fmt.Sprintf("%d contacts (id, name, @username, phone)", n), Data: sb.String(),
		From: "telegram: contacts"}, nil
}

// downloadsDir is where the media read saves attachments: inside the connection's own folder.
func downloadsDir(in connectors.Instance) string { return filepath.Join(in.Dir, "downloads") }

func readMedia(ctx context.Context, in connectors.Instance, api *tg.Client, b *book, args map[string]string) (connectors.Result, error) {
	id, err := oneID(args)
	if err != nil {
		return connectors.Result{}, err
	}
	if in.Dir == "" {
		return connectors.Result{}, connectors.Sayf("no folder to save to")
	}
	peer, chat, err := resolve(ctx, api, b, args["chat"])
	if err != nil {
		return connectors.Result{}, err
	}
	ms, err := historyOf(ctx, api, b, peer, chat, id+1, 1)
	if err != nil {
		return connectors.Result{}, err
	}
	if len(ms) == 0 || ms[0].GetID() != id {
		return connectors.Result{}, connectors.ErrNotFound
	}
	m, ok := ms[0].(*tg.Message)
	if !ok || m.Media == nil {
		return connectors.Result{}, connectors.Sayf("message %d has no attachment", id)
	}
	loc, name, size, err := locationOf(m)
	if err != nil {
		return connectors.Result{}, err
	}
	if size > fileMax {
		return connectors.Result{}, connectors.Sayf("the attachment is %d MB: more than %d MB is not downloaded", size>>20, fileMax>>20)
	}
	dir := downloadsDir(in)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return connectors.Result{}, err
	}
	path := filepath.Join(dir, fmt.Sprintf("%d-%d-%s", chat, id, safeName(name)))
	if _, err := downloader.NewDownloader().Download(api, loc).ToPath(ctx, path); err != nil {
		return connectors.Result{}, err
	}
	return connectors.Result{Text: "Saved the attachment of message " + fmt.Sprint(id) + " to " + path + " (" + attachment(m) + ")",
		From: "telegram: attachment"}, nil
}

// safeName keeps a file name from the chat harmless: no folders, no hidden dot, no odd characters.
func safeName(s string) string {
	s = filepath.Base(strings.ReplaceAll(s, "\\", "/"))
	var out []rune
	for _, r := range s {
		switch {
		case r == '/' || r == 0 || r < 32:
		default:
			out = append(out, r)
		}
	}
	s = strings.TrimLeft(string(out), ".")
	if s == "" || s == "/" {
		s = "file"
	}
	if len(s) > 120 {
		s = s[len(s)-120:]
	}
	return s
}

// locationOf finds where Telegram keeps the attachment of a message, its file name and its size.
func locationOf(m *tg.Message) (tg.InputFileLocationClass, string, int64, error) {
	switch md := m.Media.(type) {
	case *tg.MessageMediaPhoto:
		photo, ok := md.Photo.(*tg.Photo)
		if !ok || len(photo.Sizes) == 0 {
			return nil, "", 0, connectors.Sayf("the photo is gone")
		}
		best, size := "", int64(0)
		for _, s := range photo.Sizes {
			switch s := s.(type) {
			case *tg.PhotoSize:
				if int64(s.Size) >= size {
					best, size = s.Type, int64(s.Size)
				}
			case *tg.PhotoSizeProgressive:
				if len(s.Sizes) > 0 && int64(s.Sizes[len(s.Sizes)-1]) >= size {
					best, size = s.Type, int64(s.Sizes[len(s.Sizes)-1])
				}
			}
		}
		if best == "" {
			return nil, "", 0, connectors.Sayf("the photo has no size to download")
		}
		return &tg.InputPhotoFileLocation{ID: photo.ID, AccessHash: photo.AccessHash, FileReference: photo.FileReference,
			ThumbSize: best}, fmt.Sprintf("photo-%d.jpg", photo.ID), size, nil
	case *tg.MessageMediaDocument:
		doc, ok := md.Document.(*tg.Document)
		if !ok {
			return nil, "", 0, connectors.Sayf("the file is gone")
		}
		name := fmt.Sprintf("file-%d", doc.ID)
		for _, a := range doc.Attributes {
			if a, ok := a.(*tg.DocumentAttributeFilename); ok && a.FileName != "" {
				name = a.FileName
			}
		}
		return doc.AsInputDocumentFileLocation(""), name, doc.Size, nil
	}
	return nil, "", 0, connectors.Sayf("this message has no photo or file to download")
}

func readTopics(ctx context.Context, api *tg.Client, b *book, args map[string]string) (connectors.Result, error) {
	peer, id, err := resolve(ctx, api, b, args["chat"])
	if err != nil {
		return connectors.Result{}, err
	}
	if _, ok := peer.(*tg.InputPeerChannel); !ok {
		return connectors.Result{}, connectors.Sayf("chat: a supergroup with topics")
	}
	res, err := api.MessagesGetForumTopics(ctx, &tg.MessagesGetForumTopicsRequest{Peer: peer, Limit: limitOf(args, 50)})
	if err != nil {
		if strings.Contains(err.Error(), "CHANNEL_FORUM_MISSING") {
			return connectors.Result{}, connectors.Sayf("this chat has no topics")
		}
		return connectors.Result{}, err
	}
	var sb strings.Builder
	n := 0
	for _, t := range res.Topics {
		if t, ok := t.(*tg.ForumTopic); ok {
			fmt.Fprintf(&sb, "%d %s", t.ID, clip(oneLine(t.Title), 120))
			if t.Closed {
				sb.WriteString(", closed")
			}
			if t.Pinned {
				sb.WriteString(", pinned")
			}
			if t.UnreadCount > 0 {
				fmt.Fprintf(&sb, ", unread %d", t.UnreadCount)
			}
			sb.WriteString("\n")
			n++
		}
	}
	where := chatName(b, id)
	if n == 0 {
		return connectors.Result{Text: "No topics in " + where + "."}, nil
	}
	return connectors.Result{Text: fmt.Sprintf("%d topics of %s (topic id = the number to read with messages)", n, where),
		Data: sb.String(), From: "telegram: topics of " + where}, nil
}
