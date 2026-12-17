package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/connectors/telegram/replyspec"
)

const replyToken = "123456:fake"

func replyFixture(t *testing.T, handler http.HandlerFunc) (connectors.Instance, *memo) {
	t.Helper()
	srv := httptest.NewServer(handler)
	previous := API
	API = srv.URL
	t.Cleanup(func() { API = previous; srv.Close() })
	m := &memo{Chat: 77, User: 77, Groups: []group{{ID: -123, Title: "Group"}, {ID: -321, Title: "-123"}}}
	in := connectors.Instance{ID: t.Name(), Connector: ID, HTTP: srv.Client(),
		Secret: func(string) (string, error) { return replyToken, nil },
		Load:   func(v any) error { raw, _ := json.Marshal(m); return json.Unmarshal(raw, v) },
		Store:  func(v any) error { *m = v.(memo); return nil },
	}
	return in, m
}
func groupQuestion() *tgMessage {
	return &tgMessage{MessageID: 456, Date: time.Now().Unix(), Chat: chat{ID: -123, Type: "supergroup"}, From: &user{ID: 91, FirstName: "Pat"}, Text: "Question?"}
}
func saveQuestion(t *testing.T, in connectors.Instance, msg *tgMessage) {
	t.Helper()
	if _, ok := (botConn{}).handle(context.Background(), in, replyToken, update{UpdateID: msg.MessageID, Message: msg}); !ok {
		t.Fatal("memo update failed")
	}
}
func replyRequest() replyspec.Request {
	return replyspec.Request{CallID: "auto-42", Thread: "tg:-123", Ext: "-123:456", Version: 2, Text: "**plain**"}
}
func replyTo(t *testing.T, in connectors.Instance, req replyspec.Request) (replyspec.Receipt, error) {
	t.Helper()
	raw, _ := json.Marshal(req)
	out, err := (botConn{}).AutomationReply(context.Background(), in, 2, raw)
	if err != nil {
		return replyspec.Receipt{}, err
	}
	var receipt replyspec.Receipt
	err = json.Unmarshal(out, &receipt)
	return receipt, err
}

func TestAutomationReplyExactGroupAndReceipt(t *testing.T) {
	var sends atomic.Int32
	in, _ := replyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		sends.Add(1)
		var body map[string]any
		if !strings.HasSuffix(r.URL.Path, "/sendMessage") || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("wrong Telegram request")
			return
		}
		params, _ := body["reply_parameters"].(map[string]any)
		if body["chat_id"] != float64(-123) || body["text"] != "**plain**" || body["parse_mode"] != nil ||
			params["message_id"] != float64(456) || params["allow_sending_without_reply"] != false || len(params) != 2 {
			t.Errorf("unexpected payload %+v", body)
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":789,"chat":{"id":-123},"reply_to_message":{"message_id":456}}}`))
	})
	saveQuestion(t, in, groupQuestion())
	req := replyRequest()
	for range 2 {
		receipt, err := replyTo(t, in, req)
		if err != nil || receipt.MessageID != 789 || receipt.RequestHash != req.Hash() {
			t.Fatalf("receipt %+v %v", receipt, err)
		}
	}
	req.Text = "another message"
	if _, err := replyTo(t, in, req); err == nil {
		t.Fatal("changed payload reused receipt")
	}
	req.CallID = "another"
	if _, err := replyTo(t, in, req); err == nil {
		t.Fatal("second answer allowed")
	}
	if sends.Load() != 1 {
		t.Fatalf("sent %d", sends.Load())
	}
	for _, a := range (botConn{}).Spec().Actions {
		if a.Name == "reply" {
			t.Fatal("private action published")
		}
	}
	for _, tool := range (botConn{}).Spec().Tools {
		if tool.Name == replyspec.ReadTool || tool.Name == "reply" {
			t.Fatal("private tool published")
		}
	}
	if _, err := (botConn{}).Act(context.Background(), in, "reply", map[string]string{"text": "x"}); !errors.Is(err, connectors.ErrUnknownTool) {
		t.Fatalf("public reply: %v", err)
	}
}

func TestAutomationReplyRefusesUnsafeSources(t *testing.T) {
	in, m := replyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("unexpected Telegram request")
		w.WriteHeader(400)
	})
	for name, change := range map[string]func(*tgMessage){
		"self":        func(q *tgMessage) { q.From.ID = 77 },
		"bot":         func(q *tgMessage) { q.From.IsBot = true },
		"anonymous":   func(q *tgMessage) { q.From = nil },
		"sender chat": func(q *tgMessage) { q.SenderChat = &chat{ID: -123} },
		"reply to bot": func(q *tgMessage) {
			_ = json.Unmarshal([]byte(`{"reply_to_message":{"from":{"id":99,"is_bot":true}}}`), q)
		},
		"no text":        func(q *tgMessage) { q.Text = " " },
		"stale":          func(q *tgMessage) { q.Date = time.Now().Add(-16 * time.Minute).Unix() },
		"not registered": func(q *tgMessage) { q.Chat.ID = -222 },
	} {
		t.Run(name, func(t *testing.T) {
			m.Handled = 0
			m.Recent = nil
			m.Groups[0].Reply = nil
			msg := groupQuestion()
			change(msg)
			saveQuestion(t, in, msg)
			if _, err := replyTo(t, in, replyRequest()); err == nil {
				t.Fatal("unsafe answer allowed")
			}
		})
	}
	m.Handled = 0
	saveQuestion(t, in, groupQuestion())
	for _, ext := range []string{"-321:456", "-123:0", "-123:-1", "-123:0456", "-123:456:7", "77:456", "-123:457"} {
		req := replyRequest()
		req.Ext = ext
		if _, err := replyTo(t, in, req); err == nil {
			t.Errorf("accepted %q", ext)
		}
	}
	broken := in
	broken.Store = func(any) error { return errors.New("unavailable") }
	if _, err := replyTo(t, broken, replyRequest()); err == nil {
		t.Fatal("sent without durable claim")
	}
	later := groupQuestion()
	later.MessageID = 457
	later.From.ID = 77
	later.Text = ""
	saveQuestion(t, in, later)
	if _, err := replyTo(t, in, replyRequest()); err == nil {
		t.Fatal("answered after later staff update")
	}
}

func TestAutomationReplyNoFallback(t *testing.T) {
	for _, response := range []string{
		`{"ok":false,"error_code":400,"parameters":{"migrate_to_chat_id":-987}}`,
		`{"ok":true,"result":{"message_id":0,"chat":{"id":-123},"reply_to_message":{"message_id":456}}}`,
		`{"ok":true,"result":{"message_id":789,"chat":{"id":-987},"reply_to_message":{"message_id":456}}}`,
		`{"ok":true,"result":{"message_id":789,"chat":{"id":-123}}}`,
	} {
		var sends atomic.Int32
		in, _ := replyFixture(t, func(w http.ResponseWriter, r *http.Request) { sends.Add(1); _, _ = w.Write([]byte(response)) })
		saveQuestion(t, in, groupQuestion())
		for range 2 {
			if _, err := replyTo(t, in, replyRequest()); err == nil {
				t.Fatalf("accepted %s", response)
			}
		}
		if sends.Load() != 1 {
			t.Fatalf("retried uncertain write %d times", sends.Load())
		}
	}
}

func TestAutomationReplyRequiresCurrentRegistration(t *testing.T) {
	in, m := replyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("unexpected Telegram request")
		w.WriteHeader(400)
	})
	saveQuestion(t, in, groupQuestion())
	req := replyRequest()
	req.Version++
	if _, err := replyTo(t, in, req); err == nil {
		t.Fatal("mismatched revision")
	}
	rotated := in
	rotated.Secret = func(string) (string, error) { return "111111:other", nil }
	if _, err := replyTo(t, rotated, replyRequest()); err == nil {
		t.Fatal("another bot identity")
	}
	groupID := m.Groups[0].ID
	m.Groups[0] = group{ID: groupID, Title: "re-added"}
	if _, err := replyTo(t, in, replyRequest()); err == nil {
		t.Fatal("old group message reused after re-registration")
	}
	if _, err := (botConn{}).AutomationMessage(in, json.RawMessage(`{"thread":"tg:-123","id":"-123:456"}`)); err == nil {
		t.Fatal("read an old registration")
	}
}
