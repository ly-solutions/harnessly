package store

import (
	"context"
	"database/sql"
	"strings"
)

// PromptSuggestion surfaces.
const (
	PromptSurfaceChatReply  = "chat_reply"
	PromptSurfaceChatReturn = "chat_return"
	PromptSurfaceNewChat    = "new_chat"
)

// PromptSuggestion outcomes.
const (
	PromptOutcomeAcceptedExact     = "accepted_exact"
	PromptOutcomeAcceptedEdited    = "accepted_edited"
	PromptOutcomeAcceptedAbandoned = "accepted_abandoned"
	PromptOutcomeDismissedEsc      = "dismissed_esc"
	PromptOutcomeOverridden        = "overridden"
	PromptOutcomeSuppressedDone    = "suppressed_done"
	PromptOutcomeSuppressedLowConf = "suppressed_low_conf"
	PromptOutcomeSkipped           = "skipped"
)

// PromptSuggestionImpressionDwellMs is the minimum dwell time for a shown suggestion to count as truly seen.
const PromptSuggestionImpressionDwellMs int64 = 800

// PromptSuggestion is one lifecycle record of a prompt hint.
// Times are Unix milliseconds.
type PromptSuggestion struct {
	ID             string   `json:"id"`
	UserID         string   `json:"userId"`
	MachineID      string   `json:"machineId,omitempty"`
	ConversationID string   `json:"conversationId,omitempty"`
	TurnID         string   `json:"turnId,omitempty"`
	ProjectID      string   `json:"projectId,omitempty"`
	Surface        string   `json:"surface"`
	Source         string   `json:"source,omitempty"`
	Provider       string   `json:"provider,omitempty"`
	Model          string   `json:"model,omitempty"`
	SourceRef      string   `json:"sourceRef,omitempty"`
	SuggestedText  string   `json:"suggestedText,omitempty"`
	ActualText     string   `json:"actualText,omitempty"`
	Confidence     *float64 `json:"confidence,omitempty"`
	SafetyClass    string   `json:"safetyClass,omitempty"`
	SkipReason     string   `json:"skipReason,omitempty"`
	Outcome        string   `json:"outcome,omitempty"`
	DwellMs        int64    `json:"dwellMs"`
	TimeToActionMs int64    `json:"timeToActionMs"`
	EditRatio      *float64 `json:"editRatio,omitempty"`
	GeneratedAt    int64    `json:"generatedAt"`
	ShownAt        int64    `json:"shownAt"`
	ResolvedAt     int64    `json:"resolvedAt"`
	CreatedAt      int64    `json:"createdAt"`
	UpdatedAt      int64    `json:"updatedAt"`
}

// PromptSuggestionStats aggregates prompt suggestion metrics for a user since a timestamp.
type PromptSuggestionStats struct {
	Total             int            `json:"total"`
	Shown             int            `json:"shown"`
	Impressed         int            `json:"impressed"`
	AcceptedExact     int            `json:"acceptedExact"`
	AcceptedEdited    int            `json:"acceptedEdited"`
	AcceptedAbandoned int            `json:"acceptedAbandoned"`
	DismissedEsc      int            `json:"dismissedEsc"`
	Overridden        int            `json:"overridden"`
	SuppressedDone    int            `json:"suppressedDone"`
	SuppressedLowConf int            `json:"suppressedLowConf"`
	Skipped           int            `json:"skipped"`
	AcceptanceRate    float64        `json:"acceptanceRate"`
	DismissRate       float64        `json:"dismissRate"`
	BySurface         map[string]int `json:"bySurface"`
	BySource          map[string]int `json:"bySource"`
	SkipReasons       map[string]int `json:"skipReasons"`
}

// UpsertPromptSuggestion inserts or updates a prompt suggestion record owned by r.UserID.
// A row belonging to another user is never modified.
func (s Store) UpsertPromptSuggestion(ctx context.Context, r PromptSuggestion) error {
	if r.Surface == "" {
		r.Surface = PromptSurfaceChatReply
	}
	if r.CreatedAt == 0 {
		r.CreatedAt = r.GeneratedAt
	}
	if r.UpdatedAt == 0 {
		r.UpdatedAt = r.CreatedAt
	}
	_, err := s.q.Exec(ctx, `INSERT INTO prompt_suggestions (
		id, user_id, machine_id, conversation_id, turn_id, project_id, surface, source, provider, model, source_ref,
		suggested_text, actual_text, confidence, safety_class, skip_reason, outcome, dwell_ms, time_to_action_ms,
		edit_ratio, generated_at, shown_at, resolved_at, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT (id) DO UPDATE SET
		machine_id = CASE WHEN excluded.machine_id <> '' THEN excluded.machine_id ELSE prompt_suggestions.machine_id END,
		conversation_id = CASE WHEN excluded.conversation_id <> '' THEN excluded.conversation_id ELSE prompt_suggestions.conversation_id END,
		turn_id = CASE WHEN excluded.turn_id <> '' THEN excluded.turn_id ELSE prompt_suggestions.turn_id END,
		project_id = CASE WHEN excluded.project_id <> '' THEN excluded.project_id ELSE prompt_suggestions.project_id END,
		surface = CASE WHEN excluded.surface <> '' THEN excluded.surface ELSE prompt_suggestions.surface END,
		source = CASE WHEN excluded.source <> '' THEN excluded.source ELSE prompt_suggestions.source END,
		provider = CASE WHEN excluded.provider <> '' THEN excluded.provider ELSE prompt_suggestions.provider END,
		model = CASE WHEN excluded.model <> '' THEN excluded.model ELSE prompt_suggestions.model END,
		source_ref = CASE WHEN excluded.source_ref <> '' THEN excluded.source_ref ELSE prompt_suggestions.source_ref END,
		suggested_text = CASE WHEN excluded.suggested_text <> '' THEN excluded.suggested_text ELSE prompt_suggestions.suggested_text END,
		actual_text = CASE WHEN excluded.actual_text <> '' THEN excluded.actual_text ELSE prompt_suggestions.actual_text END,
		confidence = COALESCE(excluded.confidence, prompt_suggestions.confidence),
		safety_class = CASE WHEN excluded.safety_class <> '' THEN excluded.safety_class ELSE prompt_suggestions.safety_class END,
		skip_reason = CASE WHEN excluded.skip_reason <> '' THEN excluded.skip_reason ELSE prompt_suggestions.skip_reason END,
		outcome = CASE WHEN excluded.outcome <> '' THEN excluded.outcome ELSE prompt_suggestions.outcome END,
		dwell_ms = CASE WHEN excluded.dwell_ms > prompt_suggestions.dwell_ms THEN excluded.dwell_ms ELSE prompt_suggestions.dwell_ms END,
		time_to_action_ms = CASE WHEN excluded.time_to_action_ms > 0 THEN excluded.time_to_action_ms ELSE prompt_suggestions.time_to_action_ms END,
		edit_ratio = COALESCE(excluded.edit_ratio, prompt_suggestions.edit_ratio),
		shown_at = CASE WHEN prompt_suggestions.shown_at = 0 AND excluded.shown_at > 0 THEN excluded.shown_at ELSE prompt_suggestions.shown_at END,
		resolved_at = CASE WHEN excluded.resolved_at > 0 THEN excluded.resolved_at ELSE prompt_suggestions.resolved_at END,
		updated_at = excluded.updated_at
	WHERE prompt_suggestions.user_id = excluded.user_id`,
		r.ID, r.UserID, r.MachineID, r.ConversationID, r.TurnID, r.ProjectID, r.Surface, r.Source, r.Provider, r.Model, r.SourceRef,
		r.SuggestedText, r.ActualText, r.Confidence, r.SafetyClass, r.SkipReason, r.Outcome, r.DwellMs, r.TimeToActionMs,
		r.EditRatio, r.GeneratedAt, r.ShownAt, r.ResolvedAt, r.CreatedAt, r.UpdatedAt)
	return err
}

// ListPromptSuggestions returns the most recent prompt suggestions for userID, optionally filtered by conversationID or surface.
func (s Store) ListPromptSuggestions(ctx context.Context, userID, conversationID, surface string, sinceMs int64, limit int) ([]PromptSuggestion, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var conds []string
	var args []any
	conds = append(conds, "user_id = ?")
	args = append(args, userID)
	if conversationID != "" {
		conds = append(conds, "conversation_id = ?")
		args = append(args, conversationID)
	}
	if surface != "" {
		conds = append(conds, "surface = ?")
		args = append(args, surface)
	}
	if sinceMs > 0 {
		conds = append(conds, "created_at >= ?")
		args = append(args, sinceMs)
	}
	args = append(args, limit)
	q := `SELECT id, user_id, machine_id, conversation_id, turn_id, project_id, surface, source, provider, model, source_ref,
		suggested_text, actual_text, confidence, safety_class, skip_reason, outcome, dwell_ms, time_to_action_ms,
		edit_ratio, generated_at, shown_at, resolved_at, created_at, updated_at
		FROM prompt_suggestions WHERE ` + strings.Join(conds, " AND ") + ` ORDER BY created_at DESC LIMIT ?`
	rows, err := s.q.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PromptSuggestion
	for rows.Next() {
		var r PromptSuggestion
		var conf, edit sql.NullFloat64
		if err := rows.Scan(
			&r.ID, &r.UserID, &r.MachineID, &r.ConversationID, &r.TurnID, &r.ProjectID, &r.Surface, &r.Source, &r.Provider, &r.Model, &r.SourceRef,
			&r.SuggestedText, &r.ActualText, &conf, &r.SafetyClass, &r.SkipReason, &r.Outcome, &r.DwellMs, &r.TimeToActionMs,
			&edit, &r.GeneratedAt, &r.ShownAt, &r.ResolvedAt, &r.CreatedAt, &r.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if conf.Valid {
			v := conf.Float64
			r.Confidence = &v
		}
		if edit.Valid {
			v := edit.Float64
			r.EditRatio = &v
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RecentSettledPromptRefs returns source_ref values the user recently dismissed or accepted since sinceMs,
// so precomputed target suggestions do not repeat them.
func (s Store) RecentSettledPromptRefs(ctx context.Context, userID string, sinceMs int64) (map[string]string, error) {
	rows, err := s.q.Query(ctx, `SELECT source_ref, outcome FROM prompt_suggestions
		WHERE user_id = ? AND source_ref <> '' AND created_at >= ?
		AND outcome IN (?, ?, ?, ?)
		ORDER BY updated_at DESC LIMIT 200`,
		userID, sinceMs,
		PromptOutcomeDismissedEsc, PromptOutcomeAcceptedExact, PromptOutcomeAcceptedEdited, PromptOutcomeOverridden)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var ref, outcome string
		if err := rows.Scan(&ref, &outcome); err != nil {
			return nil, err
		}
		if _, exists := out[ref]; !exists {
			out[ref] = outcome
		}
	}
	return out, rows.Err()
}

// PromptSuggestionStatsFor aggregates metrics for userID since sinceMs.
func (s Store) PromptSuggestionStatsFor(ctx context.Context, userID string, sinceMs int64) (PromptSuggestionStats, error) {
	stats := PromptSuggestionStats{
		BySurface:   map[string]int{},
		BySource:    map[string]int{},
		SkipReasons: map[string]int{},
	}
	rows, err := s.q.Query(ctx, `SELECT surface, source, skip_reason, outcome, shown_at, dwell_ms
		FROM prompt_suggestions WHERE user_id = ? AND created_at >= ?`, userID, sinceMs)
	if err != nil {
		return stats, err
	}
	defer rows.Close()
	for rows.Next() {
		var surface, source, skipReason, outcome string
		var shownAt, dwellMs int64
		if err := rows.Scan(&surface, &source, &skipReason, &outcome, &shownAt, &dwellMs); err != nil {
			return stats, err
		}
		stats.Total++
		if surface != "" {
			stats.BySurface[surface]++
		}
		if source != "" {
			stats.BySource[source]++
		}
		if skipReason != "" {
			stats.SkipReasons[skipReason]++
		}
		if shownAt > 0 {
			stats.Shown++
		}
		impressed := shownAt > 0 && (dwellMs >= PromptSuggestionImpressionDwellMs ||
			outcome == PromptOutcomeAcceptedExact || outcome == PromptOutcomeAcceptedEdited ||
			outcome == PromptOutcomeDismissedEsc)
		if impressed {
			stats.Impressed++
		}
		switch outcome {
		case PromptOutcomeAcceptedExact:
			stats.AcceptedExact++
		case PromptOutcomeAcceptedEdited:
			stats.AcceptedEdited++
		case PromptOutcomeAcceptedAbandoned:
			stats.AcceptedAbandoned++
		case PromptOutcomeDismissedEsc:
			stats.DismissedEsc++
		case PromptOutcomeOverridden:
			stats.Overridden++
		case PromptOutcomeSuppressedDone:
			stats.SuppressedDone++
		case PromptOutcomeSuppressedLowConf:
			stats.SuppressedLowConf++
		case PromptOutcomeSkipped:
			stats.Skipped++
		}
	}
	if err := rows.Err(); err != nil {
		return stats, err
	}
	if stats.Impressed > 0 {
		stats.AcceptanceRate = float64(stats.AcceptedExact+stats.AcceptedEdited) / float64(stats.Impressed)
		stats.DismissRate = float64(stats.DismissedEsc) / float64(stats.Impressed)
	}
	return stats, nil
}
