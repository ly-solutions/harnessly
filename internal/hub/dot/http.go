package dot

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// Mount registers all Dot HTTP routes on mux.
// Every person route is gated by auth.Require and the rollout switch `hub-dot` (returns 404 when off).
func (s *Service) Mount(mux *http.ServeMux) {
	s.mountReplay(mux)
	s.mountCases(mux)
	s.mountGraph(mux)
	mux.Handle("POST /api/dot/sources/{id}", s.d.Require(s.withGate(s.handleSourceAction)))
	mux.Handle("GET /api/dot/state", s.d.Require(s.withGate(s.handleState)))
	mux.Handle("POST /api/dot/read", s.d.Require(s.withGate(s.handleMarkRead)))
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
	mux.Handle("POST /api/dot/messages/{id}/prepared-action/confirm", s.d.Require(s.withGate(s.handleConfirmPreparedAction)))
	mux.Handle("POST /api/dot/messages/{id}/feedback", s.d.Require(s.withGate(s.handleFeedback)))
	mux.Handle("DELETE /api/dot/messages/{id}/feedback", s.d.Require(s.withGate(s.handleFeedback)))
	mux.Handle("GET /api/dot/messages/{id}/tags", s.d.Require(s.withGate(s.handleListCardTags)))
	mux.Handle("POST /api/dot/messages/{id}/tags", s.d.Require(s.withGate(s.handleAddCardTag)))
	mux.Handle("DELETE /api/dot/messages/{id}/tags/{tag}", s.d.Require(s.withGate(s.handleRemoveCardTag)))
	mux.Handle("GET /api/dot/profile", s.d.Require(s.withGate(s.handleGetProfile)))
	mux.Handle("PUT /api/dot/profile", s.d.Require(s.withGate(s.handlePutProfile)))
	mux.Handle("POST /api/dot/profile/consent", s.d.Require(s.withGate(s.handleProfileConsent)))
	mux.Handle("GET /api/dot/profile/onboarding-prompt", s.d.Require(s.withGate(s.handleOnboardingPrompt)))
	mux.Handle("GET /api/dot/model-chains", s.d.Require(s.withGate(s.handleGetModelChains)))
	mux.Handle("PUT /api/dot/model-chains", s.d.Require(s.withGate(s.handlePutModelChains)))
	mux.Handle("GET /api/dot/routine-styles", s.d.Require(s.withGate(s.handleListRoutineStyles)))
	mux.Handle("GET /api/dot/runs/{id}/evidence", s.d.Require(s.withGate(s.handleListRunEvidence)))
	mux.Handle("POST /api/dot/watchers/{id}/schedule", s.d.Require(s.withGate(s.handleUpdateWatcherSchedule)))
	mux.Handle("POST /api/dot/watch", s.d.Require(s.withGate(s.handleCreateWatch)))
	mux.Handle("PATCH /api/dot/watch/{id}", s.d.Require(s.withGate(s.handleUpdateWatch)))
	mux.Handle("DELETE /api/dot/watch/{id}", s.d.Require(s.withGate(s.handleDeleteWatch)))
	mux.Handle("POST /api/dot/watch/{id}/version", s.d.Require(s.withGate(s.handleWatchVersion)))
	mux.Handle("POST /api/dot/watch/{id}/links", s.d.Require(s.withGate(s.handleAddLink)))
	s.mountWatchers(mux)
	mux.Handle("GET /api/dot/rules", s.d.Require(s.withGate(s.handleListRules)))
	mux.Handle("POST /api/dot/rules", s.d.Require(s.withGate(s.handleCreateRule)))
	mux.Handle("PATCH /api/dot/rules/settings", s.d.Require(s.withGate(s.handleUpdateRuleSettings)))
	mux.Handle("PATCH /api/dot/rules/{id}", s.d.Require(s.withGate(s.handleUpdateRule)))
	mux.Handle("DELETE /api/dot/rules/{id}", s.d.Require(s.withGate(s.handleDeleteRule)))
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
	paused, readThrough, err := s.feedSettings(ctx, p.User.ID)
	if err != nil {
		return err
	}
	active, err := s.ActiveSlotCount(ctx, p.User.ID)
	if err != nil {
		return err
	}
	query := r.URL.Query()
	msgs, windowStart, unreadAfterWindow, err := s.feedMessages(ctx, p.User.ID, readThrough, query.Get("from"), query.Get("tail") == "1")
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
	rules, err := s.ListRules(ctx, p.User.ID)
	if err != nil {
		return err
	}
	var watched *int
	if n, err := s.watchedSources(ctx, p.User.ID); err != nil {
		s.d.Log.Warn("dot could not count the sources", "error", err)
	} else {
		watched = &n
	}
	httpx.WriteJSON(w, http.StatusOK, StateResponse{
		Watched:           watched,
		ReadThrough:       readThrough,
		WindowStart:       windowStart,
		UnreadAfterWindow: unreadAfterWindow,
		Threads:           threads,
		Paused:            paused,
		ActiveSlots:       active,
		MaxSlots:          MaxActiveSlotsPerUser,
		Messages:          msgs,
		WatchItems:        items,
		Rules:             rules,
		RulePresets:       DefaultRulePresets(),
		WorkStepFloor:     s.WorkStepFloorForUser(ctx, p.User.ID),
		Sources:           s.sourceRows(ctx, p.User.ID),
		PinnedMessages:    pinned,
		Activity:          s.activity(ctx, p.User.ID, active),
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
	// A reply to Metis's questions: matched answers are knowledge at once, no run needed.
	if ack, ok := s.answerFromReply(ctx, p.User.ID, original.ID, text); ok {
		reply, err := s.AppendMessage(ctx, Message{UserID: p.User.ID, Role: RoleDot, Body: ack, ReplyTo: userMsg.ID, SourceKind: SourceOwn, CreatedAt: userMsg.CreatedAt + 1})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusCreated, map[string]any{"message": userMsg, "reply": reply, "runId": ""})
		return nil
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

	// Include recent chat history plus recent direct user<->Metis exchanges so noisy feed cards never push the
	// person's own earlier messages out of conversational context.
	promptCtx := text
	if recent, err := s.recentConversationHistory(ctx, p.User.ID, userMsg.ID); err == nil && len(recent) > 0 {
		var sb strings.Builder
		sb.WriteString("Последние сообщения в чате с Дотом (от старых к новым):\n")
		for _, m := range recent {
			who := "Человек"
			if m.Role == RoleDot {
				who = "Дот"
			}
			when := ""
			if m.CreatedAt > 0 {
				when = " [" + time.UnixMilli(m.CreatedAt).In(msk).Format("02.01 15:04") + "]"
			}
			sb.WriteString("- ")
			sb.WriteString(who)
			sb.WriteString(when)
			sb.WriteString(": ")
			sb.WriteString(clip(m.Body, 600))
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

func (s *Service) handleListRules(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	rules, err := s.ListRules(r.Context(), p.User.ID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"rules":         rules,
		"presets":       DefaultRulePresets(),
		"workStepFloor": s.WorkStepFloorForUser(r.Context(), p.User.ID),
	})
	return nil
}

func (s *Service) handleCreateRule(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		PresetKey   string `json:"presetKey"`
		Title       string `json:"title"`
		Instruction string `json:"instruction"`
		Scope       string `json:"scope"`
		Enabled     *bool  `json:"enabled"`
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	rule, err := s.UpsertRule(r.Context(), p.User.ID, Rule{
		PresetKey:   in.PresetKey,
		Title:       in.Title,
		Instruction: in.Instruction,
		Scope:       in.Scope,
		Enabled:     enabled,
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"rule": rule})
	return nil
}

func (s *Service) handleUpdateRule(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in RulePatch
	if err := readJSON(r, &in); err != nil {
		return err
	}
	rule, err := s.UpdateRule(r.Context(), p.User.ID, r.PathValue("id"), in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"rule": rule})
	return nil
}

func (s *Service) handleDeleteRule(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	if err := s.DeleteRule(r.Context(), p.User.ID, r.PathValue("id")); err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Service) handleUpdateRuleSettings(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		WorkStepFloor int `json:"workStepFloor"`
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	floor, err := s.SetWorkStepFloor(r.Context(), p.User.ID, in.WorkStepFloor)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"workStepFloor": floor})
	return nil
}

// recentConversationHistory returns up to 15 recent feed messages plus the last 6 direct person<->Metis exchanges
// (within 72h) so a burst of proactive feed cards never wipes the person's own earlier messages out of context.
func (s *Service) recentConversationHistory(ctx context.Context, userID, excludeID string) ([]Message, error) {
	recent, err := s.ListMessages(ctx, userID, 15)
	if err != nil {
		return nil, err
	}
	byID := map[string]Message{}
	for _, m := range recent {
		if m.ID == excludeID {
			continue
		}
		byID[m.ID] = m
	}
	if s.d.DB != nil {
		since := store.Ms(s.d.Now().Add(-72 * time.Hour))
		direct, err := s.listMessages(ctx, `SELECT `+messageColumns+` FROM (
			SELECT * FROM dot_messages
			WHERE user_id = ? AND thread_id IS NULL AND created_at >= ?
			  AND (role = ? OR reply_to IN (SELECT id FROM dot_messages WHERE user_id = ? AND role = ? AND created_at >= ?))
			ORDER BY created_at DESC, id DESC LIMIT 6
		) sub ORDER BY created_at, id`, userID, since, RoleUser, userID, RoleUser, since)
		if err == nil {
			for _, m := range direct {
				if m.ID == excludeID {
					continue
				}
				byID[m.ID] = m
			}
		}
	}
	out := make([]Message, 0, len(byID))
	for _, m := range byID {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}
