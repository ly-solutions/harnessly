package screen

import "strings"

// signInMarks are the lines only an agent's own sign-in shows: Claude Code's /login and its first run («Select login
// method:», «Paste code here if prompted >»), Codex's onboarding («Sign in with ChatGPT …», codex-rs/tui onboarding).
var signInMarks = []string{"Select login method:", "Paste code here if prompted", "Sign in with ChatGPT",
	"Finish signing in via your browser"}

// SignIn: the bottom of a plain screen is the agent's sign-in. Meant for a screen the agent starts with: words of a
// transcript could say the same, and there is none of it yet at that moment.
func SignIn(plain string) bool {
	for _, line := range tail(trimmedNonEmpty(plain), 24) {
		line = strings.TrimLeft(line, "❯>› ")
		if len(line) > 3 && line[0] >= '1' && line[0] <= '9' && line[1] == '.' {
			line = strings.TrimSpace(line[2:])
		}
		for _, mark := range signInMarks {
			if strings.HasPrefix(line, mark) {
				return true
			}
		}
	}
	return false
}
