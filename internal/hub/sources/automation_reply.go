package sources

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/ly-solutions/harnessly/internal/connectors/telegram/replyspec"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// An approved machine proposal alone cannot authorize an automation reply.
// Only the coordinator entry points below set this request-local capability.
type automationReplyKey struct{}

var errAutomationBot = errors.New("automation: Telegram group message or connection unavailable")

func (s *Service) automationBot(ctx context.Context, owner, connection string) (Connection, error) {
	if strings.TrimSpace(owner) == "" || connection == "" {
		return Connection{}, errAutomationBot
	}
	c, err := s.Connection(ctx, connection)
	if err != nil || c.ID != connection || c.Owner != owner || c.Scope != ScopeUser || !c.Managed || c.Kind != "connector" ||
		c.Version <= 0 || c.Config["connector"] != "telegram-bot" || c.Config[hubproto.ConfigOriginID] == "" ||
		c.Config[hubproto.ConfigLocal] != "" || c.Config[configScoutOnly] == "yes" {
		return Connection{}, errAutomationBot
	}
	sources, err := s.Sources(ctx, c.ID)
	if err != nil || len(sources) != 1 || !sources[0].Enabled || sources[0].Owner != owner || sources[0].ApprovedVersion == "" {
		return Connection{}, errAutomationBot
	}
	return c, nil
}

// ReplyAutomation follows an explicit hub consent and a one-time claim of the
// journal event by the coordinator. Never retry an uncertain Telegram result.
func (s *Service) ReplyAutomation(ctx context.Context, owner, connection string, version int64, callID, thread, ext, text string) (string, error) {
	req := replyspec.Request{CallID: callID, Version: version, Thread: thread, Ext: ext, Text: text}
	if !req.Valid() {
		return "", errAutomationBot
	}
	c, err := s.automationBot(ctx, owner, connection)
	if err != nil || c.Version != version {
		return "", errAutomationBot
	}
	args, _ := json.Marshal(req)
	call := hubproto.ConnCall{CallID: callID, Connection: c.ID, Version: version, Tool: replyspec.Tool, Args: args, ViaHolder: true}
	ctx = context.WithValue(ctx, approvedNativeKey{}, true)
	ctx = context.WithValue(ctx, automationReplyKey{}, callID)
	res, err := s.Call(ctx, Caller{User: owner}, call)
	if err != nil {
		return "", err
	}
	var receipt replyspec.Receipt
	if res.Outcome != hubproto.CallOK || json.Unmarshal(res.Result, &receipt) != nil || receipt.MessageID <= 0 || receipt.RequestHash != req.Hash() {
		return "", errors.New("automation: Telegram reply not confirmed")
	}
	return strconv.FormatInt(receipt.MessageID, 10), nil
}

// ReadAutomationMessage uses the pinned read channel for one message. Do
// not parse human-readable text or fall back to a history read on old holders.
func (s *Service) ReadAutomationMessage(ctx context.Context, owner, connection, thread, ext string) (string, error) {
	if _, _, ok := replyspec.Target(thread, ext); !ok {
		return "", errAutomationBot
	}
	c, err := s.automationBot(ctx, owner, connection)
	if err != nil {
		return "", err
	}
	args, _ := json.Marshal(map[string]string{"id": ext, "thread": thread})
	callID := "auto-read-" + store.RandomBase32(12)
	ctx = context.WithValue(ctx, automationReplyKey{}, callID)
	res, err := s.Call(ctx, Caller{User: owner}, hubproto.ConnCall{CallID: callID, Connection: c.ID, Version: c.Version, Tool: replyspec.ReadTool, Args: args, ViaHolder: true})
	if err != nil {
		return "", err
	}
	var msg replyspec.Message
	if res.Outcome != hubproto.CallOK || json.Unmarshal(res.Result, &msg) != nil ||
		msg.ID != ext || msg.Thread != thread || strings.TrimSpace(msg.Text) == "" {
		return "", errAutomationBot
	}
	return msg.Text, nil
}
