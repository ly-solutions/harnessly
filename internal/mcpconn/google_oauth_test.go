package mcpconn

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeGoogle struct {
	mu            sync.Mutex
	tokenCalls    int
	refreshCalls  int
	lastTokenForm url.Values
	emailByToken  map[string]string
	revoked       map[string]bool
	omitRefresh   bool
	accessSeq     int
}

func newFakeGoogle(t *testing.T) (*fakeGoogle, *httptest.Server, *GoogleOAuthEndpoints) {
	t.Helper()
	fg := &fakeGoogle{
		emailByToken: map[string]string{},
		revoked:      map[string]bool{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		fg.mu.Lock()
		defer fg.mu.Unlock()
		fg.lastTokenForm = r.Form
		if r.Form.Get("resource") != "" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_request"})
			return
		}
		if r.Form.Get("client_id") == "" || r.Form.Get("client_secret") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_client"})
			return
		}
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			fg.tokenCalls++
			fg.accessSeq++
			code := r.Form.Get("code")
			at := "ga-tok-" + code + "-" + string(rune('a'+fg.accessSeq))
			email := "user@example.com"
			if strings.Contains(code, "work") {
				email = "work@example.com"
			} else if strings.Contains(code, "personal") {
				email = "personal@example.com"
			}
			fg.emailByToken[at] = email
			resp := map[string]any{
				"access_token": at,
				"token_type":   "Bearer",
				"expires_in":   3600,
				"scope":        "openid email https://www.googleapis.com/auth/drive.file",
			}
			if !fg.omitRefresh {
				resp["refresh_token"] = "grt-" + code
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
		case "refresh_token":
			fg.refreshCalls++
			rt := r.Form.Get("refresh_token")
			if fg.revoked[rt] {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
				return
			}
			fg.accessSeq++
			at := "ga-refreshed-" + rt + "-" + string(rune('a'+fg.accessSeq))
			fg.emailByToken[at] = "refreshed@example.com"
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": at,
				"token_type":   "Bearer",
				"expires_in":   3600,
			})
		default:
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "unsupported_grant_type"})
		}
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		fg.mu.Lock()
		email := fg.emailByToken[tok]
		fg.mu.Unlock()
		if email == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"email": email})
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return fg, ts, &GoogleOAuthEndpoints{
		Authorize: ts.URL + "/authorize",
		Token:     ts.URL + "/token",
		UserInfo:  ts.URL + "/userinfo",
	}
}

func TestGoogleOAuthCatalogManagedFlag(t *testing.T) {
	t.Setenv("RUNTIME_GOOGLE_OAUTH_CLIENT_ID", "")
	t.Setenv("RUNTIME_GOOGLE_OAUTH_CLIENT_SECRET", "")
	t.Setenv("GOOGLE_OAUTH_CLIENT_ID", "")
	t.Setenv("GOOGLE_OAUTH_CLIENT_SECRET", "")
	s, _ := newService(t)
	findEntry := func(id string) CatalogEntry {
		for _, e := range s.Catalog() {
			if e.ID == id {
				return e
			}
		}
		t.Fatalf("catalog entry %q not found", id)
		return CatalogEntry{}
	}
	drive := findEntry("google-drive")
	if drive.OAuth == nil || drive.OAuth.Provider != "google" || drive.OAuthManaged {
		t.Fatalf("drive without managed client = %+v", drive.OAuth)
	}
	if !slices.Contains(drive.OAuth.Scopes, "https://www.googleapis.com/auth/drive.file") {
		t.Fatalf("drive default scopes = %v, want drive.file", drive.OAuth.Scopes)
	}
	if slices.Contains(drive.OAuth.Scopes, "https://www.googleapis.com/auth/drive") {
		t.Fatalf("drive default scopes should not include full drive: %v", drive.OAuth.Scopes)
	}
	s.SetGoogleOAuth(GoogleOAuthClient{ClientID: "managed-cid", ClientSecret: "managed-csec"}, nil)
	for _, id := range []string{"gmail", "google-calendar", "google-drive", "google-docs", "google-sheets-oauth", "google-slides", "youtube-data", "google-contacts", "google-tasks", "google-photos-picker"} {
		e := findEntry(id)
		if e.OAuth == nil || !e.OAuthManaged {
			t.Fatalf("%s: expected OAuthManaged=true, got oauth=%+v managed=%v", id, e.OAuth, e.OAuthManaged)
		}
	}
}

func TestGoogleOAuthSignInIncrementalAndStdioEnv(t *testing.T) {
	fg, _, ep := newFakeGoogle(t)
	s, _ := newService(t)
	s.SetGoogleOAuth(GoogleOAuthClient{ClientID: "cid-managed", ClientSecret: "csec-managed"}, ep)
	c := ctx(t)

	// Add google-drive using default primary Google OAuth flow.
	srv, start, err := s.Add(c, AddInput{CatalogID: "google-drive", AuthMode: "oauth"})
	if err != nil {
		t.Fatal(err)
	}
	if srv.Auth != AuthOAuth || srv.State != StateSignIn || start == nil || start.Auth != AuthOAuth {
		t.Fatalf("added = %+v start = %+v", srv, start)
	}

	authURL, err := s.StartSignIn(c, srv.ID, redirect)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("client_id") != "cid-managed" || q.Get("access_type") != "offline" || q.Get("prompt") != "consent select_account" || q.Get("include_granted_scopes") != "true" {
		t.Fatalf("unexpected google auth query: %v", q)
	}
	if q.Get("resource") != "" {
		t.Fatalf("google auth URL must not send resource param: %v", q)
	}
	if !strings.Contains(q.Get("scope"), "drive.file") || strings.Contains(q.Get("scope"), "auth/drive ") {
		t.Fatalf("expected minimal drive.file scope, got %q", q.Get("scope"))
	}

	// FinishSignIn exchanges code, fetches userinfo email, stores OAuth cred, and maps stdio env.
	// Note: inspectLocal fails in test sandbox (no live Google API / npx package), which is expected;
	// we verify credentials, email, scopes, and env mapping directly.
	srv, err = s.FinishSignIn(c, q.Get("state"), "personal-code", "")
	if err != nil {
		t.Fatalf("FinishSignIn failed: %v", err)
	}
	if srv.Me != "personal@example.com" {
		t.Fatalf("srv.Me = %q, want personal@example.com", srv.Me)
	}
	env, err := s.localEnvOf(srv)
	if err != nil {
		t.Fatal(err)
	}
	if env["GOOGLE_DRIVE_CLIENT_ID"] != "cid-managed" || env["GOOGLE_DRIVE_CLIENT_SECRET"] != "csec-managed" || env["GOOGLE_DRIVE_REFRESH_TOKEN"] != "grt-personal-code" {
		t.Fatalf("stdio env mapping = %+v", env)
	}

	// Incremental authorization: request ExtraScopes (full drive), and verify existing refresh token is preserved if Google omits it.
	fg.omitRefresh = true
	authURL2, err := s.StartSignInWithOptions(c, srv.ID, redirect, SignInOptions{ExtraScopes: true})
	if err != nil {
		t.Fatal(err)
	}
	u2, _ := url.Parse(authURL2)
	if !strings.Contains(u2.Query().Get("scope"), "https://www.googleapis.com/auth/drive") {
		t.Fatalf("incremental scope missing full drive: %q", u2.Query().Get("scope"))
	}
	srv, err = s.FinishSignIn(c, u2.Query().Get("state"), "personal-code-2", "")
	if err != nil {
		t.Fatal(err)
	}
	env2, err := s.localEnvOf(srv)
	if err != nil {
		t.Fatal(err)
	}
	if env2["GOOGLE_DRIVE_REFRESH_TOKEN"] != "grt-personal-code" {
		t.Fatalf("refresh token was not preserved on repeat consent: %+v", env2)
	}
}

func TestGoogleOAuthAPIConnectorRefreshRevokeAndFallback(t *testing.T) {
	fg, _, ep := newFakeGoogle(t)
	s, _ := newService(t)
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	s.SetGoogleOAuth(GoogleOAuthClient{ClientID: "cid-api", ClientSecret: "csec-api"}, ep)

	// Fake Google Tasks API server.
	var seenAuth []string
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		seenAuth = append(seenAuth, auth)
		if strings.HasPrefix(auth, "Bearer expired-") {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": "Invalid Credentials"}})
			return
		}
		if auth == "Bearer manual-tok" || strings.HasPrefix(auth, "Bearer ga-") {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []string{"Inbox"}})
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer apiSrv.Close()

	c := ctx(t)
	srv, start, err := s.Add(c, AddInput{CatalogID: "google-tasks", AuthMode: "oauth"})
	if err != nil || start == nil || start.Auth != AuthOAuth {
		t.Fatalf("add google-tasks: %v %+v", err, start)
	}
	// Point server URL to fake API server for end-to-end verification.
	srv, err = s.update(srv.ID, func(x *Server) error {
		x.URL = apiSrv.URL
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	authURL, err := s.StartSignIn(c, srv.ID, redirect)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(authURL)
	srv, err = s.FinishSignIn(c, u.Query().Get("state"), "personal-tasks", "")
	if err != nil {
		t.Fatal(err)
	}
	if srv.State != StateOK || srv.Me != "personal@example.com" {
		t.Fatalf("after FinishSignIn: state=%s me=%q problem=%q", srv.State, srv.Me, srv.Problem)
	}

	// Read-only API call works with OAuth Bearer token.
	ans, err := s.CallAPIExact(c, srv.ID, APIRequest{Method: http.MethodGet, Path: "/users/@me/lists"})
	if err != nil || ans.Status != http.StatusOK {
		t.Fatalf("CallAPIExact = %+v err=%v", ans, err)
	}

	// Advance clock past access token expiry -> automatic token refresh.
	now = now.Add(2 * time.Hour)
	ans, err = s.CallAPIExact(c, srv.ID, APIRequest{Method: http.MethodGet, Path: "/users/@me/lists"})
	if err != nil || ans.Status != http.StatusOK {
		t.Fatalf("CallAPIExact after expiry = %+v err=%v", ans, err)
	}
	if fg.refreshCalls != 1 {
		t.Fatalf("refreshCalls = %d, want 1", fg.refreshCalls)
	}

	// Revoke refresh token -> Check marks server StateSignIn with actionable message.
	fg.mu.Lock()
	fg.revoked["grt-personal-tasks"] = true
	fg.mu.Unlock()
	now = now.Add(2 * time.Hour)
	checked, err := s.Check(c, srv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if checked.State != StateSignIn || !strings.Contains(strings.ToLower(checked.Problem), "sign in") {
		t.Fatalf("revoked Check = state:%s problem:%q", checked.State, checked.Problem)
	}

	// Secondary manual fallback (SetEnv) switches server to AuthEnv and works with manual token.
	manual, err := s.SetEnv(c, srv.ID, map[string]string{"GOOGLE_ACCESS_TOKEN": "manual-tok"})
	if err != nil {
		t.Fatal(err)
	}
	if manual.Auth != AuthEnv || manual.State != StateOK {
		t.Fatalf("manual fallback = auth:%s state:%s problem:%q", manual.Auth, manual.State, manual.Problem)
	}
}

func TestGoogleOAuthCallbackErrorsAndCustomClient(t *testing.T) {
	_, _, ep := newFakeGoogle(t)
	s, _ := newService(t)
	// No managed client: custom client credentials must work for self-hosted setups.
	s.SetGoogleOAuth(GoogleOAuthClient{}, ep)
	c := ctx(t)

	srv, start, err := s.Add(c, AddInput{
		CatalogID:   "google-tasks",
		AuthMode:    "oauth",
		OAuthClient: &OAuthClientInput{ClientID: "self-cid", ClientSecret: "self-csec"},
	})
	if err != nil || start == nil {
		t.Fatalf("add custom client: %v %+v", err, start)
	}
	authURL, err := s.StartSignIn(c, srv.ID, redirect)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(authURL)
	if u.Query().Get("client_id") != "self-cid" {
		t.Fatalf("client_id = %q, want self-cid", u.Query().Get("client_id"))
	}
	got, err := s.FinishSignIn(c, u.Query().Get("state"), "", "org_internal")
	if !errors.Is(err, ErrOAuthFailed) || !strings.Contains(got.Problem, "verification") {
		t.Fatalf("org_internal error: err=%v problem=%q", err, got.Problem)
	}
}

func TestMultiAccountGoogleAndKeyedConnectors(t *testing.T) {
	fg, _, ep := newFakeGoogle(t)
	s, _ := newService(t)
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	s.SetGoogleOAuth(GoogleOAuthClient{ClientID: "cid-multi", ClientSecret: "csec-multi"}, ep)

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"auth": r.Header.Get("Authorization"),
			"key":  r.URL.Query().Get("key"),
		})
	}))
	defer apiSrv.Close()

	c := ctx(t)
	// Account 1: Personal Google Tasks via OAuth.
	first, _, err := s.Add(c, AddInput{CatalogID: "google-tasks", Name: "Personal Tasks", AuthMode: "oauth"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = s.update(first.ID, func(x *Server) error { x.URL = apiSrv.URL; return nil })
	u1Raw, err := s.StartSignIn(c, first.ID, redirect)
	if err != nil {
		t.Fatal(err)
	}
	u1, _ := url.Parse(u1Raw)
	first, err = s.FinishSignIn(c, u1.Query().Get("state"), "personal-1", "")
	if err != nil || first.State != StateOK {
		t.Fatalf("first sign-in: %+v %v", first, err)
	}

	// Account 2: Work Google Tasks via AnotherAccountOf.
	second, start2, err := s.Add(c, AddInput{AnotherAccountOf: first.ID, Name: "Work Tasks", AuthMode: "oauth"})
	if err != nil || start2 == nil || !second.SeparateAccount || second.ID == first.ID {
		t.Fatalf("second account: %+v start=%+v err=%v", second, start2, err)
	}
	_, _ = s.update(second.ID, func(x *Server) error { x.URL = apiSrv.URL; return nil })
	u2Raw, err := s.StartSignIn(c, second.ID, redirect)
	if err != nil {
		t.Fatal(err)
	}
	u2, _ := url.Parse(u2Raw)
	second, err = s.FinishSignIn(c, u2.Query().Get("state"), "work-2", "")
	if err != nil || second.State != StateOK {
		t.Fatalf("second sign-in: %+v %v", second, err)
	}
	if first.Me != "personal@example.com" || second.Me != "work@example.com" {
		t.Fatalf("distinct identities failed: first=%q second=%q", first.Me, second.Me)
	}

	// Revoking Account 1 does NOT affect Account 2.
	fg.mu.Lock()
	fg.revoked["grt-personal-1"] = true
	fg.mu.Unlock()
	now = now.Add(2 * time.Hour)
	firstChecked, _ := s.Check(c, first.ID)
	secondChecked, _ := s.Check(c, second.ID)
	if firstChecked.State != StateSignIn || secondChecked.State != StateOK {
		t.Fatalf("isolation failed: first=%s second=%s", firstChecked.State, secondChecked.State)
	}

	// StrictAccounts hub refuses ambiguous shorthand and succeeds with exact ID.
	hub := &Hub{S: s, StrictAccounts: true}
	if _, _, err := hub.resolveAccount(c, "google-tasks", false); err == nil || !strings.Contains(err.Error(), "more than one account") {
		t.Fatalf("expected ambiguity error, got %v", err)
	}
	resolved, _, err := hub.resolveAccount(c, "mcp-"+second.ID, false)
	if err != nil || resolved.ID != second.ID {
		t.Fatalf("exact account resolution failed: %+v %v", resolved, err)
	}

	// Keyed API connector (youtube-data) also supports multiple independent accounts via AnotherAccountOf.
	yt1, _, err := s.Add(c, AddInput{CatalogID: "youtube-data", Name: "YT Personal", AuthMode: "env", Env: map[string]string{"YOUTUBE_API_KEY": "yt-k-1"}})
	if err != nil {
		t.Fatal(err)
	}
	yt2, _, err := s.Add(c, AddInput{AnotherAccountOf: yt1.ID, Name: "YT Work", AuthMode: "env", Env: map[string]string{"YOUTUBE_API_KEY": "yt-k-2"}})
	if err != nil || !yt2.SeparateAccount || yt2.ID == yt1.ID {
		t.Fatalf("second keyed account failed: %+v %v", yt2, err)
	}
	_, _ = s.update(yt1.ID, func(x *Server) error { x.URL = apiSrv.URL; return nil })
	_, _ = s.update(yt2.ID, func(x *Server) error { x.URL = apiSrv.URL; return nil })
	a1, err := s.CallAPIExact(c, yt1.ID, APIRequest{Method: http.MethodGet, Path: "/videos"})
	a2, err2 := s.CallAPIExact(c, yt2.ID, APIRequest{Method: http.MethodGet, Path: "/videos"})
	if err != nil || err2 != nil || !strings.Contains(string(a1.Body), "yt-k-1") || !strings.Contains(string(a2.Body), "yt-k-2") {
		t.Fatalf("keyed multi-account isolation: a1=%s (%v) a2=%s (%v)", a1.Body, err, a2.Body, err2)
	}
}

func TestYandexOAuthDiskSignInAndOAuthHeader(t *testing.T) {
	_, _, ep := newFakeGoogle(t)
	s, _ := newService(t)
	s.SetYandexOAuth(GoogleOAuthClient{ClientID: "ya-cid", ClientSecret: "ya-csec"}, ep)

	var gotAuth string
	diskSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if !strings.HasPrefix(gotAuth, "OAuth ga-") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"total_space": 1000})
	}))
	defer diskSrv.Close()

	c := ctx(t)
	srv, start, err := s.Add(c, AddInput{CatalogID: "yandex-disk", AuthMode: "oauth"})
	if err != nil || start == nil || start.Auth != AuthOAuth {
		t.Fatalf("add yandex-disk: %v %+v", err, start)
	}
	_, _ = s.update(srv.ID, func(x *Server) error { x.URL = diskSrv.URL; return nil })
	authURL, err := s.StartSignIn(c, srv.ID, redirect)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(authURL)
	if u.Query().Get("force_confirm") != "yes" || u.Query().Get("client_id") != "ya-cid" {
		t.Fatalf("unexpected yandex auth query: %v", u.Query())
	}
	srv, err = s.FinishSignIn(c, u.Query().Get("state"), "ya-disk-1", "")
	if err != nil || srv.State != StateOK {
		t.Fatalf("yandex FinishSignIn: state=%s problem=%q err=%v", srv.State, srv.Problem, err)
	}
	if !strings.HasPrefix(gotAuth, "OAuth ") {
		t.Fatalf("yandex API auth header = %q, want OAuth prefix", gotAuth)
	}
}

func TestGoogleOAuthReusesSavedClientAcrossConnectors(t *testing.T) {
	t.Setenv("RUNTIME_GOOGLE_OAUTH_CLIENT_ID", "")
	t.Setenv("RUNTIME_GOOGLE_OAUTH_CLIENT_SECRET", "")
	t.Setenv("GOOGLE_OAUTH_CLIENT_ID", "")
	t.Setenv("GOOGLE_OAUTH_CLIENT_SECRET", "")
	t.Setenv("HUB_GOOGLE_CLIENT_ID", "")
	t.Setenv("HUB_GOOGLE_CLIENT_SECRET", "")

	_, _, ep := newFakeGoogle(t)
	s, _ := newService(t)
	s.SetGoogleOAuth(GoogleOAuthClient{}, ep)

	// Simulate an already-connected Google Drive server whose Client ID/Secret live in Env credentials.
	drive, _, err := s.Add(ctx(t), AddInput{
		CatalogID: "google-drive",
		AuthMode:  "oauth",
		OAuthClient: &OAuthClientInput{
			ClientID:     "reused-cid",
			ClientSecret: "reused-csec",
		},
	})
	if err != nil {
		t.Fatalf("add google-drive: %v", err)
	}
	if err := s.writeCred(drive.ID, cred{Env: map[string]string{
		"GOOGLE_DRIVE_CLIENT_ID":     "reused-cid",
		"GOOGLE_DRIVE_CLIENT_SECRET": "reused-csec",
		"GOOGLE_DRIVE_REFRESH_TOKEN": "rt-drive",
	}}); err != nil {
		t.Fatal(err)
	}

	// Catalog must now report OAuthManaged=true for google-sheets-oauth automatically.
	var found bool
	for _, entry := range s.Catalog() {
		if entry.ID == "google-sheets-oauth" {
			found = true
			if !entry.OAuthManaged {
				t.Fatalf("expected google-sheets-oauth OAuthManaged=true when sibling Google connector has saved client")
			}
		}
	}
	if !found {
		t.Fatal("google-sheets-oauth not found in catalog")
	}

	// Connecting google-sheets-oauth without passing OAuthClient must reuse reused-cid.
	sheets, start, err := s.Add(ctx(t), AddInput{CatalogID: "google-sheets-oauth", AuthMode: "oauth"})
	if err != nil || start == nil || start.Auth != AuthOAuth {
		t.Fatalf("add google-sheets-oauth: %v %+v", err, start)
	}
	authURL, err := s.StartSignIn(ctx(t), sheets.ID, redirect)
	if err != nil {
		t.Fatalf("StartSignIn reusing saved client: %v", err)
	}
	u, _ := url.Parse(authURL)
	if u.Query().Get("client_id") != "reused-cid" {
		t.Fatalf("client_id = %q, want reused-cid", u.Query().Get("client_id"))
	}
}

func TestAddManagedOAuthSavesClientOnExistingServer(t *testing.T) {
	t.Setenv("RUNTIME_GOOGLE_OAUTH_CLIENT_ID", "")
	t.Setenv("RUNTIME_GOOGLE_OAUTH_CLIENT_SECRET", "")
	t.Setenv("GOOGLE_OAUTH_CLIENT_ID", "")
	t.Setenv("GOOGLE_OAUTH_CLIENT_SECRET", "")
	t.Setenv("HUB_GOOGLE_CLIENT_ID", "")
	t.Setenv("HUB_GOOGLE_CLIENT_SECRET", "")

	_, _, ep := newFakeGoogle(t)
	s, _ := newService(t)
	s.SetGoogleOAuth(GoogleOAuthClient{}, ep)

	// First Add without OAuthClient leaves server in StateSignIn.
	first, _, err := s.Add(ctx(t), AddInput{CatalogID: "google-sheets-oauth", AuthMode: "oauth"})
	if err != nil {
		t.Fatalf("first add: %v", err)
	}
	// Second Add with OAuthClient must save the client on the existing server so StartSignIn succeeds.
	second, _, err := s.Add(ctx(t), AddInput{
		CatalogID: "google-sheets-oauth",
		AuthMode:  "oauth",
		OAuthClient: &OAuthClientInput{
			ClientID:     "custom-sheets-cid",
			ClientSecret: "custom-sheets-csec",
		},
	})
	if err != nil || second.ID != first.ID {
		t.Fatalf("second add: id=%s (want %s) err=%v", second.ID, first.ID, err)
	}
	authURL, err := s.StartSignIn(ctx(t), second.ID, redirect)
	if err != nil {
		t.Fatalf("StartSignIn after saving OAuthClient on existing server: %v", err)
	}
	u, _ := url.Parse(authURL)
	if u.Query().Get("client_id") != "custom-sheets-cid" {
		t.Fatalf("client_id = %q, want custom-sheets-cid", u.Query().Get("client_id"))
	}
}
