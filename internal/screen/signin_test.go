package screen

import (
	"os"
	"testing"
)

func TestSignIn(t *testing.T) {
	for _, name := range []string{"claude-2.1.312-login-method", "claude-2.1.312-login-code"} {
		raw, err := os.ReadFile("../typist/testdata/tui/" + name + ".ansi.txt")
		if err != nil {
			t.Fatal(err)
		}
		if !SignIn(StripANSI(string(raw))) {
			t.Errorf("%s is the sign-in", name)
		}
	}
	// Codex's onboarding, as its own snapshot test has it (codex-rs/tui/src/onboarding/auth.rs).
	codex := "  Choose how you want to use Codex.\n\n> 1. Sign in with ChatGPT\n     Usage included with Plus, Pro, Business, and Enterprise plans\n\n" +
		"  2. Sign in with Device Code\n     Sign in from another device with a one-time code\n\n  Press enter to continue\n"
	if !SignIn(codex) {
		t.Error("Codex's onboarding is the sign-in")
	}
	for _, name := range []string{"claude-idle-placeholder.ansi.txt", "claude-trust-folder.txt", "codex-idle-placeholder.ansi.txt", "claude-status.txt"} {
		raw, err := os.ReadFile("../typist/testdata/tui/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if SignIn(StripANSI(string(raw))) {
			t.Errorf("%s is not the sign-in", name)
		}
	}
	if SignIn(" Select account\n ❯ 1. Work\n   2. Other\n Enter to confirm · Esc to cancel\n") {
		t.Error("an unknown picker is not the sign-in")
	}
}
