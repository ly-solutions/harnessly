package mcpconn

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/secrets"
)

// A renewal the previous owner's machine could not write to their safe is neither used by the new owner nor copied into
// the new owner's safe.
func TestSharedRenewalOfAPreviousOwner(t *testing.T) {
	for _, restarted := range []bool{true, false} {
		w, a, _, id := pair(t)
		w.pass(2 * time.Hour)
		w.answered = func() { a.setAway(true) }
		if got := token(t, a, id); got != "at-2" || !a.InFile("held/"+id) {
			t.Fatalf("%s is not held here", got)
		}
		held, _ := a.Held(id)
		w.answered = nil
		w.pass(time.Minute)
		a.person, a.handed, a.since = "bob", true, w.clock()
		a.setAway(false)
		if restarted {
			a.restart()
		}
		a.sync()
		if a.InFile("held/" + id) {
			t.Fatal("the renewal of the previous owner is kept")
		}
		refused := func(when string) {
			t.Helper()
			if h, err := a.svc.Authorize(ctx(t), id); !errors.Is(err, ErrSignInRequired) {
				t.Fatalf("%s: signed in with %v %v", when, h, err)
			}
			if a.hubCred(id) != nil {
				t.Fatalf("%s: it is in the new owner's safe", when)
			}
		}
		refused("handed over")
		if state(t, a, id) != StateSignIn {
			t.Fatalf("the page says %s", state(t, a, id))
		}
		// Even one that could not be dropped is nobody's to use here.
		if err := a.Hold(id, held); err != nil {
			t.Fatal(err)
		}
		a.restart()
		refused("still in the file")
		w.pass(2 * time.Hour)
		refused("run out")
		if spends, _ := w.counts(); spends != 1 {
			t.Fatalf("the previous owner's sign-in was renewed: %d", spends)
		}
	}
}

// ownPair is two machines with a server of the person's own that signs in by OAuth.
func ownPair(t *testing.T) (*world, *machine, *machine, Server) {
	w := newWorld(t)
	a, b := w.machine("ann"), w.machine("ann")
	x := a.put(Server{Name: "Mail", URL: demoURL, Transport: HTTP, Auth: AuthOAuth, CatalogID: "custom-mail", Custom: &CustomMeta{Category: KindMail}, AuthRevision: 1}, w.signedIn())
	a.sync()
	b.sync()
	return w, a, b, x
}

// Described anew on one machine while the other renews its sign-in, a service keeps the renewed one: the copy that was
// read before, from the runtime's cache or before the service was asked, is not written back.
func TestSharedEditKeepsARenewedSignIn(t *testing.T) {
	for name, stale := range map[string]func(w *world, a, b *machine, id string){
		"cached": func(w *world, a, b *machine, id string) {
			raw, _ := b.hubRead(secretName(id))
			b.cached = map[string]string{secretName(id): raw}
			token(t, a, id)
		},
		"renewed during the probe": func(w *world, a, b *machine, id string) {
			w.probed = func() { _, _ = a.svc.Authorize(t.Context(), id) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, a, b, x := ownPair(t)
			w.pass(2 * time.Hour)
			stale(w, a, b, x.ID)
			in := CustomInput{Kind: CustomMCP, ID: x.CatalogID, Name: "Team mail", URL: demoURL, CustomMeta: CustomMeta{Category: KindMail, About: "Letters of the team."}}
			got, _, err := b.svc.SaveCustom(ctx(t), in, nil)
			if err != nil || got.ID != x.ID || got.Auth != AuthOAuth || got.AuthRevision != 1 {
				t.Fatalf("%+v %v", got, err)
			}
			b.cached = nil
			if o := a.hubCred(x.ID); o == nil || o.RefreshToken != "rt-2" {
				t.Fatalf("the safe has a spent token: %+v", o)
			}
			b.sync()
			a.sync()
			if y, _ := a.svc.Get(x.ID); y.Name != "Team mail" {
				t.Fatalf("the change did not come: %s", y.Name)
			}
			w.pass(2 * time.Hour)
			if token(t, b, x.ID) != "at-3" || token(t, a, x.ID) != "at-3" {
				t.Fatal("the sign-in does not go on")
			}
			if _, revoked := w.counts(); revoked {
				t.Fatal("a spent token was sent")
			}
		})
	}
}

// A key typed on one machine goes over what the safe has at that moment, not over what this machine saw before.
func TestSharedEditMergesKeys(t *testing.T) {
	w := newWorld(t)
	a, b := w.machine("ann"), w.machine("ann")
	in := CustomInput{Kind: CustomAPI, ID: "custom-orders", Name: "Orders", URL: "https://orders.example.com/v1",
		Keys: []CustomKey{{Name: "FIRST"}, {Name: "SECOND"}}, APIHeaders: map[string]string{"X-A": "{FIRST}", "X-B": "{SECOND}"}}
	x, _, err := a.svc.SaveCustom(ctx(t), in, map[string]string{"FIRST": "one", "SECOND": "two"})
	if err != nil {
		t.Fatal(err)
	}
	a.sync()
	b.sync()
	raw, _ := b.hubRead(secretName(x.ID))
	b.cached = map[string]string{secretName(x.ID): raw}
	if _, _, err := a.svc.SaveCustom(ctx(t), in, map[string]string{"FIRST": "one-new"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.svc.SaveCustom(ctx(t), in, map[string]string{"SECOND": "two-new"}); err != nil {
		t.Fatal(err)
	}
	raw, _ = a.hubRead(secretName(x.ID))
	if c, _ := parseCred(raw); c.Env["FIRST"] != "one-new" || c.Env["SECOND"] != "two-new" {
		t.Fatal("a key of the other machine is lost")
	}
}

// A service moved to another address does not take the tokens of the old one along, on any machine.
func TestSharedMovedServiceLeavesItsTokens(t *testing.T) {
	_, a, b, x := ownPair(t)
	in := CustomInput{Kind: CustomMCP, ID: x.CatalogID, Name: "Mail", URL: "https://elsewhere.example.com/mcp"}
	if _, _, err := a.svc.SaveCustom(ctx(t), in, nil); err != nil {
		t.Fatal(err)
	}
	a.sync()
	b.sync()
	for _, m := range []*machine{a, b} {
		if y, _ := m.svc.Get(x.ID); y.URL != in.URL {
			t.Fatalf("the address: %s", y.URL)
		}
		if h, err := m.svc.Authorize(ctx(t), x.ID); !errors.Is(err, ErrSignInRequired) {
			t.Fatalf("the new address gets %v %v", h, err)
		}
	}
}

// What works on one machine alone is refused for a service the others have too, and theirs goes on as it was.
func TestSharedIsNotMovedToThisMachine(t *testing.T) {
	w := newWorld(t)
	a, b := w.machine("ann"), w.machine("ann")
	api := a.put(Server{Name: "Api", URL: "https://{HOST}/v1", Transport: API, CatalogID: "custom-api", Custom: &CustomMeta{}, Auth: AuthEnv, Env: []EnvField{{Name: "HOST"}}},
		&cred{Env: map[string]string{"HOST": "api.example.com"}})
	stdio := catalogStdio(t)
	tool := a.put(Server{Name: "Tool", URL: "stdio:" + stdio.ID, Transport: Stdio, CatalogID: stdio.ID, Auth: AuthEnv, Command: stdio.Command, Env: []EnvField{{Name: "KEY"}}},
		&cred{Env: map[string]string{"KEY": "value"}})
	own := a.put(Server{Name: "Own", URL: demoURL, Transport: HTTP, Auth: AuthHeader, HeaderName: "Authorization", CatalogID: "custom-own", Custom: &CustomMeta{}},
		&cred{Header: "Bearer typed"})
	a.sync()
	b.sync()
	before, _ := json.Marshal(w.hub.Data)
	list, _ := a.svc.List()
	claude := "sk-ant-oat01-" + strings.Repeat("x", 20)
	for name, change := range map[string]func() error{
		"an address": func() error {
			_, err := a.svc.SetEnv(ctx(t), api.ID, map[string]string{"HOST": "localhost:3000"})
			return err
		},
		"an address, by the form": func() error {
			_, _, err := a.svc.SaveCustom(ctx(t), CustomInput{Kind: CustomAPI, ID: api.CatalogID, Name: "Api", URL: "https://{HOST}/v1", Keys: []CustomKey{{Name: "HOST"}}}, map[string]string{"HOST": "127.0.0.1"})
			return err
		},
		"a file": func() error {
			_, err := a.svc.SetEnv(ctx(t), tool.ID, map[string]string{"KEY": "~/key.json"})
			return err
		},
		"a server": func() error {
			_, _, err := a.svc.SaveCustom(ctx(t), CustomInput{Kind: CustomMCP, ID: own.CatalogID, Name: "Own", URL: "http://localhost:9/mcp", Keys: []CustomKey{{Name: "TOKEN"}}}, map[string]string{"TOKEN": "typed"})
			return err
		},
		"Claude in the address": func() error {
			_, _, err := a.svc.SaveCustom(ctx(t), CustomInput{Kind: CustomMCP, ID: own.CatalogID, Name: "Own", URL: "https://own.example.com/mcp?token=" + claude, Keys: []CustomKey{{Name: "TOKEN"}}}, map[string]string{"TOKEN": "typed"})
			return err
		},
	} {
		if err := change(); !errors.Is(err, ErrStaysHere) || Reason(err) != ReasonStaysHere {
			t.Errorf("%s: %v", name, err)
		}
	}
	a.sync()
	b.sync()
	if after, _ := json.Marshal(w.hub.Data); string(after) != string(before) {
		t.Fatal("the safe was changed")
	}
	if now, _ := a.svc.List(); !sameJSON(now, list) {
		t.Fatal("the list was changed")
	}
	if h, err := b.svc.Authorize(ctx(t), own.ID); err != nil || h.Get("Authorization") != "Bearer typed" {
		t.Fatalf("the other machine: %v", err)
	}
	// One that is on this machine alone goes where the person wants it.
	alone := w.machine("eve")
	y := alone.put(api, &cred{Env: map[string]string{"HOST": "api.example.com"}})
	if _, err := alone.svc.SetEnv(ctx(t), y.ID, map[string]string{"HOST": "localhost:3000"}); err != nil {
		t.Fatal(err)
	}
}

// The hub goes back to a version without leases while sign-ins are shared: they pause, say why, ask nobody to sign in,
// spend nothing, and go on once the hub is updated.
func TestSharedSignInsPauseOnAnOlderHub(t *testing.T) {
	w, a, b, id := pair(t)
	a.older, b.older = true, true
	if token(t, a, id) != "at-1" {
		t.Fatal("a good token stops at once")
	}
	w.pass(2 * time.Hour)
	for _, m := range []*machine{a, b} {
		if _, err := m.svc.Authorize(ctx(t), id); !errors.Is(err, errPaused) || !errors.Is(err, ErrUnreachable) || errors.Is(err, ErrSignInRequired) {
			t.Fatalf("run out: %v", err)
		}
		if x, err := m.svc.Check(ctx(t), id); err != nil || x.State != StateUnreachable || x.Problem != problemPaused {
			t.Fatalf("the page says %s %q %v", x.State, x.Problem, err)
		}
	}
	if spends, revoked := w.counts(); spends != 0 || revoked {
		t.Fatal("spent without a lease")
	}
	a.older, b.older = false, false
	for _, m := range []*machine{a, b} {
		if x, err := m.svc.Check(ctx(t), id); err != nil || x.State != StateOK || x.Problem != "" {
			t.Fatalf("after the update: %s %q %v", x.State, x.Problem, err)
		}
	}
	if spends, _ := w.counts(); spends != 1 {
		t.Fatalf("spent %d times", spends)
	}
}

// A sign-in of Claude does not leave its machine as a part of something else either.
func TestSharedClaudeInsideAValue(t *testing.T) {
	w := newWorld(t)
	a := w.machine("ann")
	claude := "sk-ant-oat01-" + strings.Repeat("x", 20)
	for name, x := range map[string]Server{
		"address": {URL: "https://x.example.com/mcp?token=" + claude},
		"encoded": {URL: "https://y.example.com/mcp?token=" + strings.ReplaceAll(claude, "-", "%2D")},
		"path":    {URL: "https://z.example.com/" + claude + "/mcp"},
		"guide":   {URL: "https://g.example.com/mcp", Guide: "send " + claude},
	} {
		x.Name, x.Transport, x.Auth = name, HTTP, AuthNone
		a.put(x, nil)
	}
	a.put(Server{Name: "env", URL: "https://e.example.com/v1", Transport: API, CatalogID: "custom-e", Custom: &CustomMeta{}, Auth: AuthEnv, Env: []EnvField{{Name: "CONFIG"}}},
		&cred{Env: map[string]string{"CONFIG": `{"token":"` + claude + `"}`}})
	a.sync()
	for name, why := range reasons(a.svc.SyncState().Here) {
		if why != StayClaude {
			t.Errorf("%s: %s", name, why)
		}
	}
	if n := len(a.svc.SyncState().Here); n != 5 {
		t.Errorf("%d stay", n)
	}
	for path, d := range w.hub.Data {
		if strings.Contains(d["value"], claude[:12]) {
			t.Errorf("a sign-in of Claude is on the hub as %s", path)
		}
	}
	if len(a.record().Servers) != 0 {
		t.Errorf("%s names %v", secrets.SysMCP, serverIDs(a.record().Servers))
	}
}
