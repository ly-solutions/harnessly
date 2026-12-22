package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCodexResetsRoute(t *testing.T) {
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked++
		_, _ = w.Write([]byte(`{"data":{"latest_reset":null,"scheduled_reset":null},"meta":{}}`))
	}))
	t.Cleanup(srv.Close)
	signed := true
	get := func(setting string) *httptest.ResponseRecorder {
		t.Helper()
		t.Setenv("RUNTIME_CODEX_RESETS_URL", setting)
		route := codexResetsRoute(deps{SessionOK: func(*http.Request) bool { return signed }}, newResetNews())
		r := httptest.NewRequest(http.MethodGet, "/agents/api/v2/codex-resets", nil)
		if !route.Match(r) {
			t.Fatal("the route does not match the page's base")
		}
		w := httptest.NewRecorder()
		route.Handler.ServeHTTP(w, r)
		return w
	}
	if w := get(srv.URL); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"on":true`) || !strings.Contains(w.Body.String(), `"checkedAt":`) || asked != 1 {
		t.Fatalf("on: %d %s", w.Code, w.Body)
	}
	for _, none := range []string{"off", "not an address"} {
		if w := get(none); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"on":false}` || asked != 1 {
			t.Fatalf("%s: %d %s", none, w.Code, w.Body)
		}
	}
	signed = false
	if w := get(srv.URL); w.Code != http.StatusUnauthorized || asked != 1 {
		t.Fatalf("no session: %d", w.Code)
	}
}
