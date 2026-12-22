package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/docsreader"
	"github.com/ly-solutions/harnessly/internal/gate"
)

// A chat with apps publishes through the runtime, past the wall's guard: it does not see agent.json. Its documents are
// private, and it writes new versions of its own chat's only; the person's token does as `docs publish` always did.
func TestDocsPublishRoute(t *testing.T) {
	noDocs(t)
	t.Setenv("RUNTIME_LOCALE", "en")
	t.Setenv("RUNTIME_AGENT_TOKEN_HEADER", "")
	t.Setenv(docsreader.EnvLinked, "https://hub.example.com")
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("cli-token", "person")
	cli := &gate.CLIToken{DataDir: dir, Headers: []string{"x-cli-token"}}
	walled, err := cli.IssueAgent("launch1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	write("app-launch/launch1/grant.json", `{"apps":["acme.notes"],"conversation":"conv-1"}`)
	write("published-docs.json", `[{"slug":"mine","at":1,"session":"hs-1"},{"slug":"other","at":1,"session":"hs-2"},{"slug":"unsaid","at":1}]`)

	routes := docsPublishRoutes(deps{DataDir: dir, CLI: cli}, func(session string) string {
		return map[string]string{"hs-1": "conv-1", "hs-2": "conv-2"}[session]
	})
	guarded := confineAgentToken(cli, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !routes[0].Match(r) {
			t.Errorf("no route for %s", r.URL.Path)
			return
		}
		routes[0].Handler.ServeHTTP(w, r)
	}))
	ask := func(token, body string) (int, string) {
		r := httptest.NewRequest(http.MethodPost, "/api/cli/docs/publish", strings.NewReader(body))
		r.Header.Set("x-cli-token", token)
		w := httptest.NewRecorder()
		guarded.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}

	if code, body := ask(walled, `{"title":"T","format":"md","content":"x"}`); code != 503 || !strings.Contains(body, `"code":"no-hub"`) {
		t.Errorf("no agent: %d %s", code, body)
	}
	var got map[string]any
	answer := `{"status":200,"body":{"slug":"plan-x1","version":1,"created":true}}`
	machine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = nil
		_ = json.NewDecoder(r.Body).Decode(&got)
		if r.URL.Path != "/docs/publish" {
			t.Errorf("the agent was asked for %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(answer))
	}))
	defer machine.Close()
	at, _ := url.Parse(machine.URL)
	write("agent.json", `{"port":"`+at.Port()+`","token":"t"}`)

	for name, c := range map[string]struct {
		token, extra string
		status       int
		want         string
		session      any
	}{
		"a new one":               {walled, `,"session":"hs-1"`, 200, `"url":"https://hub.example.com/agents/docs/plan-x1"`, "hs-1"},
		"a tab of another chat":   {walled, `,"session":"hs-2"`, 200, "plan-x1", nil},
		"a version of its own":    {walled, `,"session":"hs-1","slug":"mine"`, 200, "plan-x1", "hs-1"},
		"another chat's document": {walled, `,"session":"hs-1","slug":"other"`, 403, "not-this-chat", nil},
		"nobody's document":       {walled, `,"session":"hs-1","slug":"unsaid"`, 403, "not-this-chat", nil},
		"one not from here":       {walled, `,"slug":"none"`, 403, "not-this-chat", nil},
		"public":                  {walled, `,"visibility":"public"`, 403, "private-only", nil},
		"the person's":            {"person", `,"visibility":"public","slug":"other","session":"hs-9"`, 200, "plan-x1", "hs-9"},
		"no token":                {"", "", 403, "Forbidden", nil},
	} {
		got = nil
		code, body := ask(c.token, `{"title":"T","format":"md","content":"text"`+c.extra+`}`)
		if code != c.status || !strings.Contains(body, c.want) {
			t.Errorf("%s: %d %s", name, code, body)
		}
		if (got != nil) != (c.status == 200) || (got != nil && (got["content"] != "text" || got["session"] != c.session)) {
			t.Errorf("%s: the agent got %v", name, got)
		}
	}
	answer = `{"status":503,"body":{"error":"not set up"}}`
	if code, body := ask(walled, `{"title":"T","format":"md","content":"x"}`); code != 200 || body != answer {
		t.Errorf("the hub's refusal is not passed on as it is: %d %s", code, body)
	}
}

func TestPublishedDocIsFoundByItsSlug(t *testing.T) {
	noDocs(t)
	t.Setenv(docsreader.EnvLinked, "https://hub.example.com")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "published-docs.json"), []byte(`[{"slug":"plan-x1","url":"https://pub.example.com/agents/docs/plan-x1","at":1},{"slug":"old-x2","at":1}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	for slug, want := range map[string]string{"plan-x1": "https://pub.example.com/agents/docs/plan-x1", "old-x2": "https://hub.example.com/agents/docs/old-x2", "none": "", "": ""} {
		if got := publishedDoc(dir)(slug); got != want {
			t.Errorf("%q: %q, want %q", slug, got, want)
		}
	}
}
