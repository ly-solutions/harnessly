package api_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
)

func TestDesktopDiscovery(t *testing.T) {
	s := hubtest.New(t)
	response := s.Browser().Do("GET", "/.well-known/harnessly", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("desktop discovery: %s", response)
	}
	var doc struct {
		Name, URL, Icon string
		ShellProtocols  []int
		SSO             struct{ Authorize, Exchange, PKCE string }
	}
	response.JSON(&doc)
	if doc.Name == "" || doc.URL != s.URL || doc.Icon != s.URL+"/favicon.svg" ||
		!slices.Contains(doc.ShellProtocols, 2) ||
		doc.SSO.Authorize != s.URL+"/api/auth/desktop/authorize" ||
		doc.SSO.Exchange != s.URL+"/api/auth/desktop/exchange" || doc.SSO.PKCE != "S256" {
		t.Fatalf("unexpected desktop discovery: %+v", doc)
	}
}
