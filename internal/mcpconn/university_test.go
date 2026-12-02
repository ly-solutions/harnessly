package mcpconn

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// the LMS of the Central University and Time (Mattermost) are API connections whose key is a browser
// session (bff.cookie, MMAUTHTOKEN). The fixture answers as my.centraluniversity.ru does: GET /students/me with the
// cookie, 401 once the session ran out. A refusal of keys that worked asks to sign in again, with words that say so.
func TestSessionCookieAPIAsksToSignInAgain(t *testing.T) {
	var expired atomic.Bool
	var writes atomic.Int32
	lms := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes.Add(1)
		}
		if expired.Load() || r.Header.Get("Cookie") != "bff.cookie=sess-abc-123456" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"id":"s1","firstName":"Анна","lateDaysBalance":47}`))
	}))
	defer lms.Close()
	e, ok := catalogEntry("cu-lms")
	if !ok || e.CheckPath != "/students/me" || e.APIHeaders["Cookie"] != "bff.cookie={CU_LMS_SESSION_COOKIE}" {
		t.Fatalf("cu-lms entry: %+v", e)
	}
	e.ID, e.URL = "cu-lms-fixture", lms.URL+"/api/micro-lms"
	withEntry(t, e)
	s, _ := newService(t)
	s.http.Client = lms.Client()
	ctx := context.Background()
	srv, _, err := s.Add(ctx, AddInput{CatalogID: e.ID, Env: map[string]string{"CU_LMS_SESSION_COOKIE": "sess-abc-123456"}})
	if err != nil || srv.State != StateOK {
		t.Fatalf("add: %v %+v", err, srv)
	}
	a, err := s.CallAPI(ctx, srv.ID, APIRequest{Path: "/students/me"})
	if err != nil || a.Status != 200 || !strings.Contains(string(a.Body), "lateDaysBalance") {
		t.Fatalf("read: %v %d %s", err, a.Status, a.Body)
	}
	expired.Store(true)
	if a, _ := s.CallAPI(ctx, srv.ID, APIRequest{Path: "/courses/student"}); a.Status != 401 {
		t.Fatalf("expired: %d", a.Status)
	}
	got, _ := s.Get(srv.ID)
	if got.State != StateSignIn || !strings.Contains(got.Problem, "sign in again") {
		t.Fatalf("after 401: %s %q", got.State, got.Problem)
	}
	// «Check» on its page tells the same, and a new cookie brings it back.
	if got, _ = s.Check(ctx, srv.ID); got.State != StateSignIn || !strings.Contains(got.Problem, "expired") {
		t.Fatalf("check: %s %q", got.State, got.Problem)
	}
	expired.Store(false)
	if got, _ = s.Check(ctx, srv.ID); got.State != StateOK || got.Problem != "" {
		t.Fatalf("back: %s %q", got.State, got.Problem)
	}
	if writes.Load() != 0 {
		t.Fatal("something wrote to the LMS")
	}
}
