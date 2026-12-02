package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/push"
)

func TestInboxNoticeTakesOnlyTheScopedGrant(t *testing.T) {
	secret := []byte("test only: runtime signing key for an isolated fixture")
	d := deps{Home: t.TempDir(), DataDir: t.TempDir(), Claims: func(r *http.Request) map[string]any {
		claims, _ := agent.VerifiedPayload(secret, r.Header.Get("X-Test-Token"), time.Now())
		return claims
	}}
	asked := 0
	h := inboxNoticeRoutes(d, func() *push.Sender { asked++; return nil })[0].Handler
	do := func(token, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, platformAPI+hubproto.InboxNoticeSuffix, strings.NewReader(body))
		r.Header.Set("X-Test-Token", token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	page := agent.SignHS256(secret, "owner@example.com", "", time.Minute)
	scoped := agent.SignHS256(secret, "owner@example.com", hubproto.InboxTriageAudience, time.Minute)
	if got := do(page, `{"title":"x"}`); got.Code != 403 {
		t.Fatalf("page session: %d", got.Code)
	}
	if got := do(scoped, `{"title":""}`); got.Code != 400 {
		t.Fatalf("empty title: %d", got.Code)
	}
	if got := do(scoped, `{"title":"Срочно","text":"прод"}`); got.Code != 200 || !strings.Contains(got.Body.String(), `"sent":0`) || asked != 1 {
		t.Fatalf("no push configured: %d %s", got.Code, got.Body)
	}
}
