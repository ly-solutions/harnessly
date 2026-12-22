package screen

import (
	"slices"
	"strconv"
	"strings"
)

// Codex's own question dialog (its request_user_input tool): one question at a time under a "Question 1/2" line, its
// options numbered, a note field of its own (for a question with no options the field is the answer), and a last look
// at what is left unanswered. It is not Claude's dialog: a digit there picks and at once goes to the next question or
// sends the answers, own words are a note to the option "None of the above", and there is no choice of several.

// CodexQuestion is one look at that dialog.
type CodexQuestion struct {
	// Index and Count are "Question 2/3"; both 0 on the last look at unanswered questions.
	Index, Count int
	// Text is the question as the dialog draws it, its lines joined by a space; a long one is drawn page by page.
	Text string
	// Options are the option rows on the screen, numbered; a low window hides some of them.
	Options []string
	// Cursor is the number of the focused option, 0 when none is.
	Cursor int
	// Notes: the text field is open and takes the keys. A question with no options is nothing but the field.
	Notes bool
	// Draft is the text in the field, "" when it shows its hint.
	Draft string
	// Unanswered: "Submit with unanswered questions?" stands in place of the questions.
	Unanswered bool
	// TimesOut: Codex goes on without an answer when the time it shows is over.
	TimesOut bool
}

const (
	codexOtherLabel      = "None of the above"
	codexUnansweredTitle = "Submit with unanswered questions?"
	// codexQuestionLines is how far above its footer the dialog's first line may stand: eight lines of a question,
	// its options with their descriptions, the note field.
	codexQuestionLines = 60
	codexFooterLines   = 3
)

var (
	codexQuestionHeadRE = re(`^` + sp + `*(?:page \d+/\d+ · )?(?:Question (\d+)/(\d+)(?: \(\d+ unanswered\))?|Q(\d+)/(\d+)|page \d+/\d+ · auto-resolves in ` + dot + `*)(?: · ` + dot + `*)?` + sp + `*$`)
	codexQuestionFootRE = re(`(?:^|\| )(?:` + nsp + `+(?: / ` + nsp + `+)? (?:to add notes|to submit answer|to submit all|to navigate questions|to interrupt|change question)|tab or ` + nsp + `+ to clear notes)`)
	codexUnansweredFoot = re(`(?i)enter to confirm`)
	codexFieldRE        = re(`^` + sp + `*›` + sp + `(` + dot + `*)$`)
)

// codexFieldHints are what the empty text field shows.
var codexFieldHints = []string{"Add notes", "Type your answer (optional)", "Select an option to add notes"}

// ReadCodexQuestion reads the dialog off a plain screen; false when it is not up. The dialog stands in place of the
// input box, so its footer is the screen's last line: the conversation above may quote its words.
func ReadCodexQuestion(plain string) (CodexQuestion, bool) {
	lines := trimEndLines(plain)
	for len(lines) > 0 && blank(lines[len(lines)-1]) {
		lines = lines[:len(lines)-1]
	}
	lines = tail(lines, codexQuestionLines)
	if len(lines) == 0 {
		return CodexQuestion{}, false
	}
	if q, ok := readCodexUnanswered(lines); ok {
		return q, true
	}
	// The footer wraps in a narrow window.
	foot := len(lines)
	for foot > 0 && len(lines)-foot < codexFooterLines && codexQuestionFootRE.MatchString(trim(lines[foot-1])) {
		foot--
	}
	head := lastIndex(lines[:foot], codexQuestionHeadRE.MatchString)
	if foot == len(lines) || head < 0 {
		return CodexQuestion{}, false
	}
	q := CodexQuestion{TimesOut: strings.Contains(lines[head], "auto-resolves in")}
	m := codexQuestionHeadRE.FindStringSubmatch(lines[head])
	q.Index, _ = strconv.Atoi(m[1] + m[3])
	q.Count, _ = strconv.Atoi(m[2] + m[4])
	q.readBody(lines[head+1 : foot])
	return q, true
}

func readCodexUnanswered(lines []string) (CodexQuestion, bool) {
	if !codexUnansweredFoot.MatchString(lines[len(lines)-1]) {
		return CodexQuestion{}, false
	}
	title := lastIndex(lines, func(l string) bool { return trim(l) == codexUnansweredTitle })
	if title < 0 {
		return CodexQuestion{}, false
	}
	q := CodexQuestion{Unanswered: true}
	for _, l := range lines[title:] {
		q.option(l)
	}
	return q, len(q.Options) == 2
}

// option adds a line that starts a numbered option.
func (q *CodexQuestion) option(line string) bool {
	m := numberedLineRE.FindStringSubmatch(line)
	if m == nil || !strings.Contains(line, m[2]+". ") {
		return false
	}
	if m[1] != "" {
		q.Cursor, _ = strconv.Atoi(m[2])
	}
	q.Options = append(q.Options, m[2]+". "+trim(m[3]))
	return true
}

// readBody reads what stands between the "Question" line and the footer: the question, a blank line, the options, a
// blank line, the text field. The question may hold blank lines and numbered lines of its own, so the options are the
// last run of numbers that counts up by one, and the field is below them.
func (q *CodexQuestion) readBody(body []string) {
	field := lastIndex(body, func(l string) bool { return codexFieldRE.MatchString(l) && !isNumbered(l) })
	upTo := len(body)
	if field >= 0 {
		q.Notes, upTo = true, field
		text := []string{codexFieldRE.FindStringSubmatch(body[field])[1]}
		for _, l := range body[field+1:] {
			text = append(text, trim(l))
		}
		if q.Draft = collapse(strings.Join(text, " ")); slices.Contains(codexFieldHints, q.Draft) {
			q.Draft = ""
		}
	}
	first := upTo
	for i, next := upTo-1, 0; i >= 0; i-- {
		m := numberedLineRE.FindStringSubmatch(body[i])
		if m == nil || !isNumbered(body[i]) {
			if blank(body[i]) && first < upTo {
				break // the blank line above the options
			}
			continue
		}
		n, _ := strconv.Atoi(m[2])
		if next != 0 && n != next-1 {
			break
		}
		first, next = i, n
	}
	for _, l := range body[first:upTo] {
		q.option(l)
	}
	q.Text = collapse(strings.Join(body[:first], " "))
}

// isNumbered: the line starts an option, "› 2. Label" or "  2. Label".
func isNumbered(line string) bool {
	return numberedOptionStart(trimStart(strings.TrimPrefix(trimStart(line), "›"))) && numberedLineRE.MatchString(line)
}

// Other is the number of the option that own words go to; 0 when the question on the screen has none.
func (q CodexQuestion) Other() int {
	if len(q.Options) == 0 {
		return 0
	}
	n, rest, _ := strings.Cut(q.Options[len(q.Options)-1], ". ")
	if !strings.HasPrefix(rest, codexOtherLabel) {
		return 0
	}
	i, _ := strconv.Atoi(n)
	return i
}

// Asks: the question on the screen is this one. A long question is drawn by its first page, white space aside.
func (q CodexQuestion) Asks(question string) bool {
	drawn, want := noSpace(q.Text), noSpace(question)
	return drawn != "" && (drawn == want || strings.HasPrefix(want, drawn))
}

// IsQuestionDialog: a question dialog of either CLI is on the plain screen.
func IsQuestionDialog(plain string) bool {
	if _, ok := ReadCodexQuestion(plain); ok {
		return true
	}
	return IsQuestionOnScreen(plain)
}
