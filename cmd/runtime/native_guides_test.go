package main

import (
	"encoding/json"
	"github.com/ly-solutions/harnessly/internal/connectors"
	"strings"
	"testing"
)

func TestLocalReadGuidesIncludeOnlyRegisteredActiveReads(t *testing.T) {
	rows := localReadGuides([]connectors.Conn{
		{ID: "cx-telegram", Connector: "telegram-account", State: connectors.StateOK, Name: "private-label", Account: "private-account", Config: map[string]string{"option": "private-setting"}},
		{ID: "cx-pending", Connector: "telegram-account", HubPending: true, State: connectors.StateOK},
		{ID: "cx-disabled", Connector: "telegram-account", State: connectors.StateError},
		{ID: "cx-unknown", Connector: "unregistered", State: connectors.StateOK},
		{ID: "cx-remote", Connector: "telegram-account", RemoteOnly: true, State: connectors.StateOK},
	})
	b, _ := json.Marshal(rows)
	if strings.Contains(string(b), "private-") {
		t.Fatal("personal metadata in guide")
	}
	found := false
	for _, r := range rows {
		if r.ID != "cx-telegram" || r.Tool == "send" || r.Tool == "forward" {
			t.Fatal("unexpected account or action", r.ID, r.Tool)
		}
		if r.Tool == "messages-by-id" {
			found = true
		}
	}
	if !found {
		t.Fatal("missing Telegram read")
	}
}
