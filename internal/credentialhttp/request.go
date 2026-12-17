// Package credentialhttp sends authenticated requests only to an approved origin.
package credentialhttp

import (
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

// Do checks the final request after headers and URL references have been
// resolved. Callers authorize the origin and handle any redirects explicitly.
// Local providers are supported, but link-local and unspecified addresses
// are never valid literal destinations for account credentials.
func Do(client *http.Client, req *http.Request, approved *url.URL) (*http.Response, error) {
	u := req.URL
	if approved == nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.Fragment != "" ||
		(u.Scheme != "https" && u.Scheme != "http") || u.Scheme != approved.Scheme ||
		!strings.EqualFold(u.Host, approved.Host) || (req.Host != "" && !strings.EqualFold(req.Host, u.Host)) {
		return nil, errors.New("invalid credential destination")
	}
	if ip, err := netip.ParseAddr(strings.TrimSuffix(u.Hostname(), ".")); err == nil {
		ip = ip.Unmap()
		if ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
			return nil, errors.New("unsupported credential destination")
		}
	}
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c.Do(req)
}
