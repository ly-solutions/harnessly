package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/terminal"
	"github.com/ly-solutions/harnessly/internal/tmux"
)

// The core with its prompt routes on a private tmux server: a prompt posted to a tab is typed into its pane, and the
// routes refuse callers as the previous runtime did.
func TestCorePromptRoutes(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux")
	}
	dir, home := t.TempDir(), t.TempDir()
	socket := "hs-test-core-prompts-" + strconv.Itoa(os.Getpid())
	tm := tmux.NewConfig(tmux.Config{Names: tmux.Names{Socket: socket, Prefix: "hs-"}, Home: home})
	t.Cleanup(func() {
		tm.KillServer()
		_ = os.Remove(filepath.Join(os.TempDir(), "tmux-"+strconv.Itoa(os.Getuid()), socket))
	})
	tmuxNames = tm
	_ = os.WriteFile(filepath.Join(dir, "workspaces.json"), []byte(`{"workspaces":[{"id":"ws-a","name":"A","directories":["`+home+`"]}],"sidebarCollapsed":false,"sidebarWidth":240}`), 0o600)
	c := newCore(coreConfig{DataDir: dir, Home: home, Tmux: tm, Term: terminal.New(terminal.Config{Tmux: tm, Home: home}), MetaKey: "meta",
		Prompts: promptConfigFromEnv(dir)})
	// The core slice is on for this machine.
	_ = os.WriteFile(filepath.Join(dir, "state-mode.json"), []byte(`{"goSlices":["core"]}`), 0o600)
	f, err := gate.New(gate.Config{Listen: "127.0.0.1:0", Upstream: "127.0.0.1:1", DataDir: dir, CountEvery: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	person := func(r *http.Request) bool { return r.Header.Get("Cookie") == "session-token=ok" }
	token := func(r *http.Request) bool { return r.Header.Get("x-cli-token") == "ok" }
	refusal := func(r *http.Request) (int, any, http.Header, bool) {
		if person(r) || token(r) {
			return 0, nil, nil, false
		}
		return 401, map[string]string{"error": "Unauthorized"}, http.Header{"Content-Type": {"application/json"}}, true
	}
	f.Add(c.routes(func(r *http.Request) bool { return person(r) || token(r) }, token)...)
	f.Add(c.promptRoutes(person, refusal)...)
	srv := httptest.NewServer(f)
	defer srv.Close()

	type answer struct {
		status int
		header http.Header
		body   string
	}
	call := func(method, path, body string, headers ...string) answer {
		t.Helper()
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		req, _ := http.NewRequest(method, srv.URL+path, rd)
		for i := 0; i+1 < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		return answer{res.StatusCode, res.Header, string(raw)}
	}
	asPerson := []string{"Cookie", "session-token=ok", "Content-Type", "application/json"}
	asToken := []string{"x-cli-token", "ok", "Content-Type", "application/json"}

	c.start()
	defer c.stop()
	var tabs struct {
		Tabs []struct {
			TabID       string `json:"tabId"`
			TmuxSession string `json:"tmuxSession"`
		} `json:"tabs"`
	}
	if a := call("GET", "/api/internal/core/tabs", "", "x-cli-token", "ok"); a.status != 200 || json.Unmarshal([]byte(a.body), &tabs) != nil || len(tabs.Tabs) != 1 {
		t.Fatalf("tabs: %+v", a)
	}
	tabID, session := tabs.Tabs[0].TabID, tabs.Tabs[0].TmuxSession

	// The pane runs cat, which shows what is typed.
	if err := tm.SendKeys(session, "exec cat"); err != nil {
		t.Fatal(err)
	}
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				s, _ := tm.Capture(session)
				t.Fatalf("timed out waiting for %s; screen:\n%s", what, s)
			}
		}
	}
	waitFor("cat", func() bool { return tm.PaneCurrentCommand(session) == "cat" })

	if err := c.promptService().SubmitText(session, "hello from the runtime"); err != nil {
		t.Fatal(err)
	}
	waitFor("the typed prompt", func() bool { s, _ := tm.Capture(session); return strings.Contains(s, "hello from the runtime") })

	// Refusals, in the previous runtime's order and shapes.
	if a := call("POST", platformAPI+"/switch-model", `{"session":"x","model":"y"}`, "Content-Type", "application/json"); a.status != 401 || a.body != `{"error":"Unauthorized"}` {
		t.Errorf("no session, no token: %+v", a)
	}
	if a := call("POST", platformAPI+"/switch-model", `{}`, asToken...); a.status != 403 || a.body != `{"error":"Forbidden"}` || a.header.Get("Cache-Control") != "" {
		t.Errorf("switch-model 403: %+v", a)
	}
	if a := call("GET", platformAPI+"/switch-model", "", asPerson...); a.status != 405 || a.header.Get("Allow") != "POST" || a.header.Get("Cache-Control") != "no-store" {
		t.Errorf("switch-model 405: %+v", a)
	}
	if a := call("POST", platformAPI+"/switch-model", `{"tabId":`, asPerson...); a.status != 400 || a.body != "Invalid JSON" {
		t.Errorf("broken JSON: %+v", a)
	}
	big := `{"tabId":"` + strings.Repeat("x", promptBodyLimit) + `"}`
	if a := call("POST", platformAPI+"/switch-model", big, asPerson...); a.status != 413 || a.body != "Body exceeded 1mb limit" {
		t.Errorf("too big: %d %.60s", a.status, a.body)
	}

	// Closing the tab drops its queue.
	if _, err := c.promptService().Queue().Add(tabID, "later", nil); err != nil {
		t.Fatal(err)
	}
	c.manager().RemoveTab(tabID)
	if q := c.promptService().Queue().All(); len(q) != 0 {
		t.Errorf("a closed tab keeps its queue: %v", q)
	}

	c.stop()
	if a := call("POST", platformAPI+"/switch-model", `{"tabId":"x","text":"y"}`, asPerson...); a.status != 503 {
		t.Errorf("a stopped core: %+v", a)
	}
}
