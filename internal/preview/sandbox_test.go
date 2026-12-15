package preview

import (
	"net/http/httptest"
	"testing"
)

func TestSandboxFetchMarker(t *testing.T) {
	p := &Proxy{}
	for _, tc := range []struct {
		name, prefix, origin, mode, site, want string
		port                                   int
	}{
		{"board", "/__pv/1-key", "null", "cors", "cross-site", "1", 18470},
		{"direct", "", "null", "cors", "cross-site", "", 18470},
		{"foreign", "/__pv/1-key", "https://example.org", "cors", "cross-site", "", 18470},
		{"image", "/__pv/1-key", "null", "no-cors", "cross-site", "", 18470},
		{"missing metadata", "/__pv/1-key", "null", "cors", "", "", 18470},
		{"neighbour", "/__pv/1-key", "null", "cors", "cross-site", "", 18471},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &Claim{PathPrefix: tc.prefix}
			c.Target.Kind = "port"
			c.Target.Port = 18470
			r := httptest.NewRequest("GET", "/__lib/log", nil)
			r.Header.Set("Origin", tc.origin)
			r.Header.Set("Sec-Fetch-Site", tc.site)
			r.Header.Set("Sec-Fetch-Mode", tc.mode)
			r.Header.Set("Sec-Preview-Sandbox", "1")
			h := p.upstreamHeaders(r, c, &route{kind: "port", port: tc.port}, false, false)
			if got := h.Get("sec-preview-sandbox"); got != tc.want {
				t.Fatalf("marker = %q, want %q", got, tc.want)
			}
		})
	}
}
