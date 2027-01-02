package remotemcp

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/ratelimit"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// Only the grant is visible in account settings. Its API-token hash is random
// and never handed out. The MCP-only bearer and rotating refresh credentials
// point to that grant and cannot authenticate to the rest of the hub.
const (
	scopeNotify      = "notify"
	offline          = "offline_access"
	accessTTL        = time.Hour
	grantTTL         = 90 * 24 * time.Hour
	mcpDevice        = "Harnessly MCP"
	resourceMetadata = "/.well-known/oauth-protected-resource/mcp"
	serverMetadata   = "/.well-known/oauth-authorization-server"
)

var (
	authMethods     = []string{"none", "client_secret_post", "client_secret_basic"}
	verifierRE      = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)
	chatGPTCallback = regexp.MustCompile(`^https://chatgpt\.com/connector/oauth/[a-zA-Z0-9_-]{1,160}$`)
	errInvalidGrant = errors.New("invalid or expired MCP grant")
)

func (s *service) scopes() []string {
	scopes := []string{auth.ScopeRead, auth.ScopePrompt}
	if s.Bus != nil {
		scopes = append(scopes, auth.ScopeEvents)
	}
	if s.Notices != nil {
		scopes = append(scopes, scopeNotify)
	}
	return scopes
}

func (s *service) mountOAuth(mux *http.ServeMux) {
	pr := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		httpx.WriteJSON(w, http.StatusOK, object{
			"resource": s.base + "/mcp", "resource_name": "Harnessly",
			"authorization_servers": []string{s.base}, "scopes_supported": s.scopes(),
			"bearer_methods_supported": []string{"header"},
		})
	}
	as := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		httpx.WriteJSON(w, http.StatusOK, object{
			"issuer": s.base, "authorization_response_iss_parameter_supported": true,
			"authorization_endpoint":                s.base + "/oauth/mcp/authorize",
			"registration_endpoint":                 s.base + "/oauth/mcp/register",
			"token_endpoint":                        s.base + "/oauth/mcp/token",
			"revocation_endpoint":                   s.base + "/oauth/mcp/revoke",
			"response_types_supported":              []string{"code"},
			"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
			"token_endpoint_auth_methods_supported": authMethods,
			"code_challenge_methods_supported":      []string{"S256"},
			"scopes_supported":                      append(s.scopes(), offline),
		})
	}
	mux.HandleFunc("GET "+resourceMetadata, pr)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", pr)
	mux.HandleFunc("GET "+serverMetadata, as)
	if p := s.Config.BasePath; p != "" {
		// RFC 8414 and RFC 9728 insert the well-known prefix before a path.
		mux.HandleFunc("GET "+serverMetadata+p, as)
		mux.HandleFunc("GET /.well-known/oauth-protected-resource"+p+"/mcp", pr)
	}
	mux.Handle("POST /oauth/mcp/register", s.public("register", 30, s.register))
	mux.Handle("GET /oauth/mcp/authorize", s.public("authorize", 90, s.authorize))
	mux.Handle("POST /oauth/mcp/token", s.public("token", 240, s.exchange))
	mux.Handle("POST /oauth/mcp/revoke", s.public("revoke", 120, s.exchange))
	// These two routes alone accept a hub session, under the hub's CSRF guard.
	mux.Handle("GET /api/me/mcp/consent", s.Auth.Require(s.consent))
	mux.Handle("POST /api/me/mcp/consent", s.Auth.Require(s.decide))
}

func (s *service) public(route string, limit int, f http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if ok, wait := s.Limiter.Allow("mcp:"+route+":"+ratelimit.IPKey(s.Auth.ClientIP(r)), limit, time.Minute); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(ratelimit.RetrySeconds(wait)))
			httpx.WriteJSON(w, http.StatusTooManyRequests, object{"error": "temporarily_unavailable"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		f(w, r)
	}
}

func reject(w http.ResponseWriter, code string) {
	status := http.StatusBadRequest
	if code == "server_error" {
		status = http.StatusInternalServerError
	}
	httpx.WriteJSON(w, status, object{"error": code})
}

// The key namespace also separates client IDs (public), consent requests,
// authorization codes, access and refresh tokens. Only hashes go into storage.
func save(ctx context.Context, st store.Store, kind, key string, data any, now time.Time, ttl time.Duration) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return st.CreateChallenge(ctx, store.Challenge{ID: store.HashToken(kind + ":" + key), Kind: kind, Data: string(raw), CreatedAt: now, ExpiresAt: now.Add(ttl)})
}

func (s *service) load(ctx context.Context, kind, key string, dst any) (store.Challenge, error) {
	ch, err := s.DB.S().ChallengeByID(ctx, store.HashToken(kind+":"+key))
	if store.IsNotFound(err) {
		return ch, errInvalidGrant
	}
	if err != nil {
		return ch, err
	}
	if ch.Kind != kind || !s.Now().Before(ch.ExpiresAt) {
		return ch, errInvalidGrant
	}
	return ch, json.Unmarshal([]byte(ch.Data), dst)
}

type client struct {
	Redirects  []string `json:"redirect_uris"`
	Method     string   `json:"token_endpoint_auth_method"`
	SecretHash string   `json:"secretHash,omitempty"`
}

func (s *service) allowedCallback(raw string) bool {
	if len(raw) > 1024 || strings.ContainsAny(raw, "#\\\r\n\t") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || u.Hostname() == "" {
		return false
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		return err == nil && port > 0 && u.Scheme == "http" && u.RawQuery == ""
	}
	return raw == "https://chatgpt.com/connector_platform_oauth_redirect" || chatGPTCallback.MatchString(raw) ||
		raw == "https://claude.ai/api/mcp/auth_callback" || slices.Contains(s.Config.MCPRedirectURIs, raw)
}

func (s *service) register(w http.ResponseWriter, r *http.Request) {
	var c client
	if !httpx.IsJSON(r) || httpx.Decode(r, &c) != nil || len(c.Redirects) < 1 || len(c.Redirects) > 8 {
		reject(w, "invalid_client_metadata")
		return
	}
	for _, uri := range c.Redirects {
		if !s.allowedCallback(uri) {
			reject(w, "invalid_redirect_uri")
			return
		}
	}
	if c.Method == "" {
		c.Method = "none"
	}
	if !slices.Contains(authMethods, c.Method) {
		reject(w, "invalid_client_metadata")
		return
	}
	id := "hlmc_" + oauth2.GenerateVerifier()
	now := s.Now()
	out := object{"client_id": id, "client_id_issued_at": now.Unix(), "redirect_uris": c.Redirects,
		"token_endpoint_auth_method": c.Method, "grant_types": []string{"authorization_code", "refresh_token"},
		"response_types": []string{"code"}}
	c.SecretHash = ""
	if c.Method != "none" {
		secret := oauth2.GenerateVerifier()
		c.SecretHash = store.HashToken(secret)
		out["client_secret"] = secret
		out["client_secret_expires_at"] = now.Add(5 * 365 * 24 * time.Hour).Unix()
	}
	if err := save(r.Context(), s.DB.S(), "mcp-client", id, c, now, 5*365*24*time.Hour); err != nil {
		reject(w, "server_error")
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, out)
}

type request struct {
	ClientID, Redirect, State, Challenge, Resource string
	Scopes                                         []string
}

func single(v url.Values) bool {
	for _, values := range v {
		if len(values) != 1 {
			return false
		}
	}
	return true
}

func (s *service) authorize(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || !single(q) || len(r.URL.RawQuery) > 8192 {
		reject(w, "invalid_request")
		return
	}
	a := request{ClientID: q.Get("client_id"), Redirect: q.Get("redirect_uri"), State: q.Get("state"), Challenge: q.Get("code_challenge"), Resource: s.base + "/mcp"}
	var c client
	if _, err := s.load(r.Context(), "mcp-client", a.ClientID, &c); err != nil || !slices.Contains(c.Redirects, a.Redirect) || !s.allowedCallback(a.Redirect) {
		reject(w, "invalid_redirect_uri")
		return
	}
	challenge, err := base64.RawURLEncoding.Strict().DecodeString(a.Challenge)
	if q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || err != nil || len(challenge) != 32 || len(a.Challenge) != 43 || len(a.State) > 2048 {
		reject(w, "invalid_request")
		return
	}
	if q.Has("resource") && q.Get("resource") != a.Resource {
		reject(w, "invalid_target")
		return
	}
	allowed := append(s.scopes(), offline)
	a.Scopes = strings.Fields(q.Get("scope"))
	if len(a.Scopes) == 0 || slices.Equal(a.Scopes, []string{offline}) {
		a.Scopes = allowed
	}
	for _, sc := range a.Scopes {
		if !slices.Contains(allowed, sc) {
			reject(w, "invalid_scope")
			return
		}
	}
	if !slices.Contains(a.Scopes, auth.ScopeRead) {
		reject(w, "invalid_scope")
		return
	}
	key := oauth2.GenerateVerifier()
	if err := save(r.Context(), s.DB.S(), "mcp-consent", key, a, s.Now(), 10*time.Minute); err != nil {
		reject(w, "server_error")
		return
	}
	http.Redirect(w, r, s.base+"/connect?mcp="+key, http.StatusFound)
}

func (s *service) pending(r *http.Request, p *auth.Principal, key string) (request, store.Challenge, error) {
	var a request
	if !s.Auth.ClientAPIOn(r.Context(), p.User) {
		return a, store.Challenge{}, httpx.New(http.StatusForbidden, "client_api_off", "Доступ внешних приложений отключён администратором")
	}
	ch, err := s.load(r.Context(), "mcp-consent", key, &a)
	if err != nil || a.Resource != s.base+"/mcp" || !s.allowedCallback(a.Redirect) {
		return a, ch, httpx.ErrExpired
	}
	return a, ch, nil
}

func (s *service) consent(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	a, _, err := s.pending(r, p, r.URL.Query().Get("id"))
	if err != nil {
		return err
	}
	u, _ := url.Parse(a.Redirect)
	var scopes []string
	for _, sc := range s.scopes() {
		if sc == scopeNotify && !s.bellOn(r.Context(), p) {
			continue
		}
		if slices.Contains(a.Scopes, sc) {
			scopes = append(scopes, sc)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, object{"client": u.Host, "account": p.User.Email, "scopes": scopes, "offline": slices.Contains(a.Scopes, offline)})
	return nil
}

type credential struct {
	ClientID, Resource, GrantID string
	Redirect, Challenge         string `json:",omitempty"`
}

func (s *service) decide(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		ID, Account string
		Allow       bool
		Scopes      []string
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	a, ch, err := s.pending(r, p, in.ID)
	if err != nil {
		return err
	}
	if in.Account != p.User.Email {
		return httpx.ErrForbidden
	}
	u, _ := url.Parse(a.Redirect)
	q := u.Query()
	q.Set("iss", s.base)
	if a.State != "" {
		q.Set("state", a.State)
	}
	now := s.Now()
	grant := store.APIToken{ID: store.NewID(), UserID: p.User.ID, TokenHash: store.HashToken(oauth2.GenerateVerifier()), Device: mcpDevice,
		Client: u.Host, CreatedAt: now, LastUsedAt: now, ExpiresAt: now.Add(2 * time.Minute), IP: s.Auth.ClientIP(r)}
	if in.Allow {
		scopes := []string{auth.ScopeRead}
		for _, sc := range in.Scopes {
			if !slices.Contains(a.Scopes, sc) || !slices.Contains(s.scopes(), sc) || sc == scopeNotify && !s.bellOn(r.Context(), p) {
				return httpx.ErrForbidden
			}
			if !slices.Contains(scopes, sc) {
				scopes = append(scopes, sc)
			}
		}
		if slices.Contains(a.Scopes, offline) {
			scopes = append(scopes, offline)
		}
		grant.Scopes = strings.Join(scopes, " ")
	}
	ctx := r.Context()
	err = s.DB.Tx(ctx, func(st store.Store) error {
		ok, err := st.ConsumeChallenge(ctx, ch.ID)
		if err != nil {
			return err
		}
		if !ok {
			return httpx.ErrExpired
		}
		if !in.Allow {
			q.Set("error", "access_denied")
			return nil
		}
		if err := st.CreateAPIToken(ctx, grant); err != nil {
			return err
		}
		code := oauth2.GenerateVerifier()
		q.Set("code", code)
		return save(ctx, st, "mcp-code", code, credential{ClientID: a.ClientID, Resource: a.Resource, GrantID: grant.ID, Redirect: a.Redirect, Challenge: a.Challenge}, now, 2*time.Minute)
	})
	if err != nil {
		return err
	}
	if in.Allow {
		s.Auth.Audit(ctx, p.User.ID, "mcp_granted", r, grant.ID+" "+grant.Client+" "+grant.Scopes)
	}
	u.RawQuery = q.Encode()
	httpx.WriteJSON(w, http.StatusOK, object{"redirect": u.String()})
	return nil
}

func (s *service) authenticateClient(r *http.Request) (string, bool) {
	id, secret := r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	method := "none"
	if r.Header.Get("Authorization") != "" {
		user, pw, ok := r.BasicAuth()
		if !ok || secret != "" || id != "" && id != user {
			return "", false
		}
		id, secret, method = user, pw, "client_secret_basic"
	} else if secret != "" {
		method = "client_secret_post"
	}
	var c client
	_, err := s.load(r.Context(), "mcp-client", id, &c)
	return id, err == nil && method == c.Method && (method == "none" || subtle.ConstantTimeCompare([]byte(c.SecretHash), []byte(store.HashToken(secret))) == 1)
}

func (s *service) grant(ctx context.Context, id string) (*auth.Principal, error) {
	t, err := s.DB.S().APITokenByID(ctx, id)
	if store.IsNotFound(err) {
		return nil, errInvalidGrant
	}
	if err != nil {
		return nil, err
	}
	if t.Device != mcpDevice || t.RevokedAt != nil || !s.Now().Before(t.ExpiresAt) {
		return nil, errInvalidGrant
	}
	u, err := s.DB.S().UserByID(ctx, t.UserID)
	if store.IsNotFound(err) {
		return nil, errInvalidGrant
	}
	if err != nil {
		return nil, err
	}
	if u.DisabledAt != nil || !s.Auth.ClientAPIOn(ctx, u) {
		return nil, errInvalidGrant
	}
	return &auth.Principal{User: u, Token: &t}, nil
}

func (s *service) exchange(w http.ResponseWriter, r *http.Request) {
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if typ != "application/x-www-form-urlencoded" || r.ParseForm() != nil || !single(r.PostForm) {
		reject(w, "invalid_request")
		return
	}
	id, ok := s.authenticateClient(r)
	if !ok {
		reject(w, "invalid_client")
		return
	}
	f, ctx := r.PostForm, r.Context()
	kind, key := "mcp-code", f.Get("code")
	revoke := r.URL.Path == "/oauth/mcp/revoke"
	switch {
	case revoke:
		kind, key = "mcp-access", f.Get("token")
		if strings.HasPrefix(key, "hlmr_") {
			kind = "mcp-refresh"
		}
	case f.Get("grant_type") == "refresh_token":
		kind, key = "mcp-refresh", f.Get("refresh_token")
	case f.Get("grant_type") != "authorization_code":
		reject(w, "unsupported_grant_type")
		return
	}
	var c credential
	ch, err := s.load(ctx, kind, key, &c)
	if err != nil || c.ClientID != id || c.Resource != s.base+"/mcp" {
		if revoke {
			w.WriteHeader(http.StatusOK)
			return
		}
		reject(w, "invalid_grant")
		return
	}
	if f.Has("resource") && f.Get("resource") != c.Resource {
		reject(w, "invalid_target")
		return
	}
	p, err := s.grant(ctx, c.GrantID)
	if revoke {
		if err == nil {
			if _, err = s.DB.S().RevokeAPIToken(ctx, p.User.ID, c.GrantID, s.Now()); err != nil {
				reject(w, "server_error")
				return
			}
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	if err != nil {
		reject(w, "invalid_grant")
		return
	}
	if kind == "mcp-code" {
		v := f.Get("code_verifier")
		if f.Get("redirect_uri") != c.Redirect || !s.allowedCallback(c.Redirect) || !verifierRE.MatchString(v) ||
			subtle.ConstantTimeCompare([]byte(c.Challenge), []byte(oauth2.S256ChallengeFromVerifier(v))) != 1 {
			reject(w, "invalid_grant")
			return
		}
	}
	c.Challenge, c.Redirect = "", ""
	now := s.Now()
	access := "hlma_" + oauth2.GenerateVerifier()
	refresh := "hlmr_" + oauth2.GenerateVerifier()
	out := object{"access_token": access, "token_type": "Bearer", "expires_in": int(accessTTL.Seconds()), "scope": p.Token.Scopes}
	lifetime := accessTTL
	if p.Can(offline) {
		lifetime = grantTTL
		out["refresh_token"] = refresh
	}
	// The spent refresh row survives until expiry for replay detection.
	reused := false
	err = s.DB.Tx(ctx, func(st store.Store) error {
		_, used, err := st.TakeAttempt(ctx, ch.ID, 1)
		if err != nil {
			return err
		}
		if !used {
			reused = true
			if kind == "mcp-refresh" {
				_, err = st.RevokeAPIToken(ctx, p.User.ID, c.GrantID, now)
			}
			return err
		}
		if err = st.TouchAPIToken(ctx, c.GrantID, now, now.Add(lifetime)); err != nil {
			return err
		}
		if err = save(ctx, st, "mcp-access", access, c, now, accessTTL); err != nil {
			return err
		}
		if p.Can(offline) {
			return save(ctx, st, "mcp-refresh", refresh, c, now, grantTTL)
		}
		return nil
	})
	if err != nil {
		reject(w, "server_error")
		return
	}
	if reused {
		reject(w, "invalid_grant")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}
