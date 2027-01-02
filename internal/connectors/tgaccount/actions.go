package tgaccount

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"github.com/ly-solutions/harnessly/internal/connectors"
)

// More of what a person's Telegram account does: editing, forwarding, reactions, pins, reading, votes,
// closing a poll, groups and their members, the archive, notifications, blocking, joining and leaving. Every one of
// them is an action, so it waits for the person's yes on the card; `parse…` reads and checks the arguments (no
// network, tested), `act…` does it.

// actions are the actions of this file by name; Act hands them the connection and the arguments.
var actions = map[string]func(ctx context.Context, in connectors.Instance, args map[string]string) (connectors.Result, error){
	"edit":      actEdit,
	"forward":   actForward,
	"react":     actReact,
	"pin":       actPin,
	"pin-chat":  actPinChat,
	"unpin":     actUnpin,
	"read":      actRead,
	"vote":      actVote,
	"stop-poll": actStopPoll,
	"create":    actCreate,
	"invite":    actInvite,
	"kick":      actKick,
	"rename":    actRename,
	"describe":  actDescribe,
	"archive": func(ctx context.Context, in connectors.Instance, a map[string]string) (connectors.Result, error) {
		return actArchive(ctx, in, a, true)
	},
	"unarchive": func(ctx context.Context, in connectors.Instance, a map[string]string) (connectors.Result, error) {
		return actArchive(ctx, in, a, false)
	},
	"mute": func(ctx context.Context, in connectors.Instance, a map[string]string) (connectors.Result, error) {
		return actMute(ctx, in, a, true)
	},
	"unmute": func(ctx context.Context, in connectors.Instance, a map[string]string) (connectors.Result, error) {
		return actMute(ctx, in, a, false)
	},
	"block": func(ctx context.Context, in connectors.Instance, a map[string]string) (connectors.Result, error) {
		return actBlock(ctx, in, a, true)
	},
	"unblock": func(ctx context.Context, in connectors.Instance, a map[string]string) (connectors.Result, error) {
		return actBlock(ctx, in, a, false)
	},
	"join":  actJoin,
	"leave": actLeave,
}

// ---- reading the arguments -----------------------------------------------------------------------------------------

// idsOf reads message numbers from the named arguments: numbers separated by commas, semicolons or spaces, without
// repeats, in the order given.
func idsOf(args map[string]string, names ...string) ([]int, error) {
	seen := map[int]bool{}
	var ids []int
	for _, name := range names {
		for _, f := range strings.FieldsFunc(args[name], func(r rune) bool { return r == ',' || r == ';' || r == ' ' }) {
			n, err := strconv.Atoi(f)
			if err != nil || n <= 0 {
				return nil, connectors.Sayf("%s: message numbers, separated by commas (got %q)", name, f)
			}
			if !seen[n] {
				seen[n] = true
				ids = append(ids, n)
			}
		}
	}
	return ids, nil
}

// oneID reads the single message number of the argument id.
func oneID(args map[string]string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(args["id"]))
	if err != nil || n <= 0 {
		return 0, connectors.Sayf("id: the number of the message")
	}
	return n, nil
}

const (
	// scheduleMin and scheduleMax bound a delayed send: Telegram takes a time a little ahead and within a year.
	scheduleMin = 10 * time.Second
	scheduleMax = 365 * 24 * time.Hour
)

// parseAt reads at=: a time with its zone (2026-12-24T09:00:00+03:00) or a wait from now (+90m, +2h30m, +3d). Empty:
// send now (0). The answer is the Unix time Telegram wants.
func parseAt(s string, now time.Time) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	var at time.Time
	if rest, ok := strings.CutPrefix(s, "+"); ok {
		d, err := parseSpan(rest)
		if err != nil {
			return 0, connectors.Sayf("at: a time with its zone (2026-12-24T09:00:00+03:00) or a wait like +90m, +2h, +3d")
		}
		at = now.Add(d)
	} else {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return 0, connectors.Sayf("at: a time with its zone (2026-12-24T09:00:00+03:00) or a wait like +90m, +2h, +3d")
		}
		at = t
	}
	if at.Before(now.Add(scheduleMin)) {
		return 0, connectors.Sayf("at: at least %s ahead", scheduleMin)
	}
	if at.After(now.Add(scheduleMax)) {
		return 0, connectors.Sayf("at: within a year")
	}
	return int(at.Unix()), nil
}

// parseSpan reads a length of time: Go's (90m, 2h30m) or days (3d).
func parseSpan(s string) (time.Duration, error) {
	if n, ok := strings.CutSuffix(s, "d"); ok {
		days, err := strconv.Atoi(n)
		if err != nil || days <= 0 {
			return 0, fmt.Errorf("days")
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("span")
	}
	return d, nil
}

// whoList reads a list of people: @usernames, +phones or ids separated by commas, at most max.
func whoList(s string, max int) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == '\n' }) {
		if f = strings.TrimSpace(f); f != "" && !seen[strings.ToLower(f)] {
			seen[strings.ToLower(f)] = true
			out = append(out, f)
		}
	}
	if len(out) > max {
		return nil, connectors.Sayf("at most %d people at once", max)
	}
	return out, nil
}

// editSpec is what edit says.
type editSpec struct {
	ID     int
	Text   string
	Format string
}

func parseEdit(args map[string]string) (editSpec, error) {
	id, err := oneID(args)
	if err != nil {
		return editSpec{}, err
	}
	text := strings.TrimSpace(args["text"])
	if text == "" {
		return editSpec{}, connectors.Sayf("text: the new text of the message")
	}
	if utf8.RuneCountInString(text) > textMax {
		return editSpec{}, connectors.Sayf("text: at most %d characters in one message", textMax)
	}
	return editSpec{ID: id, Text: text, Format: args["format"]}, nil
}

// forwardSpec is what forward says.
type forwardSpec struct {
	IDs  []int
	Copy bool
}

func parseForward(args map[string]string) (forwardSpec, error) {
	ids, err := idsOf(args, "id", "ids")
	if err != nil {
		return forwardSpec{}, err
	}
	if len(ids) == 0 {
		return forwardSpec{}, connectors.Sayf("id or ids: the numbers of the messages to forward")
	}
	if len(ids) > deleteMax {
		return forwardSpec{}, connectors.Sayf("ids: at most %d messages at once", deleteMax)
	}
	if strings.TrimSpace(args["to"]) == "" {
		return forwardSpec{}, connectors.Sayf("to: the chat to forward to")
	}
	c, err := flagOf(args, "copy", false)
	return forwardSpec{IDs: ids, Copy: c}, err
}

// parseReaction reads emoji=: one emoji, or none (or an empty value) to take the person's reaction back.
func parseReaction(args map[string]string) ([]tg.ReactionClass, error) {
	e := strings.TrimSpace(args["emoji"])
	switch strings.ToLower(e) {
	case "":
		return nil, connectors.Sayf("emoji: one emoji, or none to take the reaction back")
	case "none", "remove":
		return []tg.ReactionClass{}, nil
	}
	if utf8.RuneCountInString(e) > 8 || strings.ContainsAny(e, " ,|") {
		return nil, connectors.Sayf("emoji: one emoji, or none to take the reaction back")
	}
	return []tg.ReactionClass{&tg.ReactionEmoji{Emoticon: e}}, nil
}

// pinSpec is what pin and unpin say.
type pinSpec struct {
	ID     int
	All    bool
	Silent bool
	// OnlyMe pins in a private chat for the person only.
	OnlyMe bool
}

func parsePin(args map[string]string, unpin bool) (pinSpec, error) {
	var p pinSpec
	var err error
	if p.All, err = flagOf(args, "all", false); err != nil {
		return p, err
	}
	if p.All && !unpin {
		return p, connectors.Sayf("all: only with unpin")
	}
	if !p.All {
		if p.ID, err = oneID(args); err != nil {
			return p, err
		}
	}
	if p.Silent, err = flagOf(args, "silent", true); err != nil {
		return p, err
	}
	p.OnlyMe, err = flagOf(args, "only_me", false)
	return p, err
}

// parseVote reads options=: the numbers of the options as the poll read shows them (1, 2…), separated by commas; none
// takes the vote back. The answer is the zero-based indexes.
func parseVote(args map[string]string) (idx []int, err error) {
	s := strings.ToLower(strings.TrimSpace(args["options"]))
	if s == "" {
		return nil, connectors.Sayf("options: the numbers of the options to vote for (1,3), or none to take the vote back")
	}
	if s == "none" {
		return []int{}, nil
	}
	seen := map[int]bool{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' }) {
		n, err := strconv.Atoi(f)
		if err != nil || n < 1 || n > pollOptionsMax {
			return nil, connectors.Sayf("options: option numbers from 1, got %q", f)
		}
		if !seen[n] {
			seen[n] = true
			idx = append(idx, n-1)
		}
	}
	return idx, nil
}

// groupSpec is a chat to create.
type groupSpec struct {
	Title   string
	About   string
	Kind    string // group, supergroup or channel
	Members []string
}

const groupTitleMax = 128

func parseGroup(args map[string]string) (groupSpec, error) {
	g := groupSpec{Title: strings.TrimSpace(oneLine(args["title"])), About: strings.TrimSpace(args["about"]),
		Kind: strings.ToLower(strings.TrimSpace(args["kind"]))}
	if g.Title == "" {
		return g, connectors.Sayf("title: required")
	}
	if utf8.RuneCountInString(g.Title) > groupTitleMax {
		return g, connectors.Sayf("title: at most %d characters", groupTitleMax)
	}
	if utf8.RuneCountInString(g.About) > aboutMax {
		return g, connectors.Sayf("about: at most %d characters", aboutMax)
	}
	switch g.Kind {
	case "":
		g.Kind = "group"
	case "group", "supergroup", "channel":
	default:
		return g, connectors.Sayf("kind: group (the default), supergroup or channel")
	}
	var err error
	if g.Members, err = whoList(args["members"], 200); err != nil {
		return g, err
	}
	if g.Kind == "group" && len(g.Members) == 0 {
		return g, connectors.Sayf("members: a group starts with at least one person (@username, +phone or id, separated by commas)")
	}
	return g, nil
}

const aboutMax = 255

// parseTitle reads the new name of a chat.
func parseTitle(args map[string]string) (string, error) {
	t := strings.TrimSpace(oneLine(args["title"]))
	if t == "" {
		return "", connectors.Sayf("title: the new name")
	}
	if utf8.RuneCountInString(t) > groupTitleMax {
		return "", connectors.Sayf("title: at most %d characters", groupTitleMax)
	}
	return t, nil
}

// parseAbout reads the new description; an empty one is allowed, it clears it.
func parseAbout(args map[string]string) (string, error) {
	a, ok := args["about"]
	if !ok {
		return "", connectors.Sayf("about: the new description (empty clears it)")
	}
	a = strings.TrimSpace(a)
	if utf8.RuneCountInString(a) > aboutMax {
		return "", connectors.Sayf("about: at most %d characters", aboutMax)
	}
	return a, nil
}

// muteForever is "until" of a mute that does not end.
const muteForever = 2147483647

// parseMute reads for= of mute: how long (90m, 8h, 7d), forever when absent. The answer is the time it ends.
func parseMute(args map[string]string, now time.Time) (int, error) {
	s := strings.TrimSpace(args["for"])
	if s == "" || strings.EqualFold(s, "forever") {
		return muteForever, nil
	}
	d, err := parseSpan(s)
	if err != nil {
		return 0, connectors.Sayf("for: how long (90m, 8h, 7d) or forever")
	}
	return int(now.Add(d).Unix()), nil
}

// inviteHash takes the hash of an invite link (t.me/+hash, t.me/joinchat/hash, tg://join?invite=hash); "" when the
// text is no invite.
func inviteHash(s string) string {
	s = strings.TrimSpace(s)
	for _, p := range []string{"https://", "http://"} {
		s = strings.TrimPrefix(s, p)
	}
	for _, p := range []string{"t.me/joinchat/", "telegram.me/joinchat/", "t.me/+", "telegram.me/+", "tg://join?invite="} {
		if h, ok := strings.CutPrefix(s, p); ok {
			h = strings.SplitN(strings.SplitN(h, "?", 2)[0], "/", 2)[0]
			if h != "" {
				return h
			}
		}
	}
	return ""
}

// ---- the actions ---------------------------------------------------------------------------------------------------

// onPeer runs f for a signed-in client with the chat of args resolved.
func onPeer(ctx context.Context, in connectors.Instance, args map[string]string,
	f func(ctx context.Context, api *tg.Client, b *book, peer tg.InputPeerClass, id int64) (string, error)) (connectors.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	b := bookOf(in)
	var out connectors.Result
	err := withAPI(ctx, in, func(ctx context.Context, api *tg.Client) error {
		peer, id, err := resolve(ctx, api, b, args["chat"])
		if err != nil {
			return err
		}
		text, err := f(ctx, api, b, peer, id)
		out = connectors.Result{Text: text}
		return err
	})
	return out, err
}

func actEdit(ctx context.Context, in connectors.Instance, args map[string]string) (connectors.Result, error) {
	e, err := parseEdit(args)
	if err != nil {
		return connectors.Result{}, err
	}
	text, entities, err := styled(e.Text, e.Format)
	if err != nil {
		return connectors.Result{}, err
	}
	return onPeer(ctx, in, args, func(ctx context.Context, api *tg.Client, b *book, peer tg.InputPeerClass, id int64) (string, error) {
		req := &tg.MessagesEditMessageRequest{Peer: peer, ID: e.ID, Message: text}
		if len(entities) > 0 {
			req.SetEntities(entities)
		}
		if _, err := api.MessagesEditMessage(ctx, req); err != nil {
			if tgerr.Is(err, "MESSAGE_AUTHOR_REQUIRED") {
				return "", connectors.Sayf("message %d is not yours: only your own messages are edited", e.ID)
			}
			if tgerr.Is(err, "MESSAGE_NOT_MODIFIED") {
				return "", connectors.Sayf("message %d already has this text", e.ID)
			}
			return "", err
		}
		return fmt.Sprintf("Edited message %d in %s", e.ID, chatName(b, id)), nil
	})
}

func actForward(ctx context.Context, in connectors.Instance, args map[string]string) (connectors.Result, error) {
	f, err := parseForward(args)
	if err != nil {
		return connectors.Result{}, err
	}
	return onPeer(ctx, in, args, func(ctx context.Context, api *tg.Client, b *book, from tg.InputPeerClass, fromID int64) (string, error) {
		to, toID, err := resolve(ctx, api, b, args["to"])
		if err != nil {
			return "", err
		}
		req := &tg.MessagesForwardMessagesRequest{FromPeer: from, ToPeer: to, ID: f.IDs, DropAuthor: f.Copy}
		for range f.IDs {
			req.RandomID = append(req.RandomID, randomID())
		}
		if _, err := api.MessagesForwardMessages(ctx, req); err != nil {
			return "", err
		}
		return fmt.Sprintf("Forwarded %d message(s) from %s to %s", len(f.IDs), chatName(b, fromID), chatName(b, toID)), nil
	})
}

func actReact(ctx context.Context, in connectors.Instance, args map[string]string) (connectors.Result, error) {
	id, err := oneID(args)
	if err != nil {
		return connectors.Result{}, err
	}
	reaction, err := parseReaction(args)
	if err != nil {
		return connectors.Result{}, err
	}
	return onPeer(ctx, in, args, func(ctx context.Context, api *tg.Client, b *book, peer tg.InputPeerClass, chat int64) (string, error) {
		req := &tg.MessagesSendReactionRequest{Peer: peer, MsgID: id}
		if len(reaction) > 0 {
			req.SetReaction(reaction)
		}
		if _, err := api.MessagesSendReaction(ctx, req); err != nil {
			return "", err
		}
		if len(reaction) == 0 {
			return fmt.Sprintf("Took the reaction back from message %d in %s", id, chatName(b, chat)), nil
		}
		return fmt.Sprintf("Reacted %s to message %d in %s", args["emoji"], id, chatName(b, chat)), nil
	})
}

func actPin(ctx context.Context, in connectors.Instance, args map[string]string) (connectors.Result, error) {
	return pinOrUnpin(ctx, in, args, false)
}

func actUnpin(ctx context.Context, in connectors.Instance, args map[string]string) (connectors.Result, error) {
	return pinOrUnpin(ctx, in, args, true)
}

func pinOrUnpin(ctx context.Context, in connectors.Instance, args map[string]string, unpin bool) (connectors.Result, error) {
	p, err := parsePin(args, unpin)
	if err != nil {
		return connectors.Result{}, err
	}
	return onPeer(ctx, in, args, func(ctx context.Context, api *tg.Client, b *book, peer tg.InputPeerClass, chat int64) (string, error) {
		where := chatName(b, chat)
		if p.All {
			if _, err := api.MessagesUnpinAllMessages(ctx, &tg.MessagesUnpinAllMessagesRequest{Peer: peer}); err != nil {
				return "", err
			}
			return "Unpinned every message in " + where, nil
		}
		req := &tg.MessagesUpdatePinnedMessageRequest{Peer: peer, ID: p.ID, Unpin: unpin, Silent: p.Silent, PmOneside: p.OnlyMe}
		if _, err := api.MessagesUpdatePinnedMessage(ctx, req); err != nil {
			return "", err
		}
		if unpin {
			return fmt.Sprintf("Unpinned message %d in %s", p.ID, where), nil
		}
		return fmt.Sprintf("Pinned message %d in %s", p.ID, where), nil
	})
}

// actRead marks a chat read up to max_id (the whole chat by default).
func actRead(ctx context.Context, in connectors.Instance, args map[string]string) (connectors.Result, error) {
	maxID := 0
	if s := strings.TrimSpace(args["max_id"]); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n <= 0 {
			return connectors.Result{}, connectors.Sayf("max_id: the number of the last message to mark read")
		}
		maxID = n
	}
	return onPeer(ctx, in, args, func(ctx context.Context, api *tg.Client, b *book, peer tg.InputPeerClass, chat int64) (string, error) {
		var err error
		if ch, ok := peer.(*tg.InputPeerChannel); ok {
			_, err = api.ChannelsReadHistory(ctx, &tg.ChannelsReadHistoryRequest{Channel: channelOf(ch), MaxID: maxID})
		} else {
			_, err = api.MessagesReadHistory(ctx, &tg.MessagesReadHistoryRequest{Peer: peer, MaxID: maxID})
		}
		if err != nil {
			return "", err
		}
		return "Marked " + chatName(b, chat) + " as read", nil
	})
}

func channelOf(p *tg.InputPeerChannel) *tg.InputChannel {
	return &tg.InputChannel{ChannelID: p.ChannelID, AccessHash: p.AccessHash}
}

// pollOf reads the poll of a message of the chat.
func pollOf(ctx context.Context, api *tg.Client, b *book, peer tg.InputPeerClass, chat int64, id int) (*tg.Message, *tg.MessageMediaPoll, error) {
	ms, err := historyOf(ctx, api, b, peer, chat, id+1, 1)
	if err != nil {
		return nil, nil, err
	}
	if len(ms) == 0 || ms[0].GetID() != id {
		return nil, nil, connectors.ErrNotFound
	}
	m, ok := ms[0].(*tg.Message)
	if !ok {
		return nil, nil, connectors.Sayf("message %d is not a poll", id)
	}
	md, ok := m.Media.(*tg.MessageMediaPoll)
	if !ok {
		return nil, nil, connectors.Sayf("message %d is not a poll", id)
	}
	return m, md, nil
}

func actVote(ctx context.Context, in connectors.Instance, args map[string]string) (connectors.Result, error) {
	id, err := oneID(args)
	if err != nil {
		return connectors.Result{}, err
	}
	idx, err := parseVote(args)
	if err != nil {
		return connectors.Result{}, err
	}
	return onPeer(ctx, in, args, func(ctx context.Context, api *tg.Client, b *book, peer tg.InputPeerClass, chat int64) (string, error) {
		_, md, err := pollOf(ctx, api, b, peer, chat, id)
		if err != nil {
			return "", err
		}
		if md.Poll.Closed {
			return "", connectors.Sayf("the poll is closed")
		}
		if len(idx) > 1 && !md.Poll.MultipleChoice {
			return "", connectors.Sayf("options: this poll takes one option")
		}
		req := &tg.MessagesSendVoteRequest{Peer: peer, MsgID: id, Options: [][]byte{}}
		for _, i := range idx {
			if i >= len(md.Poll.Answers) {
				return "", connectors.Sayf("options: the poll has %d options", len(md.Poll.Answers))
			}
			a, ok := md.Poll.Answers[i].(*tg.PollAnswer)
			if !ok {
				return "", connectors.Sayf("options: cannot vote in this poll")
			}
			req.Options = append(req.Options, a.Option)
		}
		if _, err := api.MessagesSendVote(ctx, req); err != nil {
			return "", err
		}
		if len(idx) == 0 {
			return fmt.Sprintf("Took the vote back in poll %d of %s", id, chatName(b, chat)), nil
		}
		return fmt.Sprintf("Voted in poll %d of %s", id, chatName(b, chat)), nil
	})
}

func actStopPoll(ctx context.Context, in connectors.Instance, args map[string]string) (connectors.Result, error) {
	id, err := oneID(args)
	if err != nil {
		return connectors.Result{}, err
	}
	return onPeer(ctx, in, args, func(ctx context.Context, api *tg.Client, b *book, peer tg.InputPeerClass, chat int64) (string, error) {
		m, md, err := pollOf(ctx, api, b, peer, chat, id)
		if err != nil {
			return "", err
		}
		if !m.Out {
			return "", connectors.Sayf("message %d is not yours: only your own polls are closed", id)
		}
		if md.Poll.Closed {
			return "", connectors.Sayf("the poll is already closed")
		}
		poll := md.Poll
		poll.Closed = true
		if _, err := api.MessagesEditMessage(ctx, &tg.MessagesEditMessageRequest{Peer: peer, ID: id,
			Media: &tg.InputMediaPoll{Poll: poll}}); err != nil {
			return "", err
		}
		return fmt.Sprintf("Closed poll %d in %s", id, chatName(b, chat)), nil
	})
}

// inputUser makes the user of "@name", "+phone", an id or "me".
func inputUser(ctx context.Context, api *tg.Client, b *book, who string) (tg.InputUserClass, error) {
	peer, _, err := resolve(ctx, api, b, who)
	if err != nil {
		return nil, err
	}
	switch p := peer.(type) {
	case *tg.InputPeerSelf:
		return &tg.InputUserSelf{}, nil
	case *tg.InputPeerUser:
		return &tg.InputUser{UserID: p.UserID, AccessHash: p.AccessHash}, nil
	}
	return nil, connectors.Sayf("%q is a chat, not a person", who)
}

func inputUsers(ctx context.Context, api *tg.Client, b *book, who []string) ([]tg.InputUserClass, error) {
	var out []tg.InputUserClass
	for _, w := range who {
		u, err := inputUser(ctx, api, b, w)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, nil
}

func actCreate(ctx context.Context, in connectors.Instance, args map[string]string) (connectors.Result, error) {
	g, err := parseGroup(args)
	if err != nil {
		return connectors.Result{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	b := bookOf(in)
	var out connectors.Result
	err = withAPI(ctx, in, func(ctx context.Context, api *tg.Client) error {
		users, err := inputUsers(ctx, api, b, g.Members)
		if err != nil {
			return err
		}
		if g.Kind == "group" {
			res, err := api.MessagesCreateChat(ctx, &tg.MessagesCreateChatRequest{Title: g.Title, Users: users})
			if err != nil {
				return err
			}
			out = connectors.Result{Text: fmt.Sprintf("Created the group %q with %d people", g.Title, len(users))}
			if upd, ok := res.Updates.(*tg.Updates); ok {
				b.learn(upd.Users, upd.Chats)
				if len(upd.Chats) > 0 {
					if c, ok := upd.Chats[0].(*tg.Chat); ok {
						out.Text += fmt.Sprintf(", chat id %d", markChat(c.ID))
					}
				}
			}
			return nil
		}
		res, err := api.ChannelsCreateChannel(ctx, &tg.ChannelsCreateChannelRequest{Title: g.Title, About: g.About,
			Megagroup: g.Kind == "supergroup", Broadcast: g.Kind == "channel"})
		if err != nil {
			return err
		}
		out = connectors.Result{Text: fmt.Sprintf("Created the %s %q", g.Kind, g.Title)}
		if upd, ok := res.(*tg.Updates); ok {
			b.learn(upd.Users, upd.Chats)
			for _, c := range upd.Chats {
				if ch, ok := c.(*tg.Channel); ok {
					id := markChannel(ch.ID)
					out.Text += fmt.Sprintf(", chat id %d", id)
					if len(users) > 0 {
						if _, err := api.ChannelsInviteToChannel(ctx, &tg.ChannelsInviteToChannelRequest{
							Channel: &tg.InputChannel{ChannelID: ch.ID, AccessHash: ch.AccessHash}, Users: users}); err != nil {
							out.Text += "; the people were not invited: " + said(err).Error()
						} else {
							out.Text += fmt.Sprintf("; invited %d", len(users))
						}
					}
				}
			}
		}
		return nil
	})
	return out, err
}

func actInvite(ctx context.Context, in connectors.Instance, args map[string]string) (connectors.Result, error) {
	who, err := whoList(args["users"], 100)
	if err != nil {
		return connectors.Result{}, err
	}
	if len(who) == 0 {
		return connectors.Result{}, connectors.Sayf("users: @usernames, +phones or ids, separated by commas")
	}
	return onPeer(ctx, in, args, func(ctx context.Context, api *tg.Client, b *book, peer tg.InputPeerClass, chat int64) (string, error) {
		users, err := inputUsers(ctx, api, b, who)
		if err != nil {
			return "", err
		}
		switch p := peer.(type) {
		case *tg.InputPeerChannel:
			_, err = api.ChannelsInviteToChannel(ctx, &tg.ChannelsInviteToChannelRequest{Channel: channelOf(p), Users: users})
		case *tg.InputPeerChat:
			for _, u := range users {
				if _, err = api.MessagesAddChatUser(ctx, &tg.MessagesAddChatUserRequest{ChatID: p.ChatID, UserID: u, FwdLimit: 100}); err != nil {
					break
				}
			}
		default:
			return "", connectors.Sayf("chat: a group or a channel")
		}
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Invited %d to %s", len(users), chatName(b, chat)), nil
	})
}

func actKick(ctx context.Context, in connectors.Instance, args map[string]string) (connectors.Result, error) {
	who := strings.TrimSpace(args["user"])
	if who == "" {
		return connectors.Result{}, connectors.Sayf("user: @username, +phone or id of the person to remove")
	}
	ban, err := flagOf(args, "ban", false)
	if err != nil {
		return connectors.Result{}, err
	}
	return onPeer(ctx, in, args, func(ctx context.Context, api *tg.Client, b *book, peer tg.InputPeerClass, chat int64) (string, error) {
		u, err := inputUser(ctx, api, b, who)
		if err != nil {
			return "", err
		}
		switch p := peer.(type) {
		case *tg.InputPeerChannel:
			target, _, err := resolve(ctx, api, b, who)
			if err != nil {
				return "", err
			}
			// Banned from the chat; unless ban=true, the ban is lifted at once, so that the person may come back.
			if _, err := api.ChannelsEditBanned(ctx, &tg.ChannelsEditBannedRequest{Channel: channelOf(p), Participant: target,
				BannedRights: tg.ChatBannedRights{ViewMessages: true}}); err != nil {
				return "", err
			}
			if !ban {
				if _, err := api.ChannelsEditBanned(ctx, &tg.ChannelsEditBannedRequest{Channel: channelOf(p), Participant: target,
					BannedRights: tg.ChatBannedRights{}}); err != nil {
					return "", err
				}
			}
		case *tg.InputPeerChat:
			if _, err := api.MessagesDeleteChatUser(ctx, &tg.MessagesDeleteChatUserRequest{ChatID: p.ChatID, UserID: u}); err != nil {
				return "", err
			}
		default:
			return "", connectors.Sayf("chat: a group or a channel")
		}
		return fmt.Sprintf("Removed %s from %s", who, chatName(b, chat)), nil
	})
}

func actRename(ctx context.Context, in connectors.Instance, args map[string]string) (connectors.Result, error) {
	title, err := parseTitle(args)
	if err != nil {
		return connectors.Result{}, err
	}
	return onPeer(ctx, in, args, func(ctx context.Context, api *tg.Client, b *book, peer tg.InputPeerClass, chat int64) (string, error) {
		switch p := peer.(type) {
		case *tg.InputPeerChannel:
			_, err = api.ChannelsEditTitle(ctx, &tg.ChannelsEditTitleRequest{Channel: channelOf(p), Title: title})
		case *tg.InputPeerChat:
			_, err = api.MessagesEditChatTitle(ctx, &tg.MessagesEditChatTitleRequest{ChatID: p.ChatID, Title: title})
		default:
			return "", connectors.Sayf("chat: a group or a channel")
		}
		if err != nil {
			if tgerr.Is(err, "CHAT_NOT_MODIFIED") {
				return "", connectors.Sayf("the chat already has this name")
			}
			return "", err
		}
		return fmt.Sprintf("Renamed %s to %q", chatName(b, chat), title), nil
	})
}

func actDescribe(ctx context.Context, in connectors.Instance, args map[string]string) (connectors.Result, error) {
	about, err := parseAbout(args)
	if err != nil {
		return connectors.Result{}, err
	}
	return onPeer(ctx, in, args, func(ctx context.Context, api *tg.Client, b *book, peer tg.InputPeerClass, chat int64) (string, error) {
		if _, err := api.MessagesEditChatAbout(ctx, &tg.MessagesEditChatAboutRequest{Peer: peer, About: about}); err != nil {
			if tgerr.Is(err, "CHAT_ABOUT_NOT_MODIFIED") {
				return "", connectors.Sayf("the chat already has this description")
			}
			return "", err
		}
		return "Changed the description of " + chatName(b, chat), nil
	})
}

// actArchive moves a chat to the archive (on) or back.
func actArchive(ctx context.Context, in connectors.Instance, args map[string]string, on bool) (connectors.Result, error) {
	folder, word := folderMain, "Moved out of the archive: "
	if on {
		folder, word = folderArchive, "Archived "
	}
	return onPeer(ctx, in, args, func(ctx context.Context, api *tg.Client, b *book, peer tg.InputPeerClass, chat int64) (string, error) {
		if _, ok := peer.(*tg.InputPeerSelf); ok {
			return "", connectors.Sayf("chat: Saved Messages cannot be archived")
		}
		if _, err := api.FoldersEditPeerFolders(ctx, []tg.InputFolderPeer{{Peer: peer, FolderID: folder}}); err != nil {
			return "", err
		}
		return word + chatName(b, chat), nil
	})
}

func actMute(ctx context.Context, in connectors.Instance, args map[string]string, on bool) (connectors.Result, error) {
	until := 0
	word := "Unmuted "
	if on {
		var err error
		if until, err = parseMute(args, time.Now()); err != nil {
			return connectors.Result{}, err
		}
		word = "Muted "
	}
	return onPeer(ctx, in, args, func(ctx context.Context, api *tg.Client, b *book, peer tg.InputPeerClass, chat int64) (string, error) {
		settings := tg.InputPeerNotifySettings{}
		settings.SetMuteUntil(until)
		if _, err := api.AccountUpdateNotifySettings(ctx, &tg.AccountUpdateNotifySettingsRequest{
			Peer: &tg.InputNotifyPeer{Peer: peer}, Settings: settings}); err != nil {
			return "", err
		}
		return word + chatName(b, chat), nil
	})
}

func actBlock(ctx context.Context, in connectors.Instance, args map[string]string, block bool) (connectors.Result, error) {
	return onPeer(ctx, in, args, func(ctx context.Context, api *tg.Client, b *book, peer tg.InputPeerClass, chat int64) (string, error) {
		switch peer.(type) {
		case *tg.InputPeerUser:
		default:
			return "", connectors.Sayf("chat: a person (a bot too), not a group")
		}
		var err error
		if block {
			_, err = api.ContactsBlock(ctx, &tg.ContactsBlockRequest{ID: peer})
		} else {
			_, err = api.ContactsUnblock(ctx, &tg.ContactsUnblockRequest{ID: peer})
		}
		if err != nil {
			return "", err
		}
		if block {
			return "Blocked " + chatName(b, chat), nil
		}
		return "Unblocked " + chatName(b, chat), nil
	})
}

// actJoin joins a public chat by its @username or t.me link, or a private one by its invite link.
func actJoin(ctx context.Context, in connectors.Instance, args map[string]string) (connectors.Result, error) {
	where := strings.TrimSpace(args["chat"])
	if where == "" {
		return connectors.Result{}, connectors.Sayf("chat: @username, t.me/name or an invite link (t.me/+…)")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	b := bookOf(in)
	var out connectors.Result
	err := withAPI(ctx, in, func(ctx context.Context, api *tg.Client) error {
		if h := inviteHash(where); h != "" {
			if _, err := api.MessagesImportChatInvite(ctx, h); err != nil {
				return err
			}
			out = connectors.Result{Text: "Joined by the invite link"}
			return nil
		}
		peer, id, err := resolve(ctx, api, b, where)
		if err != nil {
			return err
		}
		p, ok := peer.(*tg.InputPeerChannel)
		if !ok {
			return connectors.Sayf("chat: a public group or channel (@username), or an invite link")
		}
		if _, err := api.ChannelsJoinChannel(ctx, &tg.ChannelsJoinChannelRequest{Channel: channelOf(p)}); err != nil {
			return err
		}
		out = connectors.Result{Text: "Joined " + chatName(b, id)}
		return nil
	})
	return out, err
}

func actLeave(ctx context.Context, in connectors.Instance, args map[string]string) (connectors.Result, error) {
	return onPeer(ctx, in, args, func(ctx context.Context, api *tg.Client, b *book, peer tg.InputPeerClass, chat int64) (string, error) {
		var err error
		switch p := peer.(type) {
		case *tg.InputPeerChannel:
			_, err = api.ChannelsLeaveChannel(ctx, channelOf(p))
		case *tg.InputPeerChat:
			_, err = api.MessagesDeleteChatUser(ctx, &tg.MessagesDeleteChatUserRequest{ChatID: p.ChatID, UserID: &tg.InputUserSelf{}})
		default:
			return "", connectors.Sayf("chat: a group or a channel")
		}
		if err != nil {
			return "", err
		}
		return "Left " + chatName(b, chat), nil
	})
}
