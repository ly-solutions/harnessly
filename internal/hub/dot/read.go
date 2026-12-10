package dot

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

type readCursor struct {
	ID        string `json:"id"`
	CreatedAt int64  `json:"createdAt"`
}

func (s *Service) feedSettings(ctx context.Context, userID string) (bool, *readCursor, error) {
	var paused int
	var cursor readCursor
	err := s.d.DB.QueryRow(ctx, `SELECT paused, COALESCE(read_message_id, ''), COALESCE(read_created_at, 0)
		FROM dot_settings WHERE user_id = ?`, userID).Scan(&paused, &cursor.ID, &cursor.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil, nil
	}
	if err != nil || cursor.ID == "" {
		return paused != 0, nil, err
	}
	return paused != 0, &cursor, nil
}

// Keep the unread window aligned with the bubbles displayed by DotPage.
const feedVisible = `thread_id IS NULL AND COALESCE(case_retired,0) = 0 AND COALESCE(card_hidden,0) = 0
	AND COALESCE(attachment_json, '') NOT LIKE '%"kind":"scout_summary"%'
	AND NOT (role = 'dot' AND COALESCE(importance, 0) = 1 AND COALESCE(result_json, '') NOT LIKE '%"kind":"daily_digest"%')
	AND NOT (role = 'dot' AND source_kind = 'external' AND body LIKE 'Подключил %'
		AND (body LIKE '% — слежу за:%' OR body LIKE '% — нечего отслеживать,%'))`

const feedFrom = ` FROM dot_messages WHERE user_id = ? AND (created_at > ? OR (created_at = ? AND id >= ?)) AND ` + feedVisible
const feedAfter = ` FROM dot_messages WHERE user_id = ? AND (created_at > ? OR (created_at = ? AND id > ?)) AND ` + feedVisible

func (s *Service) feedMessages(ctx context.Context, userID string, cursor *readCursor, from string, tail bool) ([]Message, string, int, error) {
	if !tail && from != "" {
		var start readCursor
		err := s.d.DB.QueryRow(ctx, `SELECT created_at, id FROM dot_messages WHERE user_id = ? AND id = ? AND `+feedVisible,
			userID, from).Scan(&start.CreatedAt, &start.ID)
		if err == nil {
			return s.unreadWindow(ctx, userID, start, cursor)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, "", 0, err
		}
	}

	recent, err := s.ListMessages(ctx, userID, maxMessagesOut)
	if err != nil || tail || len(recent) < maxMessagesOut {
		return recent, "", 0, err
	}
	if cursor == nil {
		cursor = &readCursor{}
	}
	var first readCursor
	err = s.d.DB.QueryRow(ctx, "SELECT created_at, id"+feedAfter+" ORDER BY created_at, id LIMIT 1",
		userID, cursor.CreatedAt, cursor.CreatedAt, cursor.ID).Scan(&first.CreatedAt, &first.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return recent, "", 0, nil
	}
	if err != nil {
		return nil, "", 0, err
	}
	oldest := recent[0]
	if first.CreatedAt > oldest.CreatedAt || (first.CreatedAt == oldest.CreatedAt && first.ID >= oldest.ID) {
		return recent, "", 0, nil
	}
	return s.unreadWindow(ctx, userID, first, cursor)
}

func (s *Service) unreadWindow(ctx context.Context, userID string, start readCursor, cursor *readCursor) ([]Message, string, int, error) {
	msgs, err := s.listMessages(ctx, "SELECT "+messageColumns+feedFrom+" ORDER BY created_at, id LIMIT ?",
		userID, start.CreatedAt, start.CreatedAt, start.ID, maxMessagesOut)
	if err != nil || len(msgs) == 0 {
		return msgs, start.ID, 0, err
	}
	last := msgs[len(msgs)-1]
	after := readCursor{ID: last.ID, CreatedAt: last.CreatedAt}
	if cursor != nil && (cursor.CreatedAt > after.CreatedAt ||
		(cursor.CreatedAt == after.CreatedAt && cursor.ID > after.ID)) {
		after = *cursor
	}
	var remaining int
	err = s.d.DB.QueryRow(ctx, "SELECT COUNT(*)"+feedAfter,
		userID, after.CreatedAt, after.CreatedAt, after.ID).Scan(&remaining)
	return msgs, start.ID, remaining, err
}

func (s *Service) handleMarkRead(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var input struct {
		MessageID string `json:"messageId"`
		CreatedAt *int64 `json:"createdAt"`
	}
	if err := readJSON(r, &input); err != nil {
		return err
	}
	if input.MessageID == "" {
		return httpx.Invalid("messageId", "Укажите сообщение")
	}
	if err := s.markRead(r.Context(), p.User.ID, input.MessageID, input.CreatedAt); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Service) markRead(ctx context.Context, userID, messageID string, observed *int64) error {
	var createdAt int64
	err := s.d.DB.QueryRow(ctx, `SELECT created_at FROM dot_messages
		WHERE id = ? AND user_id = ? AND thread_id IS NULL`, messageID, userID).Scan(&createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.New(http.StatusNotFound, "not_found", "Сообщение не найдено")
	}
	if err != nil {
		return err
	}
	if observed != nil && *observed != createdAt {
		return nil
	}
	// The WHERE inside the upsert keeps concurrent clients and delayed requests from rewinding the cursor.
	_, err = s.d.DB.Exec(ctx, `INSERT INTO dot_settings (user_id, updated_at, read_message_id, read_created_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET read_message_id = excluded.read_message_id, read_created_at = excluded.read_created_at
		WHERE dot_settings.read_created_at IS NULL
		   OR dot_settings.read_created_at < excluded.read_created_at
		   OR (dot_settings.read_created_at = excluded.read_created_at AND dot_settings.read_message_id < excluded.read_message_id)`,
		userID, store.Ms(s.d.Now()), messageID, createdAt)
	return err
}
