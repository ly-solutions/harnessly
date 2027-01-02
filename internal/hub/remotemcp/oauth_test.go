package remotemcp_test

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
)

type obj = map[string]any

const callback = "https://chatgpt.com/connector_platform_oauth_redirect"

type client struct {
	s                                              *hubtest.Stack
	owner                                          *hubtest.Person
	id, verifier, requestID, code, access, refresh string
}

func setup(t *testing.T) (*hubtest.Stack, *hubtest.Person) {
	t.Helper()
	s := hubtest.New(t, hubtest.Env("HUB_EVENT_BUS", "on"), hubtest.Env("HUB_FEATURES_FORCE", "runtime.fleet"))
	p := s.SignIn("owner@example.com")
	for _, feature := range []string{"client-api", "hub-notices"} {
		if err := s.Hub.Switches.Set(t.Context(), feature, p.Email, "*", true, "", "test"); err != nil {
			t.Fatal(err)
		}
	}
	return s, p
}

func begin(t *testing.T, p *hubtest.Person, scope string) *client {
	t.Helper()
	app := p.S.Browser()
	res := app.Do("POST", "/oauth/mcp/register", obj{"redirect_uris": []string{callback}, "token_endpoint_auth_method": "none", "client_name": "untrusted name"})
	if res.Code != 201 {
		t.Fatalf("register: %d", res.Code)
	}
	var c struct {
		ID string `json:"client_id"`
	}
	res.JSON(&c)
	a := &client{s: p.S, owner: p, id: c.ID, verifier: oauth2.GenerateVerifier()}
	q := url.Values{"client_id": {a.id}, "response_type": {"code"}, "state": {"client-state"}, "redirect_uri": {callback}, "code_challenge_method": {"S256"}, "code_challenge": {oauth2.S256ChallengeFromVerifier(a.verifier)}, "resource": {p.S.URL + "/mcp"}, "scope": {scope}}
	res = app.Do("GET", "/oauth/mcp/authorize?"+q.Encode(), nil)
	if res.Code != 302 {
		t.Fatalf("authorize: %d", res.Code)
	}
	u, err := url.Parse(res.Header.Get("Location"))
	if err != nil || u.Path != "/connect" || u.Query().Get("mcp") == "" {
		t.Fatal("missing consent page")
	}
	a.requestID = u.Query().Get("mcp")
	return a
}

func (c *client) decide(scopes []string, allow bool) hubtest.Resp {
	return c.owner.Do("POST", "/api/me/mcp/consent", obj{"id": c.requestID, "account": c.owner.Email, "allow": allow, "scopes": scopes})
}

func (c *client) approve(t *testing.T, scopes ...string) {
	t.Helper()
	res := c.owner.Do("GET", "/api/me/mcp/consent?id="+c.requestID, nil)
	if res.Code != 200 || !strings.Contains(string(res.Body), "chatgpt.com") || strings.Contains(string(res.Body), "untrusted name") {
		t.Fatalf("consent: %d", res.Code)
	}
	res = c.decide(scopes, true)
	if res.Code != 200 {
		t.Fatalf("approval: %d", res.Code)
	}
	var dest struct{ Redirect string }
	res.JSON(&dest)
	u, err := url.Parse(dest.Redirect)
	if err != nil || u.Host != "chatgpt.com" || u.Query().Get("state") != "client-state" || u.Query().Get("iss") != c.s.URL || u.Query().Get("code") == "" {
		t.Fatal("wrong callback or missing code")
	}
	c.code = u.Query().Get("code")
}

func (c *client) token(form url.Values) hubtest.Resp {
	form.Set("client_id", c.id)
	return c.s.Browser().Do("POST", "/oauth/mcp/token", form.Encode(), "Content-Type", "application/x-www-form-urlencoded")
}

func (c *client) redeem(verifier string) hubtest.Resp {
	return c.token(url.Values{"grant_type": {"authorization_code"}, "code": {c.code}, "code_verifier": {verifier}, "redirect_uri": {callback}, "resource": {c.s.URL + "/mcp"}})
}

func (c *client) setTokens(t *testing.T, res hubtest.Resp) {
	t.Helper()
	var data struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
	}
	if res.Code != 200 || json.Unmarshal(res.Body, &data) != nil || data.Access == "" || data.Refresh == "" {
		t.Fatalf("token: %d", res.Code)
	}
	c.access, c.refresh = data.Access, data.Refresh
}

func connect(t *testing.T, owner *hubtest.Person, scopes ...string) *client {
	t.Helper()
	c := begin(t, owner, "")
	c.approve(t, scopes...)
	c.setTokens(t, c.redeem(c.verifier))
	return c
}

func (c *client) ping(token string) int {
	return c.s.Browser().Do("POST", "/mcp", obj{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": obj{"protocolVersion": "2025-11-25", "capabilities": obj{}, "clientInfo": obj{"name": "test", "version": "1"}}}, "Authorization", "Bearer "+token, "Accept", "application/json, text/event-stream").Code
}

func TestRemoteMCPAuth(t *testing.T) {
	s, p := setup(t)
	for _, path := range []string{"/.well-known/oauth-authorization-server", "/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		res := s.Browser().Do("GET", path, nil)
		if res.Code != 200 || !strings.Contains(string(res.Body), s.URL) {
			t.Fatalf("metadata %s: %d", path, res.Code)
		}
	}
	r := p.Do("POST", "/mcp", obj{})
	if r.Code != 401 || !strings.Contains(r.Header.Get("WWW-Authenticate"), s.URL+"/.well-known/oauth-protected-resource/mcp") {
		t.Fatal("a browser cookie must never authorize MCP")
	}
	if p.Do("GET", "/mcp", nil, "Origin", "https://unrelated.example.com").Code != 403 {
		t.Fatal("foreign origin accepted")
	}
	for _, uri := range []string{"http://example.com/cb", "https://chatgpt.com.example.com/cb", "http://127.0.0.1:8282/cb#fragment", "https://user@claude.ai/api/mcp/auth_callback"} {
		if p.Do("POST", "/oauth/mcp/register", obj{"redirect_uris": []string{uri}}).Code != 400 {
			t.Fatal("unexpected callback", uri)
		}
	}
	for _, uri := range []string{"https://claude.ai/api/mcp/auth_callback", "http://127.0.0.1:3456/callback", "https://chatgpt.com/connector/oauth/abc-def"} {
		if p.Do("POST", "/oauth/mcp/register", obj{"redirect_uris": []string{uri}}).Code != 201 {
			t.Fatal("unsupported callback", uri)
		}
	}
	denied := begin(t, p, "read")
	if denied.decide([]string{"prompt"}, true).Code != 403 {
		t.Fatal("scope escalation")
	}
	if r := denied.decide(nil, false); r.Code != 200 || !strings.Contains(string(r.Body), "access_denied") {
		t.Fatal("denial")
	}
	if denied.decide(nil, true).Code == 200 {
		t.Fatal("consent reused")
	}
	c := begin(t, p, "read offline_access")
	c.approve(t)
	if c.redeem(oauth2.GenerateVerifier()).Code != 400 {
		t.Fatal("wrong verifier")
	}
	if c.token(url.Values{"grant_type": {"authorization_code"}, "code": {c.code}, "redirect_uri": {callback}, "code_verifier": {c.verifier}, "resource": {"https://example.com/mcp"}}).Code != 400 {
		t.Fatal("wrong audience")
	}
	c.setTokens(t, c.redeem(c.verifier))
	if c.redeem(c.verifier).Code == 200 {
		t.Fatal("code replay")
	}
	if s.Browser().Do("GET", "/api/client/v1/me", nil, "Authorization", "Bearer "+c.access).Code != 401 {
		t.Fatal("MCP token worked outside resource")
	}
	if c.ping(c.refresh) != 401 || c.ping(c.access) != 200 {
		t.Fatal("credential confusion")
	}
	s.Clock.Advance(61 * time.Minute)
	if c.ping(c.access) != 401 {
		t.Fatal("expired access token")
	}
	refresh := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {c.refresh}}
	c.setTokens(t, c.token(refresh))
	if c.ping(c.access) != 200 || c.token(refresh).Code != 400 || c.ping(c.access) != 401 {
		t.Fatal("refresh replay did not invalidate grant")
	}
	c = connect(t, p)
	var list struct{ Tokens []struct{ ID string } }
	p.Do("GET", "/api/me/tokens", nil).JSON(&list)
	if len(list.Tokens) != 1 || p.Do("DELETE", "/api/me/tokens/"+list.Tokens[0].ID, nil).Code != 204 || c.ping(c.access) != 401 {
		t.Fatal("revocation")
	}
	c = connect(t, p)
	if err := s.Hub.Switches.Set(t.Context(), "client-api", p.Email, "*", false, "", "test"); err != nil {
		t.Fatal(err)
	}
	if c.ping(c.access) != 401 || begin(t, p, "read").decide(nil, true).Code != 403 {
		t.Fatal("client API kill switch ignored")
	}
	if strings.Contains(s.Logs.String(), c.access) || strings.Contains(s.Logs.String(), c.refresh) {
		t.Fatal("credentials in logs")
	}
}
