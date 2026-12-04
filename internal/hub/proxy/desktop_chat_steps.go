package proxy

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// desktopChatSteps reads only a short tail for the admitted machine and chat.
// Tool payloads may contain command arguments, paths or model text. The device
// feed receives labels derived from tool kinds instead of any of that content.
func (s *Service) desktopChatSteps(ctx context.Context, owner, machine, chat string) ([]hubproto.DesktopChatStep, error) {
	rows, err := s.db.Query(ctx, `SELECT e.at_ms, e.kind, e.body FROM history_entries e
		JOIN history_conversations c ON c.machine_id = e.machine_id AND c.conv_id = e.conv_id
		JOIN history_turns t ON t.machine_id = e.machine_id AND t.conv_id = e.conv_id AND t.turn_id = e.turn_id
		WHERE e.machine_id = ? AND e.conv_id = ? AND c.owner_id = ? AND c.deleted_at IS NULL
			AND t.left_after IS NULL AND e.at_ms > 0 AND e.kind IN ('tool', 'subagent')
		ORDER BY e.at_ms DESC, e.ord DESC LIMIT 4`, machine, chat, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	steps := make([]hubproto.DesktopChatStep, 0, 4)
	for rows.Next() {
		var at int64
		var kind, body string
		if err := rows.Scan(&at, &kind, &body); err != nil {
			return nil, err
		}
		label := "Работа помощника"
		if kind == "tool" {
			var entry struct {
				Tool string `json:"tool"`
			}
			if err := json.Unmarshal([]byte(body), &entry); err != nil {
				continue
			}
			label = desktopToolLabel(entry.Tool)
		}
		steps = append(steps, hubproto.DesktopChatStep{At: at, Label: label})
	}
	slices.Reverse(steps)
	return steps, rows.Err()
}

func desktopToolLabel(tool string) string {
	switch strings.ToLower(tool) {
	case "read", "files_read":
		return "Чтение файла"
	case "glob", "grep", "files_list":
		return "Поиск в файлах"
	case "edit", "write", "apply_patch", "files_write":
		return "Изменение файла"
	case "bash", "exec_command":
		return "Запуск команды"
	case "websearch", "web_search":
		return "Поиск в интернете"
	case "computer_click", "computer_type", "computer_snapshot", "computer_zoom":
		return "Работа с приложением"
	default:
		return "Вызов инструмента"
	}
}
