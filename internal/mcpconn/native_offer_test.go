package mcpconn

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func offerHub(t *testing.T, strict bool, offers ...NativeOffer) func(tool, args string) (string, bool) {
	t.Helper()
	h := &Hub{S: New(t.TempDir(), nil, nil), StrictAccounts: strict, NativeOffers: func() []NativeOffer { return offers }}
	return func(tool, args string) (string, bool) {
		t.Helper()
		r := h.tool(context.Background(), tool, json.RawMessage(args))
		c, _ := r["content"].([]map[string]any)
		if len(c) != 1 {
			t.Fatalf("%s: %v", tool, r)
		}
		text, _ := c[0]["text"].(string)
		return text, r["isError"] == true
	}
}

var telegramOffer = NativeOffer{ID: "telegram-account", Kind: "chat", Title: "Telegram account", TitleRu: "Telegram-аккаунт",
	Summary: "Your own account", SummaryRu: "Ваш собственный аккаунт", Fields: []string{"api_id", "api_hash"},
	SignIn: "Two steps: the keys, then the QR code"}

func has(t *testing.T, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("missing %q in %q", w, text)
		}
	}
}

func TestConnectionAddLeadsToANativeConnector(t *testing.T) {
	text, failed := offerHub(t, true, telegramOffer)("connection_add", `{"catalog":"telegram-account"}`)
	if !failed || strings.Contains(text, "no catalog entry") {
		t.Fatalf("%v %q", failed, text)
	}
	has(t, text, "Nothing was made", "Catalog (Каталог) → «Telegram-аккаунт»", "api_id, api_hash", "QR code", "do not ask for its passwords")
	// The page without the unified catalog has no such tab.
	text, _ = offerHub(t, false, telegramOffer)("connection_add", `{"catalog":"telegram-account"}`)
	if strings.Contains(text, "Каталог") {
		t.Fatalf("names a tab that is not there: %q", text)
	}
}

func TestConnectionAddKnowsTheStateOfANativeConnector(t *testing.T) {
	waiting, there, broken, not := telegramOffer, telegramOffer, telegramOffer, telegramOffer
	waiting.Accounts = []NativeAccount{{ID: "cx1", Waits: "Not signed in yet: scan the QR code"}}
	there.Accounts = []NativeAccount{{ID: "cx1"}}
	broken.Accounts = []NativeAccount{{ID: "cx1", Failed: true}}
	not.Unavailable = "This machine is not linked to a hub. The owner links it"
	for name, c := range map[string]struct {
		offer  NativeOffer
		args   string
		failed bool
		want   string
	}{
		"waiting":     {waiting, `{"catalog":"telegram-account"}`, true, "scan the QR code"},
		"connected":   {there, `{"catalog":"telegram-account"}`, false, "Already connected: Telegram account (cx1)"},
		"another":     {there, `{"catalog":"telegram-account","another_account":true}`, true, "Tell the person to open"},
		"broken":      {broken, `{"catalog":"telegram-account"}`, true, "stopped with an error"},
		"unavailable": {not, `{"catalog":"telegram-account"}`, true, "The owner links it"},
		"unknown":     {there, `{"catalog":"nonesuch"}`, true, "no catalog entry"},
	} {
		text, failed := offerHub(t, true, c.offer)("connection_add", c.args)
		if failed != c.failed || !strings.Contains(text, c.want) {
			t.Errorf("%s: %v %q", name, failed, text)
		}
	}
}

// "telegram" found the bot's API only, and the person's own account was said not to exist.
func TestSearchOffersNativeConnectors(t *testing.T) {
	hook := NativeOffer{ID: "webhook", Kind: "webhook", Title: "Telegram webhook", Unavailable: "no hub"}
	for _, tool := range []string{"connections", "search_tools"} {
		text, _ := offerHub(t, true, telegramOffer, hook)(tool, `{"query":"telegram"}`)
		has(t, text, "Telegram account (telegram-account)", "Telegram Bot API")
		if strings.Contains(text, "Telegram webhook") {
			t.Errorf("%s offers what cannot be connected: %q", tool, text)
		}
		if text, _ = offerHub(t, true, telegramOffer)(tool, `{"query":"postgresql"}`); strings.Contains(text, "telegram-account") {
			t.Errorf("%s offers what was not asked: %q", tool, text)
		}
		there := telegramOffer
		there.Accounts = []NativeAccount{{ID: "cx1"}}
		if text, _ = offerHub(t, true, there)(tool, `{"query":"telegram"}`); strings.Contains(text, "not usable yet") {
			t.Errorf("%s offers a connected account: %q", tool, text)
		}
		there.Accounts[0].Waits = "Not signed in yet"
		if text, _ = offerHub(t, true, there)(tool, `{"query":"telegram"}`); !strings.Contains(text, "Added, but: Not signed in yet") {
			t.Errorf("%s hides the waiting sign-in: %q", tool, text)
		}
	}
}
