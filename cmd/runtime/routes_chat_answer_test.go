package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents/claude"
	"github.com/ly-solutions/harnessly/internal/convo"
	"github.com/ly-solutions/harnessly/internal/delegation"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// `harnessly chat answer` acts for the chat the connection comes from: a session or a parent named in the body changes
// nothing, and a caller nobody can tell answers nothing.
func TestChatAnswerRoute(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cli-token"), []byte("tok"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := deps{DataDir: dir, CLI: &gate.CLIToken{DataDir: dir, Headers: []string{"x-cli-token"}}}
	caller := "tab-lead"
	var by, got string
	route := chatAnswerRoute(d, gateAnswers{
		caller: func(*http.Request) (string, string) { return caller, "outside" },
		open: func(_ context.Context, c, id string) (string, error) {
			by, got = c, "open "+id
			return "It asks", nil
		},
		answer: func(_ context.Context, c, id string, a delegation.GateAnswer) (string, error) {
			by, got = c, string(a.Decision)+" "+id+" "+a.Gate+" "+a.Reason+strings.Join(a.Pick, "/")
			if a.Gate == "p:old#1" {
				return "", &delegation.Refusal{Code: "stale-gate", Msg: "that gate has changed"}
			}
			return "done", nil
		},
	})
	call := func(token, body string) (int, string) {
		by, got = "", ""
		req := httptest.NewRequest(http.MethodPost, "/api/cli/chat/answer", bytes.NewBufferString(body))
		req.Header.Set("x-cli-token", token)
		w := httptest.NewRecorder()
		route.Handler.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	for _, c := range []struct {
		body string
		code int
		got  string
	}{
		{`{"id":"tab-kid"}`, 200, "open tab-kid"},
		{`{"id":"tab-kid","gate":"p:1#a","decision":"allow","session":"hs-other"}`, 200, "allow tab-kid p:1#a "},
		{`{"id":"tab-kid","gate":"p:1#a","decision":"deny","reason":"no"}`, 200, "deny tab-kid p:1#a no"},
		{`{"id":"tab-kid","gate":"q:1#a","decision":"pick","pick":["1","2"]}`, 200, "pick tab-kid q:1#a 1/2"},
		{`{"id":"tab-kid","gate":"p:old#1","decision":"allow"}`, 409, "allow tab-kid p:old#1 "},
		{`{"id":"tab-kid","gate":"p:1#a"}`, 400, ""},
		{`{"id":"tab-kid","gate":"p:1#a","decision":"always"}`, 400, ""},
		{`{"gate":"p:1#a","decision":"allow"}`, 400, ""},
	} {
		if code, body := call("tok", c.body); code != c.code || got != c.got || c.got != "" && by != "tab-lead" {
			t.Errorf("%s: %d %s, got %q by %q", c.body, code, body, got, by)
		}
	}
	if code, _ := call("bad", `{"id":"tab-kid"}`); code != http.StatusForbidden || got != "" {
		t.Errorf("without the token: %d %q", code, got)
	}
	caller = ""
	if code, body := call("tok", `{"id":"tab-kid","gate":"p:1#a","decision":"allow"}`); code != http.StatusForbidden || got != "" || !strings.Contains(body, "outside") {
		t.Errorf("an unknown caller: %d %s", code, body)
	}
}

// The reminder of an unanswered gate counts on the wait Claude's hook is really given.
func TestClaudePermissionWaitIsTheHooks(t *testing.T) {
	if want := claude.PermissionHookTimeout * time.Second; convo.ClaudePermissionWait != want {
		t.Fatalf("%s, the hook waits %s", convo.ClaudePermissionWait, want)
	}
}

func TestWhoAnswersIsASettingOfThePerson(t *testing.T) {
	if v := runtimeSettingValues(wire.RuntimeSettings{})["runtime.delegation.answers"]; v != "person" {
		t.Fatalf("the default is %q", v)
	}
	set := wire.RuntimeSettings{Delegation: &wire.DelegationSettings{MaxChildren: 3, Answers: wire.AnswersParent}}
	if v := runtimeSettingValues(set)["runtime.delegation.answers"]; v != "parent" {
		t.Fatalf("set to parent it reads %q", v)
	}
	d := deps{DataDir: t.TempDir()}
	for _, it := range settingsItems(d) {
		if it.Key != "runtime.delegation.answers" {
			continue
		}
		if err := it.Set("parent"); err != nil {
			t.Fatal(err)
		}
		if v, _ := it.Get(); v != "parent" {
			t.Fatalf("after the change: %q", v)
		}
		return
	}
	t.Fatal("the setting is not in the catalog")
}
