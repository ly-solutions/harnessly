package mcpconn

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSetupRedirectOrigin(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("request reached another origin") }))
	defer other.Close()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/next", 302)
			return
		}
		http.Redirect(w, r, other.URL, 302)
	}))
	defer s.Close()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, s.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := sendSameOrigin(s.Client(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.Request.URL.Path != "/next" || res.StatusCode != 302 {
		t.Fatal(res.StatusCode)
	}
}
