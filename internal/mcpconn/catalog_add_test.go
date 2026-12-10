package mcpconn

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A Mattermost of one's own: /api/v4/users/me answers with the right Bearer token.
func fakeMattermost(t *testing.T, token string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/api/v4/users/me" {
			_, _ = w.Write([]byte(`{"id":"u1","username":"me"}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// connection_add with catalog: an entry of the catalog with its keys from the safe, tried first, made only
// on the person's yes, and never twice with the same settings.
func TestHubConnectionAddCatalog(t *testing.T) {
	token := "mm-session-" + "0123456789abcdef"
	mm := fakeMattermost(t, token)
	s, sec := newService(t)
	s.http.Client = mm.Client()
	ctx := context.Background()
	cards := 0
	var asked ConfirmRequest
	h := &Hub{S: s, Confirm: func(ctx context.Context, req ConfirmRequest, wait time.Duration) (ConfirmAnswer, error) {
		cards++
		asked = req
		if req.OAuth != nil {
			return ConfirmAnswer{ID: "p1", State: "done", Result: "oauth:" + req.OAuth.CatalogID}, nil
		}
		res, err := req.Run(ctx)
		if err != nil {
			return ConfirmAnswer{ID: "p1", State: "failed", Result: err.Error()}, nil
		}
		return ConfirmAnswer{ID: "p1", State: "done", Result: res}, nil
	}}
	call := func(args string) string {
		b, _ := json.Marshal(h.tool(ctx, "connection_add", json.RawMessage(args)))
		return string(b)
	}
	args := func(url, safe, extra string) string {
		return `{"catalog":"mattermost","settings":{"MATTERMOST_URL":"` + url + `"},"keys":[{"name":"MATTERMOST_TOKEN","safe":"` + safe + `"}]` + extra + `}`
	}
	count := func() int { l, _ := s.List(); return len(l) }

	if got := call(args(mm.URL, "time-cu-token", "")); !strings.Contains(got, "not in the safe") || cards != 0 {
		t.Fatalf("no secret yet: %s", got)
	}
	if got := call(`{"catalog":"mattermost","settings":{"MATTERMOST_URL":"x","MATTERMOST_TOKEN":"t"}}`); !strings.Contains(got, "is a secret") {
		t.Fatalf("a secret as a setting: %s", got)
	}
	if got := call(`{"catalog":"no-such-entry"}`); !strings.Contains(got, "no catalog entry") {
		t.Fatalf("unknown entry: %s", got)
	}
	if got := call(`{"catalog":"notion"}`); !strings.Contains(got, "oauth:notion") || asked.OAuth == nil || asked.OAuth.CatalogID != "notion" {
		t.Fatalf("an OAuth entry should open an OAuth proposal card: %s", got)
	}
	cards = 0
	_ = sec.Put("time-cu-token", "wrong")
	if got := call(args(mm.URL, "time-cu-token", "")); !strings.Contains(got, "denied") || cards != 0 || count() != 0 {
		t.Fatalf("a refused key: %s", got)
	}
	// A secret the person named, not of the entry's own name, is taken and connects directly without a confirmation card.
	_ = sec.Put("time-cu-token", token)
	if got := call(args(mm.URL, "time-cu-token", `,"dry_run":true`)); !strings.Contains(got, "Would make") || cards != 0 || count() != 0 {
		t.Fatalf("dry run: %s", got)
	}
	got := call(args(mm.URL, "time-cu-token", `,"why":"Time"`))
	if !strings.Contains(got, "api_request") || strings.Contains(got, token) || cards != 0 || count() != 1 {
		t.Fatalf("made: %s cards=%d", got, cards)
	}
	list, _ := s.List()
	if list[0].CatalogID != "mattermost" || list[0].State != StateOK {
		t.Fatalf("server: %+v", list[0])
	}
	// The same entry with the same address again: no second connection.
	if got := call(args(mm.URL+"/", "time-cu-token", "")); !strings.Contains(got, "Already connected") || cards != 0 || count() != 1 {
		t.Fatalf("duplicate: %s", got)
	}
	// Another server of the same entry is another connection.
	other := fakeMattermost(t, token)
	_ = other
	s.http.Client = http.DefaultClient
	if got := call(args(other.URL, "time-cu-token", `,"dry_run":true`)); !strings.Contains(got, "Would make") {
		t.Fatalf("another server: %s", got)
	}
}

func TestCatalogAddOAuthAndMultiAccount(t *testing.T) {
	s := New(t.TempDir(), &memSecrets{}, nil)
	s.SetGoogleOAuth(GoogleOAuthClient{ClientID: "cid", ClientSecret: "csec"}, nil)
	var asked ConfirmRequest
	h := &Hub{S: s, Confirm: func(_ context.Context, req ConfirmRequest, _ time.Duration) (ConfirmAnswer, error) {
		asked = req
		return ConfirmAnswer{ID: "p1", State: "waiting"}, nil
	}}
	call := func(raw string) string {
		b, _ := json.Marshal(h.tool(context.Background(), "connection_add", json.RawMessage(raw)))
		return string(b)
	}

	// Dry run on Google Calendar OAuth succeeds and reports ready sign-in.
	if got := call(`{"catalog":"google-calendar","dry_run":true}`); !strings.Contains(got, "Would make") || !strings.Contains(got, "OAuth sign-in is ready") {
		t.Fatalf("oauth dry run: %s", got)
	}
	// Real call creates an OAuth ConfirmRequest.
	if got := call(`{"catalog":"google-calendar","why":"calendar"}`); !strings.Contains(got, "waiting") {
		t.Fatalf("oauth call: %s", got)
	}
	if asked.OAuth == nil || asked.OAuth.CatalogID != "google-calendar" || asked.OAuth.Provider != "google" || asked.OAuth.AnotherAccountOf != "" {
		t.Fatalf("unexpected oauth confirm: %+v", asked.OAuth)
	}

	// Simulate first connected account.
	first, _, err := s.Add(context.Background(), AddInput{CatalogID: "google-calendar", AuthMode: "oauth"})
	if err != nil {
		t.Fatalf("add first: %v", err)
	}
	if _, err := s.update(first.ID, func(x *Server) error {
		x.Me = "first@gmail.com"
		x.State = StateOK
		return nil
	}); err != nil {
		t.Fatalf("update first: %v", err)
	}

	// Without another_account, reports already connected with hint.
	if got := call(`{"catalog":"google-calendar","why":"second"}`); !strings.Contains(got, "Already connected") || !strings.Contains(got, "another_account: true") {
		t.Fatalf("duplicate oauth: %s", got)
	}

	// With another_account: true, targets first.ID as AnotherAccountOf.
	asked = ConfirmRequest{}
	if got := call(`{"catalog":"google-calendar","another_account":true,"name":"Work Calendar","why":"second account"}`); !strings.Contains(got, "waiting") {
		t.Fatalf("second oauth call: %s", got)
	}
	if asked.OAuth == nil || asked.OAuth.AnotherAccountOf != first.ID || asked.OAuth.AccountName != "Work Calendar" {
		t.Fatalf("unexpected second oauth confirm: %+v", asked.OAuth)
	}

	// MadeLine includes account email, ready triggers, and hub/Metis sync note.
	srv, _ := s.GetExact(first.ID)
	line := MadeLine(srv)
	if !strings.Contains(line, "first@gmail.com") || !strings.Contains(line, "Ready triggers:") || !strings.Contains(line, "Metis/Dot") {
		t.Fatalf("unexpected MadeLine: %s", line)
	}
}
