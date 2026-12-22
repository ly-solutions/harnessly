package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/extproviders"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/secrets"
)

// What stays on a machine after the move stays with every new value of it, and what the person chose can be taken back.

const appToken = "app/tracker/token"

func putApp(t *testing.T, d deps, value string) {
	t.Helper()
	if err := safeFor(d).store.Local.PutApp("tracker", "token", value); err != nil {
		t.Fatal(err)
	}
}

func appUses(t *testing.T, d deps, want string) {
	t.Helper()
	got, err := safeFor(d).store.Local.RevealApp("tracker", []string{"token"})
	if err != nil || got["token"] != want {
		t.Fatalf("the app gets %q %v, want %q", got["token"], err, want)
	}
}

func chosen(t *testing.T, d deps, name, use string) safePlaceView {
	t.Helper()
	code, out, v := placeCall(t, d, "POST", `{"name":"`+name+`","use":"`+use+`"}`)
	if code != http.StatusOK {
		t.Fatalf("%s:%s: %d %v", use, name, code, out)
	}
	return v
}

// subscriptionToken looks like the sign-in of a Claude subscription.
func subscriptionToken(last string) string {
	return "sk-ant-" + "oat01-" + strings.Repeat("Ab3_", 20) + last
}

// restarted is the machine's runtime started anew.
func restarted(t *testing.T, d deps) deps {
	t.Helper()
	startedDefaults(t, d.DataDir)
	storesMu.Lock()
	delete(stores, d.DataDir)
	storesMu.Unlock()
	safesMu.Lock()
	delete(safesFor, d.CLI)
	safesMu.Unlock()
	connsMu.Lock()
	delete(connsFor, d.CLI)
	connsMu.Unlock()
	mcpsMu.Lock()
	delete(mcpsFor, d.CLI)
	mcpsMu.Unlock()
	return d
}

// An app refreshes its token by itself, with no word of the person: a held one is not written over the hub's by that.
func TestAHeldAppSecretStaysWithItsNewValue(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	putApp(t, d, "app-here")
	h.put(appToken, "app-hub")
	if v := moved(t, d); leftOf(v)[appToken] != "clash here,hub" {
		t.Fatalf("left %v", leftOf(v))
	}
	for _, again := range []string{"app-here-2", "app-here-3"} {
		putApp(t, d, again)
		safeFor(d).store.Local.ShareApps()
		if h.has(appToken) != "app-hub" {
			t.Fatal("the hub's value was written over without the person")
		}
		appUses(t, d, again)
		restarted(t, d)
	}
	if _, _, v := placeCall(t, d, "GET", ""); leftOf(v)[appToken] != "clash here,hub" {
		t.Fatalf("not asked any more: %v", leftOf(v))
	}
	// Once the person chose, a new value goes to every machine again.
	chosen(t, d, appToken, useHere)
	if h.has(appToken) != "app-here-3" {
		t.Fatal("the choice did not go to the hub")
	}
	putApp(t, d, "app-4")
	if h.has(appToken) != "app-4" {
		t.Fatal("a new value stays here after the choice")
	}
	if _, _, v := placeCall(t, d, "GET", ""); len(v.Left) != 0 {
		t.Fatalf("still listed: %v", leftOf(v))
	}
}

// The former owner's app goes on refreshing its token on the new owner's machine: none of it reaches the new owner's hub.
func TestAFormerOwnersRefreshedTokensStay(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	putApp(t, d, "former-app")
	putSecret(t, d, "deploy", "former-deploy")
	time.Sleep(5 * time.Millisecond)
	h.owner = agent.SafeAnswer{Person: "tag-ann", Handed: true, Since: time.Now().UnixMilli()}
	if v := moved(t, d); leftOf(v)[appToken] != "private " || !strings.Contains(leftSays(v, appToken), "the app's settings") {
		t.Fatalf("left %+v", v.Left)
	}
	putApp(t, d, "former-app-2")
	restarted(t, d)
	putApp(t, d, "former-app-3")
	if h.has(appToken) != "" {
		t.Fatal("the former owner's refreshed token went to the new owner's hub")
	}
	appUses(t, d, "former-app-3")
	// The way out the page names: removed and put again, it is the new owner's.
	if err := safeFor(d).store.Local.RemoveApp("tracker", "token"); err != nil {
		t.Fatal(err)
	}
	putApp(t, d, "ann-app")
	if h.has(appToken) != "ann-app" {
		t.Fatal("the new owner's own token stays here")
	}
	if _, _, v := placeCall(t, d, "GET", ""); leftOf(v)[appToken] != "" {
		t.Fatalf("still listed: %v", leftOf(v))
	}
}

func leftSays(v safePlaceView, id string) string {
	for _, l := range v.Left {
		if l.ID == id {
			return l.Message
		}
	}
	return ""
}

// The sign-in of a Claude subscription is renewed under its name: the new one stays as the old one did.
func TestARenewedSignInStaysHere(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	putSecret(t, d, "login", subscriptionToken("AA"))
	putSecret(t, d, "asked", subscriptionToken("AA"))
	putSecret(t, d, "copied", "v-copied")
	putApp(t, d, subscriptionToken("AA"))
	if v := moved(t, d); leftOf(v)["login"] != "sign-in " || leftOf(v)[appToken] != "sign-in " {
		t.Fatalf("left %v", leftOf(v))
	}
	store := safeFor(d).store
	putSecret(t, d, "login", subscriptionToken("BB"))
	if _, _, err := store.PutAsked(secrets.Ask{Name: "asked"}, subscriptionToken("BB")); err != nil {
		t.Fatal(err)
	}
	putApp(t, d, subscriptionToken("BB"))
	// One that is new here, or whose name was removed on the hub meanwhile, does not go either.
	putSecret(t, d, "fresh", `{"token":"`+subscriptionToken("CC")+`"}`)
	_ = h.kv.Delete(context.Background(), moveFolder+"copied")
	putSecret(t, d, "copied", subscriptionToken("CC"))
	if err := store.Local.PutApp("tracker", "second", subscriptionToken("CC")); err != nil {
		t.Fatal(err)
	}
	store.Local.ShareApps()
	check := func() {
		t.Helper()
		for p, data := range h.kv.Data {
			if strings.Contains(data[secrets.ValueKey], "sk-ant-"+"oat") {
				t.Errorf("a sign-in is on the hub under %s", p)
			}
		}
		for n, last := range map[string]string{"login": "BB", "asked": "BB", "fresh": `CC"}`, "copied": "CC"} {
			if !strings.HasSuffix(usedValue(t, d, n), last) {
				t.Errorf("%s does not have its new value here", n)
			}
		}
		appUses(t, d, subscriptionToken("BB"))
	}
	check()
	restarted(t, d)
	check()
	// Another kind of value under the name is the person's secret like any other.
	putSecret(t, d, "login", "v-plain")
	if h.has("login") != "v-plain" {
		t.Error("a secret that is no sign-in stays here")
	}
}

// Ann moved the machine and Bob has it now: her names do not stand before his, and what is left is his to decide.
func TestAMovedMachineThatIsAnothersNow(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	putSecret(t, d, "one", "ann-one")
	putSecret(t, d, "both", "ann-both")
	putSecret(t, d, "only", "ann-only")
	putApp(t, d, "ann-app")
	h.put("one", "ann-hub-one")
	h.put(appToken, "ann-hub-app")
	moved(t, d)
	time.Sleep(5 * time.Millisecond)
	h.set(func() {
		h.owner = agent.SafeAnswer{Person: "tag-bob", Handed: true, Since: time.Now().UnixMilli()}
		clear(h.kv.Data)
	})
	h.put("one", "bob-one")
	h.put("both", "bob-both")
	h.put(appToken, "bob-app")
	n := h.writes
	// The runtime notices by itself, with nobody at the page.
	if err := safeMoverFor(d).lookAtOwner(t.Context()); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"one": "bob-one", "both": "bob-both", "only": "ann-only"} {
		if got := usedValue(t, d, name); got != want {
			t.Errorf("%s is %s", name, got)
		}
	}
	appUses(t, d, "bob-app")
	_, _, v := placeCall(t, d, "GET", "")
	if got := leftOf(v); len(got) != 1 || got["only"] != "private " || !v.CanReturn {
		t.Fatalf("left %v", got)
	}
	if h.writes != n || h.has("only") != "" {
		t.Fatal("something of the former owner was sent")
	}
	// A former owner's name removed on the hub does not come to life from the file, also after a restart.
	_ = h.kv.Delete(context.Background(), moveFolder+"one")
	restarted(t, d)
	if _, err := safeFor(d).store.Reveal([]string{"one"}, secrets.Use{}); secrets.ReasonOf(err) != secrets.ReasonNotFound {
		t.Fatalf("the former owner's value is used: %v", err)
	}
	// The way back gives the machine what its file had.
	if code, out, _ := placeCall(t, d, "POST", `{"to":"local"}`); code != http.StatusOK {
		t.Fatalf("%v", out)
	}
	appUses(t, d, "ann-app")
}

// A choice pressed on a page of before the handover: the former owner's value does not go to the new owner's hub, and the
// hub's is in use by then.
func TestAChoiceAfterTheMachineChangedHands(t *testing.T) {
	for use, want := range map[string]int{useHere: http.StatusConflict, useHub: http.StatusOK} {
		h := newMoveHub()
		d := oldMachine(t, h)
		putSecret(t, d, "one", "ann-one")
		h.put("one", "hub-one")
		moved(t, d)
		h.set(func() { h.owner = agent.SafeAnswer{Person: "tag-bob", Handed: true} })
		code, out, _ := placeCall(t, d, "POST", `{"name":"one","use":"`+use+`"}`)
		if code != want || code == http.StatusConflict && out["error"] != "person-changed" {
			t.Fatalf("%s: %d %v", use, code, out)
		}
		if h.has("one") != "hub-one" || usedValue(t, d, "one") != "hub-one" {
			t.Fatalf("%s: the former owner's value is in use or was sent", use)
		}
		if _, _, v := placeCall(t, d, "GET", ""); len(v.Left) != 0 {
			t.Fatalf("%s: left %v", use, leftOf(v))
		}
	}
}

// A move cut short leaves nothing that a later switch by the installation could go by: a value put meanwhile stays.
func TestAValuePutAfterAMoveCutShortIsKept(t *testing.T) {
	for _, restart := range []bool{false, true} {
		h := newMoveHub()
		d := oldMachine(t, h)
		putApp(t, d, "v1")
		putSecret(t, d, "a", "v1")
		putSecret(t, d, "b", "v1")
		if err := safeFor(d).store.Local.PutApp("tracker", "late", "late-1"); err != nil {
			t.Fatal(err)
		}
		h.set(func() { h.stop = 3 })
		if code, _, _ := placeCall(t, d, "POST", `{"to":"hub"}`); code != http.StatusConflict || h.has(appToken) != "v1" || h.has("a") != "v1" || h.has("b") != "" {
			t.Fatalf("the cut-short move: %d", code)
		}
		h.set(func() { h.stop, h.away = 0, false })
		time.Sleep(5 * time.Millisecond)
		putApp(t, d, "v2")
		putSecret(t, d, "a", "v2")
		// The installation's word reaches every machine now.
		b := hubBlock()
		b.Defaults["safe"] = hubproto.MachineDefault{Value: "hub", From: hubproto.FromInstallation, ApplyTo: hubproto.ApplyAll}
		(&loopbackAgent{dir: d.DataDir}).list(t, b)
		if restart {
			restarted(t, d)
		} else {
			defaultsOf(d.DataDir).apply()
		}
		if safeFor(d).at().Mode != safeModeHub {
			t.Fatal("the installation's word did not reach the machine")
		}
		appUses(t, d, "v2")
		if usedValue(t, d, "a") != "v2" || h.has("a") != "v1" || h.has(appToken) != "v1" {
			t.Fatal("the stale copy on the hub is used, or was written over")
		}
		// What the move did not reach stays apart, as on a machine that never began one.
		safeFor(d).store.Local.ShareApps()
		if h.has("app/tracker/late") != "" {
			t.Fatal("an app's secret of before went up by itself")
		}
		_, _, v := placeCall(t, d, "GET", "")
		if got := leftOf(v); got["a"] != "clash here,hub" || got[appToken] != "clash here,hub" {
			t.Fatalf("left %v", got)
		}
	}
}

// «Use the hub's» for an app's secret keeps this machine's value beside it, and the way back brings it into use again.
func TestTheWayBackBringsAnAppsOwnValue(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	putApp(t, d, "app-here")
	h.put(appToken, "app-hub")
	moved(t, d)
	chosen(t, d, appToken, useHub)
	appUses(t, d, "app-hub")
	restarted(t, d)
	if list, err := safeFor(d).store.List(); err != nil || len(list) != 0 {
		t.Fatalf("the value kept aside is listed: %v %v", list, err)
	}
	// Another press does not ask again, whatever the hub's value became.
	h.put(appToken, "app-hub-2")
	if v := moved(t, d); len(v.Left) != 0 {
		t.Fatalf("asked again: %v", leftOf(v))
	}
	appUses(t, d, "app-hub-2")
	back := func() safePlaceView {
		t.Helper()
		code, out, v := placeCall(t, d, "POST", `{"to":"local"}`)
		if code != http.StatusOK {
			t.Fatalf("%v", out)
		}
		return v
	}
	if v := back(); leftOf(v)[appToken] != "differs " {
		t.Fatalf("not said that the two differ: %v", leftOf(v))
	}
	appUses(t, d, "app-here")
	if h.has(appToken) != "app-hub-2" {
		t.Fatal("the hub lost its value")
	}
	// A value put after the choice is the newer one: it goes to the hub and comes back.
	moved(t, d)
	chosen(t, d, appToken, useHub)
	putApp(t, d, "app-new")
	if v := back(); len(v.Left) != 0 {
		t.Fatalf("left %v", leftOf(v))
	}
	appUses(t, d, "app-new")
}

// A way back that failed half way leaves the running safe as a restarted one would be: a copy it made is no secret of
// the machine's own.
func TestAWayBackCutShortHoldsInTheRunningSafe(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	putSecret(t, d, "z", "v-z")
	moved(t, d)
	h.put("b", "v-b")
	h.set(func() { h.reading = func(name string) bool { return name != "z" } })
	if code, _, _ := placeCall(t, d, "POST", `{"to":"local"}`); code != http.StatusConflict || !safeFor(d).store.Local.Has("b") {
		t.Fatalf("the way back: %d", code)
	}
	h.set(func() { h.reading = nil })
	_ = h.kv.Delete(context.Background(), moveFolder+"b")
	if _, err := safeFor(d).store.Reveal([]string{"b"}, secrets.Use{}); secrets.ReasonOf(err) != secrets.ReasonNotFound {
		t.Fatalf("a secret removed on another machine works here: %v", err)
	}
	if list, err := safeFor(d).store.List(); err != nil || len(list) != 1 {
		t.Fatalf("listed %+v %v", list, err)
	}
}

// The words beside the choice say whom each side of it reaches.
func TestTheChoiceSaysWhomItReaches(t *testing.T) {
	for _, reason := range []string{heldClash, heldLimits} {
		for lang, want := range map[string]string{"en": "on all your machines", "ru": "на всех ваших машинах"} {
			t.Setenv("RUNTIME_LOCALE", lang)
			if got := heldMessage("deploy", heldSecret{Reason: reason, OnHub: true}); !strings.Contains(got, want) {
				t.Errorf("%s in %s: %s", reason, lang, got)
			}
		}
	}
}

// byInstallation gives the machine the hub's safe by the installation's word, with no move of the person.
func byInstallation(t *testing.T, d deps) {
	t.Helper()
	b := hubBlock()
	b.Defaults["safe"] = hubproto.MachineDefault{Value: "hub", From: hubproto.FromInstallation, ApplyTo: hubproto.ApplyAll}
	(&loopbackAgent{dir: d.DataDir}).list(t, b)
	defaultsOf(d.DataDir).apply()
	if safeFor(d).at().Mode != safeModeHub {
		t.Fatal("the installation's word did not reach the machine")
	}
}

// safeCall is a request of the person's page to the safe.
func safeCall(t *testing.T, d deps, method, path, body string) {
	t.Helper()
	r := httptest.NewRequest(method, "http://machine.example"+platformAPI+path, strings.NewReader(body))
	r.Header.Set("Origin", "http://machine.example")
	routes := safeFor(d).routes(d, func(string) (string, string) { return "", "" })
	if code, out := serveJSON(t, routes, r); code != http.StatusOK {
		t.Fatalf("%s %s: %d %v", method, path, code, out)
	}
}

// The sign-in of a Claude subscription put under a name the hub keeps another secret under stays on this machine, by every
// way in and however the hub's safe came here. What is put in its place waits for the person, as any other of two values.
func TestASignInUnderATakenNameStaysHere(t *testing.T) {
	const conn, key = "conn-c0123456789ab", "provider-main-key" // gitleaks:allow (names of secrets, not values)
	line := func(t *testing.T, d deps) {
		t.Setenv("RUNTIME_SECRETS_MODE", "hub")
		againDefaults(d.DataDir)
	}
	for way, c := range map[string]struct{ come, again func(*testing.T, deps) }{
		"by the move":         {func(t *testing.T, d deps) { moved(t, d) }, func(t *testing.T, d deps) { restarted(t, d) }},
		"by the installation": {byInstallation, func(t *testing.T, d deps) { restarted(t, d) }},
		"by a line": {line, func(t *testing.T, d deps) {
			restarted(t, d)
			line(t, d)
		}},
	} {
		t.Run(way, func(t *testing.T) {
			h := newMoveHub()
			d := oldMachine(t, h)
			c.come(t, d)
			names := []string{"page", "card", "app-put", conn, key, appToken}
			for _, n := range names {
				h.put(n, "hub-"+n)
			}
			// Every way in, with a value that ends so.
			put := func(value string) {
				t.Helper()
				sf := safeFor(d)
				safeCall(t, d, "PUT", "/secrets/page", `{"value":"`+value+`"}`)
				a, _, err := sf.asks.OpenScoped(secrets.Ask{Name: "card", Why: "w", Replace: true})
				if err != nil {
					t.Fatal(err)
				}
				safeCall(t, d, "POST", "/secret-asks/"+a.ID+"/put", `{"value":"`+value+`"}`)
				if _, _, err := sf.store.PutAsked(secrets.Ask{Name: "app-put"}, value); err != nil {
					t.Fatal(err)
				}
				if err := (&connSecrets{store: sf.store}).Put(conn, `{"token":"`+value+`"}`); err != nil {
					t.Fatal(err)
				}
				if err := (extproviders.SafeSecrets{Store: sf.store}).PutFor(key, value, "https://llm.example.com/v1"); err != nil {
					t.Fatal(err)
				}
				putApp(t, d, value)
			}
			check := func(last, reason string) {
				t.Helper()
				sf := safeFor(d)
				sf.store.Local.ShareApps()
				for _, n := range names {
					if h.has(n) != "hub-"+n {
						t.Errorf("the hub's %s was written over", n)
					}
					if n != appToken && !strings.HasSuffix(strings.TrimSuffix(usedValue(t, d, n), `"}`), last) {
						t.Errorf("this machine does not use its own %s", n)
					}
				}
				if got, err := sf.store.Local.RevealApp("tracker", []string{"token"}); err != nil || !strings.HasSuffix(got["token"], last) {
					t.Errorf("the app does not use this machine's own: %v", err)
				}
				_, _, v := placeCall(t, d, "GET", "")
				for _, n := range names {
					if got := leftOf(v)[n]; got != reason {
						t.Errorf("%s is listed as %q, want %q", n, got, reason)
					}
				}
				if state := strings.Join(safePlaceItem(d).State(), "\n"); !strings.Contains(state, "Stays here: page") {
					t.Errorf("the CLI does not list it: %s", state)
				}
			}
			put(subscriptionToken("AA"))
			check("AA", "sign-in hub")
			c.again(t, d)
			check("AA", "sign-in hub")
			put(subscriptionToken("BB"))
			check("BB", "sign-in hub")
			put("plain-1")
			check("plain-1", "clash here,hub")
			c.again(t, d)
			check("plain-1", "clash here,hub")
			// The person chooses.
			for n, use := range map[string]string{"page": useHere, "card": useHub, appToken: useHere} {
				if v := chosen(t, d, n, use); leftOf(v)[n] != "" {
					t.Errorf("%s is still asked", n)
				}
			}
			if h.has("page") != "plain-1" || h.has(appToken) != "plain-1" || h.has("card") != "hub-card" || usedValue(t, d, "card") != "hub-card" {
				t.Error("the choice is not in force")
			}
		})
	}
}

// The person may take the hub's in place of a sign-in, also where the machine was never moved.
func TestTheHubsValueInPlaceOfASignIn(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	byInstallation(t, d)
	h.put("login", "hub-login")
	putSecret(t, d, "login", subscriptionToken("AA"))
	chosen(t, d, "login", useHub)
	restarted(t, d)
	if usedValue(t, d, "login") != "hub-login" {
		t.Fatal("the hub's value is not in use")
	}
	putSecret(t, d, "login", subscriptionToken("BB"))
	restarted(t, d)
	if h.has("login") != "hub-login" || usedValue(t, d, "login") != subscriptionToken("BB") {
		t.Fatal("the next sign-in went to the hub or is not used")
	}
}

// A sign-in in place of a secret of some projects and sites is for the same ones, and other projects cannot put it.
func TestASignInTakesTheLimitsOfTheName(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	moved(t, d)
	store := safeFor(d).store
	for _, n := range []string{"page", "card"} {
		putSecret(t, d, n, "hub-"+n)
		if _, err := store.Metadata(n, []string{"https://api.example.com"}, []string{"/work/shop"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := store.PutAsked(secrets.Ask{Name: "card", Project: "/work/other"}, subscriptionToken("AA")); secrets.ReasonOf(err) != secrets.ReasonNotFound {
		t.Fatalf("another project took the name: %v", err)
	}
	putSecret(t, d, "page", subscriptionToken("AA"))
	if _, _, err := store.PutAsked(secrets.Ask{Name: "card", Project: "/work/shop", Origin: "https://b.example.com"}, subscriptionToken("AA")); err != nil {
		t.Fatal(err)
	}
	for n, sites := range map[string]int{"page": 1, "card": 2} {
		if h.has(n) != "hub-"+n {
			t.Errorf("the hub's %s was written over", n)
		}
		if _, err := store.Reveal([]string{n}, secrets.Use{Project: "/work/other"}); err == nil {
			t.Errorf("%s is open to another project", n)
		}
		if got, err := store.Reveal([]string{n}, secrets.Use{Project: "/work/shop"}); err != nil || got[n] != subscriptionToken("AA") {
			t.Errorf("%s does not work in its project: %v", n, err)
		}
		if v, err := store.Lookup(n, "/work/shop"); err != nil || len(v.Origins) != sites || v.Where != secrets.WhereLocal {
			t.Errorf("%s: %+v %v", n, v, err)
		}
	}
}

// While the hub is away nobody knows what it has: a sign-in is not tried there, and the hub's stands when it is back.
func TestASignInPutWhileTheHubIsAway(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	moved(t, d)
	putSecret(t, d, "login", "hub-login")
	putApp(t, d, "hub-app")
	h.set(func() { h.away = true })
	putSecret(t, d, "login", subscriptionToken("AA"))
	putApp(t, d, subscriptionToken("AA"))
	h.set(func() { h.away = false })
	restarted(t, d)
	safeFor(d).store.Local.ShareApps()
	appUses(t, d, subscriptionToken("AA"))
	if usedValue(t, d, "login") != subscriptionToken("AA") || h.has("login") != "hub-login" || h.has(appToken) != "hub-app" {
		t.Fatal("the sign-in is lost, or the hub's value is")
	}
}

// An app's sign-in under a name the hub does not have gives place to an ordinary value, which goes to every machine.
func TestAnAppsSignInUnderAFreeName(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	moved(t, d)
	putApp(t, d, subscriptionToken("AA"))
	if _, _, v := placeCall(t, d, "GET", ""); leftOf(v)[appToken] != "sign-in " || h.has(appToken) != "" {
		t.Fatalf("left %v", leftOf(v))
	}
	putApp(t, d, "app-plain")
	if _, _, v := placeCall(t, d, "GET", ""); h.has(appToken) != "app-plain" || len(v.Left) != 0 {
		t.Fatalf("left %v", leftOf(v))
	}
}

// An app's secret that was here before the installation gave the machine the hub's safe goes with its next value while the
// machine is its owner's, and stays with every value once it is somebody else's.
func TestAnAppsSecretOfBeforeTheInstallationsSafe(t *testing.T) {
	for name, c := range map[string]struct {
		handed bool
		// first is the state of the hub when the app puts the first new value.
		first func(h *moveHub, on bool)
	}{
		"the same owner":                    {false, nil},
		"the same owner, the hub is away":   {false, func(h *moveHub, on bool) { h.away = on }},
		"the same owner, an older hub":      {false, func(h *moveHub, on bool) { h.older = on }},
		"another owner":                     {true, nil},
		"another owner, the hub is away":    {true, func(h *moveHub, on bool) { h.away = on }},
		"another owner, an older hub first": {true, func(h *moveHub, on bool) { h.older = on }},
	} {
		t.Run(name, func(t *testing.T) {
			h := newMoveHub()
			d := oldMachine(t, h)
			putApp(t, d, "v1")
			time.Sleep(5 * time.Millisecond)
			if c.handed {
				h.owner = agent.SafeAnswer{Person: "tag-bob", Handed: true, Since: time.Now().UnixMilli()}
			}
			set := func(on bool) {
				if c.first != nil {
					h.set(func() { c.first(h, on) })
				}
			}
			set(true)
			byInstallation(t, d)
			putApp(t, d, "v2")
			appUses(t, d, "v2")
			if c.first != nil && h.has(appToken) != "" {
				t.Fatal("it went before it was known whose the hub's safe is")
			}
			restarted(t, d)
			set(false)
			safeFor(d).store.Local.ShareApps()
			appUses(t, d, "v2")
			_, _, v := placeCall(t, d, "GET", "")
			if !c.handed {
				if h.has(appToken) != "v2" || len(v.Left) != 0 {
					t.Fatalf("the new value does not reach the person's machines, left %v", leftOf(v))
				}
				return
			}
			if h.has(appToken) != "" || leftOf(v)[appToken] != "private " {
				t.Fatalf("the former owner's token went to the new owner's hub, left %v", leftOf(v))
			}
			restarted(t, d)
			putApp(t, d, "v3")
			appUses(t, d, "v3")
			if h.has(appToken) != "" {
				t.Fatal("the next one went")
			}
			// The new owner's own goes.
			if err := safeFor(d).store.Local.RemoveApp("tracker", "token"); err != nil {
				t.Fatal(err)
			}
			putApp(t, d, "bob-app")
			if h.has(appToken) != "bob-app" {
				t.Fatal("the new owner's own token stays here")
			}
		})
	}
}

// A machine with the installation's safe changes hands: what its apps shared with the former owner's hub does not go to the
// new owner's, not even before the runtime noticed.
func TestASharedAppSecretWhenTheMachineChangesHands(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	byInstallation(t, d)
	putApp(t, d, "ann-1")
	if h.has(appToken) != "ann-1" {
		t.Fatal("the owner's own token stays here")
	}
	time.Sleep(5 * time.Millisecond)
	h.set(func() {
		h.owner = agent.SafeAnswer{Person: "tag-bob", Handed: true, Since: time.Now().UnixMilli()}
		clear(h.kv.Data)
	})
	stays := func(value string) {
		t.Helper()
		putApp(t, d, value)
		safeFor(d).store.Local.ShareApps()
		appUses(t, d, value)
		if h.has(appToken) != "" {
			t.Fatal("the former owner's token went to the new owner's hub")
		}
	}
	stays("ann-2")
	placeCall(t, d, "GET", "") // the runtime notices
	stays("ann-3")
	restarted(t, d)
	stays("ann-4")
	if _, _, v := placeCall(t, d, "GET", ""); leftOf(v)[appToken] != "private " {
		t.Fatalf("left %v", leftOf(v))
	}
}

// The accounts' own sync takes no key that has a sign-in of a Claude subscription in it, however it is wrapped.
func TestAnAccountsKeyWithASignInStays(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	if _, err := extProvidersFor(d).Create(extproviders.Input{Name: "Main", BaseURL: "https://llm.example.com/v1", API: extproviders.APIOpenAI, Key: "acc-key"}); err != nil {
		t.Fatal(err)
	}
	own, err := extProvidersFor(d).OwnKeys()
	if err != nil || len(own) != 1 {
		t.Fatalf("%v %v", own, err)
	}
	for ref := range own {
		putSecret(t, d, ref, `{"token":"`+subscriptionToken("AA")+`"}`)
	}
	moved(t, d)
	if err := accountSyncFor(d).shared.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	for ref := range own {
		if h.has(ref) != "" || !strings.Contains(usedValue(t, d, ref), subscriptionToken("AA")) {
			t.Fatal("the sign-in went to the hub, or is lost")
		}
	}
	if here := accountSyncFor(d).shared.State().Here; len(here) != 1 || here[0].Reason != extproviders.ReasonSubscriptionToken {
		t.Fatalf("%+v", here)
	}
}
