package mcpconn

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestToolDispatchOnlyRetriesSetup(t *testing.T) {
	for _, mode := range []string{"setup-refused", "answer-lost", "redirect"} {
		t.Run(mode, func(t *testing.T) {
			var setups, calls, redirected atomic.Int32
			var ready atomic.Bool
			fake := &fakeMCP{t: t}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/elsewhere" {
					redirected.Add(1)
					w.WriteHeader(http.StatusNoContent)
					return
				}
				raw, err := io.ReadAll(r.Body)
				var msg rpcMsg
				if err != nil || json.Unmarshal(raw, &msg) != nil {
					t.Error("bad test MCP request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if ready.Load() {
					switch msg.Method {
					case "initialize":
						if setups.Add(1) == 1 && mode == "setup-refused" {
							w.WriteHeader(http.StatusServiceUnavailable)
							return
						}
					case "tools/call":
						calls.Add(1)
						switch mode {
						case "answer-lost":
							w.WriteHeader(http.StatusBadGateway)
						case "redirect":
							http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
						default:
							w.Header().Set("Content-Type", "application/json")
							_ = json.NewEncoder(w).Encode(rpcMsg{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"content":[]}`)})
						}
						return
					}
				}
				r.Body = io.NopCloser(bytes.NewReader(raw))
				fake.ServeHTTP(w, r)
			}))
			defer server.Close()
			s, _ := newService(t)
			c, _, err := s.Add(ctx(t), AddInput{URL: server.URL + "/mcp"})
			if err != nil {
				t.Fatal(err)
			}
			ready.Store(true)
			_, err = s.CallTool(ctx(t), c.ID, "write", nil)
			wantSetups := int32(1)
			if mode == "setup-refused" {
				wantSetups = 2
				if err != nil {
					t.Fatal(err)
				}
			} else if !errors.Is(err, ErrOutcomeUnknown) {
				t.Fatalf("expected an unknown outcome, got %v", err)
			}
			if setups.Load() != wantSetups || calls.Load() != 1 || redirected.Load() != 0 {
				t.Fatalf("setup attempts = %d, operations = %d, redirected = %d", setups.Load(), calls.Load(), redirected.Load())
			}
		})
	}
}

func TestAPIMutationDoesNotFollowRedirect(t *testing.T) {
	var first, redirected atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/write" {
			first.Add(1)
			http.Redirect(w, r, "/api/elsewhere", http.StatusTemporaryRedirect)
			return
		}
		redirected.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	s, _ := newService(t)
	_, err := s.doAPI(ctx(t), Server{URL: server.URL + "/api"}, nil,
		APIRequest{Method: http.MethodPost, Path: "/write", Body: json.RawMessage(`{"x":1}`)})
	if !errors.Is(err, ErrOutcomeUnknown) || first.Load() != 1 || redirected.Load() != 0 {
		t.Fatalf("got error = %v, first = %d, redirected = %d", err, first.Load(), redirected.Load())
	}
}
