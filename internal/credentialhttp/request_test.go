package credentialhttp

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCredentialDestination(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			t.Error("unexpected redirect")
		}
		http.Redirect(w, r, "/other", http.StatusFound)
	}))
	defer server.Close()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := server.Client()
	wrong := *req.URL
	wrong.Host = "example.invalid"
	if _, err := Do(c, req, &wrong); err == nil {
		t.Fatal("other host")
	}
	res, err := Do(c, req, req.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusFound || c.CheckRedirect != nil {
		t.Fatal("redirect policy")
	}
}
