package connections

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// Workspaces of linear.app repeat each other's keys: a link opens on the connection of its own workspace only.
func TestLinearLinkKeepsToItsWorkspace(t *testing.T) {
	link := func(raw string, extra map[string]string) bool {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		_, ok := linearProvider{}.Link(Conn{Kind: Linear, BaseURL: "https://linear.app", Extra: extra}, u)
		return ok
	}
	acme := map[string]string{"workspace": "acme"}
	if !link("https://linear.app/Acme/issue/ENG-12/title", acme) || !link("https://linear.app/beta/issue/ENG-12", nil) {
		t.Error("a link of the connection's workspace is refused")
	}
	if link("https://linear.app/beta/issue/ENG-12/title", acme) {
		t.Error("a link of another workspace is taken")
	}
}

func TestLinearLearnsItsWorkspace(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		provJSON(w, 200, `{"data":{"viewer":{"id":"a1","name":"Anna"},"organization":{"urlKey":"acme"}}}`)
	}))
	t.Cleanup(srv.Close)
	s := New(t.TempDir(), newPerson(), hostRewriteHTTP(t, srv))
	ctx := context.Background()
	// The pasted address names another workspace than the key's.
	u, _ := url.Parse("https://linear.app/beta/issue/ENG-12")
	d, err := linearProvider{}.Detect(ctx, nil, u)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Connect(ctx, ConnectInput{Detection: *d, Method: "api-key", Cred: Credentials{FieldToken: "lin_api_x"}})
	if err != nil || c.Extra["workspace"] != "acme" {
		t.Fatalf("connected to %v (%v)", c.Extra, err)
	}
	// A connection of an older version knows none: the next check tells.
	if _, err := s.update(c.ID, false, func(x *Conn) error { x.Extra = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	if c, err = s.Check(ctx, c.ID); err != nil || c.State != "ok" || c.Extra["workspace"] != "acme" {
		t.Fatalf("checked: %s %v (%v)", c.State, c.Extra, err)
	}
	if m, _, err := s.MatchLink("https://linear.app/beta/issue/ENG-12", ""); err != nil || m != nil {
		t.Fatalf("the other workspace's link opens on %+v (%v)", m, err)
	}
}
