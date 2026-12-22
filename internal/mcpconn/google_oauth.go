package mcpconn

// Managed OAuth 2.0 sign-in for catalog connectors (Google Workspace/API and Yandex OAuth):
//   - Primary flow: "Sign in with Google" / "Sign in with Yandex" using a deployment-managed OAuth client
//     (RUNTIME_GOOGLE_OAUTH_CLIENT_ID / RUNTIME_GOOGLE_OAUTH_CLIENT_SECRET or
//     RUNTIME_YANDEX_OAUTH_CLIENT_ID / RUNTIME_YANDEX_OAUTH_CLIENT_SECRET, with fallbacks),
//     or custom client credentials for self-hosted setups.
//   - Authorization code flow with PKCE (S256), state validation, offline/refresh tokens,
//     multi-account selection (Google prompt=consent select_account, Yandex force_confirm=yes),
//     and incremental authorization.
//   - Secondary fallback: manual API keys, OAuth tokens, or custom OAuth client credentials
//     remain supported for every connector.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/ly-solutions/harnessly/internal/connections"
)

const (
	googleProviderName = "google"
	googleAuthServer   = "https://accounts.google.com"
	googleAuthURL      = "https://accounts.google.com/o/oauth2/v2/auth"
	googleTokenURL     = "https://oauth2.googleapis.com/token"
	googleUserInfoURL  = "https://www.googleapis.com/oauth2/v2/userinfo"

	yandexProviderName = "yandex"
	yandexAuthServer   = "https://oauth.yandex.ru"
	yandexAuthURL      = "https://oauth.yandex.ru/authorize"
	yandexTokenURL     = "https://oauth.yandex.ru/token"
	yandexUserInfoURL  = "https://login.yandex.ru/info?format=json"
)

// OAuthProvider describes a catalog entry's managed OAuth 2.0 sign-in.
type OAuthProvider struct {
	Provider    string   `json:"provider"`
	Scopes      []string `json:"scopes"`
	ExtraScopes []string `json:"extraScopes,omitempty"`
	// CheckPath overrides the entry's CheckPath when authenticated with OAuth (e.g. YouTube Data API).
	CheckPath string `json:"-"`
	// TokenPrefix is the Authorization header prefix ("OAuth " for Yandex; defaults to "Bearer ").
	TokenPrefix string `json:"-"`
	// EnvClientID, EnvClientSecret, EnvRefreshToken and EnvAccessToken map stored OAuth credentials into a
	// Stdio server's environment variables. Empty for Transport=API/HTTP connectors.
	EnvClientID     string `json:"-"`
	EnvClientSecret string `json:"-"`
	EnvRefreshToken string `json:"-"`
	EnvAccessToken  string `json:"-"`
}

// GoogleOAuthClient holds an OAuth 2.0 web application client pair.
type GoogleOAuthClient struct {
	ClientID     string
	ClientSecret string
}

// GoogleOAuthEndpoints allows tests to point a managed OAuth provider at a local fake server.
type GoogleOAuthEndpoints struct {
	Authorize string
	Token     string
	UserInfo  string
}

// OAuthClientInput lets a self-hosted user supply their own OAuth client credentials instead of a deployment-managed one.
type OAuthClientInput struct {
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
}

// SignInOptions customizes StartSignInWithOptions for incremental authorization or a custom OAuth client.
type SignInOptions struct {
	ExtraScopes  bool   `json:"extraScopes,omitempty"`
	ClientID     string `json:"clientId,omitempty"`
	ClientSecret string `json:"clientSecret,omitempty"`
}

// SetGoogleOAuth overrides the deployment-managed Google OAuth client and (optionally) endpoints.
func (s *Service) SetGoogleOAuth(c GoogleOAuthClient, ep *GoogleOAuthEndpoints) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(c.ClientID) != "" && strings.TrimSpace(c.ClientSecret) != "" {
		s.googleClient = &GoogleOAuthClient{
			ClientID:     strings.TrimSpace(c.ClientID),
			ClientSecret: strings.TrimSpace(c.ClientSecret),
		}
	} else {
		s.googleClient = nil
	}
	s.googleEndpoints = ep
}

// SetYandexOAuth overrides the deployment-managed Yandex OAuth client and (optionally) endpoints.
func (s *Service) SetYandexOAuth(c GoogleOAuthClient, ep *GoogleOAuthEndpoints) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(c.ClientID) != "" && strings.TrimSpace(c.ClientSecret) != "" {
		s.yandexClient = &GoogleOAuthClient{
			ClientID:     strings.TrimSpace(c.ClientID),
			ClientSecret: strings.TrimSpace(c.ClientSecret),
		}
	} else {
		s.yandexClient = nil
	}
	s.yandexEndpoints = ep
}

func (s *Service) managedOAuthClient(provider string) (GoogleOAuthClient, bool) {
	switch provider {
	case googleProviderName:
		s.mu.Lock()
		c := s.googleClient
		s.mu.Unlock()
		if c != nil && c.ClientID != "" && c.ClientSecret != "" {
			return *c, true
		}
		for _, pair := range [][2]string{
			{"RUNTIME_GOOGLE_OAUTH_CLIENT_ID", "RUNTIME_GOOGLE_OAUTH_CLIENT_SECRET"},
			{"GOOGLE_OAUTH_CLIENT_ID", "GOOGLE_OAUTH_CLIENT_SECRET"},
			{"HUB_GOOGLE_CLIENT_ID", "HUB_GOOGLE_CLIENT_SECRET"},
		} {
			id, secret := strings.TrimSpace(os.Getenv(pair[0])), strings.TrimSpace(os.Getenv(pair[1]))
			if id != "" && secret != "" {
				return GoogleOAuthClient{ClientID: id, ClientSecret: secret}, true
			}
		}
		if saved, ok := s.savedOAuthClient(provider); ok {
			return saved, true
		}
	case yandexProviderName:
		s.mu.Lock()
		c := s.yandexClient
		s.mu.Unlock()
		if c != nil && c.ClientID != "" && c.ClientSecret != "" {
			return *c, true
		}
		for _, pair := range [][2]string{
			{"RUNTIME_YANDEX_OAUTH_CLIENT_ID", "RUNTIME_YANDEX_OAUTH_CLIENT_SECRET"},
			{"YANDEX_OAUTH_CLIENT_ID", "YANDEX_OAUTH_CLIENT_SECRET"},
			{"HUB_YANDEX_CLIENT_ID", "HUB_YANDEX_CLIENT_SECRET"},
		} {
			id, secret := strings.TrimSpace(os.Getenv(pair[0])), strings.TrimSpace(os.Getenv(pair[1]))
			if id != "" && secret != "" {
				return GoogleOAuthClient{ClientID: id, ClientSecret: secret}, true
			}
		}
		if saved, ok := s.savedOAuthClient(provider); ok {
			return saved, true
		}
	}
	return GoogleOAuthClient{}, false
}

// savedOAuthClient reuses an OAuth client pair already saved on any existing connector of the same provider
// (from either OAuth credentials or manual Env keys such as GOOGLE_DRIVE_CLIENT_ID/SECRET), so connecting
// additional Google or Yandex services works in one click without re-entering Client ID and Secret.
func (s *Service) savedOAuthClient(provider string) (GoogleOAuthClient, bool) {
	list, err := s.List()
	if err != nil {
		return GoogleOAuthClient{}, false
	}
	extract := func(srv Server) (GoogleOAuthClient, bool) {
		prov, ok := managedProviderOf(srv)
		if !ok || prov.Provider != provider {
			return GoogleOAuthClient{}, false
		}
		cr, err := s.readCred(srv.ID)
		if err != nil {
			return GoogleOAuthClient{}, false
		}
		if cr.OAuth != nil {
			cid, csec := strings.TrimSpace(cr.OAuth.ClientID), strings.TrimSpace(cr.OAuth.ClientSecret)
			if cid != "" && csec != "" {
				return GoogleOAuthClient{ClientID: cid, ClientSecret: csec}, true
			}
		}
		if prov.EnvClientID != "" && prov.EnvClientSecret != "" && cr.Env != nil {
			cid, csec := strings.TrimSpace(cr.Env[prov.EnvClientID]), strings.TrimSpace(cr.Env[prov.EnvClientSecret])
			if cid != "" && csec != "" {
				return GoogleOAuthClient{ClientID: cid, ClientSecret: csec}, true
			}
		}
		return GoogleOAuthClient{}, false
	}
	for _, srv := range list {
		if srv.Enabled && srv.State == StateOK {
			if c, ok := extract(srv); ok {
				return c, true
			}
		}
	}
	for _, srv := range list {
		if !srv.Enabled || srv.State != StateOK {
			if c, ok := extract(srv); ok {
				return c, true
			}
		}
	}
	return GoogleOAuthClient{}, false
}

func (s *Service) hasManagedOAuth(provider string) bool {
	_, ok := s.managedOAuthClient(provider)
	return ok
}

func (s *Service) managedEndpointsOf(provider string) (GoogleOAuthEndpoints, string) {
	s.mu.Lock()
	var ep *GoogleOAuthEndpoints
	var out GoogleOAuthEndpoints
	var authServer string
	if provider == yandexProviderName {
		ep = s.yandexEndpoints
		out = GoogleOAuthEndpoints{Authorize: yandexAuthURL, Token: yandexTokenURL, UserInfo: yandexUserInfoURL}
		authServer = yandexAuthServer
	} else {
		ep = s.googleEndpoints
		out = GoogleOAuthEndpoints{Authorize: googleAuthURL, Token: googleTokenURL, UserInfo: googleUserInfoURL}
		authServer = googleAuthServer
	}
	s.mu.Unlock()
	if ep != nil {
		if ep.Authorize != "" {
			out.Authorize = ep.Authorize
		}
		if ep.Token != "" {
			out.Token = ep.Token
		}
		if ep.UserInfo != "" {
			out.UserInfo = ep.UserInfo
		}
	}
	return out, authServer
}

func managedProviderOf(srv Server) (*OAuthProvider, bool) {
	entry, ok := entryOf(srv)
	if !ok || entry.OAuth == nil {
		return nil, false
	}
	if entry.OAuth.Provider != googleProviderName && entry.OAuth.Provider != yandexProviderName {
		return nil, false
	}
	return entry.OAuth, true
}

func providerDisplayName(provider string) string {
	if provider == yandexProviderName {
		return "Yandex"
	}
	return "Google"
}

func authHeaderPrefix(prov *OAuthProvider) string {
	if prov != nil && prov.TokenPrefix != "" {
		return prov.TokenPrefix
	}
	return "Bearer "
}

func mergeScopes(groups ...[]string) []string {
	var out []string
	seen := map[string]bool{}
	for _, g := range groups {
		for _, raw := range g {
			for _, sc := range strings.Fields(raw) {
				if !seen[sc] {
					seen[sc] = true
					out = append(out, sc)
				}
			}
		}
	}
	return out
}

// resolveManagedClient picks the OAuth client for a managed OAuth connector:
// 1. Explicit client passed in SignInOptions,
// 2. Previously saved custom client in the server's credential,
// 3. Deployment-managed OAuth client from environment/configuration.
func (s *Service) resolveManagedClient(id, provider string, opts SignInOptions) (client, error) {
	cid := strings.TrimSpace(opts.ClientID)
	csec := strings.TrimSpace(opts.ClientSecret)
	if (cid != "") != (csec != "") {
		return client{}, fmt.Errorf("%w: both OAuth client ID and client secret are required", ErrBadRequest)
	}
	if cid != "" {
		return client{ID: cid, Secret: csec, Method: authPost}, nil
	}
	s.memMu.Lock()
	typed, ok := s.mem.clients[id]
	s.memMu.Unlock()
	if ok {
		return typed, nil
	}
	if cr, err := s.readCred(id); err == nil && cr.OAuth != nil && cr.OAuth.ClientID != "" && cr.OAuth.ClientSecret != "" {
		return client{ID: cr.OAuth.ClientID, Secret: cr.OAuth.ClientSecret, Method: authPost}, nil
	}
	if managed, ok := s.managedOAuthClient(provider); ok {
		return client{ID: managed.ClientID, Secret: managed.ClientSecret, Method: authPost}, nil
	}
	return client{}, fmt.Errorf("%w: %s OAuth client is not configured; provide custom OAuth client credentials or use manual keys", ErrOAuthFailed, providerDisplayName(provider))
}

func (s *Service) startManagedSignIn(srv Server, prov *OAuthProvider, redirectURI string, opts SignInOptions) (string, error) {
	c, err := s.resolveManagedClient(srv.ID, prov.Provider, opts)
	if err != nil {
		return "", err
	}
	ep, authServer := s.managedEndpointsOf(prov.Provider)
	var baseScopes []string
	if prov.Provider == googleProviderName {
		baseScopes = []string{"openid", "email"}
	}
	scopes := mergeScopes(baseScopes, prov.Scopes, srv.Scopes)
	if opts.ExtraScopes && len(prov.ExtraScopes) > 0 {
		scopes = mergeScopes(scopes, prov.ExtraScopes)
	}
	scopeStr := strings.Join(scopes, " ")

	au, err := url.Parse(ep.Authorize)
	if err != nil {
		return "", fmt.Errorf("%w: bad %s authorization endpoint", ErrOAuthFailed, providerDisplayName(prov.Provider))
	}
	verifier := randomString(32)
	state := randomString(32)
	q := au.Query()
	q.Set("response_type", "code")
	q.Set("client_id", c.ID)
	q.Set("redirect_uri", redirectURI)
	q.Set("code_challenge", challengeOf(verifier))
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	if scopeStr != "" {
		q.Set("scope", scopeStr)
	}
	if prov.Provider == googleProviderName {
		q.Set("access_type", "offline")
		q.Set("prompt", "consent select_account")
		q.Set("include_granted_scopes", "true")
	} else if prov.Provider == yandexProviderName {
		q.Set("force_confirm", "yes")
	}
	au.RawQuery = q.Encode()

	d := discovery{
		AuthServer: authServer,
		Authorize:  ep.Authorize,
		Token:      ep.Token,
		Scope:      scopeStr,
	}
	s.flowMu.Lock()
	defer s.flowMu.Unlock()
	s.pruneFlows()
	s.flows[state] = flow{
		serverID:    srv.ID,
		verifier:    verifier,
		redirectURI: redirectURI,
		client:      c,
		d:           d,
		managed:     prov.Provider,
		created:     s.now(),
	}
	return au.String(), nil
}

// managedCallbackProblem turns OAuth callback error codes into clear, actionable descriptions.
func managedCallbackProblem(provider, code string) string {
	name := providerDisplayName(provider)
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "access_denied":
		return name + " sign-in was declined or access was not granted"
	case "org_internal", "admin_policy_enforced":
		return name + " Workspace admin policy or app verification restricts this sign-in"
	case "redirect_uri_mismatch":
		return name + " OAuth redirect URI is not registered in the OAuth app settings"
	case "invalid_scope":
		return "Requested " + name + " OAuth scope is not enabled or requires verification"
	default:
		return fmt.Sprintf("%s OAuth failed (%s)", name, safeWord(code))
	}
}

// managedProblemOf maps check/refresh failures on a managed OAuth connector to actionable guidance.
func managedProblemOf(provider string, err error) string {
	if err == nil {
		return ""
	}
	name := providerDisplayName(provider)
	switch {
	case errors.Is(err, ErrSignInExpired):
		return name + " access was revoked or expired: sign in with " + name + " again"
	case errors.Is(err, ErrDenied):
		return name + " refused the request (missing permission or scope): reauthorize with the required scopes"
	default:
		return problemOf(err)
	}
}

// managedUserEmail reads the signed-in account's email/login from the provider's userinfo endpoint.
func (s *Service) managedUserEmail(ctx context.Context, provider, accessToken string) string {
	if accessToken == "" {
		return ""
	}
	ep, _ := s.managedEndpointsOf(provider)
	ctx, cancel := timeoutCtx(ctx)
	defer cancel()
	scheme := "Bearer "
	if provider == yandexProviderName {
		scheme = "OAuth "
	}
	res, err := s.http.Do(ctx, connections.Request{
		Method: http.MethodGet,
		URL:    ep.UserInfo,
		Header: http.Header{
			"Authorization": {scheme + accessToken},
			"Accept":        {"application/json"},
			"User-Agent":    {userAgent},
		},
	})
	if err != nil || res.Status != http.StatusOK {
		return ""
	}
	var info struct {
		Email        string `json:"email"`
		DefaultEmail string `json:"default_email"`
		Login        string `json:"login"`
	}
	if json.Unmarshal(res.Body, &info) != nil {
		return ""
	}
	for _, candidate := range []string{info.Email, info.DefaultEmail, info.Login} {
		if v := strings.TrimSpace(candidate); v != "" {
			return v
		}
	}
	return ""
}

func managedStdioEnv(prov *OAuthProvider, o *oauthCred) map[string]string {
	env := map[string]string{}
	if prov == nil || o == nil {
		return env
	}
	if prov.EnvClientID != "" && o.ClientID != "" {
		env[prov.EnvClientID] = o.ClientID
	}
	if prov.EnvClientSecret != "" && o.ClientSecret != "" {
		env[prov.EnvClientSecret] = o.ClientSecret
	}
	if prov.EnvRefreshToken != "" && o.RefreshToken != "" {
		env[prov.EnvRefreshToken] = o.RefreshToken
	}
	if prov.EnvAccessToken != "" && o.AccessToken != "" {
		env[prov.EnvAccessToken] = o.AccessToken
	}
	return env
}

// signInFailed keeps why a managed sign-in did not finish. A repeat consent (more scopes) that was declined or failed
// leaves a connection that has its credential as it was: only the answer of the sign-in says so.
func (s *Service) signInFailed(srv Server, problem string) Server {
	updated, err := s.update(srv.ID, func(x *Server) error {
		if x.State == StateOK || x.State == StateUnreachable {
			return nil
		}
		x.State, x.Problem, x.CheckedAt = StateSignIn, problem, s.now().UTC()
		return nil
	})
	if err != nil {
		return srv
	}
	return updated
}

func (s *Service) finishManagedSignIn(ctx context.Context, srv Server, fl flow, code, errParam string) (Server, error) {
	provider := fl.managed
	if errParam != "" {
		problem := managedCallbackProblem(provider, errParam)
		srv = s.signInFailed(srv, problem)
		if errParam == "access_denied" {
			return srv, fmt.Errorf("%w: %s", ErrDenied, problem)
		}
		return srv, fmt.Errorf("%w: %s", ErrOAuthFailed, problem)
	}
	if code == "" {
		return srv, fmt.Errorf("%w: no code", ErrBadRequest)
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {fl.redirectURI},
		"code_verifier": {fl.verifier},
	}
	ans, err := s.token(ctx, fl.d.Token, fl.client, form)
	if errors.Is(err, errInvalidGrant) {
		err = fmt.Errorf("%w: the authorization code was refused", ErrOAuthFailed)
	}
	if err != nil {
		return s.signInFailed(srv, managedProblemOf(provider, err)), err
	}

	// Preserve existing refresh token if provider omits it on a repeat consent.
	refreshToken := ans.RefreshToken
	if refreshToken == "" {
		if old, rerr := s.readCred(srv.ID); rerr == nil && old.OAuth != nil {
			refreshToken = old.OAuth.RefreshToken
		}
	}
	o := &oauthCred{
		ClientID:      fl.client.ID,
		ClientSecret:  fl.client.Secret,
		AuthMethod:    fl.client.Method,
		AccessToken:   ans.AccessToken,
		RefreshToken:  refreshToken,
		ExpiresAt:     s.expiry(ans.ExpiresIn),
		TokenEndpoint: fl.d.Token,
		Scope:         ans.Scope,
		AuthServer:    fl.d.AuthServer,
	}
	if o.Scope == "" {
		o.Scope = fl.d.Scope
	}
	email := s.managedUserEmail(ctx, provider, o.AccessToken)

	lock := s.refreshLock(srv.ID)
	lock.Lock()
	err = s.writeCred(srv.ID, cred{OAuth: o})
	lock.Unlock()
	if err != nil {
		return srv, err
	}

	// Verify the connection with the freshly obtained credentials.
	prov, _ := managedProviderOf(srv)
	var tools []Tool
	var cerr error
	switch srv.Transport {
	case Stdio:
		runner.drop(srv.ID)
		env := managedStdioEnv(prov, o)
		for _, f := range srv.Env {
			if env[f.Name] == "" && f.Default != "" {
				env[f.Name] = f.Default
			}
		}
		tools, cerr = s.inspectLocal(ctx, srv, env)
	case API:
		cerr = s.checkAPIWithOAuth(ctx, srv, o.AccessToken)
		tools = apiTools(srv)
	default:
		tools, cerr = s.inspect(ctx, srv, http.Header{"Authorization": {authHeaderPrefix(prov) + o.AccessToken}})
	}

	return s.update(srv.ID, func(x *Server) error {
		x.Auth = AuthOAuth
		x.Scopes = strings.Fields(o.Scope)
		if email != "" {
			x.Me = email
			if x.SeparateAccount {
				baseName := ""
				if entry, ok := catalogEntry(x.CatalogID); ok {
					baseName = entry.Name
				}
				if strings.TrimSpace(x.Name) == "" || (baseName != "" && strings.EqualFold(strings.TrimSpace(x.Name), baseName)) {
					if baseName != "" {
						x.Name = baseName + " (" + email + ")"
					} else {
						x.Name = email
					}
				}
			}
		}
		x.AuthRevision++
		s.applyCheck(x, tools, cerr)
		x.Problem = managedProblemOf(provider, cerr)
		return nil
	})
}

// checkAPIWithOAuth runs the API's read-only CheckPath authenticated with an OAuth token.
func (s *Service) checkAPIWithOAuth(ctx context.Context, srv Server, accessToken string) error {
	checkPath := srv.CheckPath
	if prov, ok := managedProviderOf(srv); ok && prov.CheckPath != "" {
		checkPath = prov.CheckPath
	}
	if checkPath == "" {
		return nil
	}
	ctx, cancel := timeoutCtx(ctx)
	defer cancel()
	a, err := s.doAPIWithBearer(ctx, srv, nil, accessToken, APIRequest{Method: http.MethodGet, Path: checkPath})
	switch {
	case err != nil:
		return err
	case a.Status == http.StatusUnauthorized:
		return fmt.Errorf("%w: %w", ErrDenied, errHTTP401)
	case a.Status == http.StatusForbidden:
		return fmt.Errorf("%w: %d", ErrDenied, a.Status)
	case a.Status >= 400:
		return fmt.Errorf("%w: answered HTTP %d", ErrUnreachable, a.Status)
	}
	return nil
}

func (s *Service) saveCustomOAuthClient(serverID, provider string, in *OAuthClientInput) error {
	if in == nil {
		return nil
	}
	cid := strings.TrimSpace(in.ClientID)
	csec := strings.TrimSpace(in.ClientSecret)
	if (cid != "") != (csec != "") {
		return fmt.Errorf("%w: both OAuth client ID and client secret are required", ErrBadRequest)
	}
	if cid == "" {
		return nil
	}
	ep, authServer := s.managedEndpointsOf(provider)
	o := &oauthCred{
		ClientID:      cid,
		ClientSecret:  csec,
		AuthMethod:    authPost,
		TokenEndpoint: ep.Token,
		AuthServer:    authServer,
	}
	old, err := s.readCred(serverID)
	if err == nil && old.OAuth != nil && old.OAuth.AccessToken != "" && s.marksOf(serverID).shared {
		// The person's other machines work with the sign-in there is: the client waits for the new one here.
		s.memMu.Lock()
		s.mem.clients[serverID] = client{ID: cid, Secret: csec, Method: authPost}
		s.memMu.Unlock()
		return nil
	}
	if err == nil && old.OAuth != nil && old.OAuth.RefreshToken != "" {
		o.RefreshToken = old.OAuth.RefreshToken
	}
	return s.writeCred(serverID, cred{OAuth: o})
}

// addManagedOAuth creates a managed-OAuth connector Server in StateSignIn ready for OAuth sign-in.
func (s *Service) addManagedOAuth(entry CatalogEntry, in AddInput) (Server, *AuthStart, error) {
	if in.AnotherAccountOf == "" {
		if existing, ok := s.byCatalogAny(entry.ID, in.Owner); ok {
			if err := s.saveCustomOAuthClient(existing.ID, entry.OAuth.Provider, in.OAuthClient); err != nil {
				return Server{}, nil, err
			}
			return existing, authStart(existing), nil
		}
	}
	srv := s.newKeyed(entry, in)
	srv.Auth = AuthOAuth
	srv.State = StateSignIn
	if entry.Transport == HTTP || entry.Transport == SSE {
		srv.URL = entry.URL
		srv.HeaderName = entry.HeaderName
	}
	if in.AnotherAccountOf != "" {
		srv.SeparateAccount = true
	}
	if err := s.saveCustomOAuthClient(srv.ID, entry.OAuth.Provider, in.OAuthClient); err != nil {
		return Server{}, nil, err
	}
	srv, err := s.keep(srv)
	if err != nil {
		return Server{}, nil, err
	}
	return srv, authStart(srv), nil
}

// wantsManagedOAuth reports whether AddInput should use the managed OAuth flow on a catalog entry that supports it.
func wantsManagedOAuth(entry CatalogEntry, in AddInput) bool {
	if entry.OAuth == nil || (entry.OAuth.Provider != googleProviderName && entry.OAuth.Provider != yandexProviderName) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(in.AuthMode)) {
	case "oauth":
		return true
	case "env", "keys", "api", "header", "token":
		return false
	default:
		// If caller supplied manual env keys or a header token, use the keyed/header path; otherwise use OAuth.
		return len(in.Env) == 0 && (in.Header == nil || strings.TrimSpace(in.Header.Value) == "")
	}
}
