package webstatic

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDesktopProtocolBeforeServingBundle(t *testing.T) {
	html := []byte(`<meta name="harnessly-shell-protocols" content="2, 3" /><script type="module" src="/assets/app.js"></script>`)
	for _, test := range []struct {
		protocol string
		status   int
	}{
		{protocol: "", status: http.StatusOK},
		{protocol: "2", status: http.StatusOK},
		{protocol: "3", status: http.StatusOK},
		{protocol: "1", status: http.StatusUpgradeRequired},
		{protocol: "2,3", status: http.StatusUpgradeRequired},
	} {
		t.Run(test.protocol, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Header.Set("X-Harnessly-Shell-Protocol", test.protocol)
			w := httptest.NewRecorder()
			if AllowDesktopDocument(w, r, html) {
				_, _ = w.Write(html)
			}
			if w.Code != test.status || w.Header().Get("Vary") != "X-Harnessly-Shell-Protocol" {
				t.Fatalf("status %d, headers %v", w.Code, w.Header())
			}
			hasBundle := strings.Contains(w.Body.String(), "app.js")
			if hasBundle != (test.status == http.StatusOK) {
				t.Fatalf("unexpected bootstrap document %q", w.Body.String())
			}
		})
	}
}
