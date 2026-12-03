package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/connections"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestConnectionRoutesWriteAndLocalTools(t *testing.T) {
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/user":
			_, _ = w.Write([]byte(`{"id":1,"login":"ada","name":"Ada Lovelace"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/org/repo/issues":
			_, _ = w.Write([]byte(`{"id":10,"number":12,"title":"New bug","body":"Details","state":"open","html_url":"https://github.com/org/repo/issues/12","repository_url":"https://api.github.com/repos/org/repo"}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/org/repo/issues/12":
			_, _ = w.Write([]byte(`{"id":10,"number":12,"title":"Fixed bug","body":"Details","state":"closed","html_url":"https://github.com/org/repo/issues/12","repository_url":"https://api.github.com/repos/org/repo"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/repos/org/repo/issues/12/comments":
			_, _ = w.Write([]byte(`{"id":99,"body":"On it","created_at":"2026-12-03T10:00:00Z","user":{"login":"ada","name":"Ada Lovelace"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghSrv.Close()

	data := t.TempDir()
	if err := os.WriteFile(filepath.Join(data, "cli-token"), []byte("tok"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := deps{DataDir: data, Home: t.TempDir(), CLI: &gate.CLIToken{DataDir: data, Headers: []string{"x-cli-token"}}, SessionOK: func(*http.Request) bool { return true }}
	sf := safeFor(d)
	t.Cleanup(sf.files.Close)
	cs := connectionsFor(d)

	ctx := context.Background()
	conn, err := cs.Connect(ctx, connections.ConnectInput{
		Detection: connections.Detection{
			Kind:         connections.GitHub,
			BaseURL:      "https://github.com",
			APIURL:       ghSrv.URL,
			Deployment:   connections.Cloud,
			Methods:      []connections.Method{{ID: "pat", Fields: []connections.Field{{ID: connections.FieldToken, Secret: true}}}},
			Capabilities: []connections.Capability{connections.Issues, connections.Code},
		},
		Method: "pat",
		Cred:   connections.Credentials{connections.FieldToken: "ghp_test"},
		Name:   "github.com",
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}

	routes := connectionRoutesOf(d, cs)
	call := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("x-cli-token", "tok")
		w := httptest.NewRecorder()
		for _, rt := range routes {
			if rt.Match(req) {
				rt.Handler.ServeHTTP(w, req)
				var out map[string]any
				_ = json.Unmarshal(w.Body.Bytes(), &out)
				return w.Code, out
			}
		}
		t.Fatalf("no route for %s %s", method, path)
		return 0, nil
	}

	// CLI can create, update, and comment on issues.
	code, out := call(http.MethodPost, "/api/cli/connections/"+conn.ID+"/issues", `{"project":"org/repo","title":"New bug","description":"Details"}`)
	if code != 200 || out["issue"].(map[string]any)["key"] != "org/repo#12" {
		t.Fatalf("cli create issue: %d %+v", code, out)
	}
	code, out = call(http.MethodPatch, "/api/cli/connections/"+conn.ID+"/issue?key=org/repo%2312", `{"title":"Fixed bug","status":"closed"}`)
	if code != 200 || out["issue"].(map[string]any)["title"] != "Fixed bug" {
		t.Fatalf("cli update issue: %d %+v", code, out)
	}
	code, out = call(http.MethodPost, "/api/cli/connections/"+conn.ID+"/issue/comments?key=org/repo%2312", `{"text":"On it"}`)
	if code != 200 || out["comment"].(map[string]any)["text"] != "On it" {
		t.Fatalf("cli comment issue: %d %+v", code, out)
	}
	// CLI still cannot manage connections themselves.
	if code, _ := call(http.MethodPost, "/api/cli/connections", `{}`); code != 405 {
		t.Fatalf("cli post /connections: want 405, got %d", code)
	}
	if code, _ := call(http.MethodDelete, "/api/cli/connections/"+conn.ID, ""); code != 405 {
		t.Fatalf("cli delete /connections/<id>: want 405, got %d", code)
	}

	// Cross-machine localTools publishes both read and write tools with accurate readOnlyHint annotations.
	b := hubproto.Binding{Connection: "conn_gh", Kind: "mcp", OnOrigin: true,
		Config: map[string]string{hubproto.ConfigLocal: hubproto.LocalConn, hubproto.ConfigOriginID: conn.ID}}
	tools, err := localTools(ctx, d, b)
	if err != nil {
		t.Fatalf("localTools: %v", err)
	}
	if !hasTool(tools, "search_issues") || !hasTool(tools, "create_issue") || !hasTool(tools, "update_issue") || !hasTool(tools, "comment_issue") {
		t.Fatalf("expected read + write tools, got %+v", tools)
	}
	for _, tl := range tools {
		var ann struct {
			ReadOnlyHint bool `json:"readOnlyHint"`
		}
		_ = json.Unmarshal(tl.Annotations, &ann)
		if tl.Name == "create_issue" && ann.ReadOnlyHint {
			t.Fatalf("create_issue must not have readOnlyHint:true")
		}
		if tl.Name == "search_issues" && !ann.ReadOnlyHint {
			t.Fatalf("search_issues must have readOnlyHint:true")
		}
	}
	res, err := callLocal(ctx, d, b, "create_issue", json.RawMessage(`{"project":"org/repo","title":"New bug"}`))
	if err != nil || !strings.Contains(string(res), "org/repo#12") {
		t.Fatalf("callLocal create_issue: %s %v", res, err)
	}
}
