package webstatic

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDeviceFrameIsStaticAndIsolated(t *testing.T) {
	w := httptest.NewRecorder()
	ServeDeviceFrame(w, httptest.NewRequest(http.MethodGet, DeviceFramePath+"?target=not-interpolated", nil))
	h := w.Result().Header
	if h.Get("Referrer-Policy") != "no-referrer" || h.Get("Cache-Control") != "no-store" || h.Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Fatal("missing device frame privacy headers")
	}
	policy := h.Get("Content-Security-Policy")
	sum := sha256.Sum256([]byte(deviceFrameScript))
	for _, part := range []string{
		"default-src 'none'", "script-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'",
		"frame-src https: http:", "frame-ancestors 'self'", "sandbox allow-forms allow-scripts",
	} {
		if !strings.Contains(policy, part) {
			t.Fatalf("missing device frame policy %q", part)
		}
	}
	body := w.Body.String()
	if strings.Contains(policy+body, "allow-same-origin") || strings.Contains(body, "not-interpolated") || !strings.Contains(body, "location.hash") {
		t.Fatal("device frame is not isolated from the app or is not static")
	}
}
