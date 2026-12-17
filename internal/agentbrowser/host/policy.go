package host

import (
	"net/url"
	"strings"
)

// AllowedNavigation says whether a page may be opened at raw: an http(s) address without a user name, or about:blank.
// file:, chrome:, javascript:, data:, view-source: and the rest never become a page of the agent's Chrome; the relay
// refuses them for every client (Page.navigate, Target.createTarget), whatever the tool that asked. Where an address
// leads is not the browser's to decide: the deployment's network says what Chrome reaches.
func AllowedNavigation(raw string) bool {
	if raw == "about:blank" {
		return true
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.Hostname() == "" {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}
