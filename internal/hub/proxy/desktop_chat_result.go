package proxy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/wire"
)

func desktopGateID(value, prefix string) string {
	if len(value) <= len(prefix) || len(value) > 256 || !strings.HasPrefix(value, prefix) {
		return ""
	}
	return value
}

// desktopChatResult loads the final answer by its recorded entry ID. Both reads
// remain scoped to the exact machine, conversation and owner.
func (s *Service) desktopChatResult(ctx context.Context, owner, machine, chat, turn string) (*hubproto.DesktopResult, error) {
	var body string
	err := s.db.QueryRow(ctx, `SELECT t.body FROM history_turns t
		JOIN history_conversations c ON c.machine_id = t.machine_id AND c.conv_id = t.conv_id
		WHERE t.machine_id = ? AND t.conv_id = ? AND t.turn_id = ? AND c.owner_id = ?
			AND c.deleted_at IS NULL AND t.left_after IS NULL AND t.ended_ms IS NOT NULL`, machine, chat, turn, owner).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var record struct {
		AnswerEntryID *string           `json:"answerEntryId"`
		Outputs       []wire.TurnOutput `json:"outputs"`
	}
	if json.Unmarshal([]byte(body), &record) != nil {
		return nil, nil
	}
	result := &hubproto.DesktopResult{}
	if record.AnswerEntryID != nil && *record.AnswerEntryID != "" {
		err = s.db.QueryRow(ctx, `SELECT e.body FROM history_entries e
			JOIN history_conversations c ON c.machine_id = e.machine_id AND c.conv_id = e.conv_id
			JOIN history_turns t ON t.machine_id = e.machine_id AND t.conv_id = e.conv_id AND t.turn_id = e.turn_id
			WHERE e.machine_id = ? AND e.conv_id = ? AND e.turn_id = ? AND e.entry_id = ? AND c.owner_id = ?
				AND c.deleted_at IS NULL AND t.left_after IS NULL AND e.kind = 'say'`,
			machine, chat, turn, *record.AnswerEntryID, owner).Scan(&body)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err == nil {
			var entry struct {
				Text string `json:"md"`
			}
			if json.Unmarshal([]byte(body), &entry) == nil {
				runes := []rune(strings.TrimSpace(entry.Text))
				result.Answer = string(runes[:min(len(runes), 600)])
			}
		}
	}
	for _, output := range record.Outputs {
		if output.Kind == "" || strings.TrimSpace(output.Title) == "" {
			continue
		}
		artifact := hubproto.DesktopArtifact{Kind: string(output.Kind), Title: clipDesktopTitle(output.Title)}
		if len(output.Ref) <= 1024 {
			if link, err := url.Parse(output.Ref); err == nil && link.Scheme == "https" && link.Hostname() != "" && link.User == nil {
				artifact.URL = link.String()
			}
		}
		result.Artifacts = append(result.Artifacts, artifact)
		if len(result.Artifacts) == 4 {
			break
		}
	}
	if result.Answer == "" && len(result.Artifacts) == 0 {
		return nil, nil
	}
	return result, nil
}
