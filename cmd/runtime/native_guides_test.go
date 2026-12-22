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

func TestOwnConnectorsAreOfferedWithTheirState(t *testing.T) {
	waits := &connectors.Step{Text: connectors.T("Not signed in yet", "Вход не выполнен")}
	list := []connectors.Conn{{ID: "cx-new", Connector: "telegram-account", State: connectors.StateOK, Name: "private-label", Next: waits}}
	got := map[string]bool{}
	for _, o := range ownConnectors(connectors.Catalog(), list) {
		got[o.ID] = true
		if o.ID != "telegram-account" {
			continue
		}
		b, _ := json.Marshal(o)
		if strings.Contains(string(b), "private-") {
			t.Fatal("personal metadata in an offer")
		}
		if len(o.Accounts) != 1 || o.Accounts[0].Waits != "Not signed in yet" || !strings.Contains(o.SignIn, "QR") ||
			!strings.Contains(strings.Join(o.Fields, ","), "api_id,api_hash") {
			t.Fatalf("%+v", o)
		}
	}
	if !got["telegram-account"] || got["mcp-recipe"] {
		t.Fatalf("offered: %v", got)
	}
	// Its reads would only fail before the sign-in.
	if rows := localReadGuides(list); len(rows) != 0 {
		t.Fatalf("reads of an account that is not signed in: %v", rows)
	}
}
