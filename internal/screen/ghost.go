package screen

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ghostNot are the placeholders Claude Code draws in an empty input box that suggest nothing for this chat: its
// example of a first prompt, the way back to a queued or an unanswered message, the names of the box.
var ghostNot = regexp.MustCompile(`(?i)^(?:try ["“']|press \S+ to |resend your message|type (?:your|a) |ask claude|message @|reply to |enter to )`)

// ReadGhost is the prompt Claude Code suggests in its empty input box, drawn dim where the person would type (its
// first letter may stand under the block cursor instead): the whole text, its wrapped lines joined. "" when the box
// is not empty, is not whole on the screen or shows another placeholder.
func ReadGhost(styled string) string {
	lines := trimEndLines(styled)
	row := InputLineRow(styled)
	if row < 0 {
		return ""
	}
	first := lines[row]
	at := strings.IndexRune(first, '❯')
	if at < 0 {
		return ""
	}
	var parts []string
	// The attributes run on from the marker's line into the wrapped ones.
	var dim, inverse bool
	text, ok := dimText(first[at+len("❯"):], &dim, &inverse, true)
	if !ok || text == "" {
		return ""
	}
	parts = append(parts, text)
	for _, line := range lines[row+1:] {
		if strings.HasPrefix(strings.TrimSpace(StripANSI(line)), "───") {
			out := strings.Join(parts, " ")
			if ghostNot.MatchString(out) {
				return ""
			}
			return out
		}
		text, ok := dimText(line, &dim, &inverse, false)
		if !ok {
			return ""
		}
		if text != "" {
			parts = append(parts, text)
		}
	}
	return "" // the box has no lower edge: not all of it is seen
}

// dimText is the text of a line when all of it is dim; cursor lets its first letter be inverse instead.
func dimText(line string, dim, inverse *bool, cursor bool) (string, bool) {
	var b strings.Builder
	for line != "" {
		if m := sgrRE.FindStringSubmatchIndex(line); m != nil && m[0] == 0 {
			sgr(line[m[2]:m[3]], dim, inverse)
			line = line[m[1]:]
			continue
		}
		r, size := utf8.DecodeRuneInString(line)
		line = line[size:]
		if unicode.IsSpace(r) {
			b.WriteByte(' ')
			continue
		}
		if !*dim && !(cursor && *inverse) {
			return "", false
		}
		cursor = false
		b.WriteRune(r)
	}
	return strings.Join(strings.Fields(b.String()), " "), true
}

// sgr follows one SGR sequence's parameters; the numbers of a colour (38;5;2) are not attributes.
func sgr(params string, dim, inverse *bool) {
	list := strings.Split(params, ";")
	for i := 0; i < len(list); i++ {
		switch list[i] {
		case "", "0":
			*dim, *inverse = false, false
		case "2":
			*dim = true
		case "22":
			*dim = false
		case "7":
			*inverse = true
		case "27":
			*inverse = false
		case "38", "48", "58":
			if i+1 < len(list) && list[i+1] == "5" {
				i += 2
			} else if i+1 < len(list) && list[i+1] == "2" {
				i += 4
			}
		}
	}
}
