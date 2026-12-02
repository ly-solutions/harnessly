package sources

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// The hub's own way to an OAuth provider (route direct, docs/hub/sources.md «OAuth в хабе»): a transport of its own,
// apart from every other client of the hub. It connects only to an address it checked after the name resolved — never a
// private address, the loopback or a cloud's metadata on a cloud hub — follows no redirect, and is only ever given the
// endpoints pinned when the connection was made. Nothing else of the hub reaches out to a person's addresses.

// OAuthNet is how the hub reaches OAuth providers itself.
type OAuthNet struct {
	// AllowPrivate lets the direct route reach private addresses and the loopback: a hub installed inside the company's
	// network (on-prem), never the cloud one. Cloud metadata addresses stay refused.
	AllowPrivate bool
	// RootCAs are the authorities the direct route trusts (nil: the system's).
	RootCAs *x509.CertPool
	// Route is the route of a connection that asks for auto: auto, or via_machine where the installation's policy says
	// the providers are inside the company's network.
	Route string
}

// errRefusedAddress is a name that resolved only to addresses the direct route may not reach.
var errRefusedAddress = errors.New("the provider's address is not reachable from the hub")

// errRedirect refuses every redirect of the direct route.
var errRedirect = errors.New("the provider redirected")

// metadata addresses of clouds: never, even on-prem.
var metadataAddrs = []netip.Prefix{
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("fd00:ec2::254/128"),
	netip.MustParsePrefix("100.100.100.200/32"),
}

var privateAddrs = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("0.0.0.0/8"),
}

// reachable says whether the direct route may connect to ip.
func (n OAuthNet) reachable(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	for _, p := range metadataAddrs {
		if p.Contains(ip) {
			return false
		}
	}
	if n.AllowPrivate {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() {
		return false
	}
	for _, p := range privateAddrs {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// dial resolves the name itself and connects to the first address it may reach: the very address it checked, so a
// name that changes its answer between the check and the connection changes nothing.
func (n OAuthNet) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else {
		found, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		ips = found
	}
	d := &net.Dialer{Timeout: 10 * time.Second}
	var last error = errRefusedAddress
	for _, ip := range ips {
		if !n.reachable(ip) {
			continue
		}
		c, err := d.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return c, nil
		}
		last = err
	}
	return nil, last
}

// client is the direct route's HTTP client: no proxy, no redirects, no connection kept between requests.
func (n OAuthNet) client() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           n.dial,
			TLSClientConfig:       &tls.Config{RootCAs: n.RootCAs, MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: hubproto.OAuthTimeout,
			DisableKeepAlives:     true,
			ForceAttemptHTTP2:     false,
		},
		Timeout:       hubproto.OAuthTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return errRedirect },
	}
}

// probe connects to an endpoint and shakes TLS hands without sending a request: the hourly check whether the direct
// route works again.
func (n OAuthNet) probe(ctx context.Context, endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return fmt.Errorf("not an https endpoint")
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c, err := n.dial(ctx, "tcp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return err
	}
	defer c.Close()
	tc := tls.Client(c, &tls.Config{RootCAs: n.RootCAs, ServerName: u.Hostname(), MinVersion: tls.VersionTLS12})
	return tc.HandshakeContext(ctx)
}

// validEndpoint is an endpoint the hub pins for a connection: https, a host, no credentials or fragment in it.
func validEndpoint(raw string, required bool) error {
	if raw == "" {
		if required {
			return invalid("an OAuth connection names its endpoints")
		}
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || strings.ContainsAny(raw, " \n\r\t") {
		return invalid("OAuth endpoint %q: an https address", raw)
	}
	return nil
}
