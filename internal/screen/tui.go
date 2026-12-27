package screen

import (
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	// Claude draws its todo list between the spinner and the input box: a list of ten pushes the spinner 20 lines up.
	busyTailLines  = 30
	menuScanLines  = 25
	panelHintLines = 20
	panelLines     = 30
	headingLines   = 4
)

var (
	escToInterruptRE = re(`(?i)esc to interrupt`)
	// In a narrow terminal Codex truncates the interrupt hint after the live timer.
	// The longer background terminal label can push even the separator off screen.
	codexTerminalWaitRE = re(`^\s*• Waiting for background terminal \((?:\d+h )?(?:\d+m )?\d+s (?:•)?…\s*$`)
	codexClippedRE      = re(`^\s*• .+ \((?:\d+h )?(?:\d+m )?\d+s • ([a-z ]{0,16})…\s*$`)
	// Claude: "✽ Contemplating… (2s · ↓ 20 tokens)" while working, "✻ Baked for 5s" (no ellipsis) when done. The verb
	// may be a few words — "✻ Compacting conversation… (2s)", "· Running PreCompact hooks…" — and a narrow pane or a
	// draft in the box drops "esc to interrupt" from the footer, so the spinner alone must say busy. At most four
	// words and the ellipsis at a word's end: a line of output that starts with "* " and trails off is longer.
	claudeSpinnerRE = re(`^[·✢✳✶✻✽*]` + sp + `+` + nsp + `+(?: ` + nsp + `+){0,3}…(?:` + sp + `|$)`)
)

func busyLine(line string) bool {
	if escToInterruptRE.MatchString(line) || claudeSpinnerRE.MatchString(line) {
		return true
	}
	if !strings.Contains(line, "•") {
		return false
	}
	m := codexClippedRE.FindStringSubmatch(line)
	return m != nil && strings.HasPrefix("esc to interrupt", m[1]) || codexTerminalWaitRE.MatchString(line)
}

// IsBusy: the bottom of a plain screen says the agent is working — Claude's spinner line, or "esc to interrupt"
// (Codex "Working (3s • esc to interrupt)", older Claude). While Claude streams text the spinner may be off screen,
// so callers also look at the hook-driven state.
func IsBusy(plain string) bool {
	if _, attempt, _ := ClaudeRetry(plain); attempt > 0 {
		return true
	}
	for _, line := range tail(trimEndLines(plain), busyTailLines) {
		if busyLine(line) {
			return true
		}
	}
	return false
}

// IsBusyAnywhere is IsBusy over the whole screen: a long todo list pushes the spinner above the last lines.
func IsBusyAnywhere(plain string) bool {
	for _, line := range trimEndLines(plain) {
		if busyLine(line) {
			return true
		}
	}
	return false
}

// Menu is a numbered choice block with a focus marker near the bottom of the screen, with its title and question.
type Menu struct {
	Title        *string  `json:"title"`
	Request      *string  `json:"request"`
	Options      []string `json:"options"`
	FocusedIndex int      `json:"focusedIndex"`
	// Cut: the window is too low for the menu, and it shows only the options that fit (Claude scrolls the list).
	Cut bool `json:"-"`
	// ContinuePrompt: an interstitial notice ending with "Enter to continue [· Esc to cancel]" (no numbered options).
	ContinuePrompt bool `json:"-"`
}

var (
	menuSeparatorRE = re(`^` + sp + `*[▔─━]+` + sp + `*$`)
	boxEdgeRE       = re(`^` + sp + `*[│╰╭╮╯┃]`)
	optionNumberRE  = re(`^\d+\.` + sp + `*`)
	yesOptionRE     = re(`^1\.` + sp + `*Yes`)
	// A dialog's last line: an input box never ends on one of these.
	dialogFooterRE = re(`^` + sp + `*(?:ctrl\+g to edit|Esc to cancel|Enter to (?:select|confirm|continue)|(?:.*·` + sp + `)?esc to cancel` + sp + `*$)`)
	// Interstitial notice footer: "Enter to continue · Esc to cancel" or "Press Enter to continue".
	continueFooterRE = re(`^` + sp + `*(?:Press` + sp + `+)?[Ee]nter to continue(?:` + sp + `*[·•]` + sp + `*[Ee]sc to cancel)?` + sp + `*$`)
	escCancelRE      = re(`(?i)esc to cancel`)
	// An option line with the arrow of a list scrolled in its window.
	scrolledOptionRE = re(`^` + sp + `*(?:[❯›>]` + sp + `+)?[↓↑]` + sp + `*\d+\.?`)
)

// cutOptionLines is how many wrapped lines one option may take in cutMenu.
const cutOptionLines = 3

// cutMenu is the dialog of a window so low that one option fits, the focused one, right above the dialog's footer
// (Claude at nine lines and fewer: a terminal docked under the chat). nil when the screen does not end that way.
func cutMenu(lines []string) *Menu {
	end := len(lines) - 1
	for end >= 0 && blank(lines[end]) {
		end--
	}
	if end < 1 || !dialogFooterRE.MatchString(lines[end]) {
		return nil
	}
	seen := 0
	for i := end - 1; i >= 0 && seen < cutOptionLines; i-- {
		if blank(lines[i]) {
			continue
		}
		seen++
		m := numberedLineRE.FindStringSubmatch(lines[i])
		if m == nil || m[1] == "" {
			continue
		}
		rest := trim(m[3])
		if rest == "" {
			return nil
		}
		for _, more := range lines[i+1 : end] {
			if !blank(more) {
				rest += " " + trim(more)
			}
		}
		option := m[2] + ". " + normalizeOption(rest)
		menu := &Menu{Options: []string{option}, Cut: true}
		fillHeading(menu, lines, option)
		return menu
	}
	return nil
}

func fillHeading(menu *Menu, lines []string, firstOption string) {
	heading := menuHeading(lines, firstOption)
	if len(heading) > 0 {
		menu.Title = &heading[0]
	}
	if len(heading) > 1 {
		request := strings.Join(heading[1:], "\n")
		menu.Request = &request
	}
}

// menuHeading is the lines just above the first option, up to a rule, a box edge or unindented text: the menu's title
// and question. Claude puts blank lines between them, Codex does not.
func menuHeading(lines []string, firstOption string) []string {
	label := optionNumberRE.ReplaceAllString(firstOption, "")
	start := -1
	for i, line := range lines {
		if strings.ContainsAny(line, "0123456789") && strings.Contains(line, label) {
			start = i
			break
		}
	}
	var heading []string
	for i := start - 1; i >= 0 && len(heading) < headingLines; i-- {
		line := lines[i]
		if blank(line) {
			continue
		}
		if menuSeparatorRE.MatchString(line) || boxEdgeRE.MatchString(line) || !startsWithSpace(line) {
			break
		}
		heading = append([]string{trim(line)}, heading...)
	}
	return heading
}

// continueMenu is an interstitial notice ending on "Enter to continue [· Esc to cancel]" with no numbered options
// (e.g. Claude Code's billing/auto-mode update notice). It surfaces as a dialog card with Continue [/ Cancel].
func continueMenu(lines []string) *Menu {
	end := len(lines) - 1
	for end >= 0 && blank(lines[end]) {
		end--
	}
	if end < 1 || !continueFooterRE.MatchString(lines[end]) {
		return nil
	}
	var body []string
	for i := end - 1; i >= 0 && len(body) < 16; i-- {
		line := lines[i]
		if blank(line) {
			continue
		}
		if menuSeparatorRE.MatchString(line) || boxEdgeRE.MatchString(line) {
			break
		}
		body = append([]string{trim(line)}, body...)
	}
	if len(body) == 0 {
		return nil
	}
	opts := []string{"Continue"}
	if escCancelRE.MatchString(lines[end]) {
		opts = append(opts, "Cancel")
	}
	menu := &Menu{Options: opts, ContinuePrompt: true}
	menu.Title = &body[0]
	if len(body) > 1 {
		req := strings.Join(body[1:], "\n")
		menu.Request = &req
	}
	return menu
}

// FindMenu is the choice block in the last 25 lines of a plain screen; nil when there is none.
func FindMenu(plain string) *Menu {
	lines := tail(trimEndLines(plain), menuScanLines)
	parsed := ParseChoiceOptions(strings.Join(lines, "\n"))
	if len(parsed.Options) < 2 {
		if cut := cutMenu(lines); cut != nil {
			return cut
		}
		return continueMenu(lines)
	}
	var heading []string
	if parsed.Title != "" {
		for _, l := range strings.Split(parsed.Title, "\n") {
			if l != "" {
				heading = append(heading, l)
			}
		}
	} else {
		heading = menuHeading(lines, parsed.Options[0])
	}
	menu := &Menu{Options: parsed.Options, FocusedIndex: parsed.FocusedIndex, Cut: slices.ContainsFunc(lines, scrolledOptionRE.MatchString)}
	if len(heading) > 0 {
		menu.Title = &heading[0]
	}
	if len(heading) > 1 {
		request := strings.Join(heading[1:], "\n")
		menu.Request = &request
	}
	return menu
}

// YesFocused: the focus is on the first option and it reads "1. Yes…" — Claude's "Switch model?" asked with its
// default answer.
func (m *Menu) YesFocused() bool {
	return m != nil && m.FocusedIndex == 0 && len(m.Options) > 0 && yesOptionRE.MatchString(m.Options[0])
}

// Footers of TUI panels and pickers. Case matters: Claude's "(shift+tab to cycle)" and "esc to interrupt" are no panels.
var panelHintRE = re(`Esc to (?:cancel|close|exit|go back|dismiss)|esc to (?:close|go back|cancel|exit|dismiss)|Enter to (?:select|confirm|set|continue)|enter to (?:select|confirm|continue)|↑/↓|←/→|Tab to (?:switch|cycle)`)

// mayHoldPanelHint is what every match of panelHintRE contains: the unanchored alternation tried each position of
// every line, the most of the runtime's time on a screen.
func mayHoldPanelHint(line string) bool {
	return strings.Contains(line, " to ") || strings.Contains(line, "↑/↓") || strings.Contains(line, "←/→")
}

// CountPanelHints counts the panel footer lines among the last 20 lines of a plain screen.
func CountPanelHints(plain string) int {
	n := 0
	for _, line := range tail(trimEndLines(plain), panelHintLines) {
		if mayHoldPanelHint(line) && panelHintRE.MatchString(line) {
			n++
		}
	}
	return n
}

var (
	panelTopRE  = re(`^` + sp + `*▔{8,}` + sp + `*$`)
	panelRuleRE = re(`^(?:[▔─━]|` + sp + `)+$`)
)

// PanelSnapshot is the panel part of a plain screen: below Claude's ▔▔▔ top rule when there is one (the history above
// it is not the panel), without blank lines and rules, at most the last 30 lines.
func PanelSnapshot(plain string) string {
	lines := trimEndLines(plain)
	top := lastIndex(lines, panelTopRE.MatchString)
	var kept []string
	for _, line := range lines[top+1:] {
		if !blank(line) && !panelRuleRE.MatchString(line) {
			kept = append(kept, line)
		}
	}
	return strings.Join(tail(kept, panelLines), "\n")
}

// sgrRE is one SGR sequence; parameter 2 is "dim", which both CLIs draw their input placeholder with.
var sgrRE = re(`^\x1b\[([0-9;]*)m`)

func hasParam(params, want string) bool {
	for _, p := range strings.Split(params, ";") {
		if p == want {
			return true
		}
	}
	return false
}

// inputMarker: the line starts with ❯ (Claude) or › (Codex) followed by a space, a no-break space, an escape or
// nothing; the rest of the line comes back.
func inputMarker(line string, escapeEnds bool) (string, bool) {
	r, size := utf8.DecodeRuneInString(line)
	if r != '❯' && r != '›' {
		return "", false
	}
	rest := line[size:]
	if rest == "" {
		return rest, true
	}
	next, _ := utf8.DecodeRuneInString(rest)
	return rest, next == ' ' || next == ' ' || (escapeEnds && next == '\x1b')
}

// ReadInputLine reads the text typed into the TUI's own input line from a styled capture: the last line that starts
// at column 0 with ❯ or › (leading SGR resets aside). An input showing its dim placeholder reads "". ok is false when
// no input line is on screen. Only the input line itself counts: a wrapped draft is judged by its first line.
func ReadInputLine(styled string) (text string, ok bool) {
	text, row := readInputLine(styled)
	return text, row >= 0
}

// InputLineRow is the row, from the top of the capture, of the line ReadInputLine reads; -1 when there is none.
func InputLineRow(styled string) int {
	_, row := readInputLine(styled)
	return row
}

func readInputLine(styled string) (string, int) {
	lines := trimEndLines(styled)
	if strings.Contains(styled, "»") {
		if frame := doubleChevronBox(lines); frame != nil {
			if !frame.input {
				return "", -1
			}
			if trim(strings.TrimPrefix(StripANSI(lines[frame.start]), "»")) == codexPlaceholder &&
				frame.end == frame.start+1 {
				return "", frame.start
			}
			lines = lines[:frame.start+1]
			lines[frame.start] = strings.Replace(lines[frame.start], "»", "›", 1)
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		// Leading attribute changes belong to the previous line's styling.
		for {
			m := sgrRE.FindStringIndex(line)
			if m == nil {
				break
			}
			line = line[m[1]:]
		}
		rest, found := inputMarker(line, true)
		if !found {
			continue
		}
		dim, inv := false, false
		for {
			if m := sgrRE.FindStringSubmatch(rest); m != nil {
				switch {
				case hasParam(m[1], "2"):
					dim = true
				case m[1] == "" || hasParam(m[1], "0") || hasParam(m[1], "22"):
					dim = false
				}
				switch {
				case hasParam(m[1], "7"):
					inv = true
				case m[1] == "" || hasParam(m[1], "0") || hasParam(m[1], "27"):
					inv = false
				}
				rest = rest[len(m[0]):]
				continue
			}
			if strings.HasPrefix(rest, " ") {
				rest = rest[1:]
				continue
			}
			if strings.HasPrefix(rest, " ") {
				rest = rest[len(" "):]
				continue
			}
			break
		}
		if dim {
			return "", i
		}
		// Ink/Claude Code draws the block cursor in inverse video (SGR 7) over the first character of a dim
		// placeholder (e.g. `\x1b[7mR\x1b[27m\x1b[2mesend your message to try again`), so dim starts right after
		// that single rune.
		if inv && rest != "" {
			_, sz := utf8.DecodeRuneInString(rest)
			tail := rest[sz:]
			tailDim := false
			for {
				m := sgrRE.FindStringSubmatch(tail)
				if m == nil {
					break
				}
				switch {
				case hasParam(m[1], "2"):
					tailDim = true
				case m[1] == "" || hasParam(m[1], "0") || hasParam(m[1], "22"):
					tailDim = false
				}
				tail = tail[len(m[0]):]
			}
			if tailDim {
				return "", i
			}
		}
		plain := trim(strings.ReplaceAll(StripANSI(rest), " ", " "))
		if plain == "Resend your message to try again" {
			return "", i
		}
		return plain, i
	}
	return "", -1
}

// MenuBottomRow is the row, from the top of the plain capture, of the menu's last option as drawn; -1 when it is not
// found. An input line at or above it is no input line: the prompt of an earlier message in the scrollback (Claude), or
// the menu's own focused option (Codex marks it with the › of its input line).
func MenuBottomRow(plain string, m *Menu) int {
	if m == nil || len(m.Options) == 0 {
		return -1
	}
	if m.ContinuePrompt {
		lines := trimEndLines(plain)
		for i := len(lines) - 1; i >= 0; i-- {
			if continueFooterRE.MatchString(lines[i]) {
				return i
			}
		}
		return -1
	}
	num, ok := OptionNumber(m.Options[len(m.Options)-1])
	if !ok {
		return -1
	}
	lines := trimEndLines(plain)
	for i := len(lines) - 1; i >= 0; i-- {
		if mm := numberedLineRE.FindStringSubmatch(lines[i]); mm != nil && mm[2] == num {
			return i
		}
	}
	return -1
}

// State is one look at a styled capture.
type State struct {
	// Plain is the capture without escape sequences.
	Plain string
	Busy  bool
	Menu  *Menu
	// Panel: a panel or picker footer is among the last lines.
	Panel bool
	// Input is the typed text of the input line ("" when empty or when there is no input line); InputLine says
	// whether an input line is on screen at all.
	Input     string
	InputLine bool
}

// Read classifies a styled capture.
func Read(styled string) State {
	plain := StripANSI(styled)
	input, ok := ReadInputLine(styled)
	return State{
		Plain:     plain,
		Busy:      IsBusy(plain),
		Menu:      FindMenu(plain),
		Panel:     CountPanelHints(plain) > 0,
		Input:     input,
		InputLine: ok,
	}
}

var (
	launchConfirmRE = re(`Switch model\?|Change effort level\?`)
	modelSetRE      = re(`Set model to\b`)
	// "/effort ultracode" answers "Ultracode on (this session only): …".
	effortSetRE = re(`Set effort level to\b|Ultracode on\b`)
	keptRE      = re(`Kept (?:model|effort)\b`)
)

// IsLaunchConfirm: Claude asks "Switch model?" or "Change effort level?".
func IsLaunchConfirm(plain string) bool { return launchConfirmRE.MatchString(plain) }

// CountModelSet counts Claude's "Set model to" lines; a new one means a /model change was applied.
func CountModelSet(plain string) int { return len(modelSetRE.FindAllStringIndex(plain, -1)) }

// CountEffortSet counts Claude's "Set effort level to" and "Ultracode on" lines.
func CountEffortSet(plain string) int { return len(effortSetRE.FindAllStringIndex(plain, -1)) }

// CountKept counts Claude's "Kept model"/"Kept effort" lines; a new one means the change was declined.
func CountKept(plain string) int { return len(keptRE.FindAllStringIndex(plain, -1)) }

var (
	confirmFocusRE = re(`^` + sp + `*[❯›>]` + sp + `+(\d+)\.` + sp + `*(` + nsp + `+)`)
	ultracodeOnRE  = re(`Ultracode on \(`)
	ultracodeOffRE = re(`Ultracode off\.`)
	// "/effort ultracode on" on a model or a setup that cannot run it: «Ultracode isn't available on claude-haiku-4-5.
	// Valid options are: …», «Ultracode needs dynamic workflows enabled (see /config). …».
	ultracodeRefusedRE = re(`Ultracode isn['’]t available on|Ultracode needs dynamic workflows`)
)

// ConfirmFocus reads the focused answer of Claude's "Switch model?"/"Change effort level?" from the lines under its
// title: seen is whether a focused numbered answer is on screen, yes whether it is "1. Yes…". It does not need the
// whole menu: in a short pane (a terminal docked under the chat) Claude's dialog is cut at the bottom and "2. No, go
// back" is not drawn, but its focused first answer is.
func ConfirmFocus(plain string) (seen, yes bool) {
	option, text := ConfirmChoice(plain)
	return option != "", option == "1" && strings.HasPrefix(text, "Yes")
}

// ConfirmChoice returns the focused option number and full text below Claude's confirmation title.
func ConfirmChoice(plain string) (string, string) {
	lines := tail(trimEndLines(plain), menuScanLines)
	title := -1
	for i, line := range lines {
		if launchConfirmRE.MatchString(line) {
			title = i
		}
	}
	if title >= 0 {
		for _, line := range lines[title+1:] {
			if m := confirmFocusRE.FindStringSubmatchIndex(line); m != nil {
				return line[m[2]:m[3]], strings.Join(strings.Fields(line[m[4]:]), " ")
			}
		}
	}
	return "", ""
}

// CountUltracode counts Claude's answers to "/effort ultracode on" ("Ultracode on (this session only): …") or, with
// on false, to "/effort ultracode off" ("Ultracode off. Effort stays high.").
func CountUltracode(plain string, on bool) int {
	if on {
		return len(ultracodeOnRE.FindAllStringIndex(plain, -1))
	}
	return len(ultracodeOffRE.FindAllStringIndex(plain, -1))
}

// CountUltracodeRefused counts Claude's refusals of "/effort ultracode on".
func CountUltracodeRefused(plain string) int {
	return len(ultracodeRefusedRE.FindAllStringIndex(plain, -1))
}

// LastEcho is the answer Claude printed under the last echo of a command line («❯ /model opus» then «⎿  Set model to
// Opus 5.5 …»): the answer's first line, without its «⎿». ok is false when the command's echo is not on the screen.
// Counting answer lines alone misleads in a short pane, where an older answer scrolls off as the new one comes.
func LastEcho(plain, line string) (answer string, ok bool) {
	lines := trimEndLines(plain)
	at := -1
	for i, l := range lines {
		if m := echoRE.FindStringSubmatch(l); m != nil && strings.TrimSpace(m[1]) == line {
			at = i
		}
	}
	if at < 0 {
		return "", false
	}
	for _, l := range lines[at+1:] {
		if blank(l) {
			continue
		}
		if m := answerRE.FindStringSubmatch(l); m != nil {
			return m[1], true
		}
		return "", true
	}
	return "", true
}

var (
	echoRE   = re(`^❯` + sp + `(.+)$`)
	answerRE = re(`^` + sp + `*⎿` + sp + `+(.*)$`)
)

// SpinnerLine: the line is Claude's spinner — «✻ Working… (2s)».
func SpinnerLine(line string) bool { return claudeSpinnerRE.MatchString(line) }
