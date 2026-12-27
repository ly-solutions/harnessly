package proxy

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/wire"
)

func desktopGateID(value, prefix string) string {
	if len(value) <= len(prefix) || len(value) > 256 || !strings.HasPrefix(value, prefix) {
		return ""
	}
	return value
}

type desktopTurn struct {
	index int
	turn  string
}

// A desktop feed has at most 64 chats. Read only their completed turns and
// the exact answers they name in two batches, even when every chat is unread.
// The index is the position in this feed, not an identifier from a chat.
func fillDesktopResults(ctx context.Context, q store.Q, owner string, chats []hubproto.DesktopChat, completed []desktopTurn) error {
	if len(completed) == 0 {
		return nil
	}
	args := make([]any, 0, len(completed)*4+1)
	for _, t := range completed {
		c := &chats[t.index]
		args = append(args, t.index, c.MachineID, c.ConversationID, t.turn)
	}
	const row = `(CAST(? AS INTEGER), ?, ?, ?),`
	rows, err := q.Query(ctx, `WITH wanted (pos, machine_id, conv_id, turn_id) AS (VALUES `+
		strings.TrimSuffix(strings.Repeat(row, len(completed)), ",")+`)
		SELECT w.pos, t.turn_id, t.body FROM wanted w
		JOIN history_turns t ON t.machine_id = w.machine_id AND t.conv_id = w.conv_id AND t.turn_id = w.turn_id
		JOIN history_conversations c ON c.machine_id = t.machine_id AND c.conv_id = t.conv_id
		WHERE c.owner_id = ? AND c.deleted_at IS NULL AND t.left_after IS NULL AND t.ended_ms IS NOT NULL`, append(args, owner)...)
	if err != nil {
		return err
	}
	answers := make([]any, 0, len(completed)*5+1)
	for rows.Next() {
		var i int
		var turn string
		var body []byte
		if err := rows.Scan(&i, &turn, &body); err != nil {
			rows.Close()
			return err
		}
		var record struct {
			AnswerEntryID string `json:"answerEntryId"`
		}
		if json.Unmarshal(body, &record) != nil {
			continue
		}
		c := &chats[i]
		answers = append(answers, i, c.MachineID, c.ConversationID, turn, record.AnswerEntryID)
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(answers) == 0 {
		return err
	}
	return readDesktopAnswers(ctx, q, owner, chats, answers)
}

func readDesktopAnswers(ctx context.Context, q store.Q, owner string, chats []hubproto.DesktopChat, answers []any) error {
	const row = `(CAST(? AS INTEGER), ?, ?, ?, ?),`
	rows, err := q.Query(ctx, `WITH wanted (pos, machine_id, conv_id, turn_id, entry_id) AS (VALUES `+
		strings.TrimSuffix(strings.Repeat(row, len(answers)/5), ",")+`)
		SELECT w.pos, w.entry_id, t.body, e.body FROM wanted w
		JOIN history_turns t ON t.machine_id = w.machine_id AND t.conv_id = w.conv_id AND t.turn_id = w.turn_id
		JOIN history_conversations c ON c.machine_id = t.machine_id AND c.conv_id = t.conv_id
		LEFT JOIN history_entries e ON e.machine_id = w.machine_id AND e.conv_id = w.conv_id
			AND e.turn_id = w.turn_id AND e.entry_id = w.entry_id AND e.kind = 'say'
		WHERE c.owner_id = ? AND c.deleted_at IS NULL AND t.left_after IS NULL AND t.ended_ms IS NOT NULL`, append(answers, owner)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var i int
		var answerID string
		var turn, body []byte
		if err := rows.Scan(&i, &answerID, &turn, &body); err != nil {
			return err
		}
		// Take artifacts and answer from the same statement. A concurrent
		// rewind, deletion or replacement must not leave the old result visible.
		var record struct {
			AnswerEntryID string            `json:"answerEntryId"`
			Outputs       []wire.TurnOutput `json:"outputs"`
		}
		if json.Unmarshal(turn, &record) != nil || record.AnswerEntryID != answerID {
			continue
		}
		result := &hubproto.DesktopResult{Artifacts: desktopArtifacts(record.Outputs)}
		var entry struct {
			Text string `json:"md"`
		}
		if answerID != "" && json.Unmarshal(body, &entry) == nil {
			result.Answer = desktopExcerpt(entry.Text)
		}
		if result.Answer != "" || len(result.Artifacts) > 0 {
			chats[i].Result = result
		}
	}
	return rows.Err()
}

// Copy just the visible excerpt so a short preview cannot retain the full answer.
func desktopExcerpt(text string) string {
	text = strings.TrimSpace(text)
	n := 0
	for at := range text {
		if n == 600 {
			return strings.Clone(text[:at])
		}
		n++
	}
	return strings.Clone(text)
}

func desktopArtifacts(outputs []wire.TurnOutput) []hubproto.DesktopArtifact {
	var artifacts []hubproto.DesktopArtifact
	for _, output := range outputs {
		if output.Kind == "" || strings.TrimSpace(output.Title) == "" {
			continue
		}
		artifact := hubproto.DesktopArtifact{Kind: string(output.Kind), Title: clipDesktopTitle(output.Title)}
		if len(output.Ref) <= 1024 {
			if link, err := url.Parse(output.Ref); err == nil && link.Scheme == "https" && link.Hostname() != "" && link.User == nil {
				artifact.URL = link.String()
			}
		}
		artifacts = append(artifacts, artifact)
		if len(artifacts) == 4 {
			break
		}
	}
	return artifacts
}
