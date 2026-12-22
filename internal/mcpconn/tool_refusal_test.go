package mcpconn

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// refusingOAuth is an OAuth MCP server whose tools/call answers with the status refuse gives (0: the call goes through).
func refusingOAuth(t *testing.T, as *fakeAS, refuse func(r *http.Request, tool string) int) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	as.base = ts.URL
	as.resource = ts.URL + "/mcp"
	as.mount(mux)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"resource": ts.URL + "/mcp", "authorization_servers": []string{as.issuer()},
			"scopes_supported": []string{"read", "write"}})
	})
	fake := &fakeMCP{t: t, allow: as.valid, challenge: `Bearer resource_metadata="` + ts.URL + `/.well-known/oauth-protected-resource/mcp"`}
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var msg struct {
			Method string `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		_ = json.Unmarshal(raw, &msg)
		if msg.Method == "tools/call" {
			if status := refuse(r, msg.Params.Name); status != 0 {
				w.WriteHeader(status)
				return
			}
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		fake.ServeHTTP(w, r)
	})
	return ts
}

func TestForbiddenToolKeepsTheConnection(t *testing.T) {
	as := newAS(t)
	var calls atomic.Int32
	ts := refusingOAuth(t, as, func(_ *http.Request, tool string) int {
		if tool == "write" {
			calls.Add(1)
			return http.StatusForbidden
		}
		return 0
	})
	s, _ := newService(t)
	srv := signIn(t, s, as, ts)
	h := &Hub{S: s}
	out, _ := json.Marshal(h.tool(ctx(t), "call", json.RawMessage(`{"connection":"`+srv.Slug+`","tool":"write"}`)))
	if !strings.Contains(string(out), "HTTP 403") || strings.Contains(string(out), "sign in again") {
		t.Errorf("the refusal reads %s", out)
	}
	if got, _ := s.Get(srv.ID); got.State != StateOK || len(s.Enabled()) != 1 {
		t.Errorf("after one 403: state %s, enabled %d", got.State, len(s.Enabled()))
	}
	if calls.Load() != 1 || as.refreshes.Load() != 0 {
		t.Errorf("%d calls, %d refreshes", calls.Load(), as.refreshes.Load())
	}
	if _, err := s.CallTool(ctx(t), srv.ID, "read", nil); err != nil {
		t.Errorf("another tool: %v", err)
	}
}

func TestUnauthorizedToolRenewsTheToken(t *testing.T) {
	as := newAS(t)
	var always atomic.Bool
	ts := refusingOAuth(t, as, func(r *http.Request, _ string) int {
		if always.Load() || r.Header.Get("Authorization") == "Bearer at-1" {
			return http.StatusUnauthorized
		}
		return 0
	})
	s, _ := newService(t)
	srv := signIn(t, s, as, ts)
	out, err := s.CallTool(ctx(t), srv.ID, "write", nil)
	if err != nil || !strings.Contains(string(out), "at-2") {
		t.Fatalf("call after a 401: %s %v", out, err)
	}
	if got, _ := s.Get(srv.ID); got.State != StateOK {
		t.Fatalf("state %s", got.State)
	}
	// A fresh token refused too: the person signs in again.
	always.Store(true)
	if _, err := s.CallTool(ctx(t), srv.ID, "write", nil); err == nil {
		t.Fatal("a refused call went through")
	}
	if got, _ := s.Get(srv.ID); got.State != StateSignIn {
		t.Fatalf("state after the second 401: %s", got.State)
	}
}
