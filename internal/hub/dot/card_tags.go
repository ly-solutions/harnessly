package dot

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// Multi-reaction tags on Metis feed cards:
// 3 orthogonal layers — "tag" (navigation/filtering), "signal" (Sleep-Time Compute quality feedback with 60s debounce),
// and "command" (immediate card/source action) — stored in dot_card_tags with full backward compatibility for dot_feedback.

const (
	TagLayerTag     = "tag"
	TagLayerSignal  = "signal"
	TagLayerCommand = "command"

	// TagSignalDebounceSec is the 60-second un-react window before Sleep-Time Compute ingests a reaction signal.
	TagSignalDebounceSec = 60
)

// CardTagCatalog maps each supported multi-reaction tag to its semantic layer.
var CardTagCatalog = map[string]string{
	// Layer 1: navigation / sorting tags (like Telegram Saved Messages)
	"work":   TagLayerTag,
	"life":   TagLayerTag,
	"study":  TagLayerTag,
	"trip":   TagLayerTag,
	"later":  TagLayerTag,
	"idea":   TagLayerTag,
	"closed": TagLayerTag,
	// Layer 2: quality feedback signals (Sleep-Time Compute, 60s debounce)
	"like":            TagLayerSignal,
	"important":       TagLayerSignal,
	"dislike":         TagLayerSignal,
	"not_mine":        TagLayerSignal,
	"not_interesting": TagLayerSignal,
	"duplicate":       TagLayerSignal,
	"known":           TagLayerSignal,
	"misread":         TagLayerSignal,
	"late":            TagLayerSignal,
	// Layer 3: direct commands
	"pin":         TagLayerCommand,
	"hide":        TagLayerCommand,
	"mute_source": TagLayerCommand,
}

func tagLayerOf(tag string) (string, bool) {
	t := strings.ToLower(strings.TrimSpace(tag))
	if layer, ok := CardTagCatalog[t]; ok {
		return layer, true
	}
	// Allow clean custom navigation tags prefixed with "custom:" (e.g. custom:bali).
	if strings.HasPrefix(t, "custom:") && len(t) > len("custom:") && len(t) <= 48 {
		return TagLayerTag, true
	}
	return "", false
}

// AddCardTag atomically attaches a tag to a card without revoking sibling tags (multi-select).
// Re-adding an already active tag or repeating an idempotencyKey is idempotent.
func (s *Service) AddCardTag(ctx context.Context, userID, msgID, rawTag, note, idempotencyKey string) (CardTag, error) {
	tag := strings.ToLower(strings.TrimSpace(rawTag))
	layer, ok := tagLayerOf(tag)
	if !ok {
		return CardTag{}, httpx.Invalid("tag", "Неизвестный тег реакции: "+rawTag)
	}
	msg, err := s.getMessage(ctx, userID, msgID)
	if err != nil {
		return CardTag{}, err
	}
	if key := strings.TrimSpace(idempotencyKey); key != "" {
		var existing CardTag
		err := s.d.DB.QueryRow(ctx, `SELECT id, message_id, tag_id, layer, reason, created_at FROM dot_card_tags
			WHERE user_id = ? AND idempotency_key = ? LIMIT 1`, userID, key).
			Scan(&existing.ID, &existing.MessageID, &existing.Tag, &existing.Layer, &existing.Note, &existing.CreatedAt)
		if err == nil {
			return existing, nil
		}
	}
	// If the exact tag is already active on this card, return it idempotently.
	var active CardTag
	err = s.d.DB.QueryRow(ctx, `SELECT id, message_id, tag_id, layer, reason, created_at FROM dot_card_tags
		WHERE user_id = ? AND message_id = ? AND tag_id = ? AND revoked_at = 0 ORDER BY created_at DESC LIMIT 1`,
		userID, msgID, tag).
		Scan(&active.ID, &active.MessageID, &active.Tag, &active.Layer, &active.Note, &active.CreatedAt)
	if err == nil {
		return active, nil
	}
	now := store.Ms(s.d.Now())
	ct := CardTag{
		ID:        newID("dct"),
		MessageID: msgID,
		Tag:       tag,
		Layer:     layer,
		Note:      clip(strings.TrimSpace(note), 300),
		CreatedAt: now,
	}
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO dot_card_tags (id, user_id, message_id, case_id, tag_id, layer, reason, card_version, idempotency_key, created_at, revoked_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0)`,
		ct.ID, userID, msgID, msg.WatchItemID, ct.Tag, ct.Layer, ct.Note, msg.CaseVersion, clip(strings.TrimSpace(idempotencyKey), 120), ct.CreatedAt); err != nil {
		return CardTag{}, err
	}
	// Execute immediate Layer-3 card commands cleanly.
	switch ct.Tag {
	case "hide":
		_ = s.ApplyCardAction(ctx, userID, msgID, CardActionHide, "", nil)
	case "pin":
		_, _ = s.d.DB.Exec(ctx, `UPDATE dot_messages SET pinned = 1 WHERE id = ? AND user_id = ?`, msgID, userID)
	case "mute_source":
		_, _ = s.SetFeedback(ctx, userID, msgID, FeedbackNotMine, "muted via card tag")
	}
	return ct, nil
}

// RemoveCardTag revokes only the named tag on a card, keeping all other active tags intact.
func (s *Service) RemoveCardTag(ctx context.Context, userID, msgID, rawTag string) error {
	tag := strings.ToLower(strings.TrimSpace(rawTag))
	if tag == "" {
		return httpx.Invalid("tag", "Укажите тег")
	}
	now := store.Ms(s.d.Now())
	_, err := s.d.DB.Exec(ctx, `UPDATE dot_card_tags SET revoked_at = ? WHERE user_id = ? AND message_id = ? AND tag_id = ? AND revoked_at = 0`,
		now, userID, msgID, tag)
	if err != nil {
		return err
	}
	if tag == "pin" {
		_, _ = s.d.DB.Exec(ctx, `UPDATE dot_messages SET pinned = 0 WHERE id = ? AND user_id = ?`, msgID, userID)
	}
	if tag == "hide" {
		_, _ = s.d.DB.Exec(ctx, `UPDATE dot_messages SET card_hidden = 0, card_action = '' WHERE id = ? AND user_id = ?`, msgID, userID)
	}
	return nil
}

// ListCardTags returns all active (unrevoked) tags on a single card.
func (s *Service) ListCardTags(ctx context.Context, userID, msgID string) ([]CardTag, error) {
	rows, err := s.d.DB.Query(ctx, `SELECT id, message_id, tag_id, layer, reason, created_at FROM dot_card_tags
		WHERE user_id = ? AND message_id = ? AND revoked_at = 0 ORDER BY created_at ASC, id ASC`, userID, msgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CardTag{}
	for rows.Next() {
		var ct CardTag
		if err := rows.Scan(&ct.ID, &ct.MessageID, &ct.Tag, &ct.Layer, &ct.Note, &ct.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, ct)
	}
	return out, rows.Err()
}

// withCardTags attaches active multi-reaction tags to every message in msgs.
func (s *Service) withCardTags(ctx context.Context, userID string, msgs []Message) {
	if s.d.DB == nil || len(msgs) == 0 || userID == "" {
		return
	}
	rows, err := s.d.DB.Query(ctx, `SELECT id, message_id, tag_id, layer, reason, created_at FROM dot_card_tags
		WHERE user_id = ? AND revoked_at = 0 ORDER BY created_at ASC, id ASC`, userID)
	if err != nil {
		return
	}
	defer rows.Close()
	byMsg := map[string][]CardTag{}
	for rows.Next() {
		var ct CardTag
		if rows.Scan(&ct.ID, &ct.MessageID, &ct.Tag, &ct.Layer, &ct.Note, &ct.CreatedAt) == nil {
			byMsg[ct.MessageID] = append(byMsg[ct.MessageID], ct)
		}
	}
	for i := range msgs {
		if ts := byMsg[msgs[i].ID]; len(ts) > 0 {
			msgs[i].Tags = ts
		}
	}
}

// PendingSleepTimeTagSignals returns active Layer-2 ("signal") tags older than debounceSec (default 60s),
// so rapid accidental clicks reversed within the un-react window never enter Sleep-Time Compute.
func (s *Service) PendingSleepTimeTagSignals(ctx context.Context, userID string, debounceSec int) ([]CardTag, error) {
	if debounceSec <= 0 {
		debounceSec = TagSignalDebounceSec
	}
	cutoff := store.Ms(s.d.Now().Add(-time.Duration(debounceSec) * time.Second))
	rows, err := s.d.DB.Query(ctx, `SELECT id, message_id, tag_id, layer, reason, created_at FROM dot_card_tags
		WHERE user_id = ? AND layer = ? AND revoked_at = 0 AND created_at <= ? ORDER BY created_at ASC LIMIT 500`,
		userID, TagLayerSignal, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CardTag{}
	for rows.Next() {
		var ct CardTag
		if err := rows.Scan(&ct.ID, &ct.MessageID, &ct.Tag, &ct.Layer, &ct.Note, &ct.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, ct)
	}
	return out, rows.Err()
}

func (s *Service) handleListCardTags(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	tags, err := s.ListCardTags(r.Context(), p.User.ID, r.PathValue("id"))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"tags": tags})
	return nil
}

func (s *Service) handleAddCardTag(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		Tag            string `json:"tag"`
		Note           string `json:"note"`
		IdempotencyKey string `json:"idempotencyKey"`
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	msgID := r.PathValue("id")
	ct, err := s.AddCardTag(r.Context(), p.User.ID, msgID, in.Tag, in.Note, in.IdempotencyKey)
	if err != nil {
		return err
	}
	tags, _ := s.ListCardTags(r.Context(), p.User.ID, msgID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"tag": ct, "tags": tags})
	return nil
}

func (s *Service) handleRemoveCardTag(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	msgID := r.PathValue("id")
	if err := s.RemoveCardTag(r.Context(), p.User.ID, msgID, r.PathValue("tag")); err != nil {
		return err
	}
	tags, _ := s.ListCardTags(r.Context(), p.User.ID, msgID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"tags": tags})
	return nil
}
