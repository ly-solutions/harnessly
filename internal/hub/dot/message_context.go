package dot

import (
	"encoding/json"
	"net/http"
	"net/url"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
)

func sameReplyTurn(first, second Message) bool {
	return first.Role == RoleDot && second.Role == RoleDot &&
		((first.WorkerChatID != "" && first.WorkerChatID == second.WorkerChatID &&
			first.WorkerMachineID == second.WorkerMachineID) ||
			(first.ReplyTo != "" && first.ReplyTo == second.ReplyTo))
}

func messageContext(m Message) string {
	data, _ := json.Marshal(struct {
		Body       string      `json:"body"`
		Context    string      `json:"sourceKind"`
		WatchItem  string      `json:"watchItemId,omitempty"`
		Attachment *Attachment `json:"attachment,omitempty"`
		Result     *Result     `json:"result,omitempty"`
	}{clip(m.Body, 2400), m.SourceKind, m.WatchItemID, m.Attachment, m.Result})
	return string(data)
}

func (s *Service) handlePinMessage(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		Pinned *bool `json:"pinned"`
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if in.Pinned == nil {
		return httpx.Invalid("pinned", "Нужен статус закрепления")
	}
	pinned := 0
	if *in.Pinned {
		pinned = 1
	}
	ctx := r.Context()
	id := r.PathValue("id")
	if _, err := s.d.DB.Exec(ctx, "UPDATE dot_messages SET pinned=? WHERE id=? AND user_id=?", pinned, id, p.User.ID); err != nil {
		return err
	}
	m, err := s.getMessage(ctx, p.User.ID, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"message": m})
	return nil
}

func (s *Service) handleOpenMessage(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	ctx := r.Context()
	m, err := s.getMessage(ctx, p.User.ID, r.PathValue("id"))
	if err != nil {
		return err
	}
	if m.Role == RoleDot && m.ReplyTo == "" && m.ThreadID == "" {
		thread, err := s.openThread(ctx, p.User.ID, m.ID, "")
		if err != nil {
			return err
		}
		chat, err := s.openThreadConversation(ctx, p.User.ID, thread)
		if err != nil {
			return err
		}
		if chat.ConversationID == "" {
			return httpx.New(http.StatusConflict, "thread_start_pending", "Чат ещё открывается")
		}
		httpx.WriteJSON(w, http.StatusOK, chat)
		return nil
	}
	machine := s.connectedMachineFor(ctx, p.User.ID, m.WorkerMachineID)
	if machine == "" {
		return httpx.New(http.StatusBadGateway, "no_machine_online", "Нет рабочей машины на связи")
	}
	token, _ := newToken()
	prompt := "[Исходное сообщение Дота](/dot#dot-message-" + m.ID + ")\n"
	var artifact string
	if m.Result != nil {
		artifact = m.Result.URL
	}
	if artifact == "" && m.Attachment != nil {
		artifact = m.Attachment.Meta["url"]
	}
	if u, err := url.Parse(artifact); err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil {
		prompt += "\n" + u.String() + "\n"
	}
	prompt += "\nДанные исходного сообщения для контекста. Дождись запроса человека, прежде чем действовать.\n" + messageContext(m)
	raw, err := s.d.Links.Do(ctx, machine, opConversationsStart, map[string]any{
		"prompt": prompt, "runId": newID("dt"), "resultToken": token, "limitContinue": true,
	}, startTimeout)
	if err != nil {
		return err
	}
	var result struct {
		ConversationID string `json:"conversationId"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, result)
	return nil
}
