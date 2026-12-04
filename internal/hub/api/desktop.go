package api

import (
	"net/http"

	"github.com/ly-solutions/harnessly/internal/apptoken"
	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
)

func (h *Hub) desktopDiscovery(w http.ResponseWriter, r *http.Request) error {
	type object = map[string]any
	doc := object{
		"name":           h.cfg.RPName,
		"url":            h.cfg.PublicURL,
		"icon":           h.cfg.PublicURL + "/favicon.svg",
		"shellProtocols": []int{2},
	}
	if !h.Auth.ProxiedHost(r) {
		doc["sso"] = object{
			"authorize": h.cfg.PublicURL + auth.DesktopAuthorizePath,
			"exchange":  h.cfg.PublicURL + auth.DesktopExchangePath,
			"pkce":      "S256",
		}
	}
	if h.appTokens != nil {
		doc["jwks"] = h.appTokens.signer.Issuer() + apptoken.JWKSPath
	}
	w.Header().Set("Cache-Control", "public, max-age=60")
	httpx.WriteJSON(w, http.StatusOK, doc)
	return nil
}
