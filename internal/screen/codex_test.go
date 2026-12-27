package screen

import (
	"reflect"
	"strings"
	"testing"
)

func TestIsCodexComposerReady(t *testing.T) {
	cases := []struct {
		name string
		pane string
		want bool
	}{
		{"default composer", `
╭────────────────────────╮
│ >_ OpenAI Codex        │
╰────────────────────────╯

› Ask Codex to do anything

  gpt-5.5 high · ~/repo
`, true},
		{"composer with text", `
╭────────────────────────────────────────────────────────╮
│ >_ OpenAI Codex (v0.128.0)                             │
╰────────────────────────────────────────────────────────╯

› Implement {feature}

  gpt-5.5 high · ~/Workspace/github.com/acme/app
`, true},
		{"any placeholder text", `
╭────────────────────────╮
│ >_ OpenAI Codex        │
╰────────────────────────╯

› Explain this codebase

  100% context left
`, true},
		{"disabled input", `
╭────────────────────────╮
│ >_ OpenAI Codex        │
╰────────────────────────╯

› Input disabled.

  100% context left
`, false},
		{"update prompt menu", "\n  ✨ Update available! 0.125.0 -> 0.128.0\n\n› 1. Update now (runs `npm install -g @openai/codex`)\n  2. Skip\n  3. Skip until next version\n", false},
		{"numbered popup", `
╭────────────────────────╮
│ >_ OpenAI Codex        │
╰────────────────────────╯

› 1. Yes, proceed (y)
  2. No
`, false},
		{"resumed session, banner scrolled off", `
› Implement the new feature

  Sure, I'll start by reviewing the existing code.

› Run the tests

  All tests pass. Here is the summary of changes:
  - Added validation for input
  - Updated tests

›

  gpt-5.5 high · ~/Workspace/github.com/acme/app
`, true},
		{"launch screen with pane padding", `
╭───────────────────────────────────────────────╮
│ >_ OpenAI Codex (v0.128.0)                    │
│                                               │
│ model:       gpt-5.5 high   /model to change  │
│ directory:   ~/Workspace/…/acme/app           │
│ permissions: YOLO mode                        │
╰───────────────────────────────────────────────╯

  Tip: NEW: Prevent sleep while running is now available
  in /experimental.


› Explain this codebase

  gpt-5.5 high · ~/Workspace/github.com/acme/ap…
` + strings.Repeat("\n", 20), true},
		{"stale shell content", `
$ codex resume 12345678-aaaa-bbbb-cccc-1234567890ab
Error: session not found
$
`, false},
		{"checklist popup", "› [x] Run tests\n  [ ] Lint\n", false},
		{"empty", "", false},
	}
	for _, c := range cases {
		if got := IsCodexComposerReady(c.pane); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}

func str(s string) *string { return &s }

func TestMatchCodexUpdatePrompt(t *testing.T) {
	prompt := &CodexUpdate{Status: CodexUpdatePrompt, CurrentVersion: str("0.125.0"), LatestVersion: str("0.128.0"), UpdateCommand: str("npm install -g @openai/codex")}
	cases := []struct {
		name string
		text string
		want *CodexUpdate
	}{
		{"prompt", lines(
			"  ✨ Update available! 0.125.0 -> 0.128.0", "",
			"  Release notes: https://github.com/openai/codex/releases/latest", "",
			"› 1. Update now (runs `npm install -g @openai/codex`)", "  2. Skip", "  3. Skip until next version",
		), prompt},
		{"updating", "Updating Codex via `npm install -g @openai/codex`...", &CodexUpdate{Status: CodexUpdateUpdating}},
		{"success", "🎉 Update ran successfully! Please restart Codex.", &CodexUpdate{Status: CodexUpdateSuccess}},
		{"URL cut by a column wrap", lines(
			"  ✨ Update available! 0.125.0 -> 0.128.0", "",
			"  Release notes: https://github.com/openai/codex/re", "",
			"› 1. Update now (runs `npm install -g", "     @openai/codex`)", "  2. Skip", "  3. Skip until next version",
		), prompt},
		{"URL wrapped on a narrow screen", lines(
			"  ✨ Update available! 0.125.0 -> 0.128.0", "",
			"  Release notes:", "  https://github.com/openai/codex/releases/latest", "",
			"› 1. Update now (runs `npm install -g @openai/codex`)", "  2. Skip", "  3. Skip until next version",
		), prompt},
		{"no Skip until next version", lines(
			"  ✨ Update available! 0.125.0 -> 0.128.0",
			"  Release notes: https://github.com/openai/codex/releases/latest",
		), nil},
		{"no Release notes", lines(
			"  ✨ Update available! 0.125.0 -> 0.128.0",
			"› 1. Update now (runs `npm install -g @openai/codex`)",
			"  3. Skip until next version",
		), nil},
		{"empty", "", nil},
		{"unrelated", "codex shell prompt> ", nil},
	}
	for _, c := range cases {
		if got := MatchCodexUpdatePrompt(c.text); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v", c.name, got)
		}
	}
}

func TestCodexStillInBox(t *testing.T) {
	box := func(input string) string {
		return lines("• Working (8s • esc to interrupt)", "", "› "+input, "  tab to queue message")
	}
	placeholder := lines("• Working (9s • esc to interrupt)", "", "› Find and fix a bug in @filename", "  gpt-5.6-sol low")
	if !CodexStillInBox(box("Also add the word DELTA."), "Also add the word DELTA.") {
		t.Error("the waiting message is not seen")
	}
	if CodexStillInBox(placeholder, "Also add the word DELTA.") {
		t.Error("the placeholder reads as the message")
	}
	if !CodexStillInBox(box("[Pasted Content 1204 chars]"), "long text") {
		t.Error("a pasted token is not the message")
	}
	if CodexStillInBox("no box here", "x") || CodexStillInBox(box("x"), "   ") {
		t.Error("no box, or an empty message, reads as waiting")
	}
}

func TestCodexFramedComposerAfterRestart(t *testing.T) {
	const rule = "────────────────────────────────────────"
	const footer = "  GPT-6.3 Astra ultra · /work\n  ← for agents · ? for shortcuts"
	frame := func(prompt string) string {
		return "Previous answer\n\x1b[2m" + rule + "\x1b[0m\n" + prompt + "\n" + rule + "\n" + footer
	}
	for _, tt := range []struct {
		name, prompt, want string
	}{
		{"idle", "»", ""},
		{"plain placeholder", "» Ask Codex to do anything", ""},
		{"styled placeholder", "\x1b[0m» \x1b[2mAsk Codex to do anything\x1b[0m", ""},
		{"cursor", "» \x1b[7mA\x1b[27m\x1b[2msk Codex to do anything", ""},
		{"nonbreaking space", "»\u00a0continue", "continue"},
		{"draft", "\x1b[0m»\x1b[0m save «this» draft", "save «this» draft"},
		{"multiline", "» first row\n  second row", "first row"},
		{"legacy", "› preserve input", "preserve input"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pane := frame(tt.prompt)
			state := Read(pane)
			if !IsCodexComposerReady(state.Plain) || !state.InputLine || state.Input != tt.want || state.Busy || state.Menu != nil {
				t.Fatalf("unrecognised idle composer: %+v", state)
			}
			if state.Plain != StripANSI(pane) || InputLineRow(pane) != 2 {
				t.Fatal("capture or input row changed")
			}
		})
	}
	if !CodexStillInBox(StripANSI(frame("» first row\n  second row")), "first row second row") ||
		!CodexStillInBox(StripANSI(frame("» [Pasted Content 1204 chars]")), strings.Repeat("x", 1204)) {
		t.Fatal("draft lost while submitting")
	}
	if CodexStillInBox(StripANSI(frame("» Ask Codex to do anything")), "previous answer") {
		t.Fatal("old answer treated as current draft")
	}
}

func TestCodexDoubleChevronOutsideComposer(t *testing.T) {
	const rule = "────────────────────────────"
	for _, pane := range []string{
		"» quoted answer",
		rule + "\n» quoted answer",
		"» quoted answer\n" + rule,
		rule + "\n»glued\n" + rule,
		rule + "\n» 1. Yes, proceed\n  2. No\n" + rule,
		rule + "\n» [x] Run tests\n" + rule,
		rule + "\n» Input disabled.\n" + rule,
		rule + "\n» old quote\n" + rule + "\nmessage\n" + rule + "\nother output\n" + rule,
	} {
		if IsCodexComposerReady(pane) || Read(pane).InputLine || CodexStillInBox(pane, "quoted answer") {
			t.Errorf("not a composer: %q", pane)
		}
	}
}

func TestCodexFramedComposerDoesNotOwnOtherText(t *testing.T) {
	const rule = "────────────────────────────────────────"
	const status = "  GPT-6.3 Astra ultra · /work"
	for _, tt := range []struct{ prompt, text string }{
		{"» keep my draft", "work"},
		{"» keep my draft", "my draft"},
		{"» keep my draft", "keep my"},
		{"» Ask Codex to do anything", "Ask Codex"},
		{"» [Pasted Content 110 chars]", "my note"},
		{"»  1. Yes\n   2. No", "Yes"},
	} {
		pane := lines(rule, tt.prompt, rule, status)
		if CodexStillInBox(pane, tt.text) {
			t.Errorf("%q matched %q", tt.text, tt.prompt)
		}
	}
	for _, pane := range []string{
		lines(rule, "» a quotation", rule),
		lines("› earlier", rule, "»  1. Yes", "   2. No", rule, status),
		lines("› earlier", rule, "»   [x] Run tests", rule, status),
		lines("› earlier", rule, "» Input disabled.", rule, status),
	} {
		if IsCodexComposerReady(pane) || Read(pane).InputLine {
			t.Errorf("unexpected input in %q", pane)
		}
	}
}

func TestCodexLimitLineAboveFramedComposer(t *testing.T) {
	const rule = "────────────────────────────────────────"
	const notice = "■ You've hit your usage limit. Try again at 6:05 PM."
	if got := CodexLimitLine(lines(notice, "", rule, "»", rule)); got != "You've hit your usage limit. Try again at 6:05 PM." {
		t.Fatalf("limit: %q", got)
	}
	if got := CodexLimitLine(lines(notice, "", "• Done", rule, "»", rule)); got != "" {
		t.Fatalf("stale limit: %q", got)
	}
}

func TestCodexSingleChevronExcludesFooter(t *testing.T) {
	for _, pane := range []string{
		"› keep my draft\n\n  gpt-5.6-sol high · /tmp/workspace",
		"› keep my draft\n  gpt-5.6-sol high · /tmp/workspace",
		"› keep my draft\n────────────────────────\n  gpt-5.6-sol high · /tmp/workspace",
	} {
		if CodexStillInBox(pane, "work") || CodexStillInBox(pane, "my draft") || !CodexStillInBox(pane, "keep my draft") {
			t.Fatalf("misread draft in %q", pane)
		}
	}
}
