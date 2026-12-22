package typist

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/screen"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// codexDialog plays Codex's question dialog by the rules of its own source (codex-rs/tui,
// bottom_pane/request_user_input): a digit picks and goes on at once, the last answer sends them all, a paste opens
// the note field, Tab opens and clears it, Esc stops the turn.
type codexDialog struct {
	pane    *fakePane
	asks    []codexAsk
	at      int
	cursor  []int
	notes   []bool
	text    []string
	done    []bool
	last    bool // «Submit with unanswered questions?»
	gone    bool
	stopped bool
	stray   []string // what reached the input box after the dialog had gone
	answers []string // what was sent
}

type codexAsk struct {
	text    string
	options []string // without «None of the above»
	other   bool
}

func newCodexDialog(asks ...codexAsk) *codexDialog {
	d := &codexDialog{asks: asks, cursor: make([]int, len(asks)), notes: make([]bool, len(asks)), text: make([]string, len(asks)), done: make([]bool, len(asks))}
	d.pane = newPane("")
	d.pane.onSend = d.key
	d.draw()
	return d
}

func (d *codexDialog) rows(i int) []string {
	rows := append([]string(nil), d.asks[i].options...)
	if d.asks[i].other && len(rows) > 0 {
		rows = append(rows, "None of the above")
	}
	return rows
}

func (d *codexDialog) field(i int) bool { return len(d.asks[i].options) == 0 || d.notes[i] }

func (d *codexDialog) left() (n int) {
	for _, ok := range d.done {
		if !ok {
			n++
		}
	}
	return n
}

func (d *codexDialog) draw() {
	var b strings.Builder
	b.WriteString("• One thing to ask first.\n\n")
	switch {
	case d.gone:
		fmt.Fprintf(&b, "\x1b[1m›\x1b[0m %s\n\n  gpt-5 default · ~/app\n", strings.Join(d.stray, ""))
	case d.last:
		fmt.Fprintf(&b, "  Submit with unanswered questions?\n  %d unanswered questions\n\n  › 1. Proceed  Submit\n    2. Go back  Return\n\n  Press enter to confirm or esc to go back\n", d.left())
	default:
		fmt.Fprintf(&b, "  Question %d/%d (%d unanswered)\n  %s\n\n", d.at+1, len(d.asks), d.left(), d.asks[d.at].text)
		for n, r := range d.rows(d.at) {
			mark := " "
			if n == d.cursor[d.at] {
				mark = "›"
			}
			fmt.Fprintf(&b, "  %s %d. %s\n", mark, n+1, r)
		}
		foot := "tab to add notes | enter to submit answer | esc to interrupt"
		if d.field(d.at) {
			hint := d.text[d.at]
			if hint == "" {
				hint = "Add notes"
			}
			fmt.Fprintf(&b, "\n  › %s\n\n", hint)
			foot = "tab or esc to clear notes | enter to submit answer"
		}
		if len(d.asks[d.at].options) == 0 {
			foot = "enter to submit answer | esc to interrupt"
		}
		fmt.Fprintf(&b, "\n  %s\n", foot)
	}
	d.pane.set(b.String())
}

func (d *codexDialog) next() {
	if d.at+1 < len(d.asks) {
		d.at++
		return
	}
	if d.left() > 0 {
		d.last = true
		return
	}
	for i := range d.asks {
		var a []string
		if rows := d.rows(i); len(rows) > 0 {
			a = append(a, rows[d.cursor[i]])
		}
		if d.text[i] != "" {
			a = append(a, "user_note: "+d.text[i])
		}
		d.answers = append(d.answers, strings.Join(a, "+"))
	}
	d.gone = true
}

func (d *codexDialog) key(call string) {
	defer d.draw()
	kind, v, _ := strings.Cut(call, ":")
	switch {
	case d.gone:
		d.stray = append(d.stray, v)
	case d.last:
		if v == "BSpace" {
			d.last = false
			for i, ok := range d.done {
				if !ok {
					d.at = i
					break
				}
			}
		}
	case kind == "paste":
		if !d.field(d.at) {
			d.notes[d.at] = true
		}
		d.text[d.at] += v
		d.done[d.at] = false
	case v == "C-p":
		d.at = (d.at + len(d.asks) - 1) % len(d.asks)
	case v == "Escape":
		if len(d.asks[d.at].options) > 0 && d.notes[d.at] {
			d.notes[d.at], d.text[d.at] = false, ""
			return
		}
		d.gone, d.stopped = true, true
	case v == "Tab" && len(d.asks[d.at].options) > 0:
		d.notes[d.at], d.text[d.at] = !d.notes[d.at], ""
	case v == "Enter":
		d.done[d.at] = len(d.asks[d.at].options) > 0 || d.text[d.at] != ""
		d.next()
	case d.field(d.at):
		d.text[d.at] += v
	case v == "Down":
		d.cursor[d.at] = (d.cursor[d.at] + 1) % len(d.rows(d.at))
		d.done[d.at] = false
	case len(v) == 1 && v[0] >= '1' && int(v[0]-'1') < len(d.rows(d.at)):
		d.cursor[d.at], d.done[d.at] = int(v[0]-'1'), true
		d.next()
	}
}

func (d *codexDialog) answer(choices ...screen.QuestionChoice) error {
	var texts []string
	var shapes []screen.QuestionShape
	for _, a := range d.asks {
		texts, shapes = append(texts, a.text), append(shapes, screen.QuestionShape{OptionCount: len(a.options)})
	}
	return Answer(d.pane, newClock(), wire.ProviderCodex, texts, shapes, choices)
}

func pick(i int) screen.QuestionChoice      { return screen.QuestionChoice{Picked: []int{i}} }
func own(text string) screen.QuestionChoice { return screen.QuestionChoice{Other: text} }

var (
	askColour = codexAsk{"Which colour?", []string{"Red", "Blue"}, true}
	askSize   = codexAsk{"Which size?", []string{"Yes, large", "No, small"}, true}
	askWords  = codexAsk{"Anything else?", nil, false}
)

func TestCodexAnswers(t *testing.T) {
	for name, c := range map[string]struct {
		asks    []codexAsk
		choices []screen.QuestionChoice
		want    []string
	}{
		"one question":             {[]codexAsk{askColour}, []screen.QuestionChoice{pick(1)}, []string{"Blue"}},
		"several questions":        {[]codexAsk{askColour, askSize}, []screen.QuestionChoice{pick(0), pick(1)}, []string{"Red", "No, small"}},
		"own words":                {[]codexAsk{askColour}, []screen.QuestionChoice{own("a deep green\nnot a light one")}, []string{"None of the above+user_note: a deep green\nnot a light one"}},
		"a question of no options": {[]codexAsk{askWords}, []screen.QuestionChoice{own("no, that is all")}, []string{"user_note: no, that is all"}},
		"all of them": {[]codexAsk{askColour, askWords, askSize}, []screen.QuestionChoice{own("green"), own("no"), pick(0)},
			[]string{"None of the above+user_note: green", "user_note: no", "Yes, large"}},
	} {
		d := newCodexDialog(c.asks...)
		if err := d.answer(c.choices...); err != nil {
			t.Errorf("%s: %v; keys %v", name, err, d.pane.sent())
			continue
		}
		if !reflect.DeepEqual(d.answers, c.want) || len(d.stray) > 0 || d.stopped {
			t.Errorf("%s: sent %q (stopped %v), then into the input box %q; want %q", name, d.answers, d.stopped, d.stray, c.want)
		}
	}
}

// The person walked on in the terminal before answering on the page, and opened an empty note.
func TestCodexAnswersFromWhereThePersonLeft(t *testing.T) {
	d := newCodexDialog(askColour, askSize)
	d.at, d.notes[0], d.notes[1] = 1, true, true
	d.draw()
	if err := d.answer(pick(1), pick(0)); err != nil || !reflect.DeepEqual(d.answers, []string{"Blue", "Yes, large"}) {
		t.Fatalf("answers %q, %v; keys %v", d.answers, err, d.pane.sent())
	}
	d = newCodexDialog(askColour, askSize)
	d.last = true
	d.draw()
	if err := d.answer(pick(1), pick(0)); err != nil || !reflect.DeepEqual(d.answers, []string{"Blue", "Yes, large"}) {
		t.Fatalf("from the last look: answers %q, %v; keys %v", d.answers, err, d.pane.sent())
	}
}

func TestCodexAnswerPressesNothing(t *testing.T) {
	draft := newCodexDialog(askColour)
	draft.notes[0], draft.text[0] = true, "words of the person"
	draft.draw()
	other := newCodexDialog(askSize)
	noRow := newCodexDialog(codexAsk{"Which colour?", []string{"Red", "Blue"}, false})
	gone := newCodexDialog(askColour)
	gone.gone = true
	gone.draw()
	for name, c := range map[string]struct {
		d      *codexDialog
		choice screen.QuestionChoice
	}{
		"the person is writing a note": {draft, pick(0)},
		"another question":             {other, pick(0)},
		"answered in the terminal":     {gone, pick(0)},
	} {
		err := Answer(c.d.pane, newClock(), wire.ProviderCodex, []string{"Which colour?"}, []screen.QuestionShape{{OptionCount: 2}}, []screen.QuestionChoice{c.choice})
		if !errors.Is(err, ErrMenuChanged) || len(c.d.pane.sent()) > 0 {
			t.Errorf("%s: %v, keys %v", name, err, c.d.pane.sent())
		}
	}
	// No row takes own words there: the cursor may walk, nothing is sent with another option.
	if err := noRow.answer(own("green")); !errors.Is(err, ErrMenuChanged) || noRow.answers != nil {
		t.Errorf("own words without a row for them: %v, sent %q", err, noRow.answers)
	}
}

// An Enter that was lost leaves the answer in the field: the next try sends it as it is.
func TestCodexAnswerIsNotTypedTwice(t *testing.T) {
	d := newCodexDialog(askColour)
	d.cursor[0], d.notes[0], d.text[0] = 2, true, "a deep green"
	d.draw()
	if err := d.answer(own("a deep green")); err != nil || !reflect.DeepEqual(d.answers, []string{"None of the above+user_note: a deep green"}) {
		t.Fatalf("answers %q, %v; keys %v", d.answers, err, d.pane.sent())
	}
}

func TestCodexChatAbout(t *testing.T) {
	for name, set := range map[string]func(*codexDialog){
		"on the options": func(*codexDialog) {},
		"in a note":      func(d *codexDialog) { d.notes[0] = true },
		"last look":      func(d *codexDialog) { d.last = true },
	} {
		d := newCodexDialog(askColour)
		set(d)
		d.draw()
		if !ChatAbout(d.pane, newClock(), wire.ProviderCodex) || !d.stopped || len(d.stray) > 0 {
			t.Errorf("%s: stopped %v, keys %v", name, d.stopped, d.pane.sent())
		}
	}
	d := newCodexDialog(askColour)
	d.gone = true
	d.draw()
	if ChatAbout(d.pane, newClock(), wire.ProviderCodex) || len(d.pane.sent()) > 0 {
		t.Errorf("no dialog, and keys %v went in", d.pane.sent())
	}
}

// The dialog's "esc to interrupt" is no spinner and its "Yes" is no permission.
func TestCodexQuestionIsNoPermission(t *testing.T) {
	s := Read(newCodexDialog(askSize).pane.screen, wire.ProviderCodex)
	if s.Menu != MenuQuestion || s.Busy || s.InputLine || s.Request != "Which size?" {
		t.Fatalf("menu %q, busy %v, input line %v, request %q", s.Menu, s.Busy, s.InputLine, s.Request)
	}
	if got := Deliverable(s); got != DecideBlockedMenu {
		t.Fatalf("a message may go into the dialog: %s", got)
	}
}
