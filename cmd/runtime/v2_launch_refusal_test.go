package main

import (
	"net/http"
	"testing"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/launch"
	"github.com/ly-solutions/harnessly/internal/preflight"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// What stands in the way of a start decides what the page offers: an install, a sign-in or neither.
func TestLaunchRefusalNamesTheStepToTake(t *testing.T) {
	t.Setenv("RUNTIME_ANTIGRAVITY_NATIVE", "on")
	refused := func(r preflight.Result, panel string) wire.LaunchFailure {
		u := availability(r, panel)
		if u == nil {
			t.Fatalf("%s must be unavailable", panel)
		}
		return launchRefusal(launch.Result{Status: http.StatusConflict, Body: launch.UnavailableBody(&agents.Unavailable{Code: u.Code})})
	}
	var none, signedOut preflight.Result
	signedOut.Antigravity.Installed = true
	if got := refused(signedOut, agents.AntigravityPanel); got != wire.LaunchFailedLoginRequired {
		t.Errorf("Antigravity installed and signed out: %s", got)
	}
	for _, panel := range []string{agents.ClaudePanel, agents.CodexPanel, agents.AntigravityPanel} {
		if got := refused(none, panel); got != wire.LaunchFailedCliMissing {
			t.Errorf("%s not installed: %s", panel, got)
		}
	}
	t.Setenv("RUNTIME_ANTIGRAVITY_NATIVE", "off")
	if got := refused(signedOut, agents.AntigravityPanel); got != wire.LaunchFailedNoSession {
		t.Errorf("Antigravity switched off is not a missing program: %s", got)
	}
	if got := launchRefusal(launch.Result{Status: http.StatusInternalServerError}); got != wire.LaunchFailedNoSession {
		t.Errorf("another failure: %s", got)
	}
}
