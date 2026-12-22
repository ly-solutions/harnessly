package hlcli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// What follows the person is told in the terminal: the state, what waits, what is held; --json passes the answer whole.
func TestSyncIsToldInTheTerminal(t *testing.T) {
	answers := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(answers[r.URL.Path]))
	}))
	defer srv.Close()
	const conn = `{"id":"c1","kind":"jira","name":"Acme Jira","baseUrl":"https://jira.example.com","state":"ok","capabilities":["issues"]}`
	const report = `{"at":"2026-01-02T03:04:05Z","projects":1,"pulled":["git:example.com/acme/app n.md"],"pushed":[],"deleted":[],"conflicts":[{"project":"git:example.com/acme/app","name":"n.md","copy":"n.conflict-1.md","machine":"m"}],"errors":["pull: it failed"]}`
	for _, x := range []struct {
		what, path, answer string
		has, hasNot        []string
	}{
		{"connections", "/api/cli/connections", `{"connections":[` + conn + `],"kinds":["jira"],"sync":{"on":true,"state":"ok","message":"On.","at":1767000000000,"here":[{"id":"c2","name":"Wiki","reason":"clash","message":"Remove one."}],"waiting":[]}}`,
			[]string{"c1\tjira", "connections on your machines: On. (last sync 20", "! stays here: Wiki (clash). Remove one."}, nil},
		{"connections", "/api/cli/connections", `{"connections":[],"kinds":[],"sync":{"on":true,"state":"refused","message":"The hub does not keep this list.","here":[],"waiting":[]}}`,
			[]string{"connections on your machines: The hub does not keep this list.\n"}, []string{"nothing is connected", "last sync"}},
		{"connections", "/api/cli/connections", `{"connections":[],"kinds":[],"sync":{"on":true,"state":"ok","message":"On.","here":[],"waiting":[]}}`,
			[]string{"nothing is connected", "connections on your machines: On."}, nil},
		{"connections", "/api/cli/connections", `{"connections":[],"kinds":[]}`, []string{"nothing is connected"}, []string{"on your machines"}},
		{"memory", "/api/cli/memory", `{"enabled":true,"last":null,"state":{"on":true,"state":"starting","message":"Waiting for the hub.","here":[],"waiting":[]}}`,
			[]string{"memory on your machines: Waiting for the hub.\n"}, []string{"nothing synced yet"}},
		{"memory", "/api/cli/memory", `{"enabled":true,"last":` + report + `,"waiting":[{"id":"git:example.com/acme/lib","notes":2}],"state":{"on":true,"state":"ok","message":"On.","at":1767000000000,` +
			`"here":[{"id":"x","name":"example.com/acme/app n.md","reason":"conflict","message":"Merge n.conflict-1.md."}],"waiting":[{"id":"git:example.com/acme/lib","name":"example.com/acme/lib","reason":"no-folder","message":"Notes in the hub: 2."}]}}`,
			[]string{"waits: example.com/acme/lib (no-folder). Notes in the hub: 2.", "stays here: example.com/acme/app n.md (conflict). Merge n.conflict-1.md.", "1 projects, 1 pulled", "! pull: it failed"}, []string{"! conflict"}},
		{"memory", "/api/cli/memory", `{"enabled":true,"last":null}`, []string{"nothing synced yet"}, nil},
		{"memory", "/api/cli/memory", `{"enabled":true,"last":` + report + `}`, []string{"! conflict git:example.com/acme/app n.md"}, nil},
	} {
		answers[x.path] = x.answer
		r := runConn(t, srv.URL, x.what)
		if r.code != 0 {
			t.Fatalf("%s: %d %q", x.answer, r.code, r.errs)
		}
		for _, s := range x.has {
			if !strings.Contains(r.out, s) {
				t.Errorf("%s\nhas no %q:\n%s", x.answer, s, r.out)
			}
		}
		for _, s := range x.hasNot {
			if strings.Contains(r.out, s) {
				t.Errorf("%s\nhas %q:\n%s", x.answer, s, r.out)
			}
		}
		if r := runConn(t, srv.URL, x.what, "--json"); r.code != 0 || strings.Join(strings.Fields(r.out), "") != strings.Join(strings.Fields(x.answer), "") {
			t.Errorf("--json: %d %q", r.code, r.out)
		}
	}
}
