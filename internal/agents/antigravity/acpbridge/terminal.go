package acpbridge

import (
	"bufio"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/screen"
)

// terminal draws the chat: the log scrolls above, and the frame stays at the bottom — an input box between two rules
// and a footer naming the model — the layout the runtime's screen reader takes for Antigravity's own (typist): a
// footer with «esc to interrupt» is a turn at work, a box starting «>» is the prompt with what it holds.
type terminal struct {
	out io.Writer
	raw bool

	mu         sync.Mutex
	width      func() int
	input      []rune
	drawn      []string // the previous frame, for reflow on resize
	drawnWidth int
	pend       strings.Builder
	think      bool
	closed     bool
	inReply    bool
	started    time.Time
	highlight  int

	// the last frame, drawn again after each log
	model, effort string
	busy          bool
	extra         []string
	menu          *menu
}

func newTerminal(out io.Writer, raw bool) *terminal {
	if out == nil {
		out = io.Discard
	}
	t := &terminal{out: out, raw: raw, width: func() int { return 100 }}
	if raw {
		t.width = termWidth
		_, _ = io.WriteString(out, "\x1b[?2004h\x1b[?25l") // bracketed paste: a pasted message arrives whole
	}
	return t
}

func (t *terminal) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return
	}
	t.flushTextLocked()
	t.eraseLocked()
	if t.raw {
		_, _ = io.WriteString(t.out, "\x1b[?2004l\x1b[?25h")
	}
	t.closed = true
}

// nl is a line break in raw output, where \n alone does not return the carriage.
func (t *terminal) nl(s string) string {
	if !t.raw {
		return s
	}
	return strings.ReplaceAll(s, "\n", "\r\n")
}

// eraseLocked takes the frame off the screen: the cursor goes to its first line, and the lines below are cleared.
func (t *terminal) eraseLocked() {
	if len(t.drawn) == 0 {
		return
	}
	if t.raw {
		s := "\r"
		rows := len(t.drawn)
		if w := t.width(); w > 0 && w < t.drawnWidth {
			for _, line := range t.drawn {
				rows += max(0, columns(screen.StripANSI(line))-1) / w
			}
		}
		if rows > 1 {
			s += "\x1b[" + strconv.Itoa(rows-1) + "A"
		}
		_, _ = io.WriteString(t.out, s+"\x1b[J")
	}
	t.drawn = nil
}

// log puts lines above the frame.
func (t *terminal) log(s string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.inReply = false
	if t.closed {
		_, _ = io.WriteString(t.out, t.nl(s+"\n"))
		return
	}
	t.eraseLocked()
	_, _ = io.WriteString(t.out, t.nl(s+"\n"))
	t.drawLocked()
}

// text is a chunk of the agent's answer: whole lines are shown as they come, the rest when the answer pauses.
func (t *terminal) text(chunk string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.think = false
	t.pend.WriteString(chunk)
	s := t.pend.String()
	i := strings.LastIndexByte(s, '\n')
	if i < 0 {
		return
	}
	t.pend.Reset()
	t.pend.WriteString(s[i+1:])
	t.eraseLocked()
	t.answerLocked(s[:i+1])
	t.drawLocked()
}

func (t *terminal) thinking() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.think {
		t.think = true
		t.eraseLocked()
		t.drawLocked()
	}
}

func (t *terminal) flushText() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pend.Len() == 0 {
		return
	}
	t.eraseLocked()
	t.flushTextLocked()
	t.drawLocked()
}

func (t *terminal) flushTextLocked() {
	if t.pend.Len() == 0 {
		return
	}
	t.answerLocked(t.pend.String() + "\n")
	t.pend.Reset()
}

// frame draws the frame anew with these settings.
func (t *terminal) frame(model, effort string, busy bool, extra []string, ask *pendingAsk) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if busy && !t.busy {
		t.started = time.Now()
	}
	t.model, t.effort, t.busy, t.extra = model, effort, busy, extra
	if ask != nil {
		if t.menu == nil || t.menu.ask != ask {
			t.menu = permissionMenu(ask)
		}
	} else if t.menu != nil && t.menu.ask != nil {
		t.menu = nil
	}
	if !busy {
		t.think = false
	}
	if t.closed {
		return
	}
	t.eraseLocked()
	t.drawLocked()
}

func (t *terminal) drawLocked() {
	if !t.raw || t.closed {
		return
	}
	w := max(t.width(), 8)
	rule := strings.Repeat("─", w-1)
	var lines []string
	if t.menu != nil {
		if t.menu.command != "" {
			lines = append(lines, styleUser("❯ "+t.menu.command), "")
		}
		lines = append(lines, focus(rule))
		lines = append(lines, t.menu.lines(w-1)...)
	} else if t.busy {
		if t.pend.Len() > 0 {
			lines = append(lines, clip("  "+singleLine(t.pend.String()), w-1))
		}
		lines = append(lines, t.activity(w-1))
	}
	if t.menu == nil || len(t.input) > 0 {
		lines = append(lines, styleDim(rule))
		box := boxLines(string(t.input), w-2)
		box[0] = "\x1b[1m>\x1b[0m" + strings.TrimPrefix(box[0], ">")
		if t.menu == nil {
			if len(t.input) == 0 {
				box[0] += " "
			}
			box[len(box)-1] += "\x1b[7m \x1b[0m"
		}
		lines = append(lines, box...)
		lines = append(lines, styleDim(rule))
	}
	if t.menu == nil {
		opts := suggestions(string(t.input))
		for i, opt := range opts {
			label := clip(opt.value+strings.Repeat(" ", 10-len(opt.value))+opt.label, w-3)
			if i == t.highlight%len(opts) {
				lines = append(lines, focus("❯ "+label))
			} else {
				lines = append(lines, styleDim("  "+label))
			}
		}
	}
	if t.menu == nil || (t.busy && t.menu.ask == nil) {
		model := t.model
		if model == "" {
			model = "starting"
		}
		const prefix = "  Antigravity · "
		suffix := " · " + singleLine(t.effort)
		footer := prefix + clip(singleLine(model), max(1, w-1-columns(prefix+suffix))) + suffix
		lines = append(lines, styleDim(clip(footer, w-1)))
		status := strings.Join(t.extra, " · ")
		if t.busy && (t.menu == nil || t.menu.ask == nil) {
			status = "esc to interrupt · " + status
		} else if t.menu == nil {
			if status != "" {
				status += " · "
			}
			status += "/ for commands"
		}
		if status != "" {
			lines = append(lines, styleDim(clip("  "+strings.TrimSuffix(status, " · "), w-1)))
		}
	}
	_, _ = io.WriteString(t.out, strings.Join(lines, "\r\n"))
	t.drawn, t.drawnWidth = lines, w
}

// boxLines are the box's lines: «> » before the first, two spaces before the next, wrapped at spaces where it can.
func boxLines(input string, w int) []string {
	var out []string
	for i, para := range strings.Split(input, "\n") {
		prefix := "  "
		if i == 0 {
			prefix = "> "
		}
		if para == "" {
			out = append(out, strings.TrimRight(prefix, " "))
			continue
		}
		para = strings.ReplaceAll(para, "\t", "    ")
		for len(para) > 0 {
			part := takeColumns(para, max(2, w-2))
			rest := para[len(part):]
			if len(rest) > 0 {
				if k := strings.LastIndexByte(part, ' '); k > 0 {
					part, rest = part[:k], para[k+1:]
				}
			}
			out = append(out, prefix+part)
			prefix = "  "
			para = rest
		}

	}
	return out
}

func clip(s string, w int) string {
	if w <= 0 || columns(s) <= w {
		return s
	}
	return takeColumns(s, w-1) + "…"
}

// --- input ---

// edit changes the box; redraw follows.
func (t *terminal) edit(f func(in []rune) []rune) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.highlight = 0
	t.input = f(t.input)
	if t.menu != nil {
		t.menu.moved = false
	}
	t.eraseLocked()
	t.drawLocked()
}

func (t *terminal) box() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.input)
}

// readKeys takes what the person types in the terminal: a line is a message (sent at Enter, joining a running turn),
// Escape stops the turn, y/a/n answer the oldest approval while the box is empty, ^C clears the box or stops the turn.
func (b *Bridge) readKeys(in io.Reader) {
	r := bufio.NewReader(in)
	keys := make(chan rune, 256)
	go func() {
		defer close(keys)
		for {
			c, _, err := r.ReadRune()
			if err != nil {
				return
			}
			keys <- c
		}
	}()
	pasting := false
	for c := range keys {
		switch {
		case c == 0x1b:
			// An escape alone is the key; one followed at once by more is a sequence (an arrow, a paste's mark).
			var seq []rune
			timeout := time.After(25 * time.Millisecond)
		collect:
			for {
				select {
				case n, ok := <-keys:
					if !ok {
						break collect
					}
					seq = append(seq, n)
					if len(seq) == 1 && n != '[' && n != 'O' {
						break collect
					}
					if len(seq) > 1 && n >= 0x40 && n <= 0x7e {
						break collect
					}
					timeout = time.After(25 * time.Millisecond)
				case <-timeout:
					break collect
				}
			}
			switch string(seq) {
			case "":
				if !pasting && !b.term.complete("esc") && !b.menuKey("esc") {
					b.cancel()
				}
			case "[A", "OA":
				if !pasting && !b.term.complete("up") {
					b.menuKey("up")
				}
			case "[B", "OB":
				if !pasting && !b.term.complete("down") {
					b.menuKey("down")
				}
			case "[C", "OC":
				if !pasting {
					b.menuKey("right")
				}
			case "[D", "OD":
				if !pasting {
					b.menuKey("left")
				}
			case "[200~":
				b.menuKey("esc") // Close settings before inserting text, keeping approvals pending.
				pasting = true
			case "[201~":
				pasting = false
			}
		case c == '\r' || c == '\n':
			if pasting {
				b.term.edit(func(in []rune) []rune { return append(in, '\n') })
				continue
			}
			if b.menuKey("enter") {
				continue
			}
			b.term.complete("enter")
			text := b.term.box()
			if b.term.raw && b.openMenu(strings.TrimSpace(text)) {
				continue
			}
			if strings.TrimSpace(text) == "" {
				continue
			}
			b.mu.Lock()
			b.ttyN++
			id := "tty-" + strconv.Itoa(b.ttyN) + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
			b.mu.Unlock()
			b.term.edit(func([]rune) []rune { return nil })
			if err := b.prompt(id, text, nil, nil); err != nil {
				b.term.log(styleErr("not sent: " + err.Error()))
			}
		case c == 0x7f || c == 0x08:
			b.term.edit(func(in []rune) []rune {
				if len(in) > 0 {
					return in[:len(in)-1]
				}
				return in
			})
		case c == 0x03: // ^C
			if b.term.box() != "" {
				b.term.edit(func([]rune) []rune { return nil })
			} else if !b.menuKey("esc") {
				b.cancel()
			}
		case c == 0x15: // ^U
			b.term.edit(func([]rune) []rune { return nil })
		case c == '\t' || c >= 0x20:
			if !pasting && b.menuKey(string(c)) {
				continue
			}
			if !pasting && c == '\t' && b.term.raw {
				b.term.complete("tab")
				if b.openMenu(b.term.box()) {
					continue
				}
			}
			b.term.edit(func(in []rune) []rune { return append(in, c) })
		}
	}
}

// --- styles ---

func styleUser(s string) string {
	return "\x1b[48;5;237;38;5;255m" + strings.ReplaceAll(s, "\n", "\x1b[0m\n\x1b[48;5;237;38;5;255m  ") + " \x1b[0m"
}
func styleDim(s string) string  { return "\x1b[2m" + s + "\x1b[0m" }
func styleErr(s string) string  { return "\x1b[31m" + s + "\x1b[0m" }
func styleTool(s string) string { return "\x1b[36m" + s + "\x1b[0m" }
