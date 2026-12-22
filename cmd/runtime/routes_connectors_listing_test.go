package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/gate"
)

// The agents' listing carries the whole catalog, which was read as what is connected: it says which is which, how the
// person signs in, and what this machine cannot connect.
func TestAgentsConnectorListingTellsTheCatalogFromConnections(t *testing.T) {
	d := deps{DataDir: t.TempDir(), Home: t.TempDir(), CLI: &gate.CLIToken{DataDir: t.TempDir(), Headers: []string{"x-cli-token"}}}
	t.Cleanup(safeFor(d).files.Close)
	tok, err := d.CLI.IssueAgent("hs-test", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/cli/connectors", nil)
	r.Header.Set("x-cli-token", tok)
	w := httptest.NewRecorder()
	for _, route := range connectorRoutes(d, &core{}) {
		if route.Match(r) {
			route.Handler.ServeHTTP(w, r)
			break
		}
	}
	body := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, body)
	}
	for _, want := range []string{"catalog is what this machine can connect, not what is connected", `"connections":[]`,
		`"id":"telegram-account"`, "then scan the QR code", "a webhook needs the hub's public address"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
}
