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
	if got := call(`{"catalog":"notion"}`); !strings.Contains(got, "signs in on its page") {
		t.Fatalf("an OAuth entry: %s", got)
	}
	_ = sec.Put("time-cu-token", "wrong")
	if got := call(args(mm.URL, "time-cu-token", "")); !strings.Contains(got, "denied") || cards != 0 || count() != 0 {
		t.Fatalf("a refused key: %s", got)
	}
	// A secret the person named, not of the entry's own name, is taken: the card says which one goes where.
	_ = sec.Put("time-cu-token", token)
	if got := call(args(mm.URL, "time-cu-token", `,"dry_run":true`)); !strings.Contains(got, "Would make") || cards != 0 || count() != 0 {
		t.Fatalf("dry run: %s", got)
	}
	got := call(args(mm.URL, "time-cu-token", `,"why":"Time"`))
	if !strings.Contains(got, "api_request") || strings.Contains(got, token) || cards != 1 || count() != 1 {
		t.Fatalf("made: %s cards=%d", got, cards)
	}
	card, _ := json.Marshal(asked.Pairs)
	if strings.Contains(string(card), token) || !strings.Contains(string(card), "time-cu-token") || !strings.Contains(string(card), mm.URL+"/api/v4") {
		t.Fatalf("card: %s", card)
	}
	list, _ := s.List()
	if list[0].CatalogID != "mattermost" || list[0].State != StateOK {
		t.Fatalf("server: %+v", list[0])
	}
	// The same entry with the same address again: no card, no second connection.
	if got := call(args(mm.URL+"/", "time-cu-token", "")); !strings.Contains(got, "Already connected") || cards != 1 || count() != 1 {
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
