package mcpconn

import (
	"fmt"
	"sort"
	"strings"
)

// NativeOffer is a connector of the machine itself (the person's Telegram account, a mailbox by IMAP): it is not in
// this package's catalog and connection_add cannot make it, for its form and its sign-in are the person's own on the
// page. The hub tools name it, so an agent asked for one sends the person to the right place instead of answering
// that it does not exist. Only static words and opaque ids cross this API, no account's name.
type NativeOffer struct {
	ID, Kind           string
	Title, TitleRu     string
	Summary, SummaryRu string
	// Fields are the labels of what its form asks.
	Fields []string
	// SignIn is how the sign-in goes when the form alone is not enough.
	SignIn string
	// Unavailable is why it cannot be connected on this machine and who can change that; "" when it can.
	Unavailable string
	Accounts    []NativeAccount
}

// NativeAccount is a connection of the connector that exists already. Waits is what the person still has to do ("" when
// nothing), Failed that its source stopped with an error.
type NativeAccount struct {
	ID, Waits string
	Failed    bool
}

func (h *Hub) nativeOffer(id string) (NativeOffer, bool) {
	if h.NativeOffers == nil {
		return NativeOffer{}, false
	}
	id = strings.TrimSpace(id)
	for _, o := range h.NativeOffers() {
		if o.ID == id {
			return o, true
		}
	}
	return NativeOffer{}, false
}

// nativePlace is where the person connects it: the page's layout depends on the unified connections.
func (h *Hub) nativePlace(o NativeOffer) string {
	name := "«" + o.TitleRu + "»"
	if o.Title != o.TitleRu {
		name += " (“" + o.Title + "” in English)"
	}
	if h.StrictAccounts {
		return "Settings → Connections (Настройки → Подключения) → Catalog (Каталог) → " + name
	}
	return "Settings → Connections (Настройки → Подключения) → " + name
}

// nativeAdd answers connection_add with the id of a native connector: nothing is made, the agent learns what the
// person does. nil when there is no such connector.
func (h *Hub) nativeAdd(id string, another bool) map[string]any {
	o, ok := h.nativeOffer(id)
	if !ok {
		return nil
	}
	var working []string
	for _, a := range o.Accounts {
		switch {
		case a.Waits != "":
			return textResult(fmt.Sprintf("%s is added (%s) but not usable yet. Nothing new was made. %s.", o.Title, a.ID, strings.TrimSuffix(a.Waits, ".")), true)
		case a.Failed:
			return textResult(fmt.Sprintf("%s is connected (%s) but its source stopped with an error: `harnessly connectors` says which. Nothing new was made. The person fixes it in Settings → Connections.", o.Title, a.ID), true)
		}
		working = append(working, a.ID)
	}
	if len(working) > 0 && !another {
		return textResult(fmt.Sprintf("Already connected: %s (%s). Nothing new was made. Use it with `harnessly connector read %s …`; `harnessly connectors` lists its reads and actions. Another account: %s.",
			o.Title, strings.Join(working, ", "), working[0], h.nativePlace(o)), false)
	}
	if o.Unavailable != "" {
		return textResult(o.Title+" cannot be connected on this machine now. "+strings.TrimSuffix(o.Unavailable, ".")+". Tell the person this; nothing was made.", true)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%s) exists, but connection_add cannot connect it: only the person can, on the page. Nothing was made.\nTell the person to open %s.", o.Title, o.ID, h.nativePlace(o))
	if len(o.Fields) > 0 {
		fmt.Fprintf(&b, "\nThe form asks: %s.", strings.Join(o.Fields, ", "))
	}
	if o.SignIn != "" {
		fmt.Fprintf(&b, "\n%s.", strings.TrimSuffix(o.SignIn, "."))
	}
	b.WriteString("\nThey fill it in themselves: do not ask for its passwords, keys or codes in the chat, and do not sign in for them. When they are done, `harnessly connectors` shows the connection.")
	return textResult(b.String(), true)
}

// offerNative names the machine's own connectors that match ws and are not connected here, best first.
func (h *Hub) offerNative(ws []string) string {
	if h.NativeOffers == nil {
		return ""
	}
	type hit struct {
		line  string
		score int
	}
	var hits []hit
	for _, o := range h.NativeOffers() {
		sc := scoreOf(ws, o.Title+" "+o.TitleRu+" "+o.ID, o.Summary, o.SummaryRu, kindWordsRu[Kind(o.Kind)])
		if sc == 0 || o.Unavailable != "" {
			continue
		}
		line := fmt.Sprintf("- %s (%s): %s", o.Title, o.ID, o.Summary)
		if len(o.Accounts) > 0 {
			if o.Accounts[0].Waits == "" {
				continue
			}
			line += ". Added, but: " + o.Accounts[0].Waits
		}
		hits = append(hits, hit{line, sc})
	}
	if len(hits) == 0 {
		return ""
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	var b strings.Builder
	b.WriteString("This machine's own connectors, not usable yet: the person connects them in Settings → Connections; connection_add with catalog=<id> gives the steps:\n")
	for _, x := range hits[:min(4, len(hits))] {
		b.WriteString(x.line + "\n")
	}
	return b.String()
}
