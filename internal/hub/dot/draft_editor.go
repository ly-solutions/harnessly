package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

const maxDraftText = 4000

// Lock only the database update, never the network send. An outstanding reservation stops concurrent sends.
func (s *Service) editLockedMessageAction(ctx context.Context, owner, id, actionID, kind string, edit func(*Message, *ActionButton) error) (Message, error) {
	var message Message
	err := s.d.DB.TxRetry(ctx, func(tx store.Store) error {
		q := tx.Q()
		lock := ""
		if s.d.DB.Driver() == store.Postgres {
			lock = " FOR UPDATE"
		}
		m, err := scanMessage(q.QueryRow(ctx, "SELECT "+messageColumns+" FROM dot_messages WHERE id=? AND user_id=?"+lock, id, owner))
		if errors.Is(err, sql.ErrNoRows) {
			return httpx.New(http.StatusNotFound, "not_found", "Сообщение не найдено")
		}
		if err != nil {
			return err
		}
		for i := range m.Actions {
			if m.Actions[i].ID != actionID || m.Actions[i].Kind != kind {
				continue
			}
			if err := edit(&m, &m.Actions[i]); err != nil {
				return err
			}
			actions, err := json.Marshal(m.Actions)
			if err != nil {
				return err
			}
			attachment, err := json.Marshal(m.Attachment)
			if err != nil {
				return err
			}
			result, err := json.Marshal(m.Result)
			if err != nil {
				return err
			}
			if _, err := q.Exec(ctx, `UPDATE dot_messages SET actions_json=?, attachment_json=?, result_json=?
				WHERE id=? AND user_id=?`, string(actions), string(attachment), string(result), id, owner); err != nil {
				return err
			}
			message = m
			return nil
		}
		return httpx.New(http.StatusNotFound, "action_not_found", "Действие не найдено")
	})
	return message, err
}

func (s *Service) sendDraft(ctx context.Context, owner, id, actionID, doneText string, edited *string) (Message, error) {
	var chat, text string
	claimed, err := s.editLockedMessageAction(ctx, owner, id, actionID, "send_tg", func(m *Message, action *ActionButton) error {
		chat, text = "", ""
		if m.caseRetired {
			return retiredCardError()
		}
		if action.Done {
			return nil
		}
		if action.Sending {
			return httpx.New(http.StatusConflict, "sending", "Черновик уже отправляется")
		}
		if m.Attachment != nil && m.Attachment.Kind == "draft" {
			chat, text = m.Attachment.Meta["telegramChat"], m.Attachment.Preview
		} else if d := findDigestDraft(m, actionID); d != nil {
			chat = firstNonEmpty(strings.TrimSpace(action.Payload), strings.TrimSpace(d.ChatID))
			text = d.Text
		}
		if edited != nil {
			text = *edited
		} else {
			text = strings.TrimSpace(text)
		}
		chat = strings.TrimSpace(chat)
		if chat == "" || s.d.SendTelegram == nil || strings.TrimSpace(text) == "" || utf8.RuneCountInString(text) > maxDraftText {
			return httpx.Invalid("draftText", "Нужны получатель и непустой текст черновика")
		}
		action.Sending = true
		return nil
	})
	if err != nil || chat == "" {
		return claimed, err
	}
	// The click authorizes this exact text for the recipient already bound to the draft.
	deliveryErr := s.d.SendTelegram(ctx, owner, chat, text)
	final, err := s.editLockedMessageAction(context.WithoutCancel(ctx), owner, id, actionID, "send_tg", func(m *Message, action *ActionButton) error {
		action.Sending = false
		if deliveryErr == nil {
			if m.Attachment != nil {
				m.Attachment.Preview = text
			}
			if m.Result != nil && m.Result.Kind == "message" {
				m.Result.Text = text
			}
			if d := findDigestDraft(m, actionID); d != nil {
				d.Text = text
			}
			action.Done = true
			if doneText != "" {
				action.DoneText = doneText
			} else if action.DoneText == "" {
				action.DoneText = "Отправлено"
			}
		}
		return nil
	})
	if err != nil {
		return Message{}, err
	}
	if deliveryErr != nil {
		return Message{}, httpx.New(http.StatusBadGateway, "telegram_send_failed", "Не удалось отправить в Telegram: "+deliveryErr.Error())
	}
	if final.WatchItemID != "" {
		status := StatusDone
		s.noted(s.UpdateWatchItem(ctx, owner, final.WatchItemID, WatchPatch{Status: &status}))
	}
	return final, nil
}
