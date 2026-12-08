package connections

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestServiceResponseReasons(t *testing.T) {
	for _, tc := range []struct {
		provider Kind
		status   int
		body     string
		class    error
		want     string
	}{
		{YouTrack, 400, `{"error_description":"State is required"}`, ErrBadRequest, "State is required"},
		{Jira, 400, `{"errorMessages":["invalid JQL"],"errors":{}}`, ErrBadRequest, "invalid JQL"},
		{Linear, 400, `{"errors":[{"message":"Invalid input"}]}`, ErrBadRequest, "Invalid input"},
		{GitLab, 409, `{"message":"Branch already exists"}`, ErrBadRequest, "Branch already exists"},
		{GitHub, 422, `{"message":"Validation Failed","errors":[{"field":"title","code":"missing_field"}]}`, ErrBadRequest, "Validation Failed"},
		{Gitea, 404, `{"message":"repository does not exist"}`, ErrNotFound, "repository does not exist"},
		{Redmine, 422, `{"errors":["Subject cannot be blank"]}`, ErrBadRequest, "Subject cannot be blank"},
		{YandexTracker, 400, `{"errors":{"summary":"required"}}`, ErrBadRequest, "summary"},
		{Notion, 429, `{"message":"Rate limit exceeded"}`, ErrRateLimited, "Rate limit exceeded"},
		{Confluence, 503, `{"message":"Temporarily unavailable"}`, ErrServiceResponse, "Temporarily unavailable"},
		{Outline, 400, `{"message":"Unknown collection"}`, ErrBadRequest, "Unknown collection"},
		{BookStack, 422, `{"message":"Invalid book"}`, ErrBadRequest, "Invalid book"},
		{WikiJS, 200, `{"errors":[{"message":"Wiki unavailable"}]}`, ErrServiceResponse, "Wiki unavailable"},
		{MediaWiki, 200, `{"error":{"code":"maxlag","info":"Server lag"}}`, ErrServiceResponse, "maxlag"},
	} {
		t.Run(string(tc.provider), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				fmt.Fprintln(w, tc.body)
			}))
			defer srv.Close()
			provider := ProviderOf(tc.provider)
			if provider == nil {
				t.Fatal("the provider is not registered")
			}
			client := provider.Open(Conn{Kind: tc.provider, BaseURL: srv.URL, APIURL: srv.URL}, Credentials{FieldToken: "fixture"}, NewHTTP(srv.Client().Transport))
			_, err := client.Me(context.Background())
			if !errors.Is(err, tc.class) || !strings.Contains(Detail(err), tc.want) {
				t.Fatalf("got %v with detail %q", err, Detail(err))
			}
		})
	}
}

func TestServiceResponseRedactsEchoedCredentials(t *testing.T) {
	const password = "short-secret"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pwd, _ := r.BasicAuth()
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, `{"message":"Invalid field\n%s\u001b[0m"}`, pwd)
	}))
	defer srv.Close()
	_, err := NewHTTP(srv.Client().Transport).JSON(context.Background(), Request{URL: srv.URL, Header: Header("Authorization", Basic("me", password))}, nil)
	if got := Detail(err); strings.ContainsAny(got, "\n\x1b") || strings.Contains(got, password) || !strings.Contains(got, "Invalid field") {
		t.Fatalf("unexpected detail %q", got)
	}
}

func TestServiceResponseRetryAfter(t *testing.T) {
	err := StatusErr(&Response{Status: http.StatusTooManyRequests, Header: Header("Retry-After", "17")})
	if !errors.Is(err, ErrRateLimited) || !strings.Contains(Detail(err), "Retry after 17 s") {
		t.Fatalf("missing retry duration: %v", err)
	}
	if got := RetryAfter("Sat, 05 Dec 2026 14:25:16 GMT"); got != "Retry at 2026-12-05T14:25:16Z" {
		t.Fatalf("retry date = %q", got)
	}
	if got := RetryAfter("secret"); got != "" {
		t.Fatalf("invalid header was repeated: %q", got)
	}
}
