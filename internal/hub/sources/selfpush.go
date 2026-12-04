package sources

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// The hub's own short push to the person's Telegram (Dot's urgent messages): through a connection of the
// person that has a direct action — one that reaches only the person themselves and runs without a card — called on
// its holder the way an approved action of an agent is. The hub needs no bot of its own and holds no token: the
// holder (a server that does not sleep, as a rule) sends it, so it reaches the person while their laptop sleeps.

// selfPush is the direct actions the hub may use, the first found wins: the bot's message rings the phone, a message
// to one's own Saved Messages does not.
var selfPush = []struct{ connector, action string }{
	{"telegram-bot", "notify"},
	{"telegram-account", "note"},
}

// ErrNoSelfPush says the person has no connection the hub can push through.
var ErrNoSelfPush = errors.New("no telegram connection of the person")

// selfPushMax bounds the text: a push is a short message, the rest is in the hub.
const selfPushMax = 3500

// PushSelf sends text to the person's own Telegram and reports the connection it went through. It never retries: a
// call that went out with no answer may have been made, and a second push is worse than none.
func (s *Service) PushSelf(ctx context.Context, userID, text string) (string, error) {
	text = strings.TrimSpace(text)
	if userID == "" || text == "" {
		return "", ErrNoSelfPush
	}
	if r := []rune(text); len(r) > selfPushMax {
		text = string(r[:selfPushMax-1]) + "…"
	}
	c, action, err := s.selfPushConnection(ctx, userID)
	if err != nil {
		return "", err
	}
	args, _ := json.Marshal(map[string]string{"text": text})
	id := make([]byte, 12)
	_, _ = rand.Read(id)
	call := hubproto.ConnCall{CallID: "dot-" + hex.EncodeToString(id), Connection: c.ID, Version: c.Version, Tool: action,
		Args: args, ViaHolder: true}
	res, err := s.Call(context.WithValue(ctx, approvedNativeKey{}, true), Caller{User: userID}, call)
	if err != nil {
		return c.ID, err
	}
	if res.Outcome != hubproto.CallOK {
		return c.ID, errors.New("the holder did not send: " + res.Outcome + " " + res.Error)
	}
	return c.ID, nil
}

// selfPushConnection is the person's own connection with a direct action the hub may use.
func (s *Service) selfPushConnection(ctx context.Context, userID string) (Connection, string, error) {
	rows, err := s.db.Query(ctx, `SELECT `+connCols+` FROM connections WHERE managed = 1 AND owner_id = ? AND scope = ? AND kind = 'connector' ORDER BY created_at, id`,
		userID, ScopeUser)
	if err != nil {
		return Connection{}, "", err
	}
	defer rows.Close()
	var found []Connection
	for rows.Next() {
		c, err := scanConnection(rows)
		if err != nil {
			return Connection{}, "", err
		}
		found = append(found, c)
	}
	if err := rows.Err(); err != nil {
		return Connection{}, "", err
	}
	for _, p := range selfPush {
		for _, c := range found {
			if c.Config["connector"] == p.connector && c.Config[hubproto.ConfigOriginID] != "" && c.Version > 0 {
				return c, p.action, nil
			}
		}
	}
	return Connection{}, "", ErrNoSelfPush
}

// SendTelegramChat sends a message to chatID through the person's own managed telegram-account connection.
// Must only be called when the person explicitly clicked a send confirmation button in their own session.
func (s *Service) SendTelegramChat(ctx context.Context, userID, chatID, text string) (string, error) {
	chatID = strings.TrimSpace(chatID)
	text = strings.TrimSpace(text)
	if userID == "" || chatID == "" || text == "" {
		return "", errors.New("chat and text are required")
	}
	if r := []rune(text); len(r) > selfPushMax {
		text = string(r[:selfPushMax-1]) + "…"
	}
	rows, err := s.db.Query(ctx, `SELECT `+connCols+` FROM connections WHERE managed = 1 AND owner_id = ? AND scope = ? AND kind = 'connector' ORDER BY created_at, id`,
		userID, ScopeUser)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var target Connection
	for rows.Next() {
		c, err := scanConnection(rows)
		if err != nil {
			return "", err
		}
		if c.Config["connector"] == "telegram-account" && c.Config[hubproto.ConfigOriginID] != "" && c.Version > 0 {
			target = c
			break
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if target.ID == "" {
		return "", ErrNoSelfPush
	}
	return s.sendTelegram(ctx, target, chatID, text, "", "")
}

// SendWatchTelegram sends the original message through the same Telegram account that received it.
// The Dot coordinator must claim the one-time action and derive the recipient from the original watch request.
func (s *Service) SendWatchTelegram(ctx context.Context, userID, connection, watchRun, chatID, text string) error {
	c, err := s.Connection(ctx, connection)
	peer, peerErr := strconv.ParseInt(chatID, 10, 64)
	if err != nil || c.Owner != userID || c.Scope != ScopeUser || !c.Managed || c.Kind != "connector" ||
		c.Config["connector"] != "telegram-account" || c.Version <= 0 ||
		peerErr != nil || peer <= 0 || strings.TrimSpace(text) == "" || len([]rune(text)) > 4096 {
		return ErrNoSelfPush
	}
	_, err = s.sendTelegram(ctx, c, chatID, text, "plain", "dot-watch-"+watchRun)
	return err
}

func (s *Service) sendTelegram(ctx context.Context, target Connection, chatID, text, format, callID string) (string, error) {
	args := map[string]string{"chat": chatID, "text": text}
	if format != "" {
		args["format"] = format
	}
	raw, _ := json.Marshal(args)
	if callID == "" {
		id := make([]byte, 12)
		_, _ = rand.Read(id)
		callID = "dot-send-" + hex.EncodeToString(id)
	}
	call := hubproto.ConnCall{
		CallID: callID, Connection: target.ID, Version: target.Version, Tool: "send", Args: raw, ViaHolder: true,
	}
	res, err := s.Call(context.WithValue(ctx, approvedNativeKey{}, true), Caller{User: target.Owner}, call)
	if err != nil {
		return target.ID, err
	}
	if res.Outcome != hubproto.CallOK {
		return target.ID, errors.New("telegram send failed: " + res.Outcome + " " + res.Error)
	}
	return target.ID, nil
}
