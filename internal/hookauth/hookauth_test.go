package hookauth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"testing"
	"time"
)

func hexSig(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

func TestVerifyPresets(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	body := []byte(`{"a":1}`)
	ts := strconv.FormatInt(now.Unix(), 10)
	old := strconv.FormatInt(now.Add(-10*time.Minute).Unix(), 10)
	h := func(kv ...string) http.Header {
		out := http.Header{}
		for i := 0; i+1 < len(kv); i += 2 {
			out.Set(kv[i], kv[i+1])
		}
		return out
	}
	for name, tc := range map[string]struct {
		preset, auth, path string
		h                  http.Header
		want               bool
	}{
		"github":            {PresetGitHub, "", "", h("X-Hub-Signature-256", "sha256="+hexSig("k", body)), true},
		"github wrong":      {PresetGitHub, "", "", h("X-Hub-Signature-256", "sha256="+hexSig("x", body)), false},
		"github with path":  {PresetGitHub, "", "k", h("X-Hub-Signature-256", "sha256="+hexSig("k", body)), false},
		"gitlab":            {PresetGitLab, "", "", h("X-Gitlab-Token", "k"), true},
		"sentry":            {PresetSentry, "", "", h("Sentry-Hook-Timestamp", ts, "Sentry-Hook-Signature", hexSig("k", body)), true},
		"sentry stale":      {PresetSentry, "", "", h("Sentry-Hook-Timestamp", old, "Sentry-Hook-Signature", hexSig("k", body)), false},
		"grafana signed":    {PresetGrafana, "", "", h("X-Grafana-Alerting-Signature", hexSig("k", append([]byte(ts+":"), body...)), "X-Grafana-Alerting-Signature-Timestamp", ts), true},
		"grafana bearer":    {PresetGrafana, "", "", h("Authorization", "Bearer k"), true},
		"alertmanager path": {PresetAlertmanager, AuthPath, "k", nil, true},
		"alertmanager none": {PresetAlertmanager, AuthPath, "", nil, false},
		"json signature":    {PresetJSON, "", "", h("X-Signature", hexSig("k", body)), true},
		"unknown":           {"other", "", "", h("Authorization", "Bearer k"), false},
	} {
		if got := Verify(tc.preset, tc.auth, "k", tc.h, body, tc.path, now); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

func TestRouteTokenAndDelivery(t *testing.T) {
	a, b := RouteToken("k", "src_1"), RouteToken("k", "src_2")
	if len(a) != 64 || a == b || a == RouteToken("k2", "src_1") {
		t.Fatalf("route tokens %s %s", a, b)
	}
	h := http.Header{}
	if DeliveryID(h) != "" {
		t.Fatal("a delivery id without one")
	}
	h.Set("X-GitHub-Delivery", "d1")
	if DeliveryID(h) != "X-GitHub-Delivery:d1" {
		t.Fatalf("delivery %q", DeliveryID(h))
	}
}
