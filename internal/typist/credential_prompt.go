package typist

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

const claudeKeyHeading = "Detected a custom API key in your environment"
const claudeKeyQuestion = "Do you want to use this API key?"
const claudeKeyRequest = claudeKeyHeading + "\n" + claudeKeyQuestion

// Claude's startup choice is unnumbered on current versions. Match the active question and
// both visible rows independently of the tool-permission parser. The key hint stays local.
func (s *Screen) readCredentialPrompt() {
	question := strings.LastIndex(s.Plain, claudeKeyQuestion)
	if question < 0 {
		return
	}
	var rows []string
	for line := range strings.SplitSeq(s.Plain[question+len(claudeKeyQuestion):], "\n") {
		line = strings.Join(strings.Fields(line), " ")
		if hint := strings.ToLower(line); line != "" && !strings.HasPrefix(hint, "enter to ") && !strings.HasPrefix(hint, "esc to ") {
			rows = append(rows, line)
		}
	}
	if len(rows) > 2 {
		return // Another screen follows this question in scrollback.
	}
	start := strings.LastIndex(s.Plain[:question], claudeKeyHeading)
	// With the heading clipped, only recognize an actual Yes/No menu under the exact question.
	if start < 0 && (len(rows) != 2 || !strings.Contains(rows[0], "Yes") || !strings.Contains(rows[1], "No")) {
		return
	}
	s.Menu, s.Request, s.InputLine, s.Options = MenuOther, claudeKeyRequest, false, nil
	identity := claudeKeyQuestion
	if start >= 0 {
		identity = s.Plain[start:question]
	}
	s.CredentialPromptID = fmt.Sprintf("%x", sha256.Sum256([]byte(identity)))
	if start < 0 || !strings.Contains(identity, "ANTHROPIC_API_KEY") || len(rows) != 2 {
		return
	}
	focus := 0
	for i, row := range rows {
		if strings.HasPrefix(row, "❯ ") || strings.HasPrefix(row, "› ") {
			if focus != 0 {
				return
			}
			focus = i + 1
			rows[i] = strings.TrimSpace(strings.TrimLeft(row, "❯›"))
		}
	}
	numbered := strings.HasPrefix(rows[0], "1. ") && strings.HasPrefix(rows[1], "2. ")
	if numbered {
		rows[0], rows[1] = OptionLabel(rows[0]), OptionLabel(rows[1])
	}
	if focus == 0 || rows[0] != "Yes" || (rows[1] != "No" && rows[1] != "No (recommended)") {
		return
	}
	s.Options = []string{"1. Yes", "2. " + rows[1]}
	if !numbered {
		s.credentialFocus = focus
	}
}
