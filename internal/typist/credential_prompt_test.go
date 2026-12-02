package typist

import (
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/wire"
)

const keyMenu = `
 Detected a custom API key in your environment
 ANTHROPIC_API_KEY: private-fixture-marker

 Do you want to use this API key?

    Yes
  ❯ No (recommended)

 Enter to confirm · Esc to cancel
`

func TestClaudeCredentialPrompt(t *testing.T) {
	s := Read(keyMenu, wire.ProviderClaude)
	want := PickWant{N: 1, Label: "Yes", Dialog: true, Request: claudeKeyQuestion, CredentialPromptID: s.CredentialPromptID}
	if s.Menu != MenuOther || s.Request != claudeKeyQuestion || len(s.Options) != 2 || s.CredentialPromptID == "" || Shows(s, want) != nil {
		t.Fatalf("known question not actionable: menu=%s options=%d", s.Menu, len(s.Options))
	}
	changed := Read(strings.ReplaceAll(keyMenu, "private-fixture-marker", "different"), wire.ProviderClaude)
	if Shows(changed, want) == nil {
		t.Fatal("choice matched a different credential prompt")
	}
	cut := Read(strings.ReplaceAll(keyMenu, "No (recommended)", "No (account details)"), wire.ProviderClaude)
	if cut.Request != claudeKeyQuestion || len(cut.Options) != 0 {
		t.Fatal("unrecognized options must be terminal-only")
	}
	stale := Read(keyMenu+"\n Bash command\n Do you want to proceed?\n ❯ 1. Yes\n   2. No\n", wire.ProviderClaude)
	if Shows(stale, want) == nil {
		t.Fatal("choice matched a later tool question")
	}
}

func TestCredentialChoiceConfirmsOnlyTheFocusedRow(t *testing.T) {
	s := Read(keyMenu, wire.ProviderClaude)
	want := PickWant{N: 1, Label: "Yes", Dialog: true, Request: claudeKeyQuestion, CredentialPromptID: s.CredentialPromptID}
	for _, test := range []struct {
		name, afterMove, keys string
		ok                    bool
	}{
		{"selected", strings.Replace(keyMenu, "    Yes\n  ❯ No", "  ❯ Yes\n    No", 1), "keys:Up,keys:Enter", true},
		{"focus held", keyMenu, "keys:Up", false},
		{"another question", permissionScreen, "keys:Up", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := newPane(keyMenu)
			p.onSend = func(call string) {
				if call == "keys:Up" {
					p.set(test.afterMove)
				} else if call == "keys:Enter" {
					p.set("")
				}
			}
			err := Pick(p, newClock(), wire.ProviderClaude, want)
			if (err == nil) != test.ok || strings.Join(p.sent(), ",") != test.keys {
				t.Fatalf("wrong choice outcome: %v, keys: %v", err, p.sent())
			}
		})
	}
}

func TestStartupPickerUsesTheActiveFooter(t *testing.T) {
	for _, plain := range []string{"Choose a local account? [y/N]", "Welcome\nEnter to continue"} {
		if !Read(plain, wire.ProviderCodex).StartupPicker() {
			t.Fatal("startup question with no numbered options was missed")
		}
	}
	if Read("Welcome\nEnter to continue\n\nReady now", wire.ProviderCodex).StartupPicker() {
		t.Fatal("stale picker footer was treated as a startup question")
	}
}
