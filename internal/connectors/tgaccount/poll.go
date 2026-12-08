package tgaccount

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gotd/td/tg"

	"github.com/ly-solutions/harnessly/internal/connectors"
)

// ---- a poll ------------------------------------------------------------------------------------------------------

const (
	pollQuestionMax = 255
	pollOptionMax   = 100
	pollOptionsMin  = 2
	pollOptionsMax  = 12
)

// pollSpec is a poll to send, as the arguments of the action say it.
type pollSpec struct {
	Question  string
	Options   []string
	Multiple  bool
	Anonymous bool
}

// flagOf reads a true/false argument; def is its value when the argument is absent or empty.
func flagOf(args map[string]string, name string, def bool) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(args[name])) {
	case "":
		return def, nil
	case "true", "yes", "1":
		return true, nil
	case "false", "no", "0":
		return false, nil
	}
	return false, connectors.Sayf("%s: true or false", name)
}

// optionsOf splits the options: by new lines when there are some, otherwise by |.
func optionsOf(s string) []string {
	sep := "|"
	if strings.Contains(s, "\n") {
		sep = "\n"
	}
	var out []string
	for _, o := range strings.Split(s, sep) {
		if o = strings.TrimSpace(oneLine(o)); o != "" {
			out = append(out, o)
		}
	}
	return out
}

// parsePoll checks the arguments of the poll action.
func parsePoll(args map[string]string) (pollSpec, error) {
	var p pollSpec
	p.Question = strings.TrimSpace(oneLine(args["question"]))
	if p.Question == "" {
		return p, connectors.Sayf("question: required")
	}
	if utf8.RuneCountInString(p.Question) > pollQuestionMax {
		return p, connectors.Sayf("question: at most %d characters", pollQuestionMax)
	}
	p.Options = optionsOf(args["options"])
	if n := len(p.Options); n < pollOptionsMin || n > pollOptionsMax {
		return p, connectors.Sayf("options: %d to %d, separated by | (got %d)", pollOptionsMin, pollOptionsMax, n)
	}
	seen := map[string]bool{}
	for _, o := range p.Options {
		if utf8.RuneCountInString(o) > pollOptionMax {
			return p, connectors.Sayf("options: an option is at most %d characters: %q", pollOptionMax, clip(o, 40))
		}
		if seen[strings.ToLower(o)] {
			return p, connectors.Sayf("options: %q is twice", clip(o, 40))
		}
		seen[strings.ToLower(o)] = true
	}
	var err error
	if p.Multiple, err = flagOf(args, "multiple", true); err != nil {
		return p, err
	}
	if p.Anonymous, err = flagOf(args, "anonymous", false); err != nil {
		return p, err
	}
	return p, nil
}

// media is the poll as Telegram takes it.
func (p pollSpec) media() *tg.InputMediaPoll {
	poll := tg.Poll{Question: tg.TextWithEntities{Text: p.Question}, MultipleChoice: p.Multiple, PublicVoters: !p.Anonymous}
	for i, o := range p.Options {
		poll.Answers = append(poll.Answers, &tg.PollAnswer{Text: tg.TextWithEntities{Text: o}, Option: []byte{byte('0' + i)}})
	}
	return &tg.InputMediaPoll{Poll: poll}
}

// replyArg reads the optional reply= argument: the id of the message to answer, 0 for none.
func replyArg(args map[string]string) (int, error) {
	s := strings.TrimSpace(args["reply"])
	if s == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, connectors.Sayf("reply: the number of the message to answer")
	}
	return n, nil
}

func actPoll(ctx context.Context, in connectors.Instance, args map[string]string) (connectors.Result, error) {
	p, err := parsePoll(args)
	if err != nil {
		return connectors.Result{}, err
	}
	reply, err := replyArg(args)
	if err != nil {
		return connectors.Result{}, err
	}
	at, err := parseAt(args["at"], time.Now())
	if err != nil {
		return connectors.Result{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	b := bookOf(in)
	var out connectors.Result
	err = withAPI(ctx, in, func(ctx context.Context, api *tg.Client) error {
		peer, id, err := resolve(ctx, api, b, args["chat"])
		if err != nil {
			return err
		}
		req := &tg.MessagesSendMediaRequest{Peer: peer, Media: p.media(), RandomID: randomID()}
		if reply > 0 {
			req.SetReplyTo(&tg.InputReplyToMessage{ReplyToMsgID: reply})
		}
		if at > 0 {
			req.SetScheduleDate(at)
		}
		res, err := api.MessagesSendMedia(ctx, req)
		if err != nil {
			return err
		}
		where := chatName(b, id)
		if at > 0 {
			where += ", scheduled for " + timeOf(at)
		}
		out = connectors.Result{Text: "Sent a poll to " + where}
		if n := sentID(res); n != 0 {
			b.markSent(id, n)
			out.Text = fmt.Sprintf("Sent a poll to %s, message %d", where, n)
		}
		return nil
	})
	return out, err
}

// pollText writes a poll for a reader: the question, the options with their votes when Telegram gave them, the total.
func pollText(md *tg.MessageMediaPoll) string {
	votes := map[string]int{}
	counted := false
	for _, r := range md.Results.Results {
		votes[string(r.Option)] = r.Voters
		counted = true
	}
	var kinds []string
	if md.Poll.Quiz {
		kinds = append(kinds, "quiz")
	}
	if md.Poll.MultipleChoice {
		kinds = append(kinds, "multiple choice")
	}
	if !md.Poll.PublicVoters {
		kinds = append(kinds, "anonymous")
	}
	if md.Poll.Closed {
		kinds = append(kinds, "closed")
	}
	var sb strings.Builder
	sb.WriteString(md.Poll.Question.Text)
	if len(kinds) > 0 {
		sb.WriteString(" (" + strings.Join(kinds, ", ") + ")")
	}
	for i, a := range md.Poll.Answers {
		var text string
		var opt []byte
		switch a := a.(type) {
		case *tg.PollAnswer:
			text, opt = a.Text.Text, a.Option
		case *tg.InputPollAnswer:
			text = a.Text.Text
		}
		fmt.Fprintf(&sb, "\n  %d. %s", i+1, text)
		if counted {
			n := votes[string(opt)]
			fmt.Fprintf(&sb, " — %d vote", n)
			if n != 1 {
				sb.WriteString("s")
			}
		}
	}
	if counted || md.Results.TotalVoters > 0 {
		fmt.Fprintf(&sb, "\n  total voters: %d", md.Results.TotalVoters)
	}
	return sb.String()
}

// ---- delete ------------------------------------------------------------------------------------------------------

// deleteMax is how many messages Telegram deletes in one request.
const deleteMax = 100

// parseDelete reads the message ids (id= or ids=, numbers separated by commas or spaces) and revoke (default true).
func parseDelete(args map[string]string) (ids []int, revoke bool, err error) {
	if ids, err = idsOf(args, "id", "ids"); err != nil {
		return nil, false, err
	}
	if len(ids) == 0 {
		return nil, false, connectors.Sayf("id or ids: the number of the message to delete")
	}
	if len(ids) > deleteMax {
		return nil, false, connectors.Sayf("ids: at most %d messages at once", deleteMax)
	}
	revoke, err = flagOf(args, "revoke", true)
	return ids, revoke, err
}

// ownIn says whether every message to delete is found, is in the chat and was written by the person.
func ownIn(ms []tg.NotEmptyMessage, ids []int, chat int64) error {
	got := map[int]tg.NotEmptyMessage{}
	for _, m := range ms {
		got[m.GetID()] = m
	}
	for _, id := range ids {
		nm := got[id]
		if nm == nil {
			return connectors.Sayf("message %d is not found in this chat", id)
		}
		m, isMessage := nm.(*tg.Message)
		switch {
		case markedPeer(nm.GetPeerID()) != chat:
			return connectors.Sayf("message %d is from another chat", id)
		case !isMessage || !m.Out:
			return connectors.Sayf("message %d is not yours: only your own messages are deleted", id)
		}
	}
	return nil
}

func actDelete(ctx context.Context, in connectors.Instance, args map[string]string) (connectors.Result, error) {
	ids, revoke, err := parseDelete(args)
	if err != nil {
		return connectors.Result{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	b := bookOf(in)
	var out connectors.Result
	err = withAPI(ctx, in, func(ctx context.Context, api *tg.Client) error {
		peer, id, err := resolve(ctx, api, b, args["chat"])
		if err != nil {
			return err
		}
		chat := id
		if id == 0 {
			chat = selfOf(ctx, api)
		}
		refs := make([]tg.InputMessageClass, len(ids))
		for i, n := range ids {
			refs[i] = &tg.InputMessageID{ID: n}
		}
		var res tg.MessagesMessagesClass
		ch, isChannel := peer.(*tg.InputPeerChannel)
		if isChannel {
			res, err = api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{
				Channel: &tg.InputChannel{ChannelID: ch.ChannelID, AccessHash: ch.AccessHash}, ID: refs})
		} else {
			res, err = api.MessagesGetMessages(ctx, refs)
		}
		if err != nil {
			return err
		}
		if err := ownIn(messagesOf(b, res), ids, chat); err != nil {
			return err
		}
		if isChannel {
			_, err = api.ChannelsDeleteMessages(ctx, &tg.ChannelsDeleteMessagesRequest{
				Channel: &tg.InputChannel{ChannelID: ch.ChannelID, AccessHash: ch.AccessHash}, ID: ids})
		} else {
			_, err = api.MessagesDeleteMessages(ctx, &tg.MessagesDeleteMessagesRequest{Revoke: revoke, ID: ids})
		}
		if err != nil {
			return err
		}
		out = connectors.Result{Text: fmt.Sprintf("Deleted %d message(s) in %s", len(ids), chatName(b, id))}
		return nil
	})
	return out, err
}
