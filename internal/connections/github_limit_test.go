package connections

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A spent rate limit is no refused token: the connection does not ask for a new one, and the answer says when to retry.
func TestGitHubRateLimitIsNotADeniedToken(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		header map[string]string
		body   string
		want   error
		says   string
	}{
		"primary": {403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "1796000000", "X-OAuth-Scopes": "read:user"},
			`{"message":"API rate limit exceeded for user ID 1."}`, ErrRateLimited, "API rate limit exceeded for user ID 1. Retry at 2026-11-"},
		"primary 429":     {429, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "1796000000"}, `{}`, ErrRateLimited, "Retry at 2026-11-"},
		"secondary":       {403, map[string]string{"Retry-After": "60"}, `{"message":"Slow down"}`, ErrRateLimited, "Slow down. Retry after 60 s"},
		"secondary words": {403, nil, `{"message":"You have exceeded a secondary rate limit"}`, ErrRateLimited, "secondary rate limit"},
		"no right":        {403, map[string]string{"X-RateLimit-Remaining": "4999"}, `{"message":"Resource not accessible"}`, ErrDenied, "not accessible"},
		"bad token":       {401, map[string]string{"X-RateLimit-Remaining": "0"}, `{"message":"Bad credentials"}`, ErrDenied, "Bad credentials"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				for k, v := range c.header {
					w.Header().Set(k, v)
				}
				provJSON(w, c.status, c.body)
			}))
			defer srv.Close()
			gh := gitHubProvider{}.Open(Conn{Kind: GitHub, APIURL: srv.URL}, Credentials{FieldToken: "gh-token"}, NewHTTP(srv.Client().Transport)).(*ghClient)
			_, read := gh.Me(context.Background())
			for what, err := range map[string]error{"a read": read,
				"a write": gh.send(context.Background(), http.MethodPost, "x", nil, nil),
				"graphql": gh.gql(context.Background(), "query { viewer { login } }", nil, nil)} {
				if !errors.Is(err, c.want) || !strings.Contains(Detail(err), c.says) {
					t.Errorf("%s: %v", what, err)
				}
			}
		})
	}
}

// GraphQL also tells a spent limit inside a 200.
func TestGitHubGraphQLRateLimitInAnAnswer(t *testing.T) {
	for _, kind := range []string{"RATE_LIMITED", "RATE_LIMIT"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			provJSON(w, 200, `{"errors":[{"type":"`+kind+`","message":"API rate limit exceeded"}]}`)
		}))
		gh := gitHubProvider{}.Open(Conn{Kind: GitHub, APIURL: srv.URL}, Credentials{FieldToken: "gh-token"}, NewHTTP(srv.Client().Transport)).(*ghClient)
		if err := gh.gql(context.Background(), "query { viewer { login } }", nil, nil); !errors.Is(err, ErrRateLimited) || !strings.Contains(Detail(err), "rate limit") {
			t.Errorf("%s: %v", kind, err)
		}
		srv.Close()
	}
}
