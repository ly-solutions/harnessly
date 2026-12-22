package mcpconn

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// tokenOutage makes the token endpoint answer 503 while down is set.
func tokenOutage(s *Service) *atomic.Bool {
	var down atomic.Bool
	inner := s.http.Client.Transport
	if inner == nil {
		inner = http.DefaultTransport
	}
	s.http.Client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/token" && down.Load() {
			rec := httptest.NewRecorder()
			rec.WriteHeader(http.StatusServiceUnavailable)
			res := rec.Result()
			res.Request = r
			return res, nil
		}
		return inner.RoundTrip(r)
	})}
	return &down
}

func signInManaged(t *testing.T, s *Service, id, code, errParam string) (Server, error) {
	t.Helper()
	authURL, err := s.StartSignInWithOptions(ctx(t), id, redirect, SignInOptions{ExtraScopes: true})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(authURL)
	return s.FinishSignIn(ctx(t), u.Query().Get("state"), code, errParam)
}

// A repeat consent that did not work out leaves a connection that works as it was.
func TestFailedRepeatConsentKeepsTheConnection(t *testing.T) {
	_, _, ep := newFakeGoogle(t)
	mcp := httptest.NewServer(&fakeMCP{t: t, allow: func(r *http.Request) bool {
		return strings.HasPrefix(r.Header.Get("Authorization"), "OAuth ga-")
	}})
	defer mcp.Close()
	s, _ := newService(t)
	down := tokenOutage(s)
	s.SetYandexOAuth(GoogleOAuthClient{ClientID: "ya-cid", ClientSecret: "ya-csec"}, ep)
	srv, _, err := s.Add(ctx(t), AddInput{CatalogID: "yandex-mail", AuthMode: "oauth"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.update(srv.ID, func(x *Server) error { x.URL = mcp.URL + "/mcp"; return nil }); err != nil {
		t.Fatal(err)
	}
	// The first sign-in declined: the connection says why, until a check or a sign-in works.
	if got, err := signInManaged(t, s, srv.ID, "", "access_denied"); !errors.Is(err, ErrDenied) || got.State != StateSignIn || got.Problem == "" {
		t.Fatalf("declined at first: %v %+v", err, got)
	}
	if got, err := signInManaged(t, s, srv.ID, "mail", ""); err != nil || got.State != StateOK || got.Problem != "" {
		t.Fatalf("signed in: %v %s %q", err, got.State, got.Problem)
	}
	if _, err := signInManaged(t, s, srv.ID, "", "access_denied"); !errors.Is(err, ErrDenied) {
		t.Fatalf("declined: %v", err)
	}
	down.Store(true)
	if _, err := signInManaged(t, s, srv.ID, "more", ""); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("no answer to the code: %v", err)
	}
	if got, _ := s.Get(srv.ID); got.State != StateOK || got.Problem != "" || len(s.Enabled()) != 1 {
		t.Fatalf("after the failed consents: %s %q, enabled %d", got.State, got.Problem, len(s.Enabled()))
	}
	// A problem kept by an older version goes with the first check that works.
	if _, err := s.update(srv.ID, func(x *Server) error { x.State, x.Problem = StateSignIn, "declined"; return nil }); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Check(ctx(t), srv.ID); err != nil || got.State != StateOK || got.Problem != "" {
		t.Fatalf("check: %v %s %q", err, got.State, got.Problem)
	}
}

// The service refuses the token while its token endpoint is away: the connection waits, it does not ask to sign in.
func TestTokenEndpointOutageIsNotASignIn(t *testing.T) {
	as := newAS(t)
	ts := oauthServer(t, as)
	s, _ := newService(t)
	down := tokenOutage(s)
	srv := signIn(t, s, as, ts)
	as.mu.Lock()
	clear(as.access)
	as.mu.Unlock()
	down.Store(true)
	if got, err := s.Check(ctx(t), srv.ID); err != nil || got.State != StateUnreachable {
		t.Fatalf("check in the outage: %v %s", err, got.State)
	}
	down.Store(false)
	if got, err := s.Check(ctx(t), srv.ID); err != nil || got.State != StateOK {
		t.Fatalf("check after it: %v %s", err, got.State)
	}
}

// Not every service says invalid_grant for a refresh token it revoked; a limit or an outage it may say in the same shape.
func TestRefusedRefreshAsksToSignIn(t *testing.T) {
	for _, c := range []struct {
		status int
		body   string
		want   State
	}{
		{400, `{"error":"invalid_request"}`, StateSignIn},
		{403, `{}`, StateSignIn},
		{503, `{"error":"temporarily_unavailable"}`, StateUnreachable},
		{500, `{"error":"internal"}`, StateUnreachable},
		{400, `{"error":"server_error"}`, StateUnreachable},
		{429, `{}`, StateUnreachable},
	} {
		as := newAS(t)
		ts := oauthServer(t, as)
		s, _ := newService(t)
		srv := signIn(t, s, as, ts)
		as.mu.Lock()
		clear(as.access)
		as.mu.Unlock()
		inner := s.http.Client.Transport
		if inner == nil {
			inner = http.DefaultTransport
		}
		s.http.Client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/token" {
				return inner.RoundTrip(r)
			}
			rec := httptest.NewRecorder()
			rec.Header().Set("Content-Type", "application/json")
			rec.WriteHeader(c.status)
			_, _ = rec.WriteString(c.body)
			res := rec.Result()
			res.Request = r
			return res, nil
		})}
		if got, err := s.Check(ctx(t), srv.ID); err != nil || got.State != c.want {
			t.Errorf("a refresh answered %d %s: %v %s, want %s", c.status, c.body, err, got.State, c.want)
		}
	}
}

// Two chats renew the token at once and the service ends the first one's: its refusal says nothing about the sign-in.
func TestRefusedTokenOfAnotherChatKeepsTheConnection(t *testing.T) {
	as := newAS(t)
	ts := oauthServer(t, as)
	s, _ := newService(t)
	srv := signIn(t, s, as, ts)
	first, err := s.Reauthorize(ctx(t), srv.ID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Reauthorize(ctx(t), srv.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.Refused(srv, first)
	if got, _ := s.Get(srv.ID); got.State != StateOK {
		t.Fatalf("an old token refused: %s", got.State)
	}
	s.Refused(srv, second)
	if got, _ := s.Get(srv.ID); got.State != StateSignIn {
		t.Fatalf("the current token refused: %s", got.State)
	}
}

func TestAPIWriteRenewsARefusedToken(t *testing.T) {
	_, _, ep := newFakeGoogle(t)
	var refuse atomic.Bool
	var writes atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if refuse.Load() && !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ga-refreshed-") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost {
			writes.Add(1)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []string{}})
	}))
	defer api.Close()
	s, _ := newService(t)
	down := tokenOutage(s)
	s.SetGoogleOAuth(GoogleOAuthClient{ClientID: "cid", ClientSecret: "csec"}, ep)
	srv, _, err := s.Add(ctx(t), AddInput{CatalogID: "google-tasks", AuthMode: "oauth"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.update(srv.ID, func(x *Server) error { x.URL = api.URL; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := signInManaged(t, s, srv.ID, "tasks", ""); err != nil {
		t.Fatal(err)
	}
	refuse.Store(true)
	down.Store(true)
	write := APIRequest{Method: http.MethodPost, Path: "/lists", Body: json.RawMessage(`{"title":"x"}`)}
	if _, err := s.CallAPI(ctx(t), srv.ID, write); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("a write in the outage: %v", err)
	}
	if got, _ := s.Get(srv.ID); got.State != StateOK {
		t.Fatalf("state in the outage: %s", got.State)
	}
	down.Store(false)
	if a, err := s.CallAPI(ctx(t), srv.ID, write); err != nil || a.Status != http.StatusOK || writes.Load() != 1 {
		t.Fatalf("a write with the old token: %v %d, %d written", err, a.Status, writes.Load())
	}
	if got, _ := s.Get(srv.ID); got.State != StateOK {
		t.Fatalf("state after it: %s", got.State)
	}
}

// A local server that takes the access token from its environment starts with a fresh one, by either way agents reach it.
func TestLocalServerGetsARenewedToken(t *testing.T) {
	fg, _, ep := newFakeGoogle(t)
	entry := fakeLocalEntry(t)
	entry.OAuth = &OAuthProvider{Provider: yandexProviderName, EnvAccessToken: "FAKE_KEY"}
	withEntry(t, entry)
	s, _ := newService(t)
	s.SetYandexOAuth(GoogleOAuthClient{ClientID: "ya-cid", ClientSecret: "ya-csec"}, ep)
	now := time.Now()
	s.now = func() time.Time { return now }
	srv, _, err := s.Add(ctx(t), AddInput{CatalogID: entry.ID, AuthMode: "oauth"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { runner.drop(srv.ID) })
	if got, err := signInManaged(t, s, srv.ID, "local", ""); err != nil || got.State != StateOK {
		t.Fatalf("signed in: %v %s", err, got.State)
	}
	calls := map[string]func() ([]byte, error){
		"the hub": func() ([]byte, error) {
			return s.CallTool(ctx(t), srv.ID, "echo", json.RawMessage(`{"text":"hi"}`))
		},
		"the proxy": func() ([]byte, error) {
			return s.ServeLocal(ctx(t), srv.ID, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo","arguments":{"text":"hi"}}}`))
		},
	}
	want := 0
	for who, call := range calls {
		now = now.Add(2 * time.Hour) // past the token's hour
		want++
		out, err := call()
		if err != nil || !strings.Contains(string(out), "key=ga-refreshed-") || fg.refreshCalls != want {
			t.Errorf("%s: %s %v, %d refreshes", who, out, err, fg.refreshCalls)
		}
	}
}
