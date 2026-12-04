package dot

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/scriptbox"
)

var (
	telegramMessageRef    = regexp.MustCompile(`^message chat=(-?[0-9]+) id=([1-9][0-9]*)$`)
	telegramForwardTarget = regexp.MustCompile(`(?i)(?:^|[\s,])(?:и перешли|и перешлите|and forward)[\s]+(?:сообщение[\s]+|to[\s]+)?(@[a-z][a-z0-9_]{3,31}|[\pL][\pL-]{1,39})(?:$|[\s.,!?])`)
)

type watchInput struct {
	eventbus.Event
	Message    string `json:"message,omitempty"`
	CanForward bool   `json:"-"`
}

func (s *Service) watchInput(ctx context.Context, id string, e eventbus.Event) (watchInput, error) {
	out := watchInput{Event: e}
	if e.Type != "chat.message" || e.Source != "telegram-account" {
		return out, nil
	}
	ref := telegramMessageRef.FindStringSubmatch(e.Ref)
	if ref == nil || e.Connection == "" || s.d.Sources == nil {
		return out, errors.New("Telegram message is unavailable")
	}
	c, err := s.d.Sources.Connection(ctx, e.Connection)
	if err != nil || c.Config["connector"] != "telegram-account" {
		return out, errors.New("Telegram connection is unavailable")
	}
	args, _ := json.Marshal(map[string]string{"chat": ref[1], "id": ref[2]})
	answer, err := s.d.Sources.WatchBroker(e.Owner, id, []string{e.Connection})(ctx, scriptbox.FilterRequest{
		Operation: "call", Connection: e.Connection, Target: "message", Args: args,
	})
	if err != nil {
		return out, err
	}
	var result struct {
		StructuredContent struct {
			Text     string `json:"text"`
			HasMedia bool   `json:"hasMedia"`
		} `json:"structuredContent"`
		Content []struct{ Type, Text string } `json:"content"`
	}
	if err := json.Unmarshal(answer, &result); err != nil {
		return out, err
	}
	out.Message = result.StructuredContent.Text
	out.CanForward = out.Message != "" && !result.StructuredContent.HasMedia
	if out.Message == "" && len(result.Content) == 1 && result.Content[0].Type == "text" {
		// Older holders return only the formatted connector answer. It is suitable for the filter
		// but cannot be forwarded as the original message.
		out.Message = result.Content[0].Text
	}
	if out.Message == "" {
		return out, errors.New("Telegram message is empty")
	}
	return out, nil
}

// An automatic Telegram action is available only for a destination explicitly identified in the original request.
func watchForwardTarget(request string) string {
	matches := telegramForwardTarget.FindAllStringSubmatch(request, 2)
	if len(matches) != 1 {
		return ""
	}
	return strings.ToLower(matches[0][1])
}

type watchTelegramPeer struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Username string `json:"username"`
}

// Only one dialog may match the recipient stated in the request. Store its stable ID before waiting.
func watchRecipient(peers []watchTelegramPeer, name string) string {
	name = strings.ToLower(name)
	id := ""
	for _, peer := range peers {
		if peer.Kind != "user" {
			continue
		}
		if strings.HasPrefix(name, "@") {
			if !strings.EqualFold(name, "@"+peer.Username) {
				continue
			}
		} else {
			title := strings.ToLower(strings.TrimSpace(peer.Name))
			first, _, _ := strings.Cut(title, " ")
			stem := strings.TrimSuffix(strings.TrimSuffix(name, "у"), "ю")
			if title != name && first != name && first != stem {
				continue
			}
		}
		if id != "" && id != peer.ID {
			return ""
		}
		id = peer.ID
	}
	return id
}

func (s *Service) pinWatchRecipient(ctx context.Context, id, request string, e eventbus.Event) (string, string) {
	name := watchForwardTarget(request)
	if name == "" || e.Type != "chat.message" || e.Source != "telegram-account" || s.d.Sources == nil {
		return "", ""
	}
	answer, err := s.d.Sources.WatchBroker(e.Owner, id, []string{e.Connection})(ctx, scriptbox.FilterRequest{
		Operation: "call", Connection: e.Connection, Target: "chats", Args: json.RawMessage(`{"limit":"1000"}`),
	})
	if err != nil {
		return "", name
	}
	var result struct {
		StructuredContent struct {
			Chats []watchTelegramPeer `json:"chats"`
		} `json:"structuredContent"`
	}
	if err := json.Unmarshal(answer, &result); err != nil {
		return "", name
	}
	return watchRecipient(result.StructuredContent.Chats, name), name
}
