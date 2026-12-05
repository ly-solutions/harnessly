package dot

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
)

// Mount registers all Dot HTTP routes on mux.
// Every person route is gated by auth.Require and the rollout switch `hub-dot` (returns 404 when off).
func (s *Service) Mount(mux *http.ServeMux) {
	s.mountReplay(mux)
	mux.Handle("POST /api/dot/sources/{id}", s.d.Require(s.withGate(s.handleSourceAction)))
	mux.Handle("GET /api/dot/state", s.d.Require(s.withGate(s.handleState)))
	mux.Handle("POST /api/dot/messages", s.d.Require(s.withGate(s.handlePostMessage)))
	mux.Handle("POST /api/dot/messages/{id}/open", s.d.Require(s.withGate(s.handleOpenMessage)))
	mux.Handle("PATCH /api/dot/messages/{id}", s.d.Require(s.withGate(s.handlePinMessage)))
	mux.Handle("GET /api/dot/messages/{id}/thread", s.d.Require(s.withGate(s.handleReadThread)))
	mux.Handle("POST /api/dot/messages/{id}/thread", s.d.Require(s.withGate(s.handleWriteThread)))
	mux.Handle("POST /api/dot/messages/{id}/thread/conversation", s.d.Require(s.withGate(s.handleOpenThreadConversation)))
	mux.Handle("POST /api/dot/messages/{id}/thread/summary", s.d.Require(s.withGate(s.handlePublishThreadSummary)))
	mux.Handle("POST /api/dot/messages/{id}/watch-choice", s.d.Require(s.withGate(s.handleWatchChoice)))
	mux.Handle("POST /api/dot/messages/{id}/draft", s.d.Require(s.withGate(s.handleRewriteDraft)))
	mux.Handle("GET /api/dot/messages/{id}/draft/{run}", s.d.Require(s.withGate(s.handleDraftRewriteState)))
	mux.Handle("POST /api/dot/messages/{id}/action", s.d.Require(s.withGate(s.handleMessageAction)))
	mux.Handle("POST /api/dot/watch", s.d.Require(s.withGate(s.handleCreateWatch)))
	mux.Handle("PATCH /api/dot/watch/{id}", s.d.Require(s.withGate(s.handleUpdateWatch)))
	mux.Handle("DELETE /api/dot/watch/{id}", s.d.Require(s.withGate(s.handleDeleteWatch)))
	mux.Handle("POST /api/dot/watch/{id}/version", s.d.Require(s.withGate(s.handleWatchVersion)))
	mux.Handle("POST /api/dot/watch/{id}/links", s.d.Require(s.withGate(s.handleAddLink)))
	mux.Handle("POST /api/dot/pause", s.d.Require(s.withGate(s.handlePause)))
	mux.Handle("POST /api/dot/ingest", s.d.Require(s.withGate(s.handleIngest)))
	// Worker callback authenticates via its one-time per-run resultToken hash.
	mux.Handle("POST /api/dot/worker/report", httpx.Handler(s.handleWorkerReport))
}

func (s *Service) withGate(fn func(http.ResponseWriter, *http.Request, *auth.Principal) error) func(http.ResponseWriter, *http.Request, *auth.Principal) error {
	return func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		if s.d.Gate != nil && !s.d.Gate.On(r.Context(), Switch, p.User.Email, "") {
			return httpx.New(http.StatusNotFound, "not_found", "Страница не найдена")
		}
		return fn(w, r, p)
	}
}

func readJSON(r *http.Request, dst any) error {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		return httpx.New(http.StatusBadRequest, "bad_body", "Не удалось прочитать тело запроса")
	}
	if len(body) > maxBodyBytes {
		return httpx.New(http.StatusRequestEntityTooLarge, "body_too_large", "Слишком большой запрос")
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return httpx.New(http.StatusBadRequest, "bad_json", "Некорректный JSON")
	}
	return nil
}

func (s *Service) handleState(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	ctx := r.Context()
	paused, err := s.IsPaused(ctx, p.User.ID)
	if err != nil {
		return err
	}
	active, err := s.ActiveSlotCount(ctx, p.User.ID)
	if err != nil {
		return err
	}
	msgs, err := s.ListMessages(ctx, p.User.ID, maxMessagesOut)
	if err != nil {
		return err
	}
	items, err := s.ListWatchItems(ctx, p.User.ID)
	if err != nil {
		return err
	}
	pinned, err := s.listPinnedMessages(ctx, p.User.ID)
	if err != nil {
		return err
	}
	if err := s.showWatchSelectionFailures(ctx, p.User.ID, msgs); err != nil {
		return err
	}
	threads, err := s.threadSummaries(ctx, p.User.ID, msgs)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, StateResponse{
		Threads:        threads,
		Paused:         paused,
		ActiveSlots:    active,
		MaxSlots:       MaxActiveSlotsPerUser,
		Messages:       msgs,
		WatchItems:     items,
		Sources:        s.sourceRows(ctx, p.User.ID),
		PinnedMessages: pinned,
		Activity:       s.activity(ctx, p.User.ID, active),
	})
	return nil
}

func (s *Service) handlePostMessage(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		Body       string `json:"body"`
		ReplyTo    string `json:"replyTo,omitempty"`
		ReplyTopic *int   `json:"replyTopic,omitempty"`
		ReplyWhole bool   `json:"replyWhole,omitempty"`
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	text := strings.TrimSpace(in.Body)
	if text == "" {
		return httpx.New(http.StatusBadRequest, "empty_body", "Напишите сообщение Метису")
	}
	ctx := r.Context()
	var original Message
	if in.ReplyTo != "" {
		var err error
		original, err = s.getMessage(ctx, p.User.ID, in.ReplyTo)
		if err != nil {
			return err
		}
	}

	var topic *ResultTopic
	if in.ReplyTopic != nil {
		i := *in.ReplyTopic
		if in.ReplyWhole || original.Result == nil || original.Result.Kind != "digest" || i < 0 || i >= len(original.Result.Topics) {
			return httpx.Invalid("replyTopic", "Раздел сообщения не найден")
		}
		topic = &original.Result.Topics[i]
	}

	userMsg, err := s.AppendMessage(ctx, Message{
		UserID:     p.User.ID,
		Role:       RoleUser,
		Body:       text,
		ReplyTo:    original.ID,
		SourceKind: SourceOwn,
	})
	if err != nil {
		return err
	}
	related := original.Body
	answer, replyErr := s.replyScout(ctx, p.User.ID, text, related)
	if replyErr != nil {
		s.d.Log.Warn("dot source control failed", "error", replyErr)
		answer = "Не удалось изменить опрос. Текущее состояние можно посмотреть, спросив «за чем следишь?»."
	}
	if answer != "" {
		reply, err := s.AppendMessage(ctx, Message{UserID: p.User.ID, Role: RoleDot, Body: answer, ReplyTo: userMsg.ID, SourceKind: SourceOwn, CreatedAt: userMsg.CreatedAt + 1})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusCreated, map[string]any{"message": userMsg, "reply": reply, "runId": ""})
		return nil
	}
	// Deterministically link any mentioned issue/MR/board to an existing active case (never silently creates a case).
	_, _ = s.AutoLinkText(ctx, p.User.ID, RefChat, "dot:"+userMsg.ID, "Чат с Метисом", text, text)

	// Include recent chat history so Dot has conversational continuity when replying.
	promptCtx := text
	if recent, err := s.ListMessages(ctx, p.User.ID, 8); err == nil && len(recent) > 1 {
		var sb strings.Builder
		sb.WriteString("Последние сообщения в чате с Дотом:\n")
		for _, m := range recent[:len(recent)-1] {
			who := "Человек"
			if m.Role == RoleDot {
				who = "Дот"
			}
			sb.WriteString("- ")
			sb.WriteString(who)
			sb.WriteString(": ")
			sb.WriteString(clip(m.Body, 400))
			sb.WriteString("\n")
		}
		sb.WriteString("\nНовое сообщение человека:\n")
		sb.WriteString(text)
		promptCtx = sb.String()
	}

	if original.ID != "" {
		promptCtx += "\nПользователь отвечает на эту строку Дота (контекст):\n" + messageContext(original)
		if topic != nil {
			data, _ := json.Marshal(topic)
			promptCtx += "\nОтвет адресован только этому разделу:\n" + string(data)
		}
		if in.ReplyWhole {
			promptCtx += "\nОтвет адресован всему сообщению, включая его продолжение."
			messages, _ := s.ListMessages(ctx, p.User.ID, maxMessagesOut)
			previous := original
			found := false
			for _, message := range messages {
				if !found {
					found = message.ID == original.ID
					continue
				}
				if !sameReplyTurn(previous, message) {
					break
				}
				promptCtx += "\n" + messageContext(message)
				previous = message
			}
		}
	}
	promptCtx += "\nСостояние источников и ожиданий в хабе:\n" + s.scoutContextForReply(ctx, p.User.ID)
	promptCtx += "\nДля опросов используй trigger_add с draft или replace. Для ожидания используй инструменты ожиданий Дота."

	// Queue a responsive worker run so the person's machine can act on it.
	run, err := s.QueueRun(ctx, p.User.ID, TriggerUserReply, SourceOwn, "reply:"+userMsg.ID, "", promptCtx)
	if err != nil {
		return err
	}
	// Best-effort immediate async dispatch so the HTTP reply returns immediately.
	s.dispatchAsync()

	httpx.WriteJSON(w, http.StatusCreated, map[string]any{
		"message": userMsg,
		"runId":   run.ID,
	})
	return nil
}

func (s *Service) handleMessageAction(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		ActionID  string  `json:"actionId"`
		DoneText  string  `json:"doneText,omitempty"`
		DraftText *string `json:"draftText,omitempty"`
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if strings.TrimSpace(in.ActionID) == "" {
		return httpx.New(http.StatusBadRequest, "empty_action", "Укажите actionId")
	}
	msg, err := s.completeMessageAction(r.Context(), p.User.ID, r.PathValue("id"), in.ActionID, in.DoneText, in.DraftText)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"message": msg})
	return nil
}

func (s *Service) handleCreateWatch(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in WatchItem
	if err := readJSON(r, &in); err != nil {
		return err
	}
	item, err := s.CreateWatchItem(r.Context(), p.User.ID, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, item)
	return nil
}

func (s *Service) handleUpdateWatch(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var patch WatchPatch
	if err := readJSON(r, &patch); err != nil {
		return err
	}
	item, err := s.UpdateWatchItem(r.Context(), p.User.ID, r.PathValue("id"), patch)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, item)
	return nil
}

func (s *Service) handleDeleteWatch(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	if err := s.DeleteWatchItem(r.Context(), p.User.ID, r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Service) handleAddLink(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in ItemLink
	if err := readJSON(r, &in); err != nil {
		return err
	}
	ln, err := s.AddItemLink(r.Context(), p.User.ID, r.PathValue("id"), in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, ln)
	return nil
}

func (s *Service) handlePause(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		Paused bool `json:"paused"`
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if err := s.SetPaused(r.Context(), p.User.ID, in.Paused); err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"paused": in.Paused})
	return nil
}

func (s *Service) handleIngest(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var ev DeltaEvent
	if err := readJSON(r, &ev); err != nil {
		return err
	}
	dec, run, err := s.IngestDelta(r.Context(), p.User.ID, ev)
	if err != nil {
		return err
	}
	resp := map[string]any{"decision": dec}
	if run != nil {
		resp["run"] = run
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
	return nil
}

func (s *Service) handleWorkerReport(w http.ResponseWriter, r *http.Request) error {
	var rep WorkerReport
	if err := readJSON(r, &rep); err != nil {
		return err
	}
	msg, err := s.HandleReport(r.Context(), rep)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "message": msg})
	return nil
}

func (s *Service) handleWatchVersion(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		Version int64 `json:"version"`
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	if in.Version < 1 {
		return httpx.Invalid("version", "Укажите номер версии")
	}
	if err := s.rollbackWatch(r.Context(), p.User.ID, r.PathValue("id"), in.Version); err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]int64{"version": in.Version})
	return nil
}
