package mcpconn

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"
)

// The authorization server lost its clients: the refused refresh forgets ours, so «Sign in» opens a page that works.
func TestForgottenClientRegistersAgain(t *testing.T) {
	for _, secret := range []bool{false, true} {
		as := newAS(t)
		as.issueSecret = secret
		ts := oauthServer(t, as)
		s, sec := newService(t)
		srv := signIn(t, s, as, ts)
		as.mu.Lock()
		clear(as.clients)
		as.mu.Unlock()
		if _, err := s.Reauthorize(ctx(t), srv.ID); !errors.Is(err, ErrSignInRequired) {
			t.Fatalf("reauthorize: %v", err)
		}
		if secret && len(sec.m) != 1 {
			t.Errorf("the dead client's secret is kept: %d secrets", len(sec.m))
		}
		authURL, err := s.StartSignIn(ctx(t), srv.ID, redirect)
		if err != nil {
			t.Fatal(err)
		}
		if u, _ := url.Parse(authURL); u.Query().Get("client_id") != "client-2" {
			t.Fatalf("the sign-in goes as %s", u.Query().Get("client_id"))
		}
		state, code := as.authorize(authURL)
		if got, err := s.FinishSignIn(ctx(t), state, code, ""); err != nil || got.State != StateOK {
			t.Fatalf("signed in again: %v %s", err, got.State)
		}
		if err := s.Remove(srv.ID); err != nil || len(sec.m) != 0 {
			t.Errorf("removed: %v, %d secrets left", err, len(sec.m))
		}
	}
}

// The caller gives up while the service answers with the new pair: the pair is kept, the old one is spent.
func TestRefreshOutlivesItsCaller(t *testing.T) {
	as := newAS(t)
	ts := oauthServer(t, as)
	s, _ := newService(t)
	srv := signIn(t, s, as, ts)
	brief, cancel := context.WithCancel(ctx(t))
	inner := s.http.Client.Transport
	if inner == nil {
		inner = http.DefaultTransport
	}
	s.http.Client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/token" {
			return inner.RoundTrip(r)
		}
		res, err := inner.RoundTrip(r.Clone(context.WithoutCancel(r.Context())))
		if err != nil {
			return nil, err
		}
		cancel()
		if r.Context().Err() != nil {
			res.Body.Close()
			return nil, r.Context().Err()
		}
		return res, nil
	})}
	_, _ = s.Reauthorize(brief, srv.ID)
	if h, err := s.Reauthorize(ctx(t), srv.ID); err != nil || h.Get("Authorization") != "Bearer at-3" {
		t.Fatalf("the next refresh: %v %v", h, err)
	}
	if got, _ := s.Get(srv.ID); got.State != StateOK {
		t.Fatalf("state %s", got.State)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
