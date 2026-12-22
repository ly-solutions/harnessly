package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/limits"
)

const codexWeekAnswer = `{"plan_type":"pro","rate_limit":{"primary_window":{"used_percent":3,"limit_window_seconds":604800,"reset_after_seconds":100}}}`

// The askers of a runtime that is signed in to Codex twice: its own account and one more.
func fakeAskers(t *testing.T) (cache *limits.Cache, more *limits.ProfileCache) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(codexWeekAnswer))
	}))
	t.Cleanup(srv.Close)
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte(`{"tokens":{"access_token":"main"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cache = &limits.Cache{File: filepath.Join(t.TempDir(), "rate-limits.json")}
	more = &limits.ProfileCache{File: filepath.Join(t.TempDir(), "provider-limits.json")}
	limitsAskers.own.Store(&limits.Pollers{Cache: cache, CodexHome: home, URL: srv.URL})
	limitsAskers.other.Store(&limits.Profiles{Cache: more, Client: srv.Client(),
		URL: func(string, limits.Vendor) string { return srv.URL },
		Accounts: func() []limits.Account {
			return []limits.Account{{Profile: "cx-aaaaaaaaaa", Credential: func(context.Context) (limits.Credential, error) {
				return limits.Credential{Token: "second", Login: true}, nil
			}}}
		}})
	t.Cleanup(func() {
		limitsAskers.own.Store(nil)
		limitsAskers.other.Store(nil)
	})
	return cache, more
}

func TestLimitsRefreshRoute(t *testing.T) {
	cache, more := fakeAskers(t)
	signed := true
	route := limitsRefreshRoute(deps{SessionOK: func(*http.Request) bool { return signed }})
	call := func(method, site, body string) (int, map[string]limits.Asked) {
		t.Helper()
		r := httptest.NewRequest(method, platformAPI+"/limits/refresh", strings.NewReader(body))
		r.Header.Set("Sec-Fetch-Site", site)
		if !route.Match(r) {
			t.Fatal("the route does not match its path")
		}
		w := httptest.NewRecorder()
		route.Handler.ServeHTTP(w, r)
		var out struct {
			Accounts []limits.Asked `json:"accounts"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		by := map[string]limits.Asked{}
		for _, a := range out.Accounts {
			by[a.Key] = a
		}
		return w.Code, by
	}
	if code, _ := call(http.MethodGet, "same-origin", ""); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", code)
	}
	if code, _ := call(http.MethodPost, "cross-site", "{}"); code != http.StatusForbidden {
		t.Fatalf("another site: %d", code)
	}
	signed = false
	if code, _ := call(http.MethodPost, "same-origin", "{}"); code != http.StatusUnauthorized {
		t.Fatalf("no session: %d", code)
	}
	signed = true
	if code, _ := call(http.MethodPost, "same-origin", "{"); code != http.StatusBadRequest {
		t.Fatalf("not JSON: %d", code)
	}
	// One account alone, then all of them: the first is left at its pace.
	code, got := call(http.MethodPost, "same-origin", `{"accounts":["cx-aaaaaaaaaa"]}`)
	if code != http.StatusOK || len(got) != 1 || got["cx-aaaaaaaaaa"].State != limits.AskedRead || cache.Read()["codex"] != nil {
		t.Fatalf("one: %d %v", code, got)
	}
	_, got = call(http.MethodPost, "same-origin", "")
	if len(got) != 4 || got["codex"].State != limits.AskedRead || got["cx-aaaaaaaaaa"].State != limits.AskedWait ||
		got["claude"].State != limits.AskedNone || got["antigravity"].State != limits.AskedNone {
		t.Fatalf("all: %v", got)
	}
	if cache.Read()["codex"]["seven_day"] == nil || more.Read()["cx-aaaaaaaaaa"]["seven_day"] == nil {
		t.Fatal("the answers were not kept")
	}
}

// After a sign-in the numbers of the last account go and the new one is asked at once, on its own.
func TestLimitsFollowASignIn(t *testing.T) {
	cache, more := fakeAskers(t)
	_, _ = cache.Write("codex", limits.Data{"ts": 1.0, "five_hour": limits.Data{"used_percentage": 98.0, "resets_at": 5.0}, "seven_day": nil})
	limitsAskers.signedIn("codex")
	limitsAskers.accountSignedIn("cx-aaaaaaaaaa")
	deadline := time.Now().Add(5 * time.Second)
	for cache.Read()["codex"]["seven_day"] == nil || more.Read()["cx-aaaaaaaaaa"]["seven_day"] == nil {
		if time.Now().After(deadline) {
			t.Fatalf("not asked: %v %v", cache.Read(), more.Read())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if cache.Read()["codex"]["five_hour"] != nil {
		t.Fatalf("the last account's window stayed: %v", cache.Read()["codex"])
	}
}
