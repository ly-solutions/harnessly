package typist

import (
	"regexp"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/jscompat"
	"github.com/ly-solutions/harnessly/internal/screen"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// Whitespace means what JavaScript's \s means, as everywhere the screen is read; nsp is its complement.
const (
	sp  = jscompat.SpaceClass
	nsp = `[^\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]`
)

// MenuKind is what the menu on a screen asks.
type MenuKind string

const (
	NoMenu         MenuKind = ""
	MenuQuestion   MenuKind = "question"   // the agent's own question dialog (Claude's AskUserQuestion, Codex's request_user_input)
	MenuPermission MenuKind = "permission" // a tool permission prompt
	MenuPlan       MenuKind = "plan"       // the plan approval prompt
	MenuOther      MenuKind = "other"      // any other numbered choice block (a picker, a trust dialog)
)

// Screen is one look at an agent's pane. Input is meaningful only with InputLine; Box is the whole input box (its
// wrapped lines too), Pictures the [Image #n] references in it, OnlyPictures that it holds nothing else.
type Screen struct {
	Readable bool
	Plain    string
	Busy     bool
	Menu     MenuKind
	// Panel: a TUI panel or picker is open over the box (Claude's /effort slider, its /model picker).
	Panel bool
	// Aside: one of those the person left open (Claude's /login, /model, /effort), which Esc closes safely.
	Aside   screen.Aside
	Options []string // the menu's options as the screen shows them
	// Request is what the menu asks, its heading on the screen.
	Request        string
	CodexRateLimit bool // automatic model switch offer, including between turns
	// CredentialPromptID binds a local choice to the credential hint drawn in this prompt. It never leaves the runtime.
	CredentialPromptID string
	credentialFocus    int // selected row of an unnumbered credential prompt (1 or 2)
	continuePrompt     bool
	// cut: the window is too low for the menu, some of its options are not drawn.
	cut       bool
	Input     string
	InputLine bool
	Box       string
	Pictures  int
	// OnlyPictures: the box holds picture references and nothing else.
	OnlyPictures bool
	// Queued: Claude shows messages waiting in its own queue (a steered message not handed over yet).
	Queued bool
	// Ghost: the next prompt Claude suggests in its empty box.
	Ghost string
	// Word: the reply Claude is writing, off the screen, while it works (empty: none shown).
	Word string
	// styled is the capture the screen was read from, colours and all.
	styled string
}

var startupYesNo = regexp.MustCompile(`(?i)(?:\[y/n\]|\(y/n\))\s*[:?]?$`)

// StartupPicker recognizes a menu or an active picker footer below the cursor. A stale
// footer higher in the terminal history does not consume an otherwise ready input box.
func (s Screen) StartupPicker() bool {
	if s.Menu != NoMenu {
		return true
	}
	plain := strings.TrimSpace(s.Plain)
	last := plain[strings.LastIndexByte(plain, '\n')+1:]
	return s.Panel && screen.CountPanelHints(last) != 0 || startupYesNo.MatchString(last)
}

// Cut: the menu shows only the options that fit.
func (s Screen) Cut() bool { return s.cut }

// PromptReady: the agent shows an input line and is not working.
func (s Screen) PromptReady() bool { return s.Readable && s.InputLine && !s.Busy && s.Menu == NoMenu }

var (
	// imageRef: the box wraps a long line anywhere, a reference too ("[Image" at a line's end, "#104]" next).
	imageRef      = regexp.MustCompile(`\[Image` + sp + `+#\d+\]`)
	imageRefSpace = regexp.MustCompile(sp + `+`)
	// imageTokensOnly: a box of picture references alone, one wrapped midway included.
	imageTokensOnly = regexp.MustCompile(`^` + sp + `*(?:\[Image` + sp + `+#\d+\]` + sp + `*)+$`)
	boxRule         = regexp.MustCompile(`^` + sp + `*─{3,}` + sp + `*$`)
)

// Read classifies a styled capture of an agent's pane.
func Read(styled string, provider wire.Provider) Screen {
	if provider == wire.ProviderAntigravity {
		return readAntigravity(styled)
	}
	st := screen.Read(styled)
	s := Screen{Readable: true, Plain: st.Plain, Busy: st.Busy, Panel: st.Panel, Input: st.Input, InputLine: st.InputLine,
		styled: styled}
	if provider == wire.ProviderCodex {
		if q, ok := screen.ReadCodexQuestion(st.Plain); ok {
			// Its footer says "esc to interrupt" and its options read like a permission's: neither is so.
			s.Busy, s.Panel, s.Input, s.InputLine = false, false, "", false
			s.Menu, s.Options, s.Request = MenuQuestion, q.Options, q.Text
			return s
		}
	}
	s.Menu, s.Options = menuOf(st)
	if st.InputLine && st.Menu != nil && screen.InputLineRow(styled) <= screen.MenuBottomRow(st.Plain, st.Menu) {
		// The input line is below everything: a ❯ or › line at or above a menu's options is the prompt of an earlier
		// message (Claude) or the menu's focused option (Codex), and the menu stands in place of the input line.
		s.Input, s.InputLine = "", false
	}
	if st.Menu != nil {
		// A picker scrolled in its window (the /model list) stays as it is: the person reads it in the terminal.
		s.cut = st.Menu.Cut && (len(st.Menu.Options) == 1 || s.Menu == MenuPlan || s.Menu == MenuPermission)
		s.continuePrompt = st.Menu.ContinuePrompt
		s.Request = menuRequest(st.Menu)
	}
	if provider == wire.ProviderCodex && s.Menu == MenuOther && !s.InputLine && !s.cut && len(s.Options) == 3 {
		s.readCodexRateLimit()
	}
	if provider == wire.ProviderClaude {
		s.readCredentialPrompt()
	}
	if st.Busy && provider != wire.ProviderCodex {
		s.Word = liveReply(st.Plain)
	}
	// The input line reads empty with its placeholder shown; only typed input has a box worth reading.
	if st.Input != "" {
		s.Box = st.Input
		if provider != wire.ProviderCodex {
			s.Box = inputBoxText(st.Plain)
		}
		s.Pictures, s.OnlyPictures = CountImageRefs(s.Box), imageTokensOnly.MatchString(s.Box)
	}
	if provider == wire.ProviderClaude && s.PromptReady() && s.Input == "" {
		s.Ghost = screen.ReadGhost(styled)
	}
	if provider != wire.ProviderCodex {
		s.Queued = screen.QueueInPromptBox(styled)
		s.Aside = screen.ClaudeAside(st.Plain)
	}
	return s
}

// Codex prints descriptions in a second column that wraps with the pane width.
// Keep the choice labels stable when the person resizes the terminal before answering.
func (s *Screen) readCodexRateLimit() {
	const title = "Approaching rate limits"
	const keep = "2. Keep current model"
	const never = "3. Keep current model (never show again)"
	// The generic heading reader skips blank lines, so it can include the
	// indented tail of the previous answer. Anchor on a whole title line.
	request := s.Request
	if i := strings.LastIndex(request, "\n"+title+"\n"); i >= 0 {
		request = request[i+1:]
	}
	question := strings.Join(strings.Fields(request), " ")
	if !strings.HasPrefix(question, title+" Switch to ") || !strings.HasSuffix(question, " for lower credit usage?") ||
		s.Options[1] != keep || !strings.HasPrefix(s.Options[2], never) {
		return
	}
	model := strings.TrimSuffix(strings.TrimPrefix(question, title+" Switch to "), " for lower credit usage?")
	first := "1. Switch to " + model
	if model == "" || strings.Contains(model, " ") || (s.Options[0] != first && !strings.HasPrefix(s.Options[0], first+" ")) {
		return
	}
	s.CodexRateLimit = true
	s.Request = title + "\n" + strings.TrimPrefix(question, title+" ")
	s.Options = []string{first, keep, never}
}

// Look reads the pane; a pane that cannot be read is a Screen that is not Readable. A permission dialog too tall for
// the window has its top off the screen and out of the scrollback (Claude draws it on the alternate screen), so the
// call in it cannot be read whole: the pane grows when it can, and the look reads the dialog as redrawn.
func Look(p Pane, provider wire.Provider) Screen {
	styled, ok := p.CaptureStyled()
	if !ok {
		return Screen{}
	}
	s := Read(styled, provider)
	if !s.dialogCut(provider) {
		return s
	}
	if g, ok := p.(DialogGrower); ok && g.GrowForDialog() {
		styled, ok = p.CaptureStyled()
		if !ok {
			return Screen{}
		}
		return Read(styled, provider)
	}
	// A terminal is attached and keeps its size: the dialog is read at a larger one for a moment.
	if t, ok := p.(TallCapturer); ok {
		if tall, ok := t.CaptureTall(styled); ok {
			return Read(tall, provider)
		}
	}
	return s
}

func menuRequest(m *screen.Menu) string {
	parts := []string{}
	for _, p := range []*string{m.Title, m.Request} {
		if p != nil && !blank(*p) {
			parts = append(parts, strings.TrimSpace(*p))
		}
	}
	return strings.Join(parts, "\n")
}

// dialogCut: the menu shows only the options that fit, or Claude's permission dialog is up without the solid rule it
// always opens with, so its top is off the screen.
func (s Screen) dialogCut(provider wire.Provider) bool {
	if s.cut {
		return true
	}
	if provider == wire.ProviderCodex || s.Menu != MenuPermission {
		return false
	}
	return !slices.ContainsFunc(strings.Split(s.Plain, "\n"), solidRuleRE.MatchString)
}

func menuOf(st screen.State) (MenuKind, []string) {
	switch {
	case screen.IsQuestionOnScreen(st.Plain):
		opts := []string{}
		if st.Menu != nil {
			opts = st.Menu.Options
		}
		return MenuQuestion, opts
	case st.Menu == nil:
		return NoMenu, nil
	}
	if plan := screen.ParsePlanOptions(st.Plain); len(plan) > 0 && planPrompt(st.Plain) {
		return MenuPlan, plan
	}
	if screen.IsLaunchConfirm(st.Plain) {
		// «Switch model?» and «Change effort level?» are answered by the typist that typed the command: they are
		// numbered Yes/No like a permission prompt, but no tool asked, and a gate made of one never closes.
		return MenuOther, st.Menu.Options
	}
	if perm := screen.ParsePermissionOptions(st.Plain); len(perm.Options) > 0 {
		return MenuPermission, perm.Options
	}
	return MenuOther, st.Menu.Options
}

var planPromptRE = regexp.MustCompile(`(?i)plan|auto-accept edits`)

// planPrompt: the menu is Claude's plan approval — its heading or options speak of the plan.
func planPrompt(plain string) bool {
	lines := strings.Split(plain, "\n")
	return planPromptRE.MatchString(strings.Join(lines[max(0, len(lines)-25):], "\n"))
}

var toolBullet = regexp.MustCompile(`^● [A-Za-z_][\w:.\-]*\(`)

// liveReplyMax is how much of the reply "now" carries.
const liveReplyMax = 160

// liveReply is the reply Claude writes this moment: the last bullet of a plain screen when it is text — "● …", not a
// tool call, not a group of calls (its "⎿" lines under it) — with the lines it wraps onto, joined by spaces and cut to
// liveReplyMax characters. A text bullet with anything but the spinner or the input box under it is finished: the feed
// has it already, and the line under the turn would only repeat an older thought.
func liveReply(plain string) string {
	lines := strings.Split(plain, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		rest, ok := strings.CutPrefix(lines[i], "● ")
		if !ok {
			continue
		}
		if toolBullet.MatchString(lines[i]) {
			return ""
		}
		parts := []string{strings.TrimSpace(rest)}
		next := len(lines)
		for j, l := range lines[i+1:] {
			if !strings.HasPrefix(l, "  ") || strings.TrimSpace(l) == "" || strings.HasPrefix(strings.TrimSpace(l), "⎿") {
				next = i + 1 + j
				break
			}
			parts = append(parts, strings.TrimSpace(l))
		}
		if !writtenNow(lines[next:]) {
			return ""
		}
		text := strings.Join(parts, " ")
		if rs := []rune(text); len(rs) > liveReplyMax {
			text = string(rs[:liveReplyMax-1]) + "…"
		}
		return text
	}
	return ""
}

// writtenNow: what stands under a text bullet leaves it the one Claude writes now — nothing, or (blank lines aside)
// the spinner, a tip under it, or the input box.
func writtenNow(below []string) bool {
	for _, l := range below {
		switch t := strings.TrimSpace(l); {
		case t == "":
			continue
		case screen.SpinnerLine(t), boxRule.MatchString(l), strings.HasPrefix(t, "❯"):
			return true
		default:
			return false
		}
	}
	return true
}

// inputBoxText is the text of Claude's input box on a plain screen: its input line (❯ at the line's start) and the
// lines it wraps onto, up to the box's bottom rule, joined by spaces.
func inputBoxText(plain string) string {
	lines := strings.Split(plain, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		rest, ok := strings.CutPrefix(lines[i], "❯")
		if !ok {
			continue
		}
		parts := []string{rest}
		for _, l := range lines[i+1:] {
			if boxRule.MatchString(l) {
				break
			}
			parts = append(parts, l)
		}
		return strings.Join(parts, " ")
	}
	return ""
}

// CountImageRefs counts the `[Image #n]` references in a text, wrapped ones too.
func CountImageRefs(text string) int { return len(imageRef.FindAllStringIndex(text, -1)) }

// NewImageRefs counts the references on a screen that the earlier one did not have, reference by reference: older
// ones that scrolled away meanwhile do not hide new ones, and a number shown again after a reset counts once more.
func NewImageRefs(before, now string) int {
	seen := map[string]int{}
	for _, r := range imageRef.FindAllString(before, -1) {
		seen[imageRefSpace.ReplaceAllString(r, " ")]++
	}
	n := 0
	for _, r := range imageRef.FindAllString(now, -1) {
		if r = imageRefSpace.ReplaceAllString(r, " "); seen[r] > 0 {
			seen[r]--
			continue
		}
		n++
	}
	return n
}

// Decision is whether a message may be typed now.
type Decision string

const (
	DecideSend        Decision = "send"
	DecideWait        Decision = "wait"
	DecideBlockedMenu Decision = "blocked-menu"
	DecideBlockedText Decision = "blocked-text"
)

// Deliverable decides from the screen: nothing readable or no input line, or a working agent → wait; a menu (it would
// take the keys as an answer) → blocked-menu; text in the box (it would go along with ours) → blocked-text; else send.
func Deliverable(s Screen) Decision {
	switch {
	case !s.Readable || s.Menu == NoMenu && !s.InputLine:
		return DecideWait
	case s.Menu != NoMenu:
		return DecideBlockedMenu
	case s.Busy:
		return DecideWait
	case !blank(s.Input):
		return DecideBlockedText
	}
	return DecideSend
}

// StillInBox: the box still holds text, the message's start (Claude: the whole box, its wrapped lines and wrapped
// picture references too; Codex: its prompt box).
func StillInBox(s Screen, provider wire.Provider, text string) bool {
	if provider == wire.ProviderCodex {
		return screen.CodexStillInBox(s.Plain, text)
	}
	return !blank(text) && screen.ClaudeStillInBox(unwrapRefs(s.Box), text)
}

// unwrapRefs joins references the box wrapped midway, so the screen package reads them as references.
func unwrapRefs(box string) string {
	return imageRef.ReplaceAllStringFunc(box, func(r string) string { return imageRefSpace.ReplaceAllString(r, " ") })
}

func blank(s string) bool { return strings.TrimFunc(s, jscompat.IsSpace) == "" }
