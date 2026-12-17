package hlcli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/routinetools"
)

// The watcher MCP tools and the CLI say the same: every tool's command is in `harnessly help dot`, and
// every subcommand of harnessly dot watch has a tool.
func TestWatcherToolsMatchCLIHelp(t *testing.T) {
	help := commandHelp["dot"]
	seen := map[string]bool{}
	for _, w := range routinetools.WatcherTools {
		if !strings.Contains(help, w.CLI) {
			t.Errorf("%s: %q is not in harnessly help dot", w.Name, w.CLI)
		}
		seen[w.Op] = true
	}
	for sub, op := range watchSubcommands {
		if !seen[op] {
			t.Errorf("harnessly dot watch %s (%s) has no MCP tool", sub, op)
		}
	}
}

func TestDotWatchHelpPrintsUsageWithoutCallingHub(t *testing.T) {
	for _, flag := range []string{"--help", "-h", "help"} {
		var out bytes.Buffer
		c := &cli{env: Env{Stdout: &out, Stderr: &out}}
		if err := c.dotWatch([]string{flag}); err != nil {
			t.Fatalf("dotWatch(%q) failed: %v", flag, err)
		}
		if !strings.Contains(out.String(), "harnessly dot watch") {
			t.Fatalf("dotWatch(%q) did not print help: %q", flag, out.String())
		}
	}
}

func TestWatchCheckPropagatesRefusalEvenAcrossRelay(t *testing.T) {
	const spec = `{"title":"Test","listen":{"types":["chat.poll"]},"when":"true","actions":[{"kind":"notify","text":"ok"}],"until":{"fires":1,"at":"2099-12-31"}}`
	for _, status := range []int{400, 403, 502, 503} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"missing connection (HTTP 400)"}`))
		}))
		defer srv.Close()
		for _, op := range []string{"check", "test"} {
			var out, errOut bytes.Buffer
			env := Env{Stdout: &out, Stderr: &errOut, Stdin: strings.NewReader(spec), Home: t.TempDir(), Environ: func() []string { return nil }, Getenv: func(k string) string {
				return map[string]string{"HARNESSLY_URL": srv.URL, "HARNESSLY_CLI_TOKEN": "test"}[k]
			}}
			if Run([]string{"--json", "dot", "watch", op, "--spec", "-", "--poll"}, env) == 0 || out.Len() != 0 || !strings.Contains(errOut.String(), "missing connection") {
				t.Fatalf("%s HTTP %d: out=%s err=%s", op, status, &out, &errOut)
			}
		}
	}
	var out bytes.Buffer
	env := Env{Stdout: &out, Stderr: &out, Stdin: strings.NewReader(spec), Home: t.TempDir(), Environ: func() []string { return nil }, Getenv: func(string) string { return "" }}
	if Run([]string{"--json", "dot", "watch", "check", "--spec", "-", "--local"}, env) != 0 || !strings.Contains(out.String(), `"hubChecked": false`) || strings.Contains(out.String(), `"ok": true`) {
		t.Fatalf("local syntax check: %s", &out)
	}
}
