package webstatic

import (
	"net/http"
	"regexp"
	"strings"
)

var shellProtocolsMeta = regexp.MustCompile(`<meta\s+name=["']harnessly-shell-protocols["']\s+content=["']([^"']*)["']`)

// AllowDesktopDocument negotiates against the actual HTML being served.
// Older bundles have no metadata. A rejected request receives a standalone
// document without module entries, so no incompatible app code is fetched.
func AllowDesktopDocument(w http.ResponseWriter, r *http.Request, html []byte) bool {
	match := shellProtocolsMeta.FindSubmatch(html)
	if len(match) == 0 {
		return true
	}
	const header = "X-Harnessly-Shell-Protocol"
	w.Header().Add("Vary", header)
	w.Header().Set("X-Harnessly-Shell-Protocols", string(match[1]))
	requested := strings.TrimSpace(r.Header.Get(header))
	if requested == "" {
		return true
	}
	for _, protocol := range strings.Split(string(match[1]), ",") {
		if strings.TrimSpace(protocol) == requested {
			return true
		}
	}
	w.Header().Set("X-Harnessly-Shell-Upgrade", "1")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusUpgradeRequired)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(`<!doctype html><meta charset="utf-8"><title>Harnessly</title><p>Обновите приложение Harnessly, чтобы открыть это пространство.</p>`))
	}
	return false
}
