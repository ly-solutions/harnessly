package dot

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func newID(prefix string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

func newToken() (raw, hash string) {
	var b [24]byte
	_, _ = rand.Read(b[:])
	raw = hex.EncodeToString(b[:])
	sum := sha256.Sum256([]byte(raw))
	return raw, hex.EncodeToString(sum[:])
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// IsPaused returns whether the person paused background Dot work.
func (s *Service) IsPaused(ctx context.Context, userID string) (bool, error) {
	var p int
	err := s.d.DB.QueryRow(ctx, `SELECT paused FROM dot_settings WHERE user_id = ?`, userID).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return p != 0, nil
}

// SetPaused updates the person's kill-switch and cancels queued runs when paused.
func (s *Service) SetPaused(ctx context.Context, userID string, paused bool) error {
	now := store.Ms(s.d.Now())
	val := 0
	if paused {
		val = 1
	}
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO dot_settings (user_id, paused, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET paused = excluded.paused, updated_at = excluded.updated_at`,
		userID, val, now); err != nil {
		return err
	}
	if paused {
		_, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status = ?, error = ?, finished_at = ?
			WHERE user_id = ? AND status = ? AND COALESCE(accepted_as,'')='' AND NOT (`+explicitSQL("")+`)`, RunSkipped, "paused_by_user", now, userID, RunQueued)
		return err
	}
	return nil
}

// CreateWatchItem adds a reminder or 1-level case in dot_watch_items.
func (s *Service) CreateWatchItem(ctx context.Context, userID string, in WatchItem) (WatchItem, error) {
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		return WatchItem{}, httpx.New(http.StatusBadRequest, "empty_title", "Укажите название напоминания или дела")
	}
	if in.Kind == "" {
		in.Kind = KindReminder
	}
	if in.Kind != KindReminder && in.Kind != KindCase {
		return WatchItem{}, httpx.New(http.StatusBadRequest, "bad_kind", "Тип должен быть reminder или case")
	}
	in.SourceKind = NormalizeSourceKind("", in.SourceKind)
	in.ParentID = strings.TrimSpace(in.ParentID)
	if in.ParentID != "" {
		if in.Kind != KindCase {
			return WatchItem{}, httpx.New(http.StatusBadRequest, "bad_parent", "Вложенность поддерживается только для дел (case)")
		}
		var grandParent string
		err := s.d.DB.QueryRow(ctx, `SELECT parent_id FROM dot_watch_items WHERE id = ? AND user_id = ?`, in.ParentID, userID).Scan(&grandParent)
		if errors.Is(err, sql.ErrNoRows) {
			return WatchItem{}, httpx.New(http.StatusNotFound, "parent_not_found", "Родительское дело не найдено")
		}
		if err != nil {
			return WatchItem{}, err
		}
		if grandParent != "" {
			return WatchItem{}, httpx.New(http.StatusBadRequest, "nesting_too_deep", "Максимальная вложенность — один уровень")
		}
	}
	now := store.Ms(s.d.Now())
	item := WatchItem{
		ID:          newID("dw"),
		UserID:      userID,
		Kind:        in.Kind,
		ParentID:    in.ParentID,
		Title:       in.Title,
		Notes:       strings.TrimSpace(in.Notes),
		ExternalRef: strings.TrimSpace(in.ExternalRef),
		SourceKind:  in.SourceKind,
		Status:      StatusActive,
		WakeAt:      in.WakeAt,
		ExpiresAt:   in.ExpiresAt,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO dot_watch_items
		(id, user_id, kind, parent_id, title, notes, external_ref, source_kind, status, wake_at, expires_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		item.ID, item.UserID, item.Kind, item.ParentID, item.Title, item.Notes, item.ExternalRef,
		item.SourceKind, item.Status, item.WakeAt, item.ExpiresAt, item.CreatedAt, item.UpdatedAt); err != nil {
		return WatchItem{}, err
	}
	return item, nil
}

// WatchPatch updates mutable fields on a WatchItem.
type WatchPatch struct {
	Paused      *bool   `json:"paused,omitempty"`
	Title       *string `json:"title,omitempty"`
	Notes       *string `json:"notes,omitempty"`
	Status      *string `json:"status,omitempty"`
	WakeAt      *int64  `json:"wakeAt,omitempty"`
	ExternalRef *string `json:"externalRef,omitempty"`
}

// UpdateWatchItem patches status, wake_at, title, or notes on a person's watch item.
func (s *Service) UpdateWatchItem(ctx context.Context, userID, id string, p WatchPatch) (WatchItem, error) {
	if p.Paused != nil {
		return s.setWatchPaused(ctx, userID, id, *p.Paused)
	}
	item, err := s.GetWatchItem(ctx, userID, id)
	if err != nil {
		return WatchItem{}, err
	}
	if p.Title != nil {
		t := strings.TrimSpace(*p.Title)
		if t == "" {
			return WatchItem{}, httpx.New(http.StatusBadRequest, "empty_title", "Название не может быть пустым")
		}
		item.Title = t
	}
	if p.Notes != nil {
		item.Notes = strings.TrimSpace(*p.Notes)
	}
	if p.ExternalRef != nil {
		item.ExternalRef = strings.TrimSpace(*p.ExternalRef)
	}
	if p.WakeAt != nil {
		item.WakeAt = *p.WakeAt
	}
	if p.Status != nil {
		st := strings.TrimSpace(*p.Status)
		switch st {
		case StatusActive, StatusFired, StatusDone, StatusArchived:
			item.Status = st
			if item.Kind == KindReminder && (st == StatusFired || st == StatusDone) && item.ExpiresAt == 0 {
				item.ExpiresAt = store.Ms(s.d.Now().Add(ReminderTTL))
			}
		default:
			return WatchItem{}, httpx.New(http.StatusBadRequest, "bad_status", "Неизвестный статус")
		}
	}
	item.UpdatedAt = store.Ms(s.d.Now())
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_watch_items
		SET title = ?, notes = ?, external_ref = ?, status = ?, wake_at = ?, expires_at = ?, updated_at = ?
		WHERE id = ? AND user_id = ?`,
		item.Title, item.Notes, item.ExternalRef, item.Status, item.WakeAt, item.ExpiresAt, item.UpdatedAt, id, userID); err != nil {
		return WatchItem{}, err
	}
	return item, nil
}

// DeleteWatchItem removes a person's watch item (and cascades its item_links).
func (s *Service) DeleteWatchItem(ctx context.Context, userID, id string) error {
	if strings.HasPrefix(id, "dw_routine_") {
		return s.pauseRoutineWatch(ctx, userID, id)
	}
	res, err := s.d.DB.Exec(ctx, `DELETE FROM dot_watch_items WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return httpx.New(http.StatusNotFound, "not_found", "Запись не найдена")
	}
	return nil
}

// GetWatchItem reads one watch item owned by userID.
func (s *Service) GetWatchItem(ctx context.Context, userID, id string) (WatchItem, error) {
	var it WatchItem
	err := s.d.DB.QueryRow(ctx, `SELECT id, user_id, kind, parent_id, title, notes, external_ref, source_kind, status, wake_at, expires_at, created_at, updated_at, `+watchPausedExpr+`
		FROM dot_watch_items WHERE id = ? AND user_id = ?`, id, userID).Scan(
		&it.ID, &it.UserID, &it.Kind, &it.ParentID, &it.Title, &it.Notes, &it.ExternalRef,
		&it.SourceKind, &it.Status, &it.WakeAt, &it.ExpiresAt, &it.CreatedAt, &it.UpdatedAt, &it.Paused)
	if errors.Is(err, sql.ErrNoRows) {
		return WatchItem{}, httpx.New(http.StatusNotFound, "not_found", "Запись не найдена")
	}
	if err != nil {
		return WatchItem{}, err
	}
	links, err := s.ListItemLinks(ctx, userID, it.ID)
	if err != nil {
		return WatchItem{}, err
	}
	it.Links = links
	return it, nil
}

// ListWatchItems lists active & recently fired watch items for userID with their links attached.
func (s *Service) ListWatchItems(ctx context.Context, userID string) ([]WatchItem, error) {
	rows, err := s.d.DB.Query(ctx, `SELECT id, user_id, kind, parent_id, title, notes, external_ref, source_kind, status, wake_at, expires_at, created_at, updated_at,
 EXISTS (SELECT 1 FROM dot_expectations WHERE item_id = dot_watch_items.id), `+watchPausedExpr+`
		FROM dot_watch_items
		WHERE user_id = ? AND status IN (?, ?) AND kind <> 'watcher'
		ORDER BY CASE WHEN wake_at > 0 THEN 0 ELSE 1 END, wake_at ASC, updated_at DESC
		LIMIT ?`, userID, StatusActive, StatusFired, maxWatchItems)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []WatchItem{}
	byID := map[string]int{}
	for rows.Next() {
		var it WatchItem
		if err := rows.Scan(&it.ID, &it.UserID, &it.Kind, &it.ParentID, &it.Title, &it.Notes, &it.ExternalRef,
			&it.SourceKind, &it.Status, &it.WakeAt, &it.ExpiresAt, &it.CreatedAt, &it.UpdatedAt, &it.Expectation, &it.Paused); err != nil {
			return nil, err
		}
		byID[it.ID] = len(items)
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return items, nil
	}
	masks, err := memoryMasks(ctx, s.d.DB, userID, "")
	if err != nil {
		return nil, err
	}
	for i := range items {
		items[i].Notes = masks.project(items[i].ID, items[i].Notes)
	}
	lrows, err := s.d.DB.Query(ctx, `SELECT id, item_id, user_id, ref_kind, ref_id, title, summary_3lines, created_at, updated_at
		FROM dot_item_links WHERE user_id = ? ORDER BY updated_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer lrows.Close()
	for lrows.Next() {
		var ln ItemLink
		if err := lrows.Scan(&ln.ID, &ln.ItemID, &ln.UserID, &ln.RefKind, &ln.RefID, &ln.Title, &ln.Summary3Lines, &ln.CreatedAt, &ln.UpdatedAt); err != nil {
			return nil, err
		}
		if idx, ok := byID[ln.ItemID]; ok {
			items[idx].Links = append(items[idx].Links, ln)
		}
	}
	return items, lrows.Err()
}

// AddItemLink attaches (or updates by ref_kind+ref_id) a stable link and 3-line summary to a watch item.
func (s *Service) AddItemLink(ctx context.Context, userID, itemID string, in ItemLink) (ItemLink, error) {
	if _, err := s.GetWatchItem(ctx, userID, itemID); err != nil {
		return ItemLink{}, err
	}
	in.RefKind = strings.TrimSpace(in.RefKind)
	in.RefID = strings.TrimSpace(in.RefID)
	if in.RefKind == "" || in.RefID == "" {
		return ItemLink{}, httpx.New(http.StatusBadRequest, "bad_link", "Нужны refKind и refId")
	}
	now := store.Ms(s.d.Now())
	var existingID string
	err := s.d.DB.QueryRow(ctx, `SELECT id FROM dot_item_links WHERE item_id = ? AND user_id = ? AND ref_kind = ? AND ref_id = ?`,
		itemID, userID, in.RefKind, in.RefID).Scan(&existingID)
	if err == nil && existingID != "" {
		if _, err := s.d.DB.Exec(ctx, `UPDATE dot_item_links SET title = ?, summary_3lines = ?, updated_at = ? WHERE id = ?`,
			strings.TrimSpace(in.Title), strings.TrimSpace(in.Summary3Lines), now, existingID); err != nil {
			return ItemLink{}, err
		}
		return ItemLink{
			ID:            existingID,
			ItemID:        itemID,
			UserID:        userID,
			RefKind:       in.RefKind,
			RefID:         in.RefID,
			Title:         strings.TrimSpace(in.Title),
			Summary3Lines: strings.TrimSpace(in.Summary3Lines),
			UpdatedAt:     now,
		}, nil
	}
	ln := ItemLink{
		ID:            newID("dl"),
		ItemID:        itemID,
		UserID:        userID,
		RefKind:       in.RefKind,
		RefID:         in.RefID,
		Title:         strings.TrimSpace(in.Title),
		Summary3Lines: strings.TrimSpace(in.Summary3Lines),
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO dot_item_links
		(id, item_id, user_id, ref_kind, ref_id, title, summary_3lines, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ln.ID, ln.ItemID, ln.UserID, ln.RefKind, ln.RefID, ln.Title, ln.Summary3Lines, ln.CreatedAt, ln.UpdatedAt); err != nil {
		return ItemLink{}, err
	}
	return ln, nil
}

// ListItemLinks returns links attached to one watch item.
func (s *Service) ListItemLinks(ctx context.Context, userID, itemID string) ([]ItemLink, error) {
	rows, err := s.d.DB.Query(ctx, `SELECT id, item_id, user_id, ref_kind, ref_id, title, summary_3lines, created_at, updated_at
		FROM dot_item_links WHERE item_id = ? AND user_id = ? ORDER BY updated_at DESC`, itemID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ItemLink{}
	for rows.Next() {
		var ln ItemLink
		if err := rows.Scan(&ln.ID, &ln.ItemID, &ln.UserID, &ln.RefKind, &ln.RefID, &ln.Title, &ln.Summary3Lines, &ln.CreatedAt, &ln.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, ln)
	}
	return out, rows.Err()
}

// AutoLinkText deterministically links a conversation/summary to any existing active case
// whose external_ref matches an extracted reference (TCK-/HRN-/MR/board URL). Never silently creates cases.
func (s *Service) AutoLinkText(ctx context.Context, userID, refKind, refID, title, text, summary3Lines string) (int, error) {
	refs := ExtractRefs(title + "\n" + text)
	if len(refs) == 0 {
		return 0, nil
	}
	items, err := s.ListWatchItems(ctx, userID)
	if err != nil {
		return 0, err
	}
	linked := 0
	for _, it := range items {
		if it.Kind != KindCase || it.ExternalRef == "" {
			continue
		}
		for _, r := range refs {
			if strings.EqualFold(it.ExternalRef, r) {
				if _, err := s.AddItemLink(ctx, userID, it.ID, ItemLink{
					RefKind:       refKind,
					RefID:         refID,
					Title:         title,
					Summary3Lines: summary3Lines,
				}); err != nil {
					return linked, err
				}
				linked++
				break
			}
		}
	}
	return linked, nil
}

// AppendMessage inserts a message into the person's Dot chat stream.
func (s *Service) AppendMessage(ctx context.Context, m Message) (Message, error) {
	return s.appendMessage(ctx, s.d.DB, m)
}

func (s *Service) appendMessage(ctx context.Context, db store.Q, m Message) (Message, error) {
	if m.ID == "" {
		m.ID = newID("dm")
	}
	if m.CreatedAt == 0 {
		m.CreatedAt = store.Ms(s.d.Now())
	}
	if m.SourceKind == "" {
		m.SourceKind = SourceOwn
	}
	attJSON := ""
	if m.Attachment != nil {
		b, err := json.Marshal(m.Attachment)
		if err != nil {
			return Message{}, fmt.Errorf("marshal attachment: %w", err)
		}
		attJSON = string(b)
	}
	acts := m.Actions
	if acts == nil {
		acts = []ActionButton{}
	}
	actBytes, err := json.Marshal(acts)
	if err != nil {
		return Message{}, fmt.Errorf("marshal actions: %w", err)
	}
	resultJSON, err := json.Marshal(cleanResult(m.Result))
	if err != nil {
		return Message{}, err
	}
	prepJSON := ""
	if m.PreparedAction != nil {
		m.PreparedAction = s.normalizePreparedActionForUser(ctx, m.UserID, m.PreparedAction)
		if m.PreparedAction != nil {
			b, err := json.Marshal(m.PreparedAction)
			if err != nil {
				return Message{}, fmt.Errorf("marshal prepared action: %w", err)
			}
			prepJSON = string(b)
		}
	}
	cardHidden := 0
	if m.CardHidden {
		cardHidden = 1
	}
	if _, err := db.Exec(ctx, `INSERT INTO dot_messages
		(id, user_id, role, body, step_note, attachment_json, actions_json, source_kind, watch_item_id, worker_chat_id, worker_machine_id, telegram_sent_at, created_at, reply_to, result_json, thread_id, area, importance, importance_why, card_hidden, card_action, prepared_action_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?)`,
		m.ID, m.UserID, m.Role, m.Body, m.StepNote, attJSON, string(actBytes), m.SourceKind,
		m.WatchItemID, m.WorkerChatID, m.WorkerMachineID, m.TelegramSentAt, m.CreatedAt, m.ReplyTo, string(resultJSON), m.ThreadID, m.Area, m.Importance, m.ImportanceWhy, cardHidden, m.CardAction, prepJSON); err != nil {
		return Message{}, err
	}
	return m, nil
}

const messageColumns = `id, user_id, role, body, step_note, attachment_json, actions_json,
	source_kind, watch_item_id, worker_chat_id, worker_machine_id, telegram_sent_at, created_at,
	COALESCE(reply_to, ''), COALESCE(pinned, 0), COALESCE(result_json, ''), COALESCE(thread_id, ''), COALESCE(area, ''), COALESCE(importance, 0), COALESCE(importance_why, ''), COALESCE(case_version,0), COALESCE(case_retired,0),
	COALESCE(card_hidden, 0), COALESCE(card_action, ''), COALESCE(prepared_action_json, '')`

// ListMessages returns the person's recent Dot chat messages in chronological order.
func (s *Service) ListMessages(ctx context.Context, userID string, limit int) ([]Message, error) {
	if limit <= 0 || limit > maxMessagesOut {
		limit = maxMessagesOut
	}
	return s.listMessages(ctx, `SELECT `+messageColumns+` FROM (
			SELECT * FROM dot_messages WHERE user_id = ? AND thread_id IS NULL AND COALESCE(case_retired,0) = 0 AND COALESCE(card_hidden,0) = 0
			AND NOT (role = 'dot' AND source_kind = 'external' AND body LIKE 'Подключил %'
			  AND (body LIKE '% — слежу за:%' OR body LIKE '% — нечего отслеживать,%'))
			ORDER BY created_at DESC, id DESC LIMIT ?
		) sub ORDER BY created_at ASC, id ASC`, userID, limit)
}

func (s *Service) listPinnedMessages(ctx context.Context, owner string) ([]Message, error) {
	return s.listMessages(ctx, `SELECT `+messageColumns+` FROM dot_messages WHERE user_id = ? AND pinned = 1 AND thread_id IS NULL AND COALESCE(case_retired,0) = 0 AND COALESCE(card_hidden,0) = 0
		ORDER BY created_at DESC LIMIT ?`, owner, maxMessagesOut)
}

func (s *Service) listMessages(ctx context.Context, query string, args ...any) ([]Message, error) {
	rows, err := s.d.DB.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if len(out) > 0 {
		s.withFeedback(ctx, out[0].UserID, out)
		s.withCardTags(ctx, out[0].UserID, out)
	}
	return out, nil
}

func scanMessage(row interface{ Scan(...any) error }) (Message, error) {
	var m Message
	var attRaw, actRaw, resultRaw, prepRaw string
	var cardHidden int
	if err := row.Scan(&m.ID, &m.UserID, &m.Role, &m.Body, &m.StepNote, &attRaw, &actRaw,
		&m.SourceKind, &m.WatchItemID, &m.WorkerChatID, &m.WorkerMachineID, &m.TelegramSentAt,
		&m.CreatedAt, &m.ReplyTo, &m.Pinned, &resultRaw, &m.ThreadID, &m.Area, &m.Importance, &m.ImportanceWhy, &m.CaseVersion, &m.caseRetired,
		&cardHidden, &m.CardAction, &prepRaw); err != nil {
		return Message{}, err
	}
	m.CardHidden = cardHidden != 0
	if attRaw != "" && attRaw != "null" {
		var att Attachment
		if json.Unmarshal([]byte(attRaw), &att) == nil {
			m.Attachment = &att
		}
	}
	if actRaw != "" {
		_ = json.Unmarshal([]byte(actRaw), &m.Actions)
	}
	if prepRaw != "" && prepRaw != "null" {
		var pa dotreport.PreparedAction
		if json.Unmarshal([]byte(prepRaw), &pa) == nil && pa.Kind != "" {
			m.PreparedAction = &pa
		}
	}
	m.Result = decodeResult(resultRaw)
	return m, nil
}

func (s *Service) getMessage(ctx context.Context, userID, msgID string) (Message, error) {
	m, err := scanMessage(s.d.DB.QueryRow(ctx, `SELECT `+messageColumns+` FROM dot_messages WHERE id = ? AND user_id = ?`, msgID, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, httpx.New(http.StatusNotFound, "not_found", "Сообщение не найдено")
	}
	if err == nil {
		var reason string
		_ = s.d.DB.QueryRow(ctx, `SELECT reason FROM dot_feedback WHERE user_id = ? AND message_id = ? AND revoked_at = 0 ORDER BY created_at DESC LIMIT 1`,
			userID, m.ID).Scan(&reason)
		m.Feedback = reason
		if tags, terr := s.ListCardTags(ctx, userID, m.ID); terr == nil && len(tags) > 0 {
			m.Tags = tags
		}
	}
	return m, err
}

// CompleteMessageAction marks an inline action button on a message as done and persists it.
func (s *Service) CompleteMessageAction(ctx context.Context, userID, msgID, actionID, doneText string) (Message, error) {
	return s.completeMessageAction(ctx, userID, msgID, actionID, doneText, nil)
}

func (s *Service) completeMessageAction(ctx context.Context, userID, msgID, actionID, doneText string, text *string) (Message, error) {
	m, err := s.getMessage(ctx, userID, msgID)
	if err != nil {
		return Message{}, err
	}

	if m.caseRetired {
		return Message{}, retiredCardError()
	}

	found := false
	var completed ActionButton
	actionKind := ""
	for i := range m.Actions {
		if m.Actions[i].ID == actionID {
			if text != nil && m.Actions[i].Kind != "send_tg" {
				return Message{}, httpx.Invalid("draftText", "Текст можно изменить только при отправке черновика")
			}
			actionKind = m.Actions[i].Kind
			if !m.Actions[i].Done && actionKind == "watch_offer" {
				if err := s.acceptWatchOffer(ctx, userID, m.Actions[i].Payload); err != nil {
					return Message{}, err
				}
			}
			if !m.Actions[i].Done && strings.HasPrefix(m.Actions[i].Kind, "scout_") {
				if s.d.Sources == nil {
					return Message{}, httpx.New(http.StatusBadRequest, "scout_action_unavailable", "Опрос недоступен")
				}
				if err := s.d.Sources.ScoutAction(ctx, userID, m.Actions[i].Payload, m.Actions[i].Kind); err != nil {
					return Message{}, httpx.New(http.StatusBadRequest, "scout_action_failed", "Не удалось изменить опрос")
				}
			}
			if m.Actions[i].Kind == "send_tg" {
				return s.sendDraft(ctx, userID, msgID, actionID, doneText, text)
			}
			if !m.Actions[i].Done && m.Actions[i].Kind == "start_task" {
				label, chat, err := s.startTaskRunner(ctx, userID, m, m.Actions[i].Payload)
				if err != nil {
					return Message{}, err
				}
				convID := chat.Conv
				if label != "" {
					m.Actions[i].DoneText = label
				}
				if convID != "" {
					m.Actions[i].Chat = &chat
				}
				if m.WatchItemID != "" && convID != "" {
					_, _ = s.AddItemLink(ctx, userID, m.WatchItemID, ItemLink{
						RefKind: "chat",
						RefID:   convID,
						Title:   label,
					})
				}
			}
			m.Actions[i].Done = true
			if doneText != "" {
				m.Actions[i].DoneText = doneText
			} else if m.Actions[i].DoneText == "" {
				m.Actions[i].DoneText = m.Actions[i].Label
			}
			completed = m.Actions[i]
			found = true
			break
		}
	}
	if !found {
		return Message{}, httpx.New(http.StatusNotFound, "action_not_found", "Действие не найдено")
	}
	m, err = s.editLockedMessageAction(ctx, userID, msgID, actionID, actionKind, func(_ *Message, action *ActionButton) error {
		*action = completed
		return nil
	})
	if err != nil {
		return Message{}, err
	}
	// If the message was tied to a watch item and action is ack/dismiss, mark the watch item done with 14d TTL.
	if m.WatchItemID != "" && actionKind != "start_task" {
		// A card of a case in the new model is a view of the case: answering it (a draft sent, «Помню»)
		// does not close the case — its history says what the person did, the next event or upkeep decides.
		if s.caseActedOn(ctx, userID, m.WatchItemID, actionKind) {
			return m, nil
		}
		st := StatusDone
		_, _ = s.UpdateWatchItem(ctx, userID, m.WatchItemID, WatchPatch{Status: &st})
	}
	return m, nil
}

// codeWorkEnabledFor reports whether «Метис пишет код» is enabled for this person via the per-person rollout switch
// SwitchCodeWork. Off by default so other users stay in read-only analysis mode unless opted in.
func (s *Service) codeWorkEnabledFor(ctx context.Context, userID string) bool {
	if s.d.Gate == nil || s.d.DB == nil || strings.TrimSpace(userID) == "" {
		return false
	}
	u, err := s.d.DB.S().UserByID(ctx, userID)
	if err != nil || u.Email == "" {
		return false
	}
	return s.d.Gate.On(ctx, SwitchCodeWork, u.Email, "")
}

func taskSafetyMode(codeWork bool) string {
	if codeWork {
		return SafetyFull
	}
	return SafetyReadOnlyDraft
}

// startTaskRunner promotes a read-only Dot task card into a full visible coding conversation on the person's healthy
// online machine, with built-in ground-truth verification and validation guardrails.
func (s *Service) startTaskRunner(ctx context.Context, userID string, msg Message, rawPayload string) (string, TaskChat, error) {
	var p taskWorkPayload
	if json.Unmarshal([]byte(rawPayload), &p) != nil {
		p.Key = strings.TrimSpace(rawPayload)
	}
	p.Key = strings.TrimSpace(p.Key)
	p.URL = strings.TrimSpace(p.URL)
	p.Title = strings.TrimSpace(p.Title)
	if p.Key == "" && p.URL == "" && p.Title == "" {
		return "", TaskChat{}, httpx.New(http.StatusBadRequest, "bad_task", "Не удалось определить задачу для запуска")
	}
	machineID := s.threadMachineFor(ctx, userID, msg.WorkerMachineID)
	if machineID == "" || s.d.Links == nil {
		return "", TaskChat{}, httpx.New(http.StatusBadGateway, "no_machine_online", "Нет рабочей машины на связи, чтобы взять задачу в работу")
	}
	codeWork := s.codeWorkEnabledFor(ctx, userID)
	if p.Kind == payloadDeed {
		p.Brief = strings.TrimSpace(p.Brief)
		return s.startRunner(ctx, machineID, "", deedPrompt(p, msg.Body), codeWork)
	}
	target := p.Key
	if target == "" {
		target = firstNonEmpty(p.URL, "«"+p.Title+"»")
	} else if p.URL != "" {
		target = p.Key + " (" + p.URL + ")"
	}
	var prompt strings.Builder
	prompt.WriteString("Возьми в работу задачу ")
	prompt.WriteString(target)
	prompt.WriteString(".\n")
	// The feed draws the runner's plan live: a plan from the first step is what makes it readable.
	prompt.WriteString("0. С первого шага веди план работы (TodoWrite в Claude Code, update_plan в Codex): 3–6 шагов простыми словами, ровно один шаг «в работе», обновляй его по ходу — человек видит план живьём в ленте.\n")
	if p.Key != "" {
		prompt.WriteString("1. Сначала проверь реальность: прочитай детали и комментарии через `harnessly issue ")
		prompt.WriteString(p.Key)
		prompt.WriteString("` и посмотри `git log`. Если задача уже сделана, закрыта, заблокирована другой незавершённой задачей или требует физического действия человека — не трогай код, коротко напиши причину и остановись.\n")
	} else if p.URL == "" {
		prompt.WriteString("1. Сначала проверь реальность у источника: мониторинг, журналы, сам сервис и `git log`. Если всё уже работает, это чинит кто-то другой или нужен физический шаг человека — не трогай ничего, коротко напиши причину и остановись.\n")
	} else {
		prompt.WriteString("1. Сначала проверь реальность по ссылке и в `git log`. Если задача уже сделана, закрыта, заблокирована или требует физического действия человека — не трогай код, коротко напиши причину и остановись.\n")
	}
	if codeWork {
		prompt.WriteString("2. Режим «Метис пишет код» включён: если задача актуальна и готова — реализуй её целиком сам по правилам проекта (ветка/изменения, тесты, линтеры, валидация, MR или коммит по правилам репозитория). ")
		prompt.WriteString(shipRule(s.shipEnabledFor(ctx, userID)))
	} else {
		prompt.WriteString("2. Режим «Метис пишет код» выключен: код не пиши — не правь файлы, не создавай ветки, коммиты и MR, не запускай сборки и тесты. Разбери задачу по трекеру и коду и ответь коротко: что не так и почему, какие файлы и что именно поменял бы (3–6 пунктов), как проверить, чего не хватает от человека. Закончи строкой «Могу написать код — написал бы сам, если включить режим „Метис пишет код“».")
	}
	if body := strings.TrimSpace(msg.Body); body != "" {
		prompt.WriteString("\n\nКонтекст от Дота: ")
		prompt.WriteString(body)
	}
	return s.startRunner(ctx, machineID, p.Key, prompt.String(), codeWork)
}

var errTaskStartUnconfirmed = httpx.New(http.StatusBadGateway, "task_start_unconfirmed", "Машина не подтвердила запуск чата. Проверьте список чатов перед повтором.")

// startRunner starts the visible chat of a task or a deed on the machine with the prompt.
func (s *Service) startRunner(ctx context.Context, machineID, key, prompt string, codeWork bool) (string, TaskChat, error) {
	runID := newID("dt")
	rawTok, _ := newToken()
	params := map[string]any{
		"workspaceId":   nil,
		"cwd":           nil,
		"prompt":        prompt,
		"runId":         runID,
		"resultToken":   rawTok,
		"limitContinue": true,
		"safetyMode":    taskSafetyMode(codeWork),
		"tier":          "balanced",
		"model":         "sonnet",
		"from": map[string]any{
			"app":    "dot",
			"label":  "Дот",
			"hidden": false,
		},
	}
	raw, err := s.d.Links.Do(ctx, machineID, opConversationsStart, params, startTimeout)
	if err != nil {
		return "", TaskChat{}, httpx.New(http.StatusBadGateway, "task_start_failed", "Не удалось запустить чат по задаче: "+err.Error())
	}
	var started struct {
		ConversationID string `json:"conversationId"`
	}
	if err := json.Unmarshal(raw, &started); err != nil || strings.TrimSpace(started.ConversationID) == "" {
		return "", TaskChat{}, errTaskStartUnconfirmed
	}
	label := "В работе"
	if key != "" {
		label = "В работе · " + key
	}
	return label, TaskChat{Machine: machineID, Conv: started.ConversationID, StartedAt: store.Ms(s.d.Now()), Key: key}, nil
}

// hasRecentTaskStart prevents auto-starting the same issue key twice within 24 hours.
func (s *Service) hasRecentTaskStart(ctx context.Context, userID, key string) bool {
	if key == "" || s.d.DB == nil {
		return false
	}
	cutoff := store.Ms(s.d.Now().Add(-24 * time.Hour))
	rows, err := s.d.DB.Query(ctx, `SELECT actions_json FROM dot_messages
		WHERE user_id = ? AND created_at >= ? AND actions_json <> '[]'`, userID, cutoff)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) != nil {
			continue
		}
		var acts []ActionButton
		if json.Unmarshal([]byte(raw), &acts) != nil {
			continue
		}
		for _, a := range acts {
			if a.Kind != "start_task" || !a.Done {
				continue
			}
			var p taskWorkPayload
			if json.Unmarshal([]byte(a.Payload), &p) == nil && strings.EqualFold(strings.TrimSpace(p.Key), key) {
				return true
			}
		}
	}
	return false
}

// ActiveSlotCount returns the number of currently running hidden Dot workers for userID.
func (s *Service) ActiveSlotCount(ctx context.Context, userID string) (int, error) {
	var n int
	err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_worker_runs WHERE user_id = ? AND status = ?`, userID, RunRunning).Scan(&n)
	return n, err
}

// HasActiveDedupe checks if there is already a queued or running worker for this dedupe key.
func (s *Service) HasActiveDedupe(ctx context.Context, userID, dedupeKey string) (bool, error) {
	if dedupeKey == "" {
		return false, nil
	}
	var n int
	err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_worker_runs WHERE user_id = ? AND dedupe_key = ? AND status IN (?, ?)`,
		userID, dedupeKey, RunQueued, RunRunning).Scan(&n)
	return n > 0, err
}

// HasRecentOrActiveDedupe checks if there is a queued/running worker OR a run created within cooldown for this dedupe key.
// A failed run is not "recent": the same event coming again is sorted.
func (s *Service) HasRecentOrActiveDedupe(ctx context.Context, userID, dedupeKey string, cooldown time.Duration) (bool, error) {
	if dedupeKey == "" {
		return false, nil
	}
	since := store.Ms(s.d.Now().Add(-cooldown))
	var n int
	err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_worker_runs
		WHERE user_id = ? AND dedupe_key = ? AND (status IN (?, ?) OR created_at >= ? AND status <> ?)`,
		userID, dedupeKey, RunQueued, RunRunning, since, RunFailed).Scan(&n)
	return n > 0, err
}

// UpsertWatchItem creates a new watch item or updates an existing active one with the same external_ref or title.
func (s *Service) UpsertWatchItem(ctx context.Context, userID string, in WatchItem) (WatchItem, error) {
	return s.upsertForTargets(ctx, userID, in, nil)
}

func (s *Service) upsertForTargets(ctx context.Context, userID string, in WatchItem, targets map[string]bool) (WatchItem, error) {
	in.Title = strings.TrimSpace(in.Title)
	in.ExternalRef = strings.TrimSpace(in.ExternalRef)
	in.Notes = strings.TrimSpace(in.Notes)
	if in.Title == "" {
		return WatchItem{}, httpx.New(http.StatusBadRequest, "empty_title", "Укажите название")
	}
	var existingID string
	if in.ExternalRef != "" {
		_ = s.d.DB.QueryRow(ctx, `SELECT id FROM dot_watch_items
			WHERE user_id = ? AND status IN (?, ?) AND LOWER(external_ref) = LOWER(?) ORDER BY updated_at DESC LIMIT 1`,
			userID, StatusActive, StatusFired, in.ExternalRef).Scan(&existingID)
	}
	if existingID == "" {
		_ = s.d.DB.QueryRow(ctx, `SELECT id FROM dot_watch_items
			WHERE user_id = ? AND status IN (?, ?) AND LOWER(title) = LOWER(?) ORDER BY updated_at DESC LIMIT 1`,
			userID, StatusActive, StatusFired, in.Title).Scan(&existingID)
	}
	if existingID != "" {
		if targets != nil {
			existing, err := s.GetWatchItem(ctx, userID, existingID)
			if err != nil {
				return WatchItem{}, err
			}
			if existing.Kind == KindCase {
				if !targets[existingID] {
					return WatchItem{}, ErrCaseChanged
				}
				// An event's free-form watch description must not overwrite manual notes.
				in.Notes = ""
			}
		}
		patch := WatchPatch{Title: &in.Title}
		if in.Notes != "" {
			patch.Notes = &in.Notes
		}
		if in.WakeAt > 0 {
			patch.WakeAt = &in.WakeAt
			active := StatusActive
			patch.Status = &active
		}
		if in.ExternalRef != "" {
			patch.ExternalRef = &in.ExternalRef
		}
		updated, err := s.UpdateWatchItem(ctx, userID, existingID, patch)
		if err == nil && updated.ParentID == "" && in.ParentID != "" && in.ParentID != existingID {
			if _, perr := s.d.DB.Exec(ctx, `UPDATE dot_watch_items SET parent_id = ?, updated_at = ?
				WHERE id = ? AND user_id = ? AND parent_id = ''`, in.ParentID, store.Ms(s.d.Now()), existingID, userID); perr == nil {
				updated.ParentID = in.ParentID
			}
		}
		return updated, err
	}
	return s.CreateWatchItem(ctx, userID, in)
}

// resolveParentWatchItem finds or creates a 1-level root parent case for a child task/epic reference.
func (s *Service) resolveParentWatchItem(ctx context.Context, userID, sourceKind, parentID, parentRef, parentTitle string) string {
	parentID = strings.TrimSpace(parentID)
	parentRef = strings.TrimSpace(parentRef)
	parentTitle = strings.TrimSpace(parentTitle)
	if parentID != "" {
		var grand string
		if err := s.d.DB.QueryRow(ctx, `SELECT parent_id FROM dot_watch_items
			WHERE id = ? AND user_id = ? AND status IN (?, ?)`, parentID, userID, StatusActive, StatusFired).Scan(&grand); err == nil {
			if grand == "" {
				return parentID
			}
			return grand
		}
	}
	if parentRef != "" {
		var id, grand string
		if err := s.d.DB.QueryRow(ctx, `SELECT id, parent_id FROM dot_watch_items
			WHERE user_id = ? AND status IN (?, ?) AND LOWER(external_ref) = LOWER(?) LIMIT 1`,
			userID, StatusActive, StatusFired, parentRef).Scan(&id, &grand); err == nil && id != "" {
			if grand == "" {
				return id
			}
			return grand
		}
	}
	if parentTitle != "" {
		var id, grand string
		if err := s.d.DB.QueryRow(ctx, `SELECT id, parent_id FROM dot_watch_items
			WHERE user_id = ? AND status IN (?, ?) AND parent_id = '' AND LOWER(title) = LOWER(?) LIMIT 1`,
			userID, StatusActive, StatusFired, parentTitle).Scan(&id, &grand); err == nil && id != "" {
			return id
		}
	}
	if parentRef == "" && parentTitle == "" {
		return ""
	}
	title := parentTitle
	if title == "" {
		title = parentRef
	} else if parentRef != "" && !strings.Contains(strings.ToUpper(title), strings.ToUpper(parentRef)) {
		title = parentRef + ": " + title
	}
	root, err := s.CreateWatchItem(ctx, userID, WatchItem{
		Kind:        KindCase,
		Title:       title,
		ExternalRef: parentRef,
		SourceKind:  sourceKind,
	})
	if err != nil {
		return ""
	}
	return root.ID
}

// hasActiveChildren reports whether a root watch item still has active/fired child items underneath it.
func (s *Service) hasActiveChildren(ctx context.Context, userID, itemID string) bool {
	var n int
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_watch_items
		WHERE user_id = ? AND parent_id = ? AND status IN (?, ?)`,
		userID, itemID, StatusActive, StatusFired).Scan(&n); err != nil {
		return false
	}
	return n > 0
}
