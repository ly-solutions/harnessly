package mcpconn

import (
	"errors"
	"testing"
)

// A tool whose name has no word in it ("-", "_", "") is judged, not a panic.
func TestClassifyNameWithoutWords(t *testing.T) {
	for _, name := range []string{"-", "_", "", "list"} {
		c := Classify([]ToolSpec{{Name: name}})
		if len(c) != 1 || c[0].Tool != name {
			t.Fatalf("%q: %+v", name, c)
		}
	}
}

// A local server that stops because the service refused its keys asks the person to sign in again: an
// expired Mattermost session token, not "unreachable".
func TestStderrSaysKeysRefused(t *testing.T) {
	for line, want := range map[string]error{
		"[mattermost-mcp] fatal: Mattermost authentication failed (mode=pat): Mattermost API error 401: Invalid or expired session": errKeysRefused,
		"Error: Cannot find module 'x'": errBroken,
		"listening on stdio":            nil,
		"took 4013 ms":                  nil,
	} {
		p := &localProc{}
		_, _ = p.stderr.Write([]byte(line))
		if got := p.stderrSays(); got != want {
			t.Fatalf("%q: %v, want %v", line, got, want)
		}
	}
	if !errors.Is(errKeysRefused, ErrSignInRequired) {
		t.Fatal("a refusal of the keys is a sign-in")
	}
}
