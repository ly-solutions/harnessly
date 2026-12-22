package mcpconn

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// An API whose address holds the key (a Telegram bot's): no refusal and no transport error names it.
func TestAPIErrorsNeverNameTheKeyOfTheAddress(t *testing.T) {
	const key = "bot1+key/with=signs"
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/lost"):
			panic(http.ErrAbortHandler)
		case strings.HasSuffix(r.URL.Path, "/refused"):
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, `{"message":"no method at /%s or /%s"}`, key, url.QueryEscape(key))
		default:
			_ = json.NewEncoder(w).Encode(map[string]string{"text": r.URL.Query().Get("text"), "next": "/?key=" + url.QueryEscape(key)})
		}
	}))
	defer api.Close()
	withEntry(t, CatalogEntry{ID: "key-in-url", Name: "Key In URL", Kind: KindChat, Transport: API, Auth: AuthEnv,
		URL: api.URL + "/{KEY}", Env: []EnvField{{Name: "KEY", Label: "Ключ", Secret: true}}, Blurb: "x", BlurbRu: "икс"})
	s, _ := newService(t)
	s.http.Client = api.Client()
	srv, _, err := s.Add(ctx(t), AddInput{CatalogID: "key-in-url", Env: map[string]string{"KEY": key}})
	if err != nil {
		t.Fatal(err)
	}
	h := &Hub{S: s}
	ask := func(path string) string {
		args, _ := json.Marshal(map[string]string{"connection": srv.Slug, "path": path})
		out, _ := json.Marshal(h.tool(ctx(t), "api_request", args))
		return string(out)
	}
	leaks := func(where, text string) {
		t.Helper()
		for _, form := range keyForms(key) {
			if strings.Contains(text, form) {
				t.Errorf("%s names the key: %s", where, text)
			}
		}
	}
	// What the query says is the request's own text.
	for _, text := range []string{"see https://example.com", "wait..."} {
		if got := ask("/send?text=" + text); !strings.Contains(got, "HTTP 200") || !strings.Contains(got, text) {
			t.Errorf("a query with %q: %s", text, got)
		} else {
			leaks("an answer", got)
		}
	}
	for _, path := range []string{"https://evil.example/x", "/../x", "/a/%2e%2e/%2e%2e/x", "/refused", "/lost"} {
		leaks(path, ask(path))
		_, err := s.CallAPI(ctx(t), srv.ID, APIRequest{Path: path})
		if err != nil {
			leaks(path, err.Error())
		} else if path != "/refused" {
			t.Errorf("%s was answered", path)
		}
	}
}
