package apps

import (
	"net/url"
	"regexp"
	"strings"
)

var paneObjectID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// HasPaneObjectLink identifies a publisher result worth sending to the pane. The page resolves which view can open
// it using its current app catalog (including sign-in and connection state); an unclaimed result never opens a tab.
func (r *Registry) HasPaneObjectLink(address string) bool {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	installed, err := r.ListAll()
	if err != nil {
		return false
	}
	safe := r.SafeMode()
	addressPath := u.EscapedPath()
	addressOrigin := "https://" + strings.ToLower(u.Hostname())
	for _, app := range installed {
		if app.Manifest == nil || app.Off || app.Muted || app.NeedsConsent() || (safe && !SafeAllows(app)) {
			continue
		}
		for _, view := range app.Manifest.Views {
			if !contains(view.Targets, TargetPane) {
				continue
			}
			for _, pattern := range view.ObjectLinks {
				if !objectLinkRe.MatchString(pattern) {
					continue
				}
				rest, ok := strings.CutPrefix(pattern, addressOrigin+"/")
				if !ok {
					continue
				}
				slug, ok := strings.CutPrefix(addressPath, "/"+strings.TrimSuffix(rest, "{object}"))
				if !ok {
					continue
				}
				decoded, err := url.PathUnescape(strings.TrimSuffix(slug, "/"))
				if err == nil && paneObjectID.MatchString(decoded) {
					return true
				}
			}
		}
	}
	return false
}
