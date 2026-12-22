package hlcli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// runAnswers runs the CLI against a runtime that answers each path with its JSON (404 for the others).
func runAnswers(t *testing.T, answers map[string]string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := answers[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	env := map[string]string{"HARNESSLY_URL": srv.URL, "HARNESSLY_CLI_TOKEN": "tok", "HARNESSLY_SESSION": "tab-1"}
	var out, errOut bytes.Buffer
	code = Run(args, Env{Getenv: func(k string) string { return env[k] }, Home: t.TempDir(), Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut})
	return out.String(), errOut.String(), code
}

func wantWords(t *testing.T, got string, words ...string) {
	t.Helper()
	for _, w := range words {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in %q", w, got)
		}
	}
}

// A Mac paired with Harnessly Connect was taken for one whose screen agents can use.
func TestDesktopListTellsConnectFromTheApp(t *testing.T) {
	none := `{"devices":[]}`
	out, _, code := runAnswers(t, map[string]string{"/api/cli/devices": none,
		"/api/cli/connect/devices": `{"devices":[{"id":"d1","name":"laptop"}]}`}, "desktop", "list")
	if code != 0 {
		t.Fatalf("exit %d: %q", code, out)
	}
	wantWords(t, out, "no desktop app paired", "Harnessly for Mac", "laptop: paired with Harnessly Connect", "separately")
	// A runtime that does not say what Connect has changes nothing.
	out, _, code = runAnswers(t, map[string]string{"/api/cli/devices": none}, "desktop", "list")
	if code != 0 || strings.Contains(out, "harnessly connect") {
		t.Fatalf("exit %d: %q", code, out)
	}
}

func TestConnectSaysWhatItDoesNotGive(t *testing.T) {
	out, note, code := runAnswers(t, map[string]string{"/api/cli/connect/devices": `{"devices":[]}`}, "connect")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	wantWords(t, out, "harnessly connect code")
	wantWords(t, note, "computer_*", "harnessly desktop --help")
	out, note, code = runAnswers(t, map[string]string{"/api/cli/connect/code": `{"code":"hx_1","install":"curl x | sh","installWindows":"irm x"}`}, "connect", "code")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	wantWords(t, out, "curl x | sh")
	wantWords(t, note, "computer_*", "приложением Harnessly для Mac")
	out, _, _ = runAnswers(t, nil, "connect", "--help")
	wantWords(t, out, "connect code", "need the desktop app")
}
