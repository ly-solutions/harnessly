package dot

import (
	"context"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// RunEvidence is one hub-recorded trusted tool read (or read failure) inside a run.
// Strict digests cite evidenceRef IDs; the hub derives sourceUrl and data_unavailable deterministically.
type RunEvidence struct {
	ID          string `json:"id"`
	RunID       string `json:"runId"`
	UserID      string `json:"userId,omitempty"`
	SourceKind  string `json:"sourceKind"`
	SourceURL   string `json:"sourceUrl,omitempty"`
	ToolName    string `json:"toolName,omitempty"`
	Status      string `json:"status"` // ok | error | timeout | signin
	Summary     string `json:"summary,omitempty"`
	PayloadJSON string `json:"payloadJson,omitempty"`
	ObservedAt  int64  `json:"observedAt"`
}

// RecordRunEvidence stores a trusted source read (or failure) in dot_run_evidence for deterministic verification.
func (s *Service) RecordRunEvidence(ctx context.Context, ev RunEvidence) (RunEvidence, error) {
	if s.d.DB == nil || strings.TrimSpace(ev.RunID) == "" || strings.TrimSpace(ev.UserID) == "" {
		return RunEvidence{}, httpx.Invalid("evidence", "runId и userId обязательны")
	}
	if strings.TrimSpace(ev.ID) == "" {
		ev.ID = newID("ev")
	}
	if ev.Status == "" {
		ev.Status = "ok"
	}
	if ev.ObservedAt == 0 {
		ev.ObservedAt = store.Ms(s.d.Now())
	}
	_, err := s.d.DB.Exec(ctx, `INSERT INTO dot_run_evidence (id, run_id, user_id, source_kind, source_url, tool_name, status, summary, payload_json, observed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET status = excluded.status, summary = excluded.summary, payload_json = excluded.payload_json, observed_at = excluded.observed_at`,
		ev.ID, ev.RunID, ev.UserID, clip(ev.SourceKind, 60), clip(ev.SourceURL, 500), clip(ev.ToolName, 120),
		clip(ev.Status, 32), clip(ev.Summary, 400), ev.PayloadJSON, ev.ObservedAt)
	return ev, err
}

// ListRunEvidence returns all hub-recorded evidence entries for a run owned by userID.
func (s *Service) ListRunEvidence(ctx context.Context, userID, runID string) ([]RunEvidence, error) {
	if s.d.DB == nil || userID == "" || runID == "" {
		return nil, nil
	}
	rows, err := s.d.DB.Query(ctx, `SELECT id, run_id, user_id, source_kind, source_url, tool_name, status, summary, payload_json, observed_at
		FROM dot_run_evidence WHERE user_id = ? AND run_id = ? ORDER BY observed_at ASC`, userID, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RunEvidence{}
	for rows.Next() {
		var ev RunEvidence
		if err := rows.Scan(&ev.ID, &ev.RunID, &ev.UserID, &ev.SourceKind, &ev.SourceURL, &ev.ToolName, &ev.Status, &ev.Summary, &ev.PayloadJSON, &ev.ObservedAt); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}
