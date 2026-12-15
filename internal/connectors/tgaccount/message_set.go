package tgaccount

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gotd/td/tg"
	"github.com/ly-solutions/harnessly/internal/connectors"
)

// A group of delivered events need not be consecutive in the chat. The
// usual history page can miss the earliest messages or all of one topic.
type messageSet struct {
	ids          []int
	topic, prior int
}

func parseMessageSet(args map[string]string) (messageSet, error) {
	var set messageSet
	if strings.TrimSpace(args["chat"]) == "" {
		return set, connectors.Sayf("chat is required")
	}
	seen := map[int]bool{}
	parts := strings.Split(args["ids"], ",")
	if len(parts) > 40 {
		return set, connectors.Sayf("ids: at most 40 messages")
	}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		n, err := strconv.ParseInt(p, 10, 32)
		if err != nil || n < 1 || strconv.FormatInt(n, 10) != p || seen[int(n)] {
			return set, connectors.Sayf("ids: distinct positive message numbers")
		}
		seen[int(n)] = true
		set.ids = append(set.ids, int(n))
	}
	slices.Sort(set.ids)
	if raw := args["topic"]; raw != "" {
		n, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || n <= 0 || strconv.FormatInt(n, 10) != raw {
			return set, connectors.Sayf("topic: the forum topic's number")
		}
		set.topic = int(n)
	}
	if raw := args["context"]; raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 6 {
			return set, connectors.Sayf("context: 0 to 6 preceding messages")
		}
		set.prior = n
	}
	return set, nil
}

func topicOfRow(nm tg.NotEmptyMessage) int {
	if m, ok := nm.(*tg.Message); ok {
		topic, _ := replyOf(m)
		return topic
	}
	return 0
}

// MessagesGetMessages outside a channel addresses an account-wide number.
// Check both the peer and the requested ID before exposing any row. Never
// substitute neighbours for an unavailable target.
func (set messageSet) selectRows(chat int64, page, exact []tg.NotEmptyMessage) (targets, prior []tg.NotEmptyMessage, missing []int) {
	ids := map[int]bool{}
	for _, id := range set.ids {
		ids[id] = true
	}
	inScope := func(m tg.NotEmptyMessage) bool {
		return m != nil && markedPeer(m.GetPeerID()) == chat && (set.topic == 0 || topicOfRow(m) == set.topic)
	}
	hits := map[int]tg.NotEmptyMessage{}
	for _, m := range page {
		if !inScope(m) {
			continue
		}
		n := m.GetID()
		if ids[n] {
			hits[n] = m
		} else if n > 0 && n < set.ids[0] && set.prior > 0 {
			prior = append(prior, m)
		}
	}
	for _, m := range exact {
		if inScope(m) && ids[m.GetID()] {
			hits[m.GetID()] = m
		}
	}
	for _, n := range set.ids {
		if m, ok := hits[n]; ok {
			targets = append(targets, m)
		} else {
			missing = append(missing, n)
		}
	}
	slices.SortFunc(prior, func(a, b tg.NotEmptyMessage) int { return a.GetID() - b.GetID() })
	if len(prior) > set.prior {
		prior = prior[len(prior)-set.prior:]
	}
	return
}

func fetchExactMessages(ctx context.Context, api *tg.Client, b *book, peer tg.InputPeerClass, ids []int) ([]tg.NotEmptyMessage, error) {
	refs := make([]tg.InputMessageClass, len(ids))
	for i, n := range ids {
		refs[i] = &tg.InputMessageID{ID: n}
	}
	var result tg.MessagesMessagesClass
	var err error
	if channel, ok := peer.(*tg.InputPeerChannel); ok {
		result, err = api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{Channel: &tg.InputChannel{ChannelID: channel.ChannelID, AccessHash: channel.AccessHash}, ID: refs})
	} else {
		result, err = api.MessagesGetMessages(ctx, refs)
	}
	if err != nil {
		return nil, err
	}
	return messagesOf(b, result), nil
}

func readMessageSet(ctx context.Context, api *tg.Client, b *book, args map[string]string) (connectors.Result, error) {
	set, err := parseMessageSet(args)
	if err != nil {
		return connectors.Result{}, err
	}
	peer, chat, err := resolve(ctx, api, b, args["chat"])
	if err != nil {
		return connectors.Result{}, err
	}
	self := selfOf(ctx, api)
	if chat == 0 {
		chat = self
	}
	if chat == 0 {
		return connectors.Result{}, connectors.ErrNotFound
	}
	var page []tg.NotEmptyMessage
	if set.prior > 0 {
		first, last := set.ids[0], set.ids[len(set.ids)-1]
		// Stay within the same bounded history window. When the span is
		// larger, read the small prefix and fetch exactly the requested IDs.
		before, limit := first, set.prior
		if last < 1<<31-1 && last-first+1+set.prior <= 100 {
			before, limit = last+1, last-first+1+set.prior
		}
		page, err = historyOf(ctx, api, b, peer, chat, before, limit)
		if err != nil {
			return connectors.Result{}, err
		}
	}
	targets, previous, missing := set.selectRows(chat, page, nil)
	if len(missing) > 0 {
		exact, err := fetchExactMessages(ctx, api, b, peer, missing)
		if err != nil {
			if len(targets) == 0 {
				return connectors.Result{}, err
			}
			// A partial history remains useful. The result names every gap.
		} else {
			targets, previous, missing = set.selectRows(chat, page, exact)
		}
	}
	items := append(slices.Clone(previous), targets...)
	b.ensure(ctx, api, items)
	label := chatName(b, chat)
	rows := make([]map[string]any, 0, len(items))
	var data strings.Builder
	for i, m := range items {
		line := lines(b, self, []tg.NotEmptyMessage{m}, false)
		data.WriteString(line)
		at := time.Unix(int64(m.GetDate()), 0).UTC().Format(time.RFC3339)
		text := strings.TrimSpace(strings.TrimPrefix(line, fmt.Sprintf("[%d:%d] %s ", chat, m.GetID(), at)))
		rows = append(rows, map[string]any{"chat": strconv.FormatInt(chat, 10), "id": m.GetID(), "topic": topicOfRow(m), "at": at, "context": i < len(previous), "text": clip(text, 1600)})
	}
	summary := fmt.Sprintf("%d of %d requested messages in this chat, %d earlier for context (stay unread)", len(targets), len(set.ids), len(previous))
	if len(missing) > 0 {
		summary += fmt.Sprintf(". Unavailable IDs: %v", missing)
	}
	return connectors.Result{Text: summary, Data: data.String(), From: "telegram: " + label, Structured: map[string]any{"messages": rows, "missing": missing}}, nil
}
