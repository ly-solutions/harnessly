package auth

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/oauth2"
)

func TestDesktopSSO(t *testing.T) {
	e := newEnv(t)
	systemBrowser := e.client
	desktop := e.newClient()
	verifier := oauth2.GenerateVerifier()
	request := desktopRequest{
		Challenge: oauth2.S256ChallengeFromVerifier(verifier), State: newToken(), Port: "49200",
	}
	query := url.Values{"challenge": {request.Challenge}, "state": {request.State}, "port": {request.Port}}
	path := DesktopAuthorizePath + "?" + query.Encode()
	if r := e.get(path); r.StatusCode != http.StatusFound || !strings.HasPrefix(r.Header.Get("Location"), "/signin?") {
		t.Fatalf("anonymous consent: %d %q", r.StatusCode, r.Header.Get("Location"))
	}
	person := e.signIn("desktop@example.org")
	if r := e.get(path); r.StatusCode != http.StatusOK || !strings.Contains(string(r.Body), person.User.Email) {
		t.Fatalf("consent: %d %s", r.StatusCode, r.Body)
	}
	if r := e.post(DesktopAuthorizePath, request, "Sec-Fetch-Site", "cross-site"); r.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin consent: %d", r.StatusCode)
	}
	bad := request
	bad.Port = "443@example.org"
	if r := e.post(DesktopAuthorizePath, bad); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid redirect port: %d", r.StatusCode)
	}
	var reply struct{ Redirect string }
	r := e.post(DesktopAuthorizePath, request)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("authorize: %d %s", r.StatusCode, r.Body)
	}
	r.json(&reply)
	redirect, err := url.Parse(reply.Redirect)
	if err != nil || redirect.Host != "127.0.0.1:49200" || redirect.Scheme != "http" ||
		redirect.Path != "/callback" || redirect.Query().Get("state") != request.State {
		t.Fatalf("invalid loopback redirect: %s (%v)", reply.Redirect, err)
	}
	code := redirect.Query().Get("code")
	exchange := func(verifier string) response {
		return e.do(desktop, "POST", DesktopExchangePath, map[string]string{"code": code, "verifier": verifier})
	}
	if r := exchange(oauth2.GenerateVerifier()); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong verifier: %d", r.StatusCode)
	}
	if r := e.do(desktop, "GET", "/api/me", nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthorized desktop already has a session: %d", r.StatusCode)
	}
	if r := exchange(verifier); r.StatusCode != http.StatusNoContent || len(r.Cookies()) != 1 || !r.Cookies()[0].HttpOnly {
		t.Fatalf("desktop exchange: %d", r.StatusCode)
	}
	if r := exchange(verifier); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replayed code: %d", r.StatusCode)
	}
	if r := e.do(systemBrowser, "POST", "/api/auth/logout", nil, "Content-Type", "application/json"); r.StatusCode != http.StatusNoContent {
		t.Fatalf("browser logout: %d", r.StatusCode)
	}
	if r := e.do(desktop, "GET", "/api/me", nil); r.StatusCode != http.StatusOK || !strings.Contains(string(r.Body), person.User.Email) {
		t.Fatalf("desktop session: %d %s", r.StatusCode, r.Body)
	}
}

func TestDesktopSSOAccountsOnOneHub(t *testing.T) {
	e := newEnv(t)
	signInDesktop := func(email string) *http.Client {
		systemBrowser := e.newClient()
		desktop := e.newClient()
		e.signInWith(systemBrowser, email)
		verifier := oauth2.GenerateVerifier()
		data := desktopRequest{
			Challenge: oauth2.S256ChallengeFromVerifier(verifier), State: newToken(), Port: "49200",
		}
		authorization := e.do(systemBrowser, "POST", DesktopAuthorizePath, data)
		if authorization.StatusCode != http.StatusOK {
			t.Fatalf("authorize %s: %d", email, authorization.StatusCode)
		}
		var reply struct{ Redirect string }
		authorization.json(&reply)
		redirect, err := url.Parse(reply.Redirect)
		if err != nil {
			t.Fatal(err)
		}
		response := e.do(desktop, "POST", DesktopExchangePath, map[string]string{
			"code": redirect.Query().Get("code"), "verifier": verifier,
		})
		if response.StatusCode != http.StatusNoContent {
			t.Fatalf("exchange %s: %d", email, response.StatusCode)
		}
		return desktop
	}
	alice := signInDesktop("alice@example.org")
	bob := signInDesktop("bob@example.org")
	for client, email := range map[*http.Client]string{alice: "alice@example.org", bob: "bob@example.org"} {
		var account struct{ User UserView }
		response := e.do(client, "GET", "/api/me", nil)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("desktop me: %d", response.StatusCode)
		}
		response.json(&account)
		if account.User.Email != email {
			t.Fatalf("desktop session for %s authenticated a different account", email)
		}
	}
}
