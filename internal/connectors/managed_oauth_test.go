package connectors

import (
	"context"
	"net/netip"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// The machine posts the hub's OAuth requests only to its own list (docs/hub/sources.md «OAuth в хабе»): https on 443
// unless the entry names a port, a private address only for an entry that allows it, never a cloud's metadata.
func TestOAuthListOfTheMachine(t *testing.T) {
	a := OAuthAllow{Hosts: []string{"idp.example.com", "auth.example.org:8443"}, Private: []string{"sso.corp.local"}}
	for _, c := range []struct {
		endpoint string
		ok       bool
	}{
		{"https://idp.example.com/token", true},
		{"https://IDP.example.com./token", true},
		{"https://idp.example.com:8443/token", false},
		{"https://auth.example.org:8443/token", true},
		{"https://auth.example.org/token", false},
		{"http://idp.example.com/token", false},
		{"https://user@idp.example.com/token", false},
		{"https://evil.example.com/token", false},
		{"https://sso.corp.local/token", true},
	} {
		if _, _, _, err := oauthTarget(c.endpoint, a); (err == nil) != c.ok {
			t.Errorf("%s: %v, want ok=%v", c.endpoint, err, c.ok)
		}
	}
	if _, _, private, _ := oauthTarget("https://idp.example.com/token", a); private {
		t.Error("a catalog host may resolve to a private address")
	}
	if _, _, private, _ := oauthTarget("https://sso.corp.local/token", a); !private {
		t.Error("an administrator's host may not resolve to a private address")
	}
	for _, c := range []struct {
		ip      string
		private bool
		ok      bool
	}{
		{"93.184.216.34", false, true},
		{"10.0.0.5", false, false},
		{"10.0.0.5", true, true},
		{"127.0.0.1", false, false},
		{"169.254.169.254", true, false},
		{"fe80::1", true, false},
		{"0.0.0.0", true, false},
	} {
		if got := oauthAddrOK(netip.MustParseAddr(c.ip), c.private); got != c.ok {
			t.Errorf("%s private=%v: %v, want %v", c.ip, c.private, got, c.ok)
		}
	}
}

// A request to a host off the list is refused before anything goes, and an aborted lease's answer is not spooled.
func TestOAuthRefusedAndAborted(t *testing.T) {
	s := New(t.TempDir(), nil, nil)
	m := s.Managed()
	rep := m.OAuth(context.Background(), hubproto.OAuthPost{Connection: "conn_x", Lease: 3, Kind: hubproto.OAuthKindToken,
		Endpoint: "https://evil.example.com/token", Form: map[string]string{"grant_type": "refresh_token"}}, OAuthAllow{Hosts: []string{"idp.example.com"}})
	if rep.Outcome != hubproto.OAuthHostRefused || rep.Sent {
		t.Fatalf("reply %+v", rep)
	}
	m.OAuthAbort(hubproto.OAuthAbort{Connection: "conn_x", Lease: 4})
	rep = m.OAuth(context.Background(), hubproto.OAuthPost{Connection: "conn_x", Lease: 4, Kind: hubproto.OAuthKindToken,
		Endpoint: "https://idp.example.com/token"}, OAuthAllow{Hosts: []string{"idp.example.com"}})
	if rep.Outcome != hubproto.OAuthBusy || m.SpoolLen() != 0 {
		t.Fatalf("an aborted lease: %+v, spool %d", rep, m.SpoolLen())
	}
}
