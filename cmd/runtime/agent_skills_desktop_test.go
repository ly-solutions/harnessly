package main

import (
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/integrations"
)

func TestWorkspacePromptDesktopDiagnosis(t *testing.T) {
	for _, agent := range []string{"Claude Code", "Codex", "Antigravity"} {
		prompt := workspacePromptText(agent, integrations.Config{})
		for _, required := range []string{"Always pass the linked device ID", "harnessly desktop list --json", "computer_snapshot and computer_act", "Never infer the Mac is offline", "computer_task", "link this chat"} {
			if !strings.Contains(prompt, required) {
				t.Errorf("%s prompt missing %q", agent, required)
			}
		}
	}
}

func TestWorkspacePromptDesktopBrowserBoundaries(t *testing.T) {
	for _, required := range []string{"mac_browser_tabs", "mac_browser_snapshot", "mac_browser_request_login", "During private sign-in wait", "system browser is a separate app", "Never switch browsers on failure", "close server tabs for a Desktop request"} {
		if !strings.Contains(desktopPromptText, required) {
			t.Errorf("desktop prompt missing %q", required)
		}
	}
}
