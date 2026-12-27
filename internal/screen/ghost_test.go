package screen

import (
	"os"
	"path/filepath"
	"testing"
)

// box is Claude's input box with body after the marker, on a screen with an answer above and the mode line below.
func box(body string) string {
	return "● Done.\n\n\x1b[38;5;244m──────────\n\x1b[39m❯ " + body + "\n\x1b[38;5;244m──────────\n\x1b[39m  ? for shortcuts\n"
}

// The end of a real screen of Claude Code 2.1 with a suggestion, its words replaced.
func TestReadGhostOfARealScreen(t *testing.T) {
	real := "\x1b[38;5;248m✻ Sautéed for 1h 11m 43s · done 11:29 PM\x1b[39m\n\n\x1b[38;5;244m────────────────\n" +
		"\x1b[39m❯\u00a0\x1b[2mсобери report.pptx файлом\x1b[0m\n\x1b[38;5;244m────────────────\n" +
		"\x1b[39m  \x1b[38;5;211m⏵⏵ bypass permissions on \x1b[38;5;248m(shift+tab to cycle) · install gh for PR status\x1b[39m\n"
	if got := ReadGhost(real); got != "собери report.pptx файлом" {
		t.Errorf("%q", got)
	}
}

func TestReadGhost(t *testing.T) {
	for name, c := range map[string]struct{ in, want string }{
		"dim":                      {box("\x1b[2mrun the tests\x1b[22m"), "run the tests"},
		"under the block cursor":   {box("\x1b[7mr\x1b[27m\x1b[2mun the tests\x1b[22m"), "run the tests"},
		"wrapped":                  {box("\x1b[2mrun the tests of the\n  parser and show me\x1b[0m"), "run the tests of the parser and show me"},
		"a colour that looks dim":  {box("\x1b[38;5;2mrun the tests\x1b[39m"), ""},
		"typed":                    {box("run the tests"), ""},
		"typed under the cursor":   {box("\x1b[7mr\x1b[27mun the tests"), ""},
		"typed, then dim":          {box("run \x1b[2mthe tests\x1b[22m"), ""},
		"empty":                    {box(""), ""},
		"the example":              {box("\x1b[2mTry \"fix lint errors\"\x1b[22m"), ""},
		"the queue":                {box("\x1b[2mPress up to edit queued messages\x1b[22m"), ""},
		"the unanswered message":   {box("\x1b[7mR\x1b[27m\x1b[2mesend your message to try again\x1b[22m"), ""},
		"the lower edge is hidden": {"❯ \x1b[2mrun the tests\x1b[22m\n", ""},
		"Codex":                    {"› \x1b[2mAsk Codex to do anything\x1b[22m\n──────\n", ""},
	} {
		if got := ReadGhost(c.in); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// No screen captured from the real CLIs shows a suggestion: whatever a box has there is a placeholder or a draft.
func TestReadGhostFindsNoneOnTheCapturedScreens(t *testing.T) {
	var files []string
	for _, dir := range []string{"testdata", "../typist/testdata"} {
		found, err := filepath.Glob(dir + "/tui/*.txt")
		if err != nil || len(found) == 0 {
			t.Fatal("no captures", dir, err)
		}
		files = append(files, found...)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if got := ReadGhost(string(raw)); got != "" {
			t.Errorf("%s: %q", f, got)
		}
	}
}
