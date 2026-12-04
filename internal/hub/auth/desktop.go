package auth

import (
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"golang.org/x/oauth2"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

const (
	DesktopAuthorizePath = "/api/auth/desktop/authorize"
	DesktopExchangePath  = "/api/auth/desktop/exchange"
	desktopChallengeKind = "desktop-session"
	desktopCodeTTL       = 90 * time.Second
)

var desktopConsent = template.Must(template.New("desktop-consent").Parse(`<!doctype html>
<html lang="en"><meta charset="utf-8"><title>Sign in to the desktop app</title>
<h1>Sign in to the desktop app</h1>
<p>Continue as <strong>{{.Email}}</strong> on <strong>{{.Hub}}</strong>.</p>
<form>
<input type="hidden" name="challenge" value="{{.Challenge}}">
<input type="hidden" name="state" value="{{.State}}">
<input type="hidden" name="port" value="{{.Port}}">
<button type="submit">Continue</button>
<button type="button" id="switch">Use another account</button>
</form>
<p role="status"></p>
<script nonce="{{.Nonce}}">
const form = document.querySelector("form");
const status = document.querySelector("[role=status]");
async function post(path, body) {
  const response = await fetch(path, {
    method: "POST",
    headers: {"Content-Type": "application/json"},
    body: JSON.stringify(body)
  });
  if (!response.ok) throw new Error("The hub could not finish sign-in. Please try again.");
  return response;
}
form.addEventListener("submit", async (event) => {
  event.preventDefault();
  try {
    const response = await post(location.pathname, Object.fromEntries(new FormData(form)));
    location.href = (await response.json()).redirect;
  } catch (error) {
    status.textContent = error.message;
  }
});
document.querySelector("#switch").addEventListener("click", async () => {
  try {
    await post(location.pathname.replace(/\/desktop\/authorize$/, "/logout"), {});
    location.reload();
  } catch (error) {
    status.textContent = error.message;
  }
});
</script></html>`))

type desktopRequest struct {
	Challenge string `json:"challenge"`
	State     string `json:"state"`
	Port      string `json:"port"`
}

func desktopNonce(value string) bool {
	b, err := base64.RawURLEncoding.DecodeString(value)
	return err == nil && len(b) == 32 && base64.RawURLEncoding.EncodeToString(b) == value
}

func (d desktopRequest) valid() bool {
	port, err := strconv.ParseUint(d.Port, 10, 16)
	return err == nil && port > 0 && strconv.FormatUint(port, 10) == d.Port &&
		desktopNonce(d.State) && desktopNonce(d.Challenge)
}

func (s *Service) desktopConsent(w http.ResponseWriter, r *http.Request) error {
	query := r.URL.Query()
	data := desktopRequest{Challenge: query.Get("challenge"), State: query.Get("state"), Port: query.Get("port")}
	if !data.valid() {
		return httpx.Invalid("request", "Invalid desktop sign-in request")
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	p, err := s.Authenticate(r)
	if err != nil {
		return err
	}
	if p == nil {
		next := s.cfg.BasePath + DesktopAuthorizePath + "?" + r.URL.RawQuery
		http.Redirect(w, r, "/signin?"+url.Values{"next": {next}}.Encode(), http.StatusFound)
		return nil
	}
	nonce := newToken()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'")
	return desktopConsent.Execute(w, struct {
		desktopRequest
		Nonce, Email, Hub string
	}{data, nonce, p.User.Email, s.cfg.RPName})
}

func (s *Service) desktopAuthorize(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var data desktopRequest
	if err := httpx.Decode(r, &data); err != nil {
		return err
	}
	if !data.valid() {
		return httpx.Invalid("request", "Invalid desktop sign-in request")
	}
	if err := s.limitSignin(r); err != nil {
		return err
	}
	now, code := s.now().UTC(), newToken()
	err := s.db.S().CreateChallenge(r.Context(), store.Challenge{
		ID: store.HashToken(code), Kind: desktopChallengeKind, Data: p.Session.TokenHash,
		CodeHash: data.Challenge, CreatedAt: now, ExpiresAt: now.Add(desktopCodeTTL), IP: s.ClientIP(r),
	})
	if err != nil {
		return err
	}
	// The only redirect is to the app's ephemeral IPv4 loopback listener.
	redirect := url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", data.Port), Path: "/callback"}
	redirect.RawQuery = url.Values{"state": {data.State}, "code": {code}}.Encode()
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"redirect": redirect.String()})
	return nil
}

func (s *Service) desktopExchange(w http.ResponseWriter, r *http.Request) error {
	var input struct{ Code, Verifier string }
	if err := httpx.Decode(r, &input); err != nil {
		return err
	}
	if !desktopNonce(input.Code) || !desktopNonce(input.Verifier) {
		return httpx.ErrUnauthenticated
	}
	if err := s.limitSignin(r); err != nil {
		return err
	}
	ctx, st := r.Context(), s.db.S()
	ch, err := st.ChallengeByID(ctx, store.HashToken(input.Code))
	if errors.Is(err, store.ErrNotFound) {
		return httpx.ErrUnauthenticated
	}
	if err != nil {
		return err
	}
	if ch.Kind != desktopChallengeKind || !s.now().Before(ch.ExpiresAt) ||
		subtle.ConstantTimeCompare([]byte(oauth2.S256ChallengeFromVerifier(input.Verifier)), []byte(ch.CodeHash)) != 1 {
		return httpx.ErrUnauthenticated
	}
	p, err := s.principalFor(ctx, ch.Data, KindHub)
	if err != nil {
		return err
	}
	if p == nil {
		return httpx.ErrUnauthenticated
	}
	consumed, err := st.ConsumeChallenge(ctx, ch.ID)
	if err != nil {
		return err
	}
	if !consumed {
		return httpx.ErrUnauthenticated
	}
	if err := s.startSession(ctx, w, r, p.User, "desktop"); err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.NoContent(w)
	return nil
}
