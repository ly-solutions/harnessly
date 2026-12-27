package screen

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/jscompat"
)

const composerTailLines = 8

var codexDisabledInputRE = re(`(?m)^` + sp + `*[›»]?` + sp + `*Input disabled\.`)

// A Codex composer can use » instead of ›. Unlike › this character is
// common in prose. Only consider the first row in the last pair of rules.
// A disabled input or a menu in that position masks older prompts too.
type codexFrame struct {
	start, end int // includes the marker, excludes the bottom rule
	input      bool
}

func doubleChevronBox(lines []string) *codexFrame {
	bottom := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if !strings.Contains(lines[i], "────────") {
			continue
		}
		border := trim(StripANSI(lines[i]))
		if strings.Trim(border, "─") != "" {
			continue
		}
		if bottom == -1 {
			bottom = i
			continue
		}
		if i+1 >= bottom {
			break
		}
		rest, ok := strings.CutPrefix(StripANSI(lines[i+1]), "»")
		if !ok {
			break
		}
		frame := &codexFrame{start: i + 1, end: bottom}
		text := trimStart(rest)
		if !composerLine("›"+rest) || numberedOptionStart(text) || checkboxStart(text) ||
			codexDisabledInputRE.MatchString("›"+rest) {
			return frame
		}
		// A bare prompt or the standard placeholder also occurs in a short
		// pane without a footer. For other text require a Codex status row.
		frame.input = text == "" || trim(text) == codexPlaceholder
		for _, raw := range lines[bottom+1 : min(len(lines), bottom+6)] {
			if codexStatusRow(raw) {
				frame.input = true
				break
			}
		}
		return frame
	}
	return nil
}

func codexStatusRow(line string) bool {
	row := strings.ToLower(trim(StripANSI(line)))
	return strings.Contains(row, "? for shortcuts") || strings.Contains(row, "context left") ||
		strings.Contains(row, "tab to queue") || strings.HasPrefix(row, "gpt-") && strings.Contains(row, " · ")
}

const codexPlaceholder = "Ask Codex to do anything"

// composerLine: a line of Codex's composer, "›" alone or followed by text that is not a numbered option ("› 1. Yes")
// or a checklist item ("› [x] …") of a popup.
func composerLine(line string) bool {
	rest, ok := strings.CutPrefix(trimStart(line), "›")
	if !ok {
		return false
	}
	text := trimStart(rest)
	if text == "" {
		return true
	}
	switch spaces := utf8.RuneCountInString(rest) - utf8.RuneCountInString(text); {
	case spaces == 0:
		return false
	case spaces > 1:
		// Past the first space the text still starts with a space, which is neither a number nor a checkbox.
		return true
	}
	return !numberedOptionStart(text) && !checkboxStart(text)
}

func numberedOptionStart(s string) bool {
	digits := len(s) - len(strings.TrimLeft(s, "0123456789"))
	return digits > 0 && strings.HasPrefix(s[digits:], ".")
}

func checkboxStart(s string) bool {
	return len(s) >= 3 && s[0] == '[' && (s[1] == ' ' || s[1] == 'x' || s[1] == '-') && s[2] == ']'
}

// IsCodexComposerReady: a plain capture shows Codex's composer taking input — a composer line among the last 8
// non-blank-ended lines, no "Input disabled." and no update prompt. Codex reports its session only after the first
// prompt, so this is how a fresh Codex tab is known to be up.
func IsCodexComposerReady(content string) bool {
	if content == "" {
		return false
	}
	if u := MatchCodexUpdatePrompt(content); u != nil && u.Status == CodexUpdatePrompt {
		return false
	}
	if codexDisabledInputRE.MatchString(lineTerminators.Replace(content)) {
		return false
	}
	lines := strings.Split(content, "\n")
	end := len(lines)
	for end > 0 && blank(lines[end-1]) {
		end--
	}
	if end == 0 {
		return false
	}
	if strings.Contains(content, "»") {
		if frame := doubleChevronBox(lines[:end]); frame != nil {
			return frame.input && frame.start >= end-composerTailLines
		}
	}
	for _, line := range lines[max(0, end-composerTailLines):end] {
		for _, part := range strings.Split(lineTerminators.Replace(line), "\n") {
			if composerLine(part) {
				return true
			}
		}
	}
	return false
}

// Codex update screen states.
const (
	CodexUpdatePrompt   = "prompt"
	CodexUpdateUpdating = "updating"
	CodexUpdateSuccess  = "success"
)

// CodexUpdate is Codex's own update screen.
type CodexUpdate struct {
	Status         string  `json:"status"`
	CurrentVersion *string `json:"currentVersion"`
	LatestVersion  *string `json:"latestVersion"`
	UpdateCommand  *string `json:"updateCommand"`
}

var (
	updateSuccessRE  = re(`(?i)Update ran successfully! Please restart Codex\.`)
	updateVersionRE  = re(`(?i)Update available!` + sp + `+([0-9]` + nsp + `*)` + sp + `+->` + sp + `+([0-9]` + nsp + `*)`)
	updateNotesRE    = re(`(?i)Release notes:`)
	updateSkipRE     = re(`(?i)Skip until next version`)
	updatingRE       = re("(?i)Updating Codex via `")
	updateCommandRE  = re("(?i)Update now" + sp + "+\\(runs `([^`]+)`\\)")
	updateWhitespace = re(sp + `+`)
)

// MatchCodexUpdatePrompt reads Codex's update screen from terminal text (wrapped lines are joined first): the prompt
// with both versions and the update command, the update running, or done; nil for anything else.
func MatchCodexUpdatePrompt(text string) *CodexUpdate {
	flat := updateWhitespace.ReplaceAllString(text, " ")
	if updateSuccessRE.MatchString(flat) {
		return &CodexUpdate{Status: CodexUpdateSuccess}
	}
	version := updateVersionRE.FindStringSubmatch(flat)
	choices := updateNotesRE.MatchString(flat) && updateSkipRE.MatchString(flat)
	if version == nil || !choices {
		if updatingRE.MatchString(flat) {
			return &CodexUpdate{Status: CodexUpdateUpdating}
		}
		return nil
	}
	u := &CodexUpdate{Status: CodexUpdatePrompt, CurrentVersion: &version[1], LatestVersion: &version[2]}
	if updatingRE.MatchString(flat) {
		u.Status = CodexUpdateUpdating
	}
	if m := updateCommandRE.FindStringSubmatch(flat); m != nil {
		u.UpdateCommand = &m[1]
	}
	return u
}

const codexProbeChars = 24

var (
	codexInputRE  = re(`^` + sp + `*›` + sp + `?` + dot + `*$`)
	codexBoxStart = re(`^` + sp + `*›` + sp + `?`)
	pastedTokenRE = re(`\[Pasted Content`)
)

// CodexStillInBox: Codex's prompt box (its last › line and the 5 lines under it) still holds the message — its first
// 24 characters, whitespace collapsed, or a "[Pasted Content …]" token. A placeholder or a steer list reads as gone.
func CodexStillInBox(screen, text string) bool {
	lines := strings.Split(strings.ReplaceAll(screen, "\r", ""), "\n")
	if strings.Contains(screen, "»") {
		if frame := doubleChevronBox(lines); frame != nil {
			if !frame.input {
				return false
			}
			// Never match a queued message against the project path or
			// help below the frame, or a substring of somebody else's draft.
			box := collapse(strings.TrimPrefix(strings.Join(lines[frame.start:frame.end], " "), "»"))
			if box == "" || box == codexPlaceholder || blank(text) {
				return false
			}
			if strings.HasPrefix(box, "[Pasted Content ") {
				return box == "[Pasted Content "+strconv.Itoa(utf8.RuneCountInString(text))+" chars]"
			}
			return box == collapse(text)
		}
	}
	index := lastIndex(lines, codexInputRE.MatchString)
	if index < 0 {
		return false
	}
	// Older single-chevron panes separate the footer with a blank line
	// or draw it directly below the input. A path is never part of a draft.
	end := index + 1
	for end < min(len(lines), index+6) && !blank(lines[end]) && !separatorLine(lines[end]) && !codexStatusRow(lines[end]) {
		end++
	}
	box := collapse(codexBoxStart.ReplaceAllString(strings.Join(lines[index:end], " "), ""))
	if pastedTokenRE.MatchString(box) {
		return true
	}
	msg := collapse(text)
	if box == "" || box == codexPlaceholder || msg == "" {
		return false
	}
	if utf8.RuneCountInString(msg) <= codexProbeChars {
		return box == msg
	}
	return strings.HasPrefix(box, jscompat.Slice(msg, codexProbeChars))
}

var (
	claudePastedRE = re(`\[Pasted text #\d+`)
	// claudeImageRE: a reference the box wrapped midway too ("[Image" at a line's end, "#104]" next).
	claudeImageRE = re(`\[Image` + sp + `+#\d+\]`)
)

// ClaudeStillInBox: the text on Claude Code's input line (Read's Input, its first line) is this message — a
// "[Pasted text #n …]" token, or the message's start: the line's first 24 characters, image tokens and whitespace
// aside, begin the message, or the message's first 24 characters are on the line — or, for a message too long for the
// box, a piece of it at least 24 characters long. An empty line reads as gone.
func ClaudeStillInBox(input, text string) bool {
	box := collapse(claudeImageRE.ReplaceAllString(input, " "))
	if box == "" {
		return false
	}
	if claudePastedRE.MatchString(box) {
		return true
	}
	msg := collapse(text)
	if msg == "" {
		return false
	}
	// The line starts with the message, or (a wrapped message) the whole line is the message's start, long enough not to
	// be someone's short draft that happens to begin the same way.
	probe := jscompat.Slice(msg, codexProbeChars)
	if strings.HasPrefix(box, probe) {
		return true
	}
	if utf8.RuneCountInString(box) < codexProbeChars {
		return false
	}
	// A long message does not fit the box: Claude shows the rows around the cursor, so the box's first visible row (the
	// one with ❯) starts in the middle of the message. The box is then a piece of the message, compared without white
	// space (the box wraps anywhere and joins its rows with spaces).
	return strings.HasPrefix(msg, box) || strings.Contains(noSpace(msg), noSpace(box))
}

// SameMessage: a user entry of the transcript is this message — the same text, picture references and white space
// aside, or (a message long enough not to be a coincidence) the entry carries it whole, as Claude may wrap it.
func SameMessage(entry, text string) bool {
	e := noSpace(claudeImageRE.ReplaceAllString(entry, " "))
	m := noSpace(claudeImageRE.ReplaceAllString(text, " "))
	if m == "" {
		return false
	}
	return e == m || utf8.RuneCountInString(m) >= codexProbeChars && strings.Contains(e, m)
}

// MessageHash names a message's text the way SameMessage compares it — picture references and white space aside — so
// the agent's prompt-submit hook and the queue can say «this text» without carrying it. "" for a text with no words.
func MessageHash(text string) string {
	m := noSpace(claudeImageRE.ReplaceAllString(text, " "))
	if m == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(m))
	return hex.EncodeToString(sum[:8])
}

// JoinedIn: a user entry of the transcript holds this message as one of several. Claude reads the messages waiting in
// its queue at once, as one prompt of their texts one after another, a line apart (14.11, HRN-1470: two steered messages
// came as one `queued_command`). The message is a whole run of the entry's lines — not merely a part of a line — and
// not the whole entry (that is SameMessage's case).
func JoinedIn(entry, text string) bool {
	m := noSpace(claudeImageRE.ReplaceAllString(text, " "))
	if m == "" || !strings.Contains(entry, "\n") {
		return false
	}
	lines := strings.Split(entry, "\n")
	norm := make([]string, len(lines))
	for i, l := range lines {
		norm[i] = noSpace(claudeImageRE.ReplaceAllString(l, " "))
	}
	for i := range norm {
		if norm[i] == "" || !strings.HasPrefix(m, norm[i]) {
			continue
		}
		rest := m
		for j := i; j < len(norm); j++ {
			if !strings.HasPrefix(rest, norm[j]) {
				break
			}
			rest = rest[len(norm[j]):]
			if rest == "" {
				return m != strings.Join(norm, "")
			}
		}
	}
	return false
}

// CutShort: a user entry of the transcript is the start of this message and not all of it — Claude took the box while
// the paste was still coming in (a loaded machine) and read the rest as gone. Long enough not to be a coincidence.
func CutShort(entry, text string) bool {
	e := noSpace(claudeImageRE.ReplaceAllString(entry, " "))
	m := noSpace(claudeImageRE.ReplaceAllString(text, " "))
	return len(e) < len(m) && utf8.RuneCountInString(e) >= codexProbeChars && strings.HasPrefix(m, e)
}

// ClaudeBoxHoldsEnd: Claude's box has read a paste of this message to its end — the box ends with the message's last
// 24 characters (white space and picture references aside), or Claude folded the paste into a "[Pasted text #n …]".
func ClaudeBoxHoldsEnd(box, text string) bool {
	if claudePastedRE.MatchString(collapse(box)) {
		return true
	}
	b := noSpace(claudeImageRE.ReplaceAllString(box, " "))
	m := []rune(noSpace(claudeImageRE.ReplaceAllString(text, " ")))
	tail := string(m[max(0, len(m)-codexProbeChars):])
	return tail != "" && strings.HasSuffix(b, tail)
}

// ClaudeBoxPieceOf: what is left in Claude's box (picture references aside) is a piece of text, however short — the box
// being cleared of a message of ours row by row.
func ClaudeBoxPieceOf(input, text string) bool {
	box := noSpace(claudeImageRE.ReplaceAllString(input, " "))
	return box != "" && strings.Contains(noSpace(claudeImageRE.ReplaceAllString(text, " ")), box)
}

// noSpace drops every white space character.
func noSpace(s string) string {
	return strings.Map(func(r rune) rune {
		if jscompat.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

// imageSourceRE is the line Claude Code writes under a picture it read from a path: `[Image: source: /x/y.png]`.
var imageSourceRE = re(`\[Image:\s*source:[^\]]*\]`)

// PicturesOnly: a user entry of the transcript holds picture references and nothing else — the entry of a message of
// pictures alone, which has no words to be known by.
func PicturesOnly(entry string) bool {
	if !claudeImageRE.MatchString(entry) && !imageSourceRE.MatchString(entry) {
		return false
	}
	return noSpace(imageSourceRE.ReplaceAllString(claudeImageRE.ReplaceAllString(entry, " "), " ")) == ""
}
