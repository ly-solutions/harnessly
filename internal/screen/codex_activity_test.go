package screen

import "testing"

func TestCodexActivityUsesOnlyTheLiveIndicator(t *testing.T) {
	for _, tt := range []struct{ plain, want string }{
		{"· Preparing admin overlay (42m 39s • esc to interrupt) · Running hooks\n› Ask Codex to do anything", "hooks"},
		{" • Preparing admin overlay (42m 39s • esc to interrupt)", "preparing"},
		{"• Running tests (5s • esc to interrupt)", "checking"},
		{"• Waiting for background terminal (1h 2m 3s · esc to interrupt)", "waiting-command"},
		{"• Reading /workspace/private.txt (5s • esc to interrupt)", "reading"},
		{"• Reviewing changes (9s • esc to interrupt)\n• Editing one file (9s • esc to interrupt)", "editing"},
		{"• Reading a file (4s • esc to interrupt)\n• Working (5s • esc to interrupt)", ""},
		{"Running hooks", ""},
		{"› • Running tests (5s • esc to interrupt)", ""},
		{"• Arbitrary free text (5s • esc to interrupt)", ""},
		{"• Running tests (51s)", ""},
	} {
		if got := CodexActivity(tt.plain); got != tt.want {
			t.Errorf("%q: got %q want %q", tt.plain, got, tt.want)
		}
	}
}
