package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

const maxPromptEventBodyBytes = 32 << 10

func (h *Hub) mountPromptSuggestions(mux *http.ServeMux) {
	mux.Handle("POST /api/prompt-suggestions/events", h.Auth.Require(h.handlePromptSuggestionEvent))
	mux.Handle("GET /api/prompt-suggestions/stats", h.Auth.Require(h.handlePromptSuggestionStats))
	mux.Handle("GET /api/prompt-suggestions/target", h.Auth.Require(h.handlePromptSuggestionTarget))
}

type promptSuggestionEventReq struct {
	ID             string `json:"id"`
	MachineID      string `json:"machineId,omitempty"`
	ConversationID string `json:"conversationId,omitempty"`
	TurnID         string `json:"turnId,omitempty"`
	ProjectID      string `json:"projectId,omitempty"`
	Surface        string `json:"surface,omitempty"`
	Source         string `json:"source,omitempty"`
	Provider       string `json:"provider,omitempty"`
	Model          string `json:"model,omitempty"`
	SourceRef      string `json:"sourceRef,omitempty"`
	// Older pages may send suggestedText and actualText. Intentionally omit
	// both so even those clients cannot persist the contents of the field.
	Confidence     *float64 `json:"confidence,omitempty"`
	SafetyClass    string   `json:"safetyClass,omitempty"`
	SkipReason     string   `json:"skipReason,omitempty"`
	Outcome        string   `json:"outcome,omitempty"`
	DwellMs        int64    `json:"dwellMs,omitempty"`
	TimeToActionMs int64    `json:"timeToActionMs,omitempty"`
	EditRatio      *float64 `json:"editRatio,omitempty"`
	GeneratedAt    int64    `json:"generatedAt,omitempty"`
	ShownAt        int64    `json:"shownAt,omitempty"`
	ResolvedAt     int64    `json:"resolvedAt,omitempty"`
}

func (h *Hub) handlePromptSuggestionEvent(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxPromptEventBodyBytes+1))
	if err != nil {
		return httpx.New(http.StatusBadRequest, "bad_body", "Не удалось прочитать тело запроса")
	}
	if len(body) > maxPromptEventBodyBytes {
		return httpx.New(http.StatusRequestEntityTooLarge, "body_too_large", "Слишком большой запрос")
	}
	var req promptSuggestionEventReq
	if err := json.Unmarshal(body, &req); err != nil {
		return httpx.New(http.StatusBadRequest, "bad_json", "Некорректный JSON")
	}
	req.ID = strings.TrimSpace(req.ID)
	if req.ID == "" || len(req.ID) > 128 {
		return httpx.Invalid("id", "Требуется корректный id подсказки")
	}
	now := time.Now().UnixMilli()
	if req.GeneratedAt <= 0 {
		req.GeneratedAt = now
	}
	surface := sanitizePromptSurface(req.Surface)

	rec := store.PromptSuggestion{
		ID:             req.ID,
		UserID:         p.User.ID,
		MachineID:      strings.TrimSpace(req.MachineID),
		ConversationID: strings.TrimSpace(req.ConversationID),
		TurnID:         strings.TrimSpace(req.TurnID),
		ProjectID:      strings.TrimSpace(req.ProjectID),
		Surface:        surface,
		Source:         strings.TrimSpace(req.Source),
		Provider:       strings.TrimSpace(req.Provider),
		Model:          strings.TrimSpace(req.Model),
		SourceRef:      strings.TrimSpace(req.SourceRef),
		Confidence:     req.Confidence,
		SafetyClass:    strings.TrimSpace(req.SafetyClass),
		SkipReason:     strings.TrimSpace(req.SkipReason),
		Outcome:        strings.TrimSpace(req.Outcome),
		DwellMs:        max(0, req.DwellMs),
		TimeToActionMs: max(0, req.TimeToActionMs),
		EditRatio:      req.EditRatio,
		GeneratedAt:    req.GeneratedAt,
		ShownAt:        max(0, req.ShownAt),
		ResolvedAt:     max(0, req.ResolvedAt),
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := h.db.S().UpsertPromptSuggestion(r.Context(), rec); err != nil {
		return err
	}
	if rec.Outcome != "" && rec.SourceRef != "" {
		dot.InvalidateTargetSuggestions(p.User.ID)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "id": rec.ID})
	return nil
}

func (h *Hub) handlePromptSuggestionStats(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	w.Header().Set("Cache-Control", "private, no-store")
	days := 30
	if raw := r.URL.Query().Get("days"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 && v <= 365 {
			days = v
		}
	}
	sinceMs := time.Now().Add(-time.Duration(days) * 24 * time.Hour).UnixMilli()
	stats, err := h.db.S().PromptSuggestionStatsFor(r.Context(), p.User.ID, sinceMs)
	if err != nil {
		return err
	}
	threshold := dot.CalibratePromptThreshold(stats)
	affinity, _ := dot.SourceAffinity(r.Context(), h.db.S(), p.User.ID, sinceMs)
	summary := dot.PromptPreferenceSummary(stats)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"days":                days,
		"stats":               stats,
		"calibratedThreshold": threshold,
		"sourceAffinity":      affinity,
		"preferenceSummary":   summary,
	})
	return nil
}

func (h *Hub) handlePromptSuggestionTarget(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	w.Header().Set("Cache-Control", "private, no-store")
	q := r.URL.Query()
	limit := 3
	if raw := q.Get("limit"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 && v <= 5 {
			limit = v
		}
	}
	var items []dot.TargetSuggestion
	if h.Dot != nil {
		var err error
		items, err = h.Dot.TargetSuggestions(r.Context(), p.User.ID, dot.TargetQuery{
			ConversationID: strings.TrimSpace(q.Get("conversationId")),
			ProjectID:      strings.TrimSpace(q.Get("projectId")),
			Cwd:            strings.TrimSpace(q.Get("cwd")),
			Limit:          limit,
		})
		if err != nil {
			h.log.Warn("prompt suggestion target lookup failed", "user", p.User.ID, "err", err)
			items = nil
		}
	}
	if items == nil {
		items = []dot.TargetSuggestion{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func sanitizePromptSurface(s string) string {
	switch strings.TrimSpace(s) {
	case store.PromptSurfaceNewChat:
		return store.PromptSurfaceNewChat
	case store.PromptSurfaceChatReturn:
		return store.PromptSurfaceChatReturn
	default:
		return store.PromptSurfaceChatReply
	}
}
