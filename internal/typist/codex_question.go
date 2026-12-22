package typist

import (
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/screen"
)

// The keys of Codex's question dialog. Every digit there sends the question it stands on, so the dialog is read before
// each key and nothing is typed ahead: a key too many would land in the next question, or in the input box once the
// dialog is gone.

// codexQuestionWait is how long the dialog has to follow a key.
const codexQuestionWait = 3 * time.Second

// codexQuestion waits for the dialog to be as want says; false when it did not come to that. up is the last look, with
// whether the dialog was there at all.
func codexQuestion(p Pane, c Clock, want func(q screen.CodexQuestion, up bool) bool) (q screen.CodexQuestion, up, ok bool) {
	for waited := time.Duration(0); ; waited += confirmPoll {
		if plain, read := p.Capture(); read {
			if q, up = screen.ReadCodexQuestion(plain); want(q, up) {
				return q, up, true
			}
		}
		if waited >= codexQuestionWait {
			return q, up, false
		}
		c.Sleep(confirmPoll)
	}
}

// answerCodex gives every question its answer and sees each one taken. ErrMenuChanged: the dialog on the screen is not
// the one answered, or the person is writing in it; ErrDialogStayed: a key went in and the dialog did not follow.
func answerCodex(p Pane, c Clock, questions []string, choices []screen.QuestionChoice) error {
	if len(questions) == 0 || len(questions) != len(choices) {
		return ErrMenuChanged
	}
	if err := firstCodexQuestion(p, c, questions, choices); err != nil {
		return err
	}
	for i := range questions {
		if err := codexAnswerOne(p, c, questions, i, choices[i]); err != nil {
			return err
		}
		// The next question, or none of this dialog's: another one Codex had waiting may stand there at once.
		_, _, ok := codexQuestion(p, c, func(q screen.CodexQuestion, up bool) bool {
			if i == len(questions)-1 {
				return !up || !q.Unanswered && !(q.Index == i+1 && q.Count == len(questions) && q.Asks(questions[i]))
			}
			return up && q.Index == i+2 && q.Asks(questions[i+1])
		})
		if !ok {
			return ErrDialogStayed
		}
	}
	return nil
}

// firstCodexQuestion brings the dialog to its first question with the keys on its options. The person may have walked
// on in the terminal; words they left in the text field are not thrown away.
func firstCodexQuestion(p Pane, c Clock, questions []string, choices []screen.QuestionChoice) error {
	for range len(questions) + 1 {
		q, _, ok := codexQuestion(p, c, func(q screen.CodexQuestion, up bool) bool {
			return up && (q.Unanswered || q.Index >= 1 && q.Count == len(questions) && q.Asks(questions[q.Index-1]))
		})
		switch {
		case !ok:
			return ErrMenuChanged
		case q.Unanswered:
			// Backspace goes back to the questions; Esc would stop the turn if the dialog changed under it.
			if err := p.Keys("BSpace"); err != nil {
				return err
			}
		case q.Draft != "" && !ownDraft(q, choices[q.Index-1]):
			return ErrMenuChanged
		case q.Index == 1:
			return nil
		default:
			if err := p.Keys("C-p"); err != nil {
				return err
			}
		}
		at, last := q.Index, q.Unanswered
		if _, _, ok := codexQuestion(p, c, func(q screen.CodexQuestion, up bool) bool {
			return up && (last && !q.Unanswered || !last && q.Index != at)
		}); !ok {
			return ErrDialogStayed
		}
	}
	return ErrMenuChanged
}

// ownDraft: the text in the field is this answer's, left there by a try whose Enter was lost.
func ownDraft(q screen.CodexQuestion, choice screen.QuestionChoice) bool {
	return screen.CodexStillInBox("› "+q.Draft, choice.Other)
}

func codexAnswerOne(p Pane, c Clock, questions []string, i int, choice screen.QuestionChoice) error {
	here := func(q screen.CodexQuestion, up bool) bool { return up && q.Index == i+1 && q.Asks(questions[i]) }
	q, _, ok := codexQuestion(p, c, here)
	if !ok || q.Draft != "" && !ownDraft(q, choice) {
		return ErrMenuChanged
	}
	own := strings.TrimSpace(choice.Other)
	if own == "" {
		if len(choice.Picked) != 1 || len(q.Options) == 0 {
			return ErrMenuChanged
		}
		if q.Notes {
			// The field takes the digit as text: Tab closes it.
			if err := p.Keys("Tab"); err != nil {
				return err
			}
			if _, _, ok := codexQuestion(p, c, func(q screen.CodexQuestion, up bool) bool { return here(q, up) && !q.Notes }); !ok {
				return ErrDialogStayed
			}
		}
		return p.Keys(strconv.Itoa(choice.Picked[0] + 1))
	}
	if q.Draft == "" {
		if err := openCodexField(p, c, q, here); err != nil {
			return err
		}
		if err := p.Paste(own); err != nil {
			return err
		}
		if _, _, ok := codexQuestion(p, c, func(q screen.CodexQuestion, up bool) bool { return here(q, up) && q.Draft != "" }); !ok {
			return ErrDialogStayed
		}
	}
	return p.Keys("Enter")
}

// openCodexField puts the keys into the text field that takes own words: the question's only field, or the note to
// "None of the above".
func openCodexField(p Pane, c Clock, q screen.CodexQuestion, here func(screen.CodexQuestion, bool) bool) error {
	switch {
	case len(q.Options) == 0 && q.Notes:
		return nil
	case len(q.Options) == 0:
		return ErrMenuChanged // the window is too low to show any option
	}
	if q.Notes {
		if err := p.Keys("Tab"); err != nil {
			return err
		}
		var ok bool
		if q, _, ok = codexQuestion(p, c, func(q screen.CodexQuestion, up bool) bool { return here(q, up) && !q.Notes }); !ok {
			return ErrDialogStayed
		}
	}
	// The row may be under the window's edge: the cursor walks down until it stands on it. A note to any other option
	// would answer with that option.
	for range screen.MaxAnswerOptions + 1 {
		if q.Cursor != 0 && q.Cursor == q.Other() {
			break
		}
		at := q.Cursor
		if err := p.Keys("Down"); err != nil {
			return err
		}
		var ok bool
		if q, _, ok = codexQuestion(p, c, func(q screen.CodexQuestion, up bool) bool { return here(q, up) && q.Cursor != at }); !ok {
			return ErrDialogStayed
		}
	}
	if q.Cursor == 0 || q.Cursor != q.Other() {
		return ErrMenuChanged
	}
	if err := p.Keys("Tab"); err != nil {
		return err
	}
	if _, _, ok := codexQuestion(p, c, func(q screen.CodexQuestion, up bool) bool { return here(q, up) && q.Notes }); !ok {
		return ErrDialogStayed
	}
	return nil
}

// leaveCodexQuestion closes the dialog without an answer. Its Esc stops the turn, which is what Codex offers in place
// of «Chat about this»; an open note field takes a Tab first.
func leaveCodexQuestion(p Pane, c Clock) bool {
	q, _, ok := codexQuestion(p, c, func(_ screen.CodexQuestion, up bool) bool { return up })
	if !ok {
		return false
	}
	key := ""
	switch {
	case q.Unanswered:
		key = "BSpace"
	case q.Notes && len(q.Options) > 0:
		key = "Tab"
	}
	if key != "" {
		if p.Keys(key) != nil {
			return false
		}
		if _, _, ok := codexQuestion(p, c, func(q screen.CodexQuestion, up bool) bool {
			return up && !q.Unanswered && (!q.Notes || len(q.Options) == 0)
		}); !ok {
			return false
		}
	}
	if p.Keys("Escape") != nil {
		return false
	}
	_, _, ok = codexQuestion(p, c, func(_ screen.CodexQuestion, up bool) bool { return !up })
	return ok
}
