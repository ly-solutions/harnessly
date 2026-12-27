package acpbridge

import (
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/width"
)

func accent(s string) string { return "\x1b[38;5;173m" + s + "\x1b[0m" }

func focus(s string) string { return "\x1b[1;38;5;111m" + s + "\x1b[0m" }

func cells(r rune) int {
	if unicode.Is(unicode.Mn, r) || r == '\u200d' {
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	}
	return 1
}

func columns(s string) int {
	n := 0
	for _, r := range s {
		n += cells(r)
	}
	return n
}

func takeColumns(s string, n int) string {
	for i, r := range s {
		n -= cells(r)
		if n < 0 {
			return s[:i]
		}
	}
	return s
}

func (t *terminal) welcome(cwd, id string) {
	cwd = singleLine(cwd)
	w := min(t.width()-1, 96)
	if !t.raw || w < 43 {
		t.log(accent("◆ Antigravity ACP ") + styleDim(cwd+" · "+id))
		return
	}

	row := func(text string) string {
		text = clip(text, w-4)
		return accent("│") + " " + text + strings.Repeat(" ", w-3-columns(text)) + accent("│")
	}
	title := " Antigravity  ·  ACP "
	top := accent("╭─" + title + strings.Repeat("─", w-3-columns(title)) + "╮")
	model, effort := t.settings()
	body := []string{top}
	if w >= 72 {
		left := (w - 3) / 2
		body[0] = accent("╭─" + title + strings.Repeat("─", left-1-columns(title)) + "┬" + strings.Repeat("─", w-left-3) + "╮")
		split := func(a, b string) string {
			a = clip(a, left-2)
			pad := (left - columns(a)) / 2
			b = clip(b, w-left-6)
			aWidth := columns(a)
			if strings.Contains(a, "╱") && a != cwd {
				a = accent(a)
			}
			return accent("│") + strings.Repeat(" ", pad) + a + strings.Repeat(" ", left-pad-aWidth) + accent("│") + "  " + b + strings.Repeat(" ", w-left-5-columns(b)) + accent("│")
		}
		body = append(body,
			split("", ""),
			split("   ╱╲   ", "Session controls"),
			split("  ╱◇ ╲  ", "/model    Choose a model"),
			split(" ╱ ╱╲ ╲ ", "/effort   Reasoning level"),
			split("", "/mode     Tool permissions"),
			split(model+" · "+effort, ""),
			split(cwd, "Esc       Stop current turn"),
			split("", ""),
		)
	} else {
		body = append(body, row(model+" · "+effort), row(cwd), row("/model   /effort   /mode"))
	}
	bottom := "╰" + strings.Repeat("─", w-2) + "╯"
	if w >= 72 {
		bottom = "╰" + strings.Repeat("─", (w-3)/2) + "┴" + strings.Repeat("─", w-3-(w-3)/2) + "╯"
	}
	body = append(body, accent(bottom), "")
	t.log(strings.Join(body, "\n"))
}

func (t *terminal) settings() (string, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return singleLine(t.model), singleLine(t.effort)
}

func (t *terminal) answerLocked(s string) {
	if t.raw {
		var out strings.Builder
		for line := range strings.SplitSeq(s, "\n") {
			if line != "" {
				if !t.inReply {
					out.WriteString("\x1b[1m●\x1b[0m ")
					t.inReply = true
				} else {
					out.WriteString("  ")
				}
				out.WriteString(line)
			}
			out.WriteString("\n")
		}
		s = strings.TrimSuffix(out.String(), "\n")
	}
	_, _ = io.WriteString(t.out, t.nl(s))
}

// Only animate a running turn. The caller closes done when the session exits.
func (t *terminal) animate(done <-chan struct{}) {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case <-tick.C:
			t.mu.Lock()
			if !t.closed && t.busy && t.menu == nil {
				t.eraseLocked()
				t.drawLocked()
			}
			t.mu.Unlock()
		}
	}
}

func (t *terminal) activity(w int) string {
	elapsed := time.Since(t.started)
	glyphs := []rune("·✧✦✧")
	word := "Working"
	if t.think {
		word = "Thinking"
	} else if t.pend.Len() > 0 || t.inReply {
		word = "Writing"
	}
	return accent(clip(string(glyphs[int(elapsed/(250*time.Millisecond))%len(glyphs)])+" "+word+"…", w)) + styleDim(clip("  ("+strconv.Itoa(int(elapsed.Seconds()))+"s)", max(1, w-len(word)-3)))
}

var commands = []choice{{"Choose a model", "/model"}, {"Reasoning level", "/effort"}, {"Tool permissions", "/mode"}}

func suggestions(input string) []choice {
	if !strings.HasPrefix(input, "/") {
		return nil
	}
	var matches []choice
	for _, c := range commands {
		if input == c.value {
			return []choice{c}
		}
		if strings.HasPrefix(c.value, input) {
			matches = append(matches, c)
		}
	}
	return matches
}

func (t *terminal) complete(key string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.raw || t.menu != nil {
		return false
	}
	opts := suggestions(string(t.input))
	n := len(opts)
	if n == 0 {
		return false
	}
	switch key {
	case "up":
		t.highlight = (t.highlight + n - 1) % n
	case "down":
		t.highlight = (t.highlight + 1) % n
	case "esc":
		t.input = nil
		t.highlight = 0
	case "enter", "tab":
		t.input = []rune(opts[t.highlight%n].value)
		t.highlight = 0
		return false
	}
	t.eraseLocked()
	t.drawLocked()
	return true
}
