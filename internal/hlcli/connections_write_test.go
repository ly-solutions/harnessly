package hlcli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIIssueAndPageWrites(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/cli/connections":
			_, _ = w.Write([]byte(`{"connections":[{"id":"gh1","kind":"github","name":"github.com","baseUrl":"https://github.com","state":"ok","primary":true,"capabilities":["issues","code"]},{"id":"w1","kind":"outline","name":"Wiki","baseUrl":"https://wiki.example.com","state":"ok","primary":true,"capabilities":["pages"]}],"kinds":["github","outline"]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/cli/connections/gh1/issues":
			if body["project"] != "org/repo" || body["title"] != "Bug" || body["description"] != "From file" {
				t.Errorf("unexpected create body: %+v", body)
			}
			_, _ = w.Write([]byte(`{"issue":{"key":"org/repo#5","title":"Bug","url":"https://github.com/org/repo/issues/5","status":{"name":"open"}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/cli/connections/resolve":
			_, _ = w.Write([]byte(`{"connection":{"id":"gh1"},"target":{"kind":"issue","key":"org/repo#5"}}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/api/cli/connections/gh1/issue":
			if r.URL.Query().Get("key") != "org/repo#5" || body["status"] != "closed" {
				t.Errorf("unexpected update: %s %+v", r.URL.RawQuery, body)
			}
			_, _ = w.Write([]byte(`{"issue":{"key":"org/repo#5","title":"Bug","url":"https://github.com/org/repo/issues/5","status":{"name":"closed"}}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/cli/connections/gh1/issue/comments":
			if r.URL.Query().Get("key") != "org/repo#5" || body["text"] != "Ship it" {
				t.Errorf("unexpected comment: %s %+v", r.URL.RawQuery, body)
			}
			_, _ = w.Write([]byte(`{"comment":{"id":"c1","text":"Ship it"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/cli/connections/w1/pages":
			if body["space"] != "ENG" || body["title"] != "Guide" {
				t.Errorf("unexpected page create: %+v", body)
			}
			_, _ = w.Write([]byte(`{"page":{"id":"p1","title":"Guide","url":"https://wiki.example.com/doc/guide","body":"Hello"}}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/api/cli/connections/w1/page":
			if r.URL.Query().Get("id") != "p1" || body["body"] != "Updated" {
				t.Errorf("unexpected page update: %s %+v", r.URL.RawQuery, body)
			}
			_, _ = w.Write([]byte(`{"page":{"id":"p1","title":"Guide","url":"https://wiki.example.com/doc/guide","body":"Updated"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	bodyFile := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(bodyFile, []byte("From file"), 0o600); err != nil {
		t.Fatal(err)
	}

	r := runConn(t, srv.URL, "issue", "create", "--project", "org/repo", "--title", "Bug", "--body-file", bodyFile, "--labels", "bug,urgent")
	if r.code != 0 || !strings.Contains(r.out, "org/repo#5") {
		t.Fatalf("issue create: code=%d out=%q err=%q", r.code, r.out, r.errs)
	}
	r = runConn(t, srv.URL, "issue", "update", "https://github.com/org/repo/issues/5", "--status", "closed")
	if r.code != 0 || !strings.Contains(r.out, "closed") {
		t.Fatalf("issue update by URL: code=%d out=%q err=%q", r.code, r.out, r.errs)
	}
	r = runConn(t, srv.URL, "issue", "comment", "org/repo#5", "Ship", "it")
	if r.code != 0 || !strings.Contains(r.out, "Ship it") {
		t.Fatalf("issue comment: code=%d out=%q err=%q", r.code, r.out, r.errs)
	}
	r = runConn(t, srv.URL, "page", "create", "--space", "ENG", "--title", "Guide", "--body", "Hello")
	if r.code != 0 || !strings.Contains(r.out, "Guide") {
		t.Fatalf("page create: code=%d out=%q err=%q", r.code, r.out, r.errs)
	}
	r = runConn(t, srv.URL, "page", "update", "p1", "--body", "Updated")
	if r.code != 0 || !strings.Contains(r.out, "Updated") {
		t.Fatalf("page update: code=%d out=%q err=%q", r.code, r.out, r.errs)
	}
}
