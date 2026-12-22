package main

import (
	"context"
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

	"github.com/ly-solutions/harnessly/internal/apps"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/nodejson"
	"github.com/ly-solutions/harnessly/internal/preview/devtools"
)

func previewConsoleSays(t *testing.T, slot string) string {
	t.Helper()
	args := jsvalue.NewObject()
	if slot != "" {
		args.Set("slot", slot)
	}
	return string(nodejson.Marshal(previewOf(rigDeps).mcp.Call(context.Background(), "preview_console", args)))
}

// The page hands over the console of a view it shows; the agent's preview_console reads it under the view's slot.
func TestViewConsoleRoute(t *testing.T) {
	call, _ := appRig(t)
	page := map[string]string{"X-Test-Session": "yes"}
	was := appViewPort.Load()
	t.Cleanup(func() { appViewPort.Store(was) })
	appViewPort.Store(42213)
	store := previewOf(rigDeps).store
	const view, site = "http://127.0.0.1:18471", "http://127.0.0.1:18472"
	store.Touch(view, devtools.Target{Kind: "port", Port: 42213})
	time.Sleep(2 * time.Millisecond) // the order of use is kept in milliseconds
	store.Touch(site, devtools.Target{Kind: "port", Port: 5173})
	at := platformAPI + "/apps/view-console"
	body := func(slot string) string {
		return `{"slot":"` + slot + `","events":[{"kind":"console","level":"log","source":"console","text":"loaded 3 rows"},
			{"kind":"console","level":"error","source":"exception","text":"TypeError: boom"},{"kind":"console","level":"shout","source":"console","text":"x"}]}`
	}
	if code, _ := call("POST", at, body(view), nil); code != http.StatusUnauthorized {
		t.Fatalf("without the page's session: %d", code)
	}
	if code, _ := call("POST", at, body(site), page); code != http.StatusNotFound {
		t.Fatalf("the page speaks for a slot that shows no view: %d", code)
	}
	if code, _ := call("POST", at, `{"slot":"`+view+`"}`, page); code != http.StatusBadRequest {
		t.Fatalf("no events: %d", code)
	}
	if code, got := call("POST", at, body(view), page); code != http.StatusOK {
		t.Fatalf("report: %d %s", code, got)
	}
	got := previewConsoleSays(t, view)
	if !strings.Contains(got, "loaded 3 rows") || !strings.Contains(got, "TypeError: boom") || strings.Contains(got, "shout") {
		t.Fatalf("preview_console: %s", got)
	}
	// A widget that logs by itself does not become the page the person used last.
	if last := store.Resolve(""); last != site {
		t.Fatalf("the slot used last: %s", last)
	}
}

// In a browser: a view under its real policy and sandbox logs and breaks, and its lines reach the page around it, while
// the view itself still can ask nothing, not even its own server.
func TestViewConsoleInBrowser(t *testing.T) {
	chrome := ""
	for _, name := range []string{os.Getenv("HL_CHROME"), "google-chrome", "chromium", "chromium-browser"} {
		if found, err := exec.LookPath(name); name != "" && err == nil {
			chrome = found
			break
		}
	}
	if chrome == "" {
		t.Skip("no Chrome")
	}
	call, _ := appRig(t)
	pkg := filepath.Join(t.TempDir(), "app")
	if err := apps.Scaffold(pkg, "example.app", "Example", "pane-chat"); err != nil {
		t.Fatal(err)
	}
	setRights(t, pkg)
	reg := apps.Open(decRigDir)
	const entry = "ui/index.html"
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(pkg, filepath.Dir(entry), name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Base(entry), `<!doctype html><html><head><title>v</title></head><body><script src="plain.js"></script><script crossorigin src="probe.js"></script><script>inline()</script></body></html>`)
	write("plain.js", `throw new Error("nobody sees this")`)
	write("probe.js", `console.log("rows", {n: 3}); console.info("ready"); console.warn("slow"); console.error("bad", new Error("why"));
fetch(location.href).then(() => console.log("REACHED THE SERVER"), () => console.log("no way out"));
try { localStorage.setItem("a", "b"); console.log("HAS STORAGE") } catch { console.log("no storage") }
setTimeout(() => { throw new TypeError("boom") }, 0); Promise.reject(new Error("later"));`)
	if code, body := call("POST", "/api/cli/apps/install", `{"dir":"`+pkg+`"}`, map[string]string{"x-cli-token": "tok"}); code != http.StatusOK {
		t.Fatalf("install: %d %s", code, body)
	}
	views := apps.NewViewServer(reg)
	port, err := views.EnsureServer()
	if err != nil {
		t.Fatal(err)
	}
	defer views.Close()
	sess, _ := views.Sessions.Issue("example.app", "main", "pane", "")
	src := "http://127.0.0.1:" + strconv.Itoa(port) + "/" + sess.Token + "/example.app/" + entry
	got := make(chan []json.RawMessage, 20)
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var lines []json.RawMessage
			_ = json.NewDecoder(r.Body).Decode(&lines)
			got <- lines
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, `<!doctype html><iframe id="f" sandbox="allow-scripts allow-forms" src="`+src+`"></iframe><script>
addEventListener("message", (e) => {
  if (e.source !== document.getElementById("f").contentWindow || !e.data.hlViewConsole) return;
  fetch("/", { method: "POST", body: JSON.stringify(e.data.hlViewConsole) });
});</script>`)
	}))
	defer host.Close()
	// Not t.TempDir: what Chrome started may still write there for a moment after it was stopped.
	profile, err := os.MkdirTemp("", "view-console")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(profile) })
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, chrome, "--headless=new", "--disable-gpu", "--no-sandbox", "--no-first-run",
		"--no-default-browser-check", "--disable-extensions", "--user-data-dir="+profile, "--remote-debugging-port=0", host.URL)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	var events []json.RawMessage
	for heard := ""; !strings.Contains(heard, "boom"); {
		select {
		case lines := <-got:
			events = append(events, lines...)
			raw, _ := json.Marshal(events)
			heard = string(raw)
		case <-ctx.Done():
			t.Fatal("the page around the view heard nothing of its console: " + heard)
		}
	}

	was := appViewPort.Load()
	t.Cleanup(func() { appViewPort.Store(was) })
	appViewPort.Store(int64(port))
	const slot = "http://127.0.0.1:18473"
	previewOf(rigDeps).store.Touch(slot, devtools.Target{Kind: "port", Port: port})
	body, _ := json.Marshal(map[string]any{"slot": slot, "events": events})
	if code, got := call("POST", platformAPI+"/apps/view-console", string(body), map[string]string{"X-Test-Session": "yes"}); code != http.StatusOK {
		t.Fatalf("report: %d %s", code, got)
	}
	said := previewConsoleSays(t, slot)
	for _, want := range []string{`rows {`, "ready", "slow", "bad Error: why", "TypeError: boom", "Uncaught (in promise) later",
		"no way out", "no storage", "CSP blocked inline by script-src",
		"Script error. Put crossorigin"} {
		if !strings.Contains(said, want) {
			t.Errorf("preview_console lacks %q", want)
		}
	}
	if strings.Contains(said, "REACHED THE SERVER") || strings.Contains(said, "HAS STORAGE") {
		t.Error("the view got out of its sandbox")
	}
	if t.Failed() {
		t.Log(said)
	}
}
