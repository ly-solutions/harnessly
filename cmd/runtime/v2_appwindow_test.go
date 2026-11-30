package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/apps"
)

// a window the person opens in the pane of a chat turns the app on in that chat, so its bridge, tools and
// context work with no `app enable`; the consent the app waits for still holds, and a view of another target does not
// turn anything on.
func TestOpeningAWindowTurnsTheAppOn(t *testing.T) {
	call, conv := appRig(t)
	cli := map[string]string{"x-cli-token": "tok"}
	page := map[string]string{"X-Test-Session": "yes"}
	pkg := filepath.Join(t.TempDir(), "demo")
	if err := apps.Scaffold(pkg, "acme.demo", "Демо", "pane-chat"); err != nil {
		t.Fatal(err)
	}
	if code, body := call("POST", "/api/cli/apps/install", `{"dir":"`+pkg+`"}`, cli); code != http.StatusOK {
		t.Fatalf("install: %d %s", code, body)
	}
	open := func(target string) (int, string) {
		return call("POST", platformAPI+"/apps/session", `{"app":"acme.demo","view":"main","target":"`+target+`","conversation":"tab-1"}`, page)
	}
	if code, body := open("pane"); code == http.StatusOK || len(conv.Apps) != 0 {
		t.Fatalf("an app that waits for consent stays off: %d %s %v", code, body, conv.Apps)
	}
	agreeRig(t)
	if code, body := open("app"); code != http.StatusForbidden || !strings.Contains(body, "not-on") || len(conv.Apps) != 0 {
		t.Fatalf("only the pane's window turns the app on: %d %s %v", code, body, conv.Apps)
	}
	openObject := func(conversation string) (int, string) {
		return call("POST", platformAPI+"/apps/session", `{"app":"acme.demo","view":"main","target":"pane","noActivate":true,"conversation":"`+conversation+`"}`, page)
	}
	if code, body := openObject("tab-1"); code != http.StatusForbidden || !strings.Contains(body, "not-on") || len(conv.Apps) != 0 {
		t.Fatalf("an object cannot obtain a chat-bound session with the app off: %d %s %v", code, body, conv.Apps)
	}
	if code, body := openObject(""); code != http.StatusOK || len(conv.Apps) != 0 {
		t.Fatalf("an object can open without the chat: %d %s %v", code, body, conv.Apps)
	}
	code, body := open("pane")
	var got struct{ Session, Path string }
	_ = json.Unmarshal([]byte(body), &got)
	if code != http.StatusOK || got.Session == "" || len(conv.Apps) != 1 || conv.Apps[0] != "acme.demo" {
		t.Fatalf("the pane's window: %d %s, apps %v", code, body, conv.Apps)
	}
	if code, _ := openObject("tab-1"); code != http.StatusOK || len(conv.Apps) != 1 {
		t.Fatalf("an object of an app that is already on can use the chat: %d %v", code, conv.Apps)
	}
}

// The live hook tells of an open window once, again when its block changed, and when it was closed.
func TestLiveWindowNotice(t *testing.T) {
	reg := &apps.Registry{Root: filepath.Join(t.TempDir(), "apps")}
	installLiveApp(t, reg, "acme.cash", "Кэшбэк", `{}`)
	l := &liveApps{reg: reg}
	block := func(text string) []apps.WindowBriefOf {
		return []apps.WindowBriefOf{{App: "acme.cash", Name: "Кэшбэк", Text: text}}
	}
	if first := l.windowNotice("c1", block("## Open window: Кэшбэк (acme.cash)\nstep 1"), false); !strings.Contains(first, "# Open app windows") || !strings.Contains(first, "step 1") {
		t.Fatalf("first: %q", first)
	}
	// a service turn is told what changed but spends nothing.
	if service := l.windowNotice("c1", block("## Open window: Кэшбэк (acme.cash)\nstep 1b"), true); !strings.Contains(service, "step 1b") {
		t.Fatalf("service turn: %q", service)
	}
	if again := l.windowNotice("c1", block("## Open window: Кэшбэк (acme.cash)\nstep 1"), false); again != "" {
		t.Fatalf("told once: %q", again)
	}
	if other := l.windowNotice("c2", block("## Open window: Кэшбэк (acme.cash)\nstep 1"), false); other == "" {
		t.Fatal("another chat is told of its own window")
	}
	if changed := l.windowNotice("c1", block("## Open window: Кэшбэк (acme.cash)\nstep 2"), false); !strings.Contains(changed, "step 2") {
		t.Fatalf("changed: %q", changed)
	}
	if closed := l.windowNotice("c1", nil, false); !strings.Contains(closed, "# Closed app windows") || !strings.Contains(closed, "Кэшбэк (acme.cash)") {
		t.Fatalf("closed: %q", closed)
	}
	if quiet := l.windowNotice("c1", nil, false); quiet != "" {
		t.Fatalf("a closed window is told once: %q", quiet)
	}
}
