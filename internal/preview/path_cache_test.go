package preview

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/preview/devtools"
)

func TestPathAssetRevalidation(t *testing.T) {
	p := New(Config{Store: devtools.NewStore()})
	for _, tc := range []struct {
		name, dest, mime             string
		status                       int
		watch, immutable, revalidate bool
	}{
		{"image", "", "image/png", 200, true, false, true},
		{"stylesheet", "style", "text/css", 200, true, false, true},
		{"image renewed without MIME", "image", "", 304, true, false, true},
		{"style renewed without MIME", "style", "", 304, true, false, true},
		{"missing image", "image", "text/plain", 404, true, false, true},
		{"immutable image", "image", "image/png", 200, true, true, false},
		{"unwatched image", "image", "image/png", 200, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &Claim{PathPrefix: "/__pv/1-0123456789abcdef0123456789abcdef", WatchStatic: tc.watch}
			c.Target.Kind = "port"
			c.Target.Port = 3000
			c.SlotOrigin = "https://h.example" + c.PathPrefix
			r := httptest.NewRequest("GET", "/asset", nil)
			if tc.dest != "" {
				r.Header.Set("Sec-Fetch-Dest", tc.dest)
			}
			h := Headers{}
			if tc.mime != "" {
				h.Set("content-type", tc.mime)
			}
			cc := "public, max-age=3600"
			if tc.immutable {
				cc += ", immutable"
			}
			h.Set("cache-control", cc)
			h.Set("last-modified", "Tue, 14 Nov 2023 22:13:20 GMT")
			h.Set("etag", `"v1"`)
			w := httptest.NewRecorder()
			p.deliver(&trackedWriter{ResponseWriter: w}, r, c, &route{kind: "port", port: 3000}, answer{status: tc.status, headers: h, body: http.NoBody}, delivery{log: &requestLog{}})
			got := w.Header().Get("Cache-Control")
			if w.Code != tc.status || strings.Contains(got, "no-cache") != tc.revalidate || strings.Contains(got, "max-age=3600") == tc.revalidate || (w.Header().Get("Last-Modified") == "") != tc.revalidate || w.Header().Get("ETag") != `"v1"` {
				t.Fatalf("status %d headers %v", w.Code, w.Header())
			}
		})
	}
}
