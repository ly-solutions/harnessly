// Package hookauth checks that an incoming webhook comes from its service: the presets (GitHub, GitLab, Grafana,
// Alertmanager, Sentry, any JSON) and their signatures or tokens, compared in constant time. The hub checks a managed
// webhook with it (docs/hub/sources.md «Вебхуки»); a machine checks its own, unmanaged one with the same code
// (internal/connectors/webhook). It knows nothing of where the secret is kept.
package hookauth

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Presets of the services it understands.
const (
	PresetGitHub       = "github"
	PresetGitLab       = "gitlab"
	PresetGrafana      = "grafana"
	PresetAlertmanager = "alertmanager"
	PresetSentry       = "sentry"
	PresetJSON         = "json"
)

// How a service proves a request is its own, for the presets that let the person choose.
const (
	AuthHeader = "header"
	AuthPath   = "path"
)

// Skew is how far a signed timestamp may be from now (Sentry, Grafana): an older request is a replay.
const Skew = 5 * time.Minute

// Known says preset is one of the presets.
func Known(preset string) bool {
	switch preset {
	case PresetGitHub, PresetGitLab, PresetGrafana, PresetAlertmanager, PresetSentry, PresetJSON:
		return true
	}
	return false
}

// PathAuth says the secret is the last part of the address (a sender that cannot sign or set a header).
func PathAuth(preset, auth string) bool {
	switch preset {
	case PresetGrafana, PresetAlertmanager, PresetJSON:
		return auth == AuthPath
	}
	return false
}

// SecretKey is the name of the field that holds the secret a preset signs with: Sentry signs with its integration's
// own Client Secret.
func SecretKey(preset string) string {
	if preset == PresetSentry {
		return "clientSecret"
	}
	return "secret"
}

// Headers are what the presets read: nothing else of a request is passed on or kept.
var Headers = []string{"Content-Type", "User-Agent", "Authorization",
	"X-Hub-Signature-256", "X-GitHub-Event", "X-GitHub-Delivery",
	"X-Gitlab-Token", "X-Gitlab-Event", "X-Gitlab-Event-UUID", "Idempotency-Key",
	"X-Grafana-Alerting-Signature", "X-Grafana-Alerting-Signature-Timestamp",
	"Sentry-Hook-Signature", "Sentry-Hook-Timestamp", "Sentry-Hook-Resource", "Request-ID",
	"X-Signature-256", "X-Signature", "X-Webhook-Signature", "X-Request-Id", "X-Delivery-Id"}

// deliveryHeaders name a delivery: the same id again is the service sending the same request again.
var deliveryHeaders = []string{"X-GitHub-Delivery", "X-Gitlab-Event-UUID", "Request-ID", "Idempotency-Key", "X-Request-Id", "X-Delivery-Id"}

// DeliveryID is the service's own id of the delivery ("Header:value"), "" when it sends none.
func DeliveryID(h http.Header) string {
	for _, name := range deliveryHeaders {
		if v := strings.TrimSpace(h.Get(name)); v != "" {
			return name + ":" + v
		}
	}
	return ""
}

// Verify checks a request by the secret of its preset. path is the secret the address carried ("" for none); a preset
// that takes the secret in the address is proved by it alone, any other refuses an address with one. Any failure is
// false, without saying which part was wrong.
func Verify(preset, auth, secret string, h http.Header, body []byte, path string, now time.Time) bool {
	if secret == "" || !Known(preset) {
		return false
	}
	if PathAuth(preset, auth) {
		return Equal(path, secret)
	}
	if path != "" {
		return false
	}
	return VerifyHeaders(preset, secret, h, body, now)
}

// VerifyHeaders checks the signature or the token a preset carries in its headers.
func VerifyHeaders(preset, secret string, h http.Header, body []byte, now time.Time) bool {
	if secret == "" {
		return false
	}
	switch preset {
	case PresetGitHub:
		got, ok := strings.CutPrefix(h.Get("X-Hub-Signature-256"), "sha256=")
		return ok && Signed(secret, body, got)
	case PresetGitLab:
		return Equal(h.Get("X-Gitlab-Token"), secret)
	case PresetSentry:
		return Fresh(h.Get("Sentry-Hook-Timestamp"), now) && Signed(secret, body, h.Get("Sentry-Hook-Signature"))
	case PresetGrafana:
		if sig := h.Get("X-Grafana-Alerting-Signature"); sig != "" {
			if ts := h.Get("X-Grafana-Alerting-Signature-Timestamp"); ts != "" {
				return Fresh(ts, now) && Signed(secret, append([]byte(ts+":"), body...), sig)
			}
			return Signed(secret, body, sig)
		}
		return Bearer(h, secret)
	case PresetAlertmanager:
		return Bearer(h, secret)
	case PresetJSON:
		for _, name := range []string{"X-Signature-256", "X-Hub-Signature-256", "X-Signature", "X-Webhook-Signature"} {
			if sig := h.Get(name); sig != "" {
				return Signed(secret, body, strings.TrimPrefix(sig, "sha256="))
			}
		}
		return Bearer(h, secret)
	}
	return false
}

// Equal compares a given secret with the kept one in constant time; an empty one is never equal.
func Equal(a, b string) bool {
	return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// Bearer checks Authorization: Bearer <secret>.
func Bearer(h http.Header, secret string) bool {
	got, ok := strings.CutPrefix(h.Get("Authorization"), "Bearer ")
	return ok && Equal(strings.TrimSpace(got), secret)
}

// Signed checks an HMAC-SHA256 of body, given in hex or base64.
func Signed(secret string, body []byte, given string) bool {
	given = strings.TrimSpace(given)
	if given == "" {
		return false
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	want := m.Sum(nil)
	if raw, err := hex.DecodeString(given); err == nil {
		return hmac.Equal(raw, want)
	}
	if raw, err := base64.StdEncoding.DecodeString(given); err == nil {
		return hmac.Equal(raw, want)
	}
	return false
}

// Fresh says a signed timestamp (unix seconds or milliseconds) is near now; an absent one is not.
func Fresh(ts string, now time.Time) bool {
	n, err := strconv.ParseFloat(strings.TrimSpace(ts), 64)
	if err != nil || n <= 0 {
		return false
	}
	if n > 1e12 {
		n /= 1000
	}
	at := time.Unix(int64(n), 0)
	return at.After(now.Add(-Skew)) && at.Before(now.Add(Skew))
}

// RouteToken is the secret part of a managed webhook's address (/hook/t/<source>/<token>): derived from the secret the
// service signs with and the source, so it changes with the secret and opens no other source. 64 hex.
func RouteToken(secret, source string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte("harnessly-hook-route/v1\n" + source))
	return hex.EncodeToString(m.Sum(nil))
}
