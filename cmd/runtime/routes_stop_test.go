package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/machines"
)

// Stopping a process from the load panel: only the platform's own page may ask, and only for a process it lists.
func TestStopRouteRefusals(t *testing.T) {
	data := t.TempDir()
	if err := os.WriteFile(data+"/cli-token", []byte("token"), 0o600); err != nil {
		t.Fatal(err)
	}
	sessionOK := func(r *http.Request) bool {
		c, err := r.Cookie("session-token")
		return err == nil && c.Value == "good"
	}
	tokenOK := cliTokenFirst(data, []string{"x-cli-token"})
	route := stopRoute(deps{SessionOK: sessionOK, APIRefusal: func(r *http.Request) (int, any, http.Header, bool) {
		return http.StatusUnauthorized, errorBody("Unauthorized"), nil, !sessionOK(r) && !tokenOK(r)
	}}, &machines.Stopper{Listed: func() ([]machines.LoadProcess, error) { return nil, nil }, UID: os.Getuid(),
		RuntimePIDs: func() []int { return []int{os.Getpid()} }})
	const listed, person = `{"pid":4194301,"starttime":"1"}`, "session-token=good"
	for name, c := range map[string]struct {
		cookie, token, kind, site, body string
		status                          int
		answer                          string
	}{
		"nobody":           {kind: "application/json", body: listed, status: 401, answer: "Unauthorized"},
		"a token alone":    {token: "token", kind: "application/json", body: listed, status: 403, answer: "unauthorized"},
		"a sibling domain": {cookie: person, kind: "application/json", site: "same-site", body: listed, status: 403, answer: "cross-site"},
		"another site":     {cookie: person, kind: "application/json", site: "cross-site", body: listed, status: 403, answer: "cross-site"},
		"not JSON":         {cookie: person, kind: "text/plain", body: listed, status: 400, answer: "bad-request"},
		"broken JSON":      {cookie: person, kind: "application/json", body: "{bad", status: 400},
		"no process":       {cookie: person, kind: "application/json", body: "[]", status: 400, answer: "bad-request"},
		"init":             {cookie: person, kind: "application/json", body: `{"pid":1,"starttime":"1"}`, status: 400, answer: "bad-request"},
		"not listed":       {cookie: person, kind: "Application/JSON; charset=utf-8", site: "none", body: listed, status: 404, answer: "gone"},
		"too long":         {cookie: person, kind: "application/json", body: strings.Repeat("x", 1<<20+1), status: 413},
	} {
		r := httptest.NewRequest("POST", platformAPI+"/machine/stop", strings.NewReader(c.body))
		r.Header.Set("Content-Type", c.kind)
		for k, v := range map[string]string{"Cookie": c.cookie, "X-Cli-Token": c.token, "Sec-Fetch-Site": c.site} {
			if v != "" {
				r.Header.Set(k, v)
			}
		}
		if !route.Match(r) {
			t.Fatalf("%s: the route does not take it", name)
		}
		status, v, _ := route.Compute(r)
		if status != c.status {
			t.Errorf("%s: status %d, want %d", name, status, c.status)
		}
		if c.answer != "" && string(gate.Encode(v)) != `{"error":"`+c.answer+`"}` {
			t.Errorf("%s: %s, want %s", name, gate.Encode(v), c.answer)
		}
	}
}
