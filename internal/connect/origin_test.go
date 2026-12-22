package connect

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestCLIWebSocketOrigin(t *testing.T) {
	s := &Server{Dir: t.TempDir()}
	for name, handler := range map[string]http.HandlerFunc{"exec": s.ServeExec, "fs": s.ServeFS} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(handler)
			defer server.Close()
			for _, tc := range []struct {
				name   string
				origin string
				want   int
			}{
				{"cli", "", http.StatusSwitchingProtocols},
				{"same-host", server.URL, http.StatusSwitchingProtocols},
				{"other-host", "https://example.org", http.StatusForbidden},
			} {
				t.Run(tc.name, func(t *testing.T) {
					header := http.Header{}
					if tc.origin != "" {
						header.Set("Origin", tc.origin)
					}
					ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
					defer cancel()
					ws, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"),
						&websocket.DialOptions{HTTPHeader: header})
					if ws != nil {
						defer ws.CloseNow()
					}
					if resp == nil {
						t.Fatalf("no handshake response: %v", err)
					}
					if resp.StatusCode != tc.want {
						t.Fatalf("got HTTP %d, want %d: %v", resp.StatusCode, tc.want, err)
					}
					if tc.want == http.StatusSwitchingProtocols && err != nil {
						t.Fatal(err)
					}
				})
			}
		})
	}
}
