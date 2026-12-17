package design

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ly-solutions/harnessly/internal/gate"
)

func TestDesignResponseTypes(t *testing.T) {
	for _, tc := range []struct {
		mime   string
		status int
	}{
		{"text/html", http.StatusInternalServerError},
		{"image/png", http.StatusInternalServerError},
		{"text/plain", http.StatusBadRequest},
	} {
		w := httptest.NewRecorder()
		writeAnswer(w, Answer{Status: http.StatusBadRequest, Body: gate.Raw{ContentType: tc.mime, Body: []byte("plain")}})
		if w.Code != tc.status || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s returned %d", tc.mime, w.Code)
		}
	}
}
