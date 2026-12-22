package screen

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The screens are the ones Codex's own tests keep (codex-rs/tui, bottom_pane/request_user_input/snapshots), with a
// line of conversation above.
func codexAsk(t *testing.T, name string) CodexQuestion {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "codex-question", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	q, ok := ReadCodexQuestion(string(raw))
	if !ok {
		t.Fatalf("%s: the dialog is not seen", name)
	}
	return q
}

func TestReadCodexQuestion(t *testing.T) {
	three := []string{"1. Option 1  First choice.", "2. Option 2  Second choice.", "3. Option 3  Third choice."}
	for name, want := range map[string]CodexQuestion{
		"options": {Index: 1, Count: 1, Text: "Choose an option.", Cursor: 1, Options: []string{"1. Option 1           First choice.",
			"2. Option 2           Second choice.", "3. Option 3           Third choice.", "4. None of the above  Optionally, add details in notes (tab)"}},
		"notes":      {Index: 1, Count: 1, Text: "Choose an option.", Cursor: 1, Options: three, Notes: true},
		"freeform":   {Index: 1, Count: 1, Text: "Share details.", Notes: true},
		"last":       {Index: 2, Count: 2, Text: "Share details.", Notes: true},
		"narrow":     {Index: 1, Count: 2, Text: "Choose an option.", Cursor: 2, Options: three},
		"countdown":  {Index: 1, Count: 3, Text: "Choose an option.", Cursor: 1, Options: three, TimesOut: true},
		"unanswered": {Unanswered: true, Cursor: 1, Options: []string{"1. Proceed  Submit with 2 unanswered questions", "2. Go back  Return to the first unanswered question"}},
		"hidden": {Index: 1, Count: 1, Text: "What would you like to do next?", Cursor: 4,
			Options: []string{"2. Run tests      Pick a crate and run its tests.", "3. Review a diff  Summarize or review current changes.", "4. Refactor       Tighten structure and remove dead code."}},
		"numbered-text": {Index: 1, Count: 1, Cursor: 1, Text: "Two ways: 1. fast 2. careful Which one?", Options: []string{"1. Fast  Now.", "2. Careful  Later."}},
	} {
		if got := codexAsk(t, name); !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, want)
		}
	}
	if n := codexAsk(t, "options").Other(); n != 4 {
		t.Errorf("own words go to option %d, not 4", n)
	}
	if n := codexAsk(t, "narrow").Other(); n != 0 {
		t.Errorf("a question without «None of the above» takes own words at %d", n)
	}
}

func TestCodexQuestionNotSeen(t *testing.T) {
	for name, plain := range map[string]string{
		"empty":              "",
		"quoted above a box": "• The dialog says:\n\n  Question 1/1 (1 unanswered)\n  Choose.\n\n  › 1. A\n    2. B\n\n  tab to add notes | enter to submit answer | esc to interrupt\n\n› Ask Codex to do anything\n\n  gpt-5 default · ~/app\n",
		"working":            "• Working (3s • esc to interrupt)\n\n› Ask Codex to do anything\n",
		"approval":           "  Would you like to run the following command?\n\n  $ ls\n\n› 1. Yes, proceed (y)\n  2. No, and tell Codex what to do differently (esc)\n\n  Press enter to confirm or esc to cancel\n",
	} {
		if q, ok := ReadCodexQuestion(plain); ok {
			t.Errorf("%s: read as a question: %+v", name, q)
		}
	}
}

func TestCodexQuestionAsks(t *testing.T) {
	q := CodexQuestion{Text: "Which of the two should go first"}
	if !q.Asks("Which of the two\nshould go first") || !q.Asks("Which of the two should go first, and why?") {
		t.Error("the question on the screen is not known")
	}
	if q.Asks("Which of the two") || q.Asks("Another one") || (CodexQuestion{}).Asks("Another one") {
		t.Error("another question is taken for this one")
	}
}
