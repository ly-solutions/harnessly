package screen

import "strings"

// Only a category from Codex's live status line. Never relay the text of the
// terminal, a command, or what follows the verb: all three can contain user data.
var codexStatusLine = re(`(?i)^\s*[•◦·✦]\s+(.{1,160}?)\s+\((?:\d+h )?(?:\d+m )?\d+s\s+[•·]\s+esc to interrupt\)(?:\s+[·•]\s+(.+))?\s*$`)

func CodexActivity(plain string) string {
	lines := tail(trimEndLines(plain), busyTailLines)
	for i := len(lines) - 1; i >= 0; i-- {
		m := codexStatusLine.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(m[2]), "Running hooks") {
			return "hooks"
		}
		title := strings.ToLower(strings.TrimSpace(m[1]))
		switch {
		case strings.HasPrefix(title, "waiting for background terminal"):
			return "waiting-command"
		case strings.HasPrefix(title, "running tests"), strings.HasPrefix(title, "testing "), strings.HasPrefix(title, "verifying "):
			return "checking"
		case strings.HasPrefix(title, "preparing "):
			return "preparing"
		case strings.HasPrefix(title, "reading "), strings.HasPrefix(title, "reviewing "), strings.HasPrefix(title, "inspecting "):
			return "reading"
		case strings.HasPrefix(title, "searching "):
			return "searching"
		case strings.HasPrefix(title, "editing "), strings.HasPrefix(title, "applying patch"):
			return "editing"
		case strings.HasPrefix(title, "running "):
			return "command"
		}
		return ""
	}
	return ""
}
