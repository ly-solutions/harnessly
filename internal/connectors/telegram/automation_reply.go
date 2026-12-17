package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/connectors/telegram/replyspec"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Only the latest eligible incoming message since registration may be
// answered. Telegram has no staff roster here, so any newer group activity
// closes the window. Old records without sender evidence are ineligible.
type replyTarget struct {
	Message int64  `json:"message"`
	Bot     int64  `json:"bot"`
	Owner   int64  `json:"owner"`
	Claim   string `json:"claim,omitempty"`
	Sent    int64  `json:"sent,omitempty"`
}

// If a full managed memo would discard the newest group update, evict
// old read history first. A stale target must never outlive a recorded reply.
func keepGroup(in connectors.Instance, m memo) error {
	err := keep(in, m)
	if err == nil {
		return nil
	}
	raw, _ := json.Marshal(m)
	if len(raw) <= hubproto.MemoMax {
		return err
	}
	for len(raw) > hubproto.MemoMax && len(m.Recent) > 1 {
		m.Recent = m.Recent[len(m.Recent)/2:]
		raw, _ = json.Marshal(m)
	}
	if len(raw) > hubproto.MemoMax {
		return err
	}
	return keep(in, m)
}

func botNumber(tok string) int64 {
	prefix, _, ok := strings.Cut(tok, ":")
	if !ok {
		return 0
	}
	id, err := strconv.ParseInt(prefix, 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

func eligibleReply(tok string, m *memo, msg *tgMessage) *replyTarget {
	bot := botNumber(tok)
	if bot == 0 || m.User <= 0 || m.Chat <= 0 || msg.Chat.ID >= 0 || (msg.Chat.Type != "group" && msg.Chat.Type != "supergroup") ||
		msg.MessageID <= 0 || msg.MigrateTo != 0 || msg.Date <= 0 || msg.SenderChat != nil || msg.From == nil || msg.From.ID <= 0 ||
		msg.From.ID == m.User || msg.From.IsBot || msg.From.ID == bot || msg.ForwardOrigin != nil ||
		(strings.TrimSpace(msg.Text) == "" && strings.TrimSpace(msg.Caption) == "") {
		return nil
	}
	if p := msg.ReplyTo; p != nil && (p.From == nil || p.From.IsBot || p.From.ID == bot) {
		return nil
	}
	return &replyTarget{Message: msg.MessageID, Bot: bot, Owner: m.User}
}

func original(m *memo, threadID, ext string) (*replyTarget, message, bool) {
	chatID, msgID, ok := replyspec.Target(threadID, ext)
	if !ok || m.Chat <= 0 || m.User <= 0 {
		return nil, message{}, false
	}
	var target *replyTarget
	for _, g := range m.Groups {
		if g.ID == chatID {
			target = g.Reply
			break
		}
	}
	if target == nil || target.Message != msgID || target.Owner != m.User || target.Bot <= 0 {
		return nil, message{}, false
	}
	for i := len(m.Recent) - 1; i >= 0; i-- {
		msg := m.Recent[i]
		if msg.Chat != chatID {
			continue
		}
		if msg.ID != ext || msg.Mine || strings.TrimSpace(msg.Text) == "" {
			break
		}
		return target, msg, true
	}
	return nil, message{}, false
}

// AutomationReply is a private holder operation. It is intentionally not an
// Actor action, so ordinary connector requests cannot propose or run it.
func (botConn) AutomationReply(ctx context.Context, in connectors.Instance, version int64, raw json.RawMessage) (json.RawMessage, error) {
	var req replyspec.Request
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF || !req.Valid() || req.Version != version ||
		in.Store == nil || in.Load == nil || in.Secret == nil || in.Conv != "" {
		return nil, connectors.ErrBadArgs
	}
	unlock := lock(in.ID)
	defer unlock()
	m, err := load(in)
	if err != nil {
		return nil, err
	}
	target, msg, ok := original(&m, req.Thread, req.Ext)
	if !ok {
		return nil, connectors.ErrNotFound
	}
	hash := req.Hash()
	if target.Claim != "" {
		if target.Claim == hash && target.Sent > 0 {
			return json.Marshal(replyspec.Receipt{MessageID: target.Sent, RequestHash: hash})
		}
		return nil, connectors.Sayf("Telegram reply already claimed")
	}
	tok, err := token(in)
	if err != nil || botNumber(tok) != target.Bot {
		return nil, connectors.ErrNotFound
	}
	deadline := msg.At.Add(15 * time.Minute)
	now := time.Now()
	if msg.At.After(now) || !deadline.After(now) {
		return nil, connectors.Sayf("Telegram reply window closed")
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	// Persist the claim before any network write. A timeout or an unreadable
	// response is ambiguous and must never lead to a second send.
	target.Claim = hash
	if err := keepGroup(in, m); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	body := map[string]any{
		"chat_id": msg.Chat, "text": req.Text,
		"reply_parameters":     map[string]any{"message_id": target.Message, "allow_sending_without_reply": false},
		"link_preview_options": map[string]bool{"is_disabled": true},
	}
	var sent tgMessage
	if err := client(in).Call(ctx, tok, "sendMessage", body, &sent); err != nil {
		return nil, said(err)
	}
	if sent.MessageID <= 0 || sent.MessageID == target.Message || sent.Chat.ID != msg.Chat || sent.ReplyTo == nil || sent.ReplyTo.MessageID != target.Message {
		return nil, connectors.Sayf("Telegram did not confirm the requested reply")
	}
	target.Sent = sent.MessageID
	if err := keepGroup(in, m); err != nil {
		return nil, err
	}
	return json.Marshal(replyspec.Receipt{MessageID: sent.MessageID, RequestHash: hash})
}

// AutomationMessage returns one exact source as data on the private pinned
// read path. Public reads retain their existing untrusted-data wrapper.
func (botConn) AutomationMessage(in connectors.Instance, raw json.RawMessage) (json.RawMessage, error) {
	var args map[string]string
	if json.Unmarshal(raw, &args) != nil || len(args) != 2 {
		return nil, connectors.ErrBadArgs
	}
	unlock := lock(in.ID)
	defer unlock()
	m, err := load(in)
	if err != nil {
		return nil, err
	}
	target, msg, ok := original(&m, args["thread"], args["id"])
	if !ok || target.Claim != "" {
		return nil, connectors.ErrNotFound
	}
	return json.Marshal(replyspec.Message{ID: msg.ID, Thread: thread(msg.Chat), Text: msg.Text})
}
