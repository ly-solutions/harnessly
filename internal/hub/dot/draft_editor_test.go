package dot

import (
	"context"
	"testing"
)

func TestDotEditedDraftIsSentOnce(t *testing.T) {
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
	edited := "Предлагаю созвониться в четверг."
	var sent []string
	s.d.SendTelegram = func(_ context.Context, owner, chat, text string) error {
		sent = append(sent, owner+"/"+chat+"/"+text)
		if len(sent) == 1 {
			if _, err := s.completeMessageAction(ctx, owner, message.ID, "ack", "", nil); err != nil {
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
