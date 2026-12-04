package dot

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func TestDotDraftRewriteStaysPrivateUntilEditedVersionIsSent(t *testing.T) {
	s, _, _, _ := setupDot(t)
	s.d.Links = nil
	ctx := context.Background()
	message, err := s.AppendMessage(ctx, Message{
		UserID: "u1", Role: RoleDot, Body: "Черновик готов.",
		Result:     &Result{Kind: "message", Recipient: "Test Recipient", Text: "Первый текст."},
		Attachment: &Attachment{Kind: "draft", Title: "Test Recipient", Preview: "Первый текст.", Meta: map[string]string{"telegramChat": "42"}},
		Actions:    []ActionButton{{ID: "send", Kind: "send_tg", Label: "Отправить"}, {ID: "ack", Kind: "ack", Label: "Принято"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("POST", "/draft", strings.NewReader(`{"text":"Моя правка.","request":"Сделай теплее"}`))
	request.SetPathValue("id", message.ID)
	user := &auth.Principal{User: store.User{ID: "u1"}}
	w := httptest.NewRecorder()
	if err := s.handleRewriteDraft(w, request, user); err != nil {
		t.Fatal(err)
	}
	var queued map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &queued); err != nil || queued["runId"] == "" {
		t.Fatalf("queued: %s (%v)", w.Body.String(), err)
	}
	const token = "draft-test-token"
	if _, err := s.d.DB.Exec(ctx, "UPDATE dot_worker_runs SET status=?, result_token_hash=? WHERE id=?", RunRunning, hashToken(token), queued["runId"]); err != nil {
		t.Fatal(err)
	}
	if msg, err := s.HandleReport(ctx, WorkerReport{RunID: queued["runId"], ResultToken: token, Body: "Предлагаю созвониться завтра."}); err != nil || msg != nil {
		t.Fatalf("rewrite produced a feed message: %+v, %v", msg, err)
	}
	read := httptest.NewRequest("GET", "/draft/run", nil)
	read.SetPathValue("id", message.ID)
	read.SetPathValue("run", queued["runId"])
	w = httptest.NewRecorder()
	if err := s.handleDraftRewriteState(w, read, user); err != nil || !strings.Contains(w.Body.String(), "Предлагаю созвониться завтра.") {
		t.Fatalf("rewrite state: %s (%v)", w.Body.String(), err)
	}
	before, err := s.getMessage(ctx, "u1", message.ID)
	if err != nil || before.Attachment.Preview != "Первый текст." {
		t.Fatalf("draft changed before sending: %+v, %v", before, err)
	}
	edited := "Предлагаю созвониться в четверг."
	var sent []string
	s.d.SendTelegram = func(_ context.Context, owner, chat, text string) error {
		sent = append(sent, owner+"/"+chat+"/"+text)
		if len(sent) == 1 {
			if _, err := s.CompleteMessageAction(ctx, owner, message.ID, "ack", ""); err != nil {
				t.Fatalf("parallel acknowledgement: %v", err)
			}
			if _, err := s.completeMessageAction(ctx, owner, message.ID, "send", "", &edited); err == nil {
				t.Fatal("duplicate send was accepted while the first was reserved")
			}
		}
		return nil
	}
	for i := 0; i < 2; i++ {
		msg, err := s.completeMessageAction(ctx, "u1", message.ID, "send", "", &edited)
		if err != nil || !msg.Actions[0].Done || msg.Attachment.Preview != edited || msg.Result.Text != edited {
			t.Fatalf("sent draft: %+v, %v", msg, err)
		}
	}
	if len(sent) != 1 || sent[0] != "u1/42/"+edited {
		t.Fatalf("delivered: %q", sent)
	}
}
