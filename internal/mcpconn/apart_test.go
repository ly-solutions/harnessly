package mcpconn

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/secrets"
)

// goesBack gives the machine its own file for a safe again, as the way back from the hub's does; joins is the next move.
func (m *machine) goesBack() {
	m.w.t.Helper()
	m.local = true
	m.restart()
	if err := m.svc.Tend(); err != nil {
		m.w.t.Fatal(err)
	}
}

func (m *machine) joins() {
	m.w.t.Helper()
	m.local = false
	m.restart()
	m.sync()
}

func (m *machine) signs(id, want string) {
	m.w.t.Helper()
	h, err := m.svc.Authorize(ctx(m.w.t), id)
	if got := h.Get("Authorization"); err != nil || got != "Bearer "+want {
		m.w.t.Fatalf("signs with %q (%v), want %s", got, err, want)
	}
}

func (m *machine) address(id string) string {
	x, _ := m.svc.Get(id)
	return x.URL
}

// keyPair is two machines with one service of the person's own that signs in with a key.
func keyPair(t *testing.T) (*world, *machine, *machine, Server) {
	w := newWorld(t)
	a, b := w.machine("ann"), w.machine("ann")
	x := a.put(Server{Name: "Mail", URL: demoURL, Transport: HTTP, Auth: AuthHeader, HeaderName: "Authorization", CatalogID: "custom-mail",
		Custom: &CustomMeta{Category: KindMail}, AuthRevision: 1}, &cred{Header: "Bearer typed"})
	a.sync()
	b.sync()
	return w, a, b, x
}

const movedURL = "https://elsewhere.example.com/mcp"

// moves changes the address of the service on this machine, with a key for the new one.
func (m *machine) moves(x Server, key string) {
	m.w.t.Helper()
	m.w.pass(time.Minute)
	if _, _, err := m.svc.SaveCustom(ctx(m.w.t), CustomInput{Kind: CustomMCP, ID: x.CatalogID, Name: "Mail", URL: movedURL,
		HeaderName: "Authorization", Keys: []CustomKey{{Name: "TOKEN"}}}, map[string]string{"TOKEN": key}); err != nil {
		m.w.t.Fatal(err)
	}
}

// A machine that went back to its file and then left the hub: the renewal the hub never got is the only one that works,
// and it is this machine's own from then on.
func TestApartARenewalOutlivesTheHub(t *testing.T) {
	w, a, _, id := pair(t)
	a.goesBack()
	w.pass(2 * time.Hour)
	w.mu.Lock()
	w.answered = func() { a.setAway(true) }
	w.mu.Unlock()
	if got := token(t, a, id); got != "at-2" {
		t.Fatalf("renewed to %s", got)
	}
	w.mu.Lock()
	w.answered = nil
	w.mu.Unlock()
	a.left = true
	a.restart()
	if got := token(t, a, id); got != "at-2" {
		t.Fatalf("after the hub: %s", got)
	}
	w.pass(2 * time.Hour)
	if got := token(t, a, id); got != "at-3" {
		t.Fatalf("renewed here: %s", got)
	}
	if err := a.svc.Tend(); err != nil {
		t.Fatal(err)
	}
	if _, revoked := w.counts(); revoked || state(t, a, id) == StateSignIn || a.svc.heldOf(id) != nil {
		t.Fatalf("revoked %v, state %s", revoked, state(t, a, id))
	}
}

// What is given on a machine that went back is that machine's: the others hear nothing of it, whether the hub answers or
// not, and the next move asks which of the two is right.
func TestApartAChangeAfterTheWayBack(t *testing.T) {
	for _, here := range []bool{true, false} {
		w, a, b, x := keyPair(t)
		a.goesBack()
		a.setAway(true)
		a.moves(x, "other")
		a.signs(x.ID, "other")
		a.setAway(false)
		b.sync()
		b.signs(x.ID, "typed")
		if a.address(x.ID) != movedURL || b.address(x.ID) != demoURL {
			t.Fatalf("addresses %s and %s", a.address(x.ID), b.address(x.ID))
		}
		a.joins()
		b.sync()
		if got := reasons(a.svc.SyncState().Here); got["Mail"] != StayTwo {
			t.Fatalf("no choice: %v", got)
		}
		if two := a.svc.Twos("ann"); len(two) != 1 || !two[0].Here || two[0].Found {
			t.Fatalf("the choice: %+v", two)
		}
		if len(a.svc.Twos("bob")) != 0 {
			t.Fatal("somebody else is asked")
		}
		a.signs(x.ID, "other")
		b.signs(x.ID, "typed")
		w.pass(time.Minute)
		if err := a.svc.Choose(x.ID, here); err != nil {
			t.Fatal(err)
		}
		if err := a.svc.Choose(x.ID, here); !errors.Is(err, ErrNoChoice) {
			t.Fatalf("chosen twice: %v", err)
		}
		key, url := "typed", demoURL
		if here {
			key, url = "other", movedURL
			// Before the other machine hears of the new address it does not send the new key to the old one.
			if h, err := b.svc.Authorize(ctx(t), x.ID); !errors.Is(err, ErrUnreachable) {
				t.Fatalf("the new key goes to the old address: %v %v", h, err)
			}
		}
		a.sync()
		b.sync()
		for _, m := range []*machine{a, b} {
			m.signs(x.ID, key)
			if m.address(x.ID) != url {
				t.Fatalf("the address is %s", m.address(x.ID))
			}
		}
		if a.InFile(secretName(x.ID)) {
			t.Fatal("the file keeps a copy")
		}
	}
}

// With the list not followed on one machine a change of the address is that machine's too, and a change made elsewhere
// brings it no key for an address it does not know.
func TestApartWithTheListSwitchedOff(t *testing.T) {
	_, a, b, x := keyPair(t)
	a.svc.SetFollowing(func() bool { return false })
	a.moves(x, "other")
	b.sync()
	a.signs(x.ID, "other")
	b.signs(x.ID, "typed")

	_, a, b, x = keyPair(t)
	a.svc.SetFollowing(func() bool { return false })
	b.moves(x, "other")
	b.sync()
	b.signs(x.ID, "other")
	if h, err := a.svc.Authorize(ctx(t), x.ID); !errors.Is(err, ErrSignInRequired) {
		t.Fatalf("the new key goes to the old address: %v %v", h, err)
	}
}

// With the list not followed a key given here is this machine's, at the address it has: the others keep theirs, and the
// person chooses between the two.
func TestApartAKeyGivenWithTheListSwitchedOff(t *testing.T) {
	_, a, b, x := keyPair(t)
	on := false
	a.svc.SetFollowing(func() bool { return on })
	b.moves(x, "other")
	b.sync()
	if _, err := a.svc.Authorize(ctx(t), x.ID); !errors.Is(err, ErrSignInRequired) || state(t, a, x.ID) != StateSignIn {
		t.Fatalf("the page does not ask for a key: %v", err)
	}
	if _, err := a.svc.SetHeader(ctx(t), x.ID, "Authorization", "typed"); err != nil {
		t.Fatal(err)
	}
	a.signs(x.ID, "typed")
	for range 2 {
		b.sync()
	}
	b.signs(x.ID, "other")
	if two := a.svc.Twos("ann"); len(two) != 1 || !two[0].Here {
		t.Fatalf("the choice: %+v", two)
	}
	on = true
	a.sync()
	a.signs(x.ID, "typed")
	b.signs(x.ID, "other")
	if err := a.svc.Choose(x.ID, false); err != nil {
		t.Fatal(err)
	}
	a.signs(x.ID, "other")
	if a.address(x.ID) != movedURL {
		t.Fatalf("the address is %s", a.address(x.ID))
	}
}

// A service removed on a machine that went back is removed there: the others keep it, with the renewal only that machine
// had.
func TestApartRemovalKeepsTheOthersSignIn(t *testing.T) {
	w, a, b, id := pair(t)
	a.goesBack()
	w.pass(2 * time.Hour)
	w.mu.Lock()
	w.answered = func() { a.setAway(true) }
	w.mu.Unlock()
	token(t, a, id)
	w.mu.Lock()
	w.answered = nil
	w.mu.Unlock()
	if err := a.svc.Remove(id); err != nil {
		t.Fatal(err)
	}
	a.setAway(false)
	if err := a.svc.Tend(); err != nil {
		t.Fatal(err)
	}
	if got := token(t, b, id); got != "at-2" {
		t.Fatalf("the other machine has %s", got)
	}
	if _, revoked := w.counts(); revoked {
		t.Fatal("the sign-in was ended")
	}
}

// The others removed the service while this machine had its own: it is not taken away here, and this machine may give it
// back to them.
func TestApartAServiceTheOthersRemoved(t *testing.T) {
	w, a, b, x := keyPair(t)
	a.goesBack()
	a.moves(x, "other")
	w.pass(time.Minute)
	if err := b.svc.Remove(x.ID); err != nil {
		t.Fatal(err)
	}
	b.sync()
	a.joins()
	a.signs(x.ID, "other")
	if err := a.svc.Choose(x.ID, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("there is none to take: %v", err)
	}
	a.signs(x.ID, "other")
	if err := a.svc.Choose(x.ID, true); err != nil {
		t.Fatal(err)
	}
	b.sync()
	b.signs(x.ID, "other")
}

// Nothing was changed on the machine that went back, so what the others removed meanwhile is removed there too, and
// nobody is asked about two values that are not there.
func TestApartACopyOfARemovedServiceGoes(t *testing.T) {
	w, a, b, x := keyPair(t)
	a.goesBack()
	if !a.InFile(secretName(x.ID)) {
		t.Fatal("the key was not copied")
	}
	w.pass(time.Minute)
	if err := b.svc.Remove(x.ID); err != nil {
		t.Fatal(err)
	}
	b.sync()
	a.joins()
	if list, _ := a.svc.List(); len(list) != 0 || len(a.svc.Twos("ann")) != 0 || a.InFile(secretName(x.ID)) {
		t.Fatalf("it stays: %+v, asked about %+v", list, a.svc.Twos("ann"))
	}
	b.sync()
	if len(b.record().Servers) != 0 {
		t.Fatal("it came back to the others")
	}
}

// A choice the hub cannot take changes nothing.
func TestApartAChoiceThatFails(t *testing.T) {
	_, a, b, x := keyPair(t)
	a.goesBack()
	a.moves(x, "other")
	a.joins()
	a.older = true
	if err := a.svc.Choose(x.ID, true); !errors.Is(err, ErrOlderHub) {
		t.Fatalf("a hub without leases: %v", err)
	}
	a.older = false
	a.swap = func(func() error) error {
		return &secrets.Refusal{Reason: secrets.ReasonUnavailable, Err: errors.New("cut")}
	}
	if err := a.svc.Choose(x.ID, true); err == nil {
		t.Fatal("the write was cut and the choice is said to be done")
	}
	a.swap = nil
	a.signs(x.ID, "other")
	b.sync()
	b.signs(x.ID, "typed")
	if len(a.svc.Twos("ann")) != 1 {
		t.Fatal("the choice is gone")
	}
}

// Credentials this machine left in the safe of a service no other machine has are not a second value: the file's, which
// were in use since, take their place.
func TestApartItsOwnLeftoverIsNoChoice(t *testing.T) {
	w := newWorld(t)
	a := w.machine("ann")
	a.local = true
	a.restart()
	x := a.put(Server{URL: demoURL, Transport: HTTP, Auth: AuthOAuth}, w.signedIn())
	old, _ := json.Marshal(&cred{OAuth: &oauthCred{AccessToken: "at-0", RefreshToken: "rt-0"}})
	if err := a.hubWrite(secretName(x.ID), string(old)); err != nil {
		t.Fatal(err)
	}
	if err := a.svc.Differ([]string{x.ID}); err != nil {
		t.Fatal(err)
	}
	a.joins()
	b := w.machine("ann")
	b.sync()
	w.pass(2 * time.Hour)
	if token(t, b, x.ID) != "at-2" || token(t, a, x.ID) != "at-2" || len(a.svc.Twos("ann")) != 0 {
		t.Fatalf("%+v", a.svc.Twos("ann"))
	}
}

// The first copy into the safe arrived and its answer did not, so this machine went on renewing its own: the safe's is spent
// by then, and the file's is the one that goes to the others.
func TestApartACopyCutShortIsNotTheOneInUse(t *testing.T) {
	w := newWorld(t)
	a := w.machine("ann")
	a.local = true
	a.restart()
	x := a.put(Server{URL: demoURL, Transport: HTTP, Auth: AuthOAuth}, w.signedIn())
	old, _ := a.ReadFile(secretName(x.ID))
	if err := a.hubWrite(secretName(x.ID), old); err != nil {
		t.Fatal(err)
	}
	w.pass(2 * time.Hour)
	if token(t, a, x.ID) != "at-2" {
		t.Fatal("not renewed")
	}
	a.joins()
	b := w.machine("ann")
	b.sync()
	w.pass(2 * time.Hour)
	if token(t, b, x.ID) != "at-3" || token(t, a, x.ID) != "at-3" {
		t.Fatal("the machines do not share the sign-in")
	}
	if _, revoked := w.counts(); revoked || a.InFile(secretName(x.ID)) {
		t.Fatalf("revoked %v", revoked)
	}
}

// Which secrets a service names, and that a name is asked about on both sides.
func TestApartNamedSecrets(t *testing.T) {
	w := newWorld(t)
	a, b := w.machine("ann"), w.machine("ann")
	_ = a.PutFile("deploy", "here")
	x := a.put(Server{Name: "Api", URL: "https://api.example.com", Transport: API, Auth: AuthEnv, Env: []EnvField{{Name: "TOKEN"}}, CatalogID: "custom-api", Custom: &CustomMeta{}},
		&cred{Env: map[string]string{"TOKEN": "here"}, EnvSafe: map[string]string{"TOKEN": "deploy"}})
	if err := a.svc.Sync(); err != nil {
		t.Fatal(err)
	}
	here := a.svc.SyncState().Here
	if i := slices.IndexFunc(here, func(l Left) bool { return l.ID == x.ID }); i < 0 || here[i].Reason != StayNamed || here[i].Secret != "deploy" {
		t.Fatalf("it went: %+v", here)
	}
	if err := a.hubWrite("deploy", "here"); err != nil {
		t.Fatal(err)
	}
	_ = a.DropFile("deploy")
	a.sync()
	b.sync()
	_ = b.PutFile("deploy", "unrelated")
	if v, ok := b.svc.valueOf(x.ID, "deploy"); ok {
		t.Fatalf("another secret of the name is used: %s", v)
	}
	if v, ok := a.svc.valueOf(x.ID, "deploy"); !ok || v != "here" {
		t.Fatalf("%q %v", v, ok)
	}
}
