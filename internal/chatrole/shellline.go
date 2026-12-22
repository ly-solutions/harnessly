package chatrole

import (
	"regexp"
	"strings"
)

// A word of a shell line that is not known until the shell runs it is given to the rules with one of these marks in
// front: no rule that names a word matches it, and a rule for a command whose flags can write refuses it (known).
const (
	expanded = "\x00$" // it holds a variable or a brace expansion
	globbed  = "\x00*" // it is a pattern of file names
)

// known tells whether the shell passes these words as they are written.
func known(words []string) bool {
	for _, w := range words {
		if strings.HasPrefix(w, "\x00") {
			return false
		}
	}
	return true
}

var (
	plainVar  = regexp.MustCompile(`^(\{[A-Za-z_][A-Za-z0-9_]*\}|[A-Za-z_][A-Za-z0-9_]*|[0-9?$!#@*-])`)
	streamRe  = regexp.MustCompile(`^&([0-9]|-)`)
	devNullRe = regexp.MustCompile(`^>?[ \t]*/dev/null`)
)

// ends tells whether a word ends where rest begins.
func ends(rest string) bool { return rest == "" || strings.IndexByte(" \t\n;|&)", rest[0]) >= 0 }

// shellSteps reads a line as a shell does and gives the words of its steps, without quotes. ok is false for whatever it
// does not know or that is more than a list of commands: a command inside another, a file written, a here-document, an
// array, a comment (which shells read in different ways). What it cannot read is never taken for a look.
func shellSteps(line string) (steps [][]string, ok bool) {
	var (
		step []string
		word strings.Builder
		in   bool // a word is open, maybe an empty one ("")
		mark string
	)
	flush := func() {
		if in {
			step = append(step, mark+word.String())
		}
		word.Reset()
		in, mark = false, ""
	}
	end := func() {
		flush()
		if len(step) > 0 {
			steps = append(steps, step)
		}
		step = nil
	}
	// variable reads what follows a $ at i; n is how much of the line it took.
	variable := func(i int) (n int, ok bool) {
		name := plainVar.FindString(line[i:])
		switch strings.Trim(name, "{}") {
		case "":
			if i < len(line) && strings.IndexByte("({['\"`", line[i]) >= 0 {
				return 0, false
			}
			word.WriteByte('$') // a lone one, as at the end of a pattern
		case "HOME", "PWD":
			word.WriteString("/" + name) // a path whatever it is: never a flag
		default:
			mark = expanded
			word.WriteString("$" + name)
		}
		return len(name), true
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch c {
		case 0, '\r':
			return nil, false
		case ' ', '\t':
			flush()
		case '\n', ';':
			end()
		case '|':
			if i+1 < len(line) && line[i+1] == '|' {
				i++
			}
			end()
		case '&':
			if rest := line[i+1:]; strings.HasPrefix(rest, ">") {
				n := len(devNullRe.FindString(rest[1:]))
				if n == 0 || !ends(rest[1+n:]) {
					return nil, false
				}
				flush()
				i += 1 + n
				continue
			}
			end()
		case '\\':
			if i++; i >= len(line) {
				return nil, false
			}
			if line[i] != '\n' {
				in = true
				word.WriteByte(line[i])
			}
		case '\'':
			n := strings.IndexByte(line[i+1:], '\'')
			if n < 0 || strings.IndexByte(line[i+1:i+1+n], 0) >= 0 {
				return nil, false
			}
			in = true
			word.WriteString(line[i+1 : i+1+n])
			i += n + 1
		case '"':
			in = true
			closed := false
			for i++; i < len(line) && !closed; i++ {
				switch q := line[i]; q {
				case '"':
					closed = true
					i--
				case 0, '`':
					return nil, false
				case '$':
					if i+1 < len(line) && line[i+1] == '"' {
						word.WriteByte('$')
						continue
					}
					n, ok := variable(i + 1)
					if !ok {
						return nil, false
					}
					i += n
				case '\\':
					if i++; i >= len(line) {
						return nil, false
					}
					if line[i] == '\n' {
						continue
					}
					if strings.IndexByte("$`\"\\", line[i]) < 0 {
						word.WriteByte('\\')
					}
					word.WriteByte(line[i])
				default:
					word.WriteByte(q)
				}
			}
			if !closed {
				return nil, false
			}
		case '$':
			in = true
			n, ok := variable(i + 1)
			if !ok {
				return nil, false
			}
			i += n
		case '`':
			return nil, false
		case '#':
			if !in {
				return nil, false
			}
			word.WriteByte(c)
		case '(':
			if in || len(step) > 0 {
				return nil, false
			}
		case ')':
			flush()
			if !ends(strings.TrimLeft(line[i+1:], " \t")) && !strings.ContainsAny(line[i+1:i+2], " \t") {
				return nil, false
			}
			end()
		case '<':
			if rest := line[i+1:]; in || rest == "" || strings.IndexByte("<>(&", rest[0]) >= 0 {
				return nil, false
			}
		case '>':
			rest := line[i+1:]
			n := len(streamRe.FindString(rest))
			if n == 0 {
				n = len(devNullRe.FindString(rest))
			}
			if n == 0 || !ends(rest[n:]) {
				return nil, false
			}
			// The digits right before it, not quoted, are the stream and not a word.
			if j := len(strings.TrimRight(line[:i], "0123456789")); j < i && word.String() == line[j:i] && (j == 0 || ends(line[j-1:])) {
				word.Reset()
				in = false
			}
			flush()
			i += n
		case '{', '}':
			in = true
			mark = expanded
			word.WriteByte(c)
		case '*', '?', '[':
			// [ alone at the start of a step is the test command.
			if !in && c == '[' && len(step) == 0 && ends(line[i+1:]) {
				in = true
				word.WriteByte(c)
				continue
			}
			if mark == "" {
				mark = globbed
			}
			in = true
			word.WriteByte(c)
		default:
			in = true
			word.WriteByte(c)
		}
	}
	end()
	return steps, true
}
