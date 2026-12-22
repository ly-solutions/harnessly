package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/secrets"
)

// The credentials of the MCP services over the whole life of a machine's safe: the move, a renewal, the way back, the
// next move, another owner.

const (
	mcpID   = "m0123456789ab"
	mcpName = "mcp-" + mcpID
)

// oneTimeAS gives refresh tokens that are good once, and ends the whole sign-in when a spent one comes again.
type oneTimeAS struct {
	mu      sync.Mutex
	url     string
	n       int
	revoked bool
	// asked runs while a renewal waits for its answer, outside the lock; answered after it was made.
	asked, answered func()
}

func newOneTimeAS(t *testing.T) *oneTimeAS {
	a := &oneTimeAS{n: 1}
	srv := httptest.NewServer(a)
	t.Cleanup(srv.Close)
	a.url = srv.URL
	return a
}

func (a *oneTimeAS) on(asked, answered func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked, a.answered = asked, answered
}

func (a *oneTimeAS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	a.mu.Lock()
	asked, answered := a.asked, a.answered
	a.mu.Unlock()
	if asked != nil {
		asked()
	}
	a.mu.Lock()
	ok := !a.revoked && r.PostForm.Get("refresh_token") == fmt.Sprintf("rt-%d", a.n)
	if ok {
		a.n++
	} else {
		a.revoked = true
	}
	n := a.n
	a.mu.Unlock()
	if answered != nil {
		answered()
	}
	if !ok {
		secretJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	secretJSON(w, http.StatusOK, map[string]any{"access_token": fmt.Sprintf("at-%d", n), "refresh_token": fmt.Sprintf("rt-%d", n), "expires_in": 3600})
}

func (a *oneTimeAS) alive(t *testing.T, spent int) {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.revoked || a.n != spent+1 {
		t.Fatalf("renewed %d times, revoked: %v", a.n-1, a.revoked)
	}
}

// cred is the sign-in as the service gave it the n-th time, run out or not.
func (a *oneTimeAS) cred(n int, left time.Duration) string {
	raw, _ := json.Marshal(map[string]any{"oauth": map[string]any{"clientId": "c", "accessToken": fmt.Sprintf("at-%d", n), "refreshToken": fmt.Sprintf("rt-%d", n),
		"expiresAt": time.Now().Add(left), "tokenEndpoint": a.url + "/token", "resource": "", "authServer": a.url}})
	return string(raw)
}

func mcpOAuth() mcpconn.Server {
	srv := mcpDemo(mcpID)
	srv.Auth, srv.HeaderName = mcpconn.AuthOAuth, ""
	return srv
}

func bearer(value string) string { return `{"header":"Bearer ` + value + `"}` }

// another is one more machine of the person, with the hub's safe from the start.
func another(t *testing.T, h http.Handler) *mcpconn.Service {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	(&loopbackAgent{dir: dir}).write(t, "agent.json", fmt.Sprintf(`{"port":%s,"token":"local"}`, srv.URL[strings.LastIndex(srv.URL, ":")+1:]))
	folder := filepath.Join(dir, "secrets")
	remote := hubRemote(os.Getenv, folder, dir)
	sf := &safe{store: &secrets.Safe{Local: secrets.Open(folder, filepath.Join(dir, "key")), Primary: remote, Refs: remote, Where: secrets.WhereVault},
		dir: folder, place: safeStore{Mode: safeModeHub}}
	sec := &connSecrets{store: sf.store}
	s := mcpconn.New(dir, sec, nil)
	shareMCP(s, sf, sec)
	return s
}

func synced(t *testing.T, list ...*mcpconn.Service) {
	t.Helper()
	for _, s := range list {
		if err := s.Sync(); err != nil {
			t.Fatal(err)
		}
	}
}

func signs(t *testing.T, s *mcpconn.Service, id, want string) {
	t.Helper()
	h, err := s.Authorize(context.Background(), id)
	if got := h.Get("Authorization"); err != nil || got != "Bearer "+want {
		t.Fatalf("signs with %q (%v), want %s", got, err, want)
	}
}

// renews is a request the service refused: the token is renewed whatever its term.
func renews(t *testing.T, s *mcpconn.Service, id, want string) {
	t.Helper()
	h, err := s.Reauthorize(context.Background(), id)
	if got := h.Get("Authorization"); err != nil || got != "Bearer "+want {
		t.Fatalf("renewed to %q (%v), want %s", got, err, want)
	}
}

func back(t *testing.T, d deps, body string) safePlaceView {
	t.Helper()
	code, out, v := placeCall(t, d, "POST", body)
	if code != http.StatusOK || v.Place != "local" {
		t.Fatalf("the way back: %d %v", code, out)
	}
	return v
}

// sharedSignIn is a machine that moved with a signed-in service, and another one that has it too.
func sharedSignIn(t *testing.T, h *moveHub, a *oneTimeAS) (deps, *mcpconn.Service) {
	t.Helper()
	d := oldMachine(t, h)
	mcpBefore(t, d, mcpOAuth(), a.cred(1, time.Hour))
	moved(t, d)
	other := another(t, h)
	synced(t, mcpFor(d), other)
	signs(t, mcpFor(d), mcpID, "at-1")
	signs(t, other, mcpID, "at-1")
	return d, other
}

// After the way back a sign-in that is good once stays in the hub's safe and is renewed there: neither machine sends a
// token the other has spent, also after a restart and after the next move.
func TestTheWayBackKeepsASharedSignInAlive(t *testing.T) {
	h, as := newMoveHub(), newOneTimeAS(t)
	d, other := sharedSignIn(t, h, as)
	v := back(t, d, `{"to":"local"}`)
	if safeFor(d).store.Local.Has(mcpName) {
		t.Fatal("the refresh token was copied into the file")
	}
	if words := leftSays(v, mcpName); !strings.Contains(words, "sign in") {
		t.Fatalf("the person is not told where the sign-in is: %q", words)
	}
	renews(t, mcpFor(d), mcpID, "at-2")
	renews(t, other, mcpID, "at-2")
	renews(t, other, mcpID, "at-3")
	d = restarted(t, d)
	signs(t, mcpFor(d), mcpID, "at-3")
	renews(t, mcpFor(d), mcpID, "at-4")
	as.alive(t, 3)
	if v := moved(t, d); len(v.Left) != 0 {
		t.Fatalf("moved again: %v", leftOf(v))
	}
	renews(t, mcpFor(d), mcpID, "at-5")
	renews(t, other, mcpID, "at-5")
	as.alive(t, 4)
}

// A renewal the hub has not got yet is the one in use after the way back, and goes to the hub from there.
func TestTheWayBackKeepsARenewalTheHubHasNotGot(t *testing.T) {
	h, as := newMoveHub(), newOneTimeAS(t)
	d, other := sharedSignIn(t, h, as)
	as.on(nil, func() { h.set(func() { h.away = true }) })
	renews(t, mcpFor(d), mcpID, "at-2")
	as.on(nil, nil)
	if strings.Contains(h.has(mcpName), "rt-2") {
		t.Fatal("the hub has it already")
	}
	back(t, d, `{"to":"local","anyway":true}`)
	d = restarted(t, d)
	signs(t, mcpFor(d), mcpID, "at-2")
	h.set(func() { h.away = false })
	renews(t, mcpFor(d), mcpID, "at-3")
	renews(t, other, mcpID, "at-3")
	as.alive(t, 2)
}

// The way back pressed while the service answers a renewal.
func TestTheWayBackDuringARenewal(t *testing.T) {
	h, as := newMoveHub(), newOneTimeAS(t)
	d, other := sharedSignIn(t, h, as)
	asked, goOn, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	var once sync.Once
	as.on(func() { once.Do(func() { close(asked); <-goOn }) }, nil)
	go func() {
		_, err := mcpFor(d).Reauthorize(context.Background(), mcpID)
		done <- err
	}()
	<-asked
	back(t, d, `{"to":"local"}`)
	close(goOn)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	renews(t, mcpFor(d), mcpID, "at-3")
	renews(t, other, mcpID, "at-3")
	as.alive(t, 2)
}

// Keys, which nothing spends, come into the file, one this machine never used among them: they work without the hub.
func TestTheWayBackBringsTheKeysOfMCPServices(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	from := another(t, h)
	h.put(mcpName, bearer("typed"))
	srv := mcpDemo(mcpID)
	srv.Enabled, srv.CreatedAt = true, time.Now()
	rec, _ := json.Marshal(map[string]any{"version": 1, "servers": []mcpconn.Server{srv}})
	h.put(secrets.SysMCP, string(rec))
	moved(t, d)
	synced(t, mcpFor(d), from)
	if v := back(t, d, `{"to":"local"}`); len(v.Left) != 0 {
		t.Fatalf("left %v", leftOf(v))
	}
	h.set(func() { h.away = true })
	d = restarted(t, d)
	signs(t, mcpFor(d), mcpID, "typed")
	h.set(func() { h.away = false })
	signs(t, from, mcpID, "typed")
	// The same key on both sides is one service again, with nothing to choose.
	if v := moved(t, d); len(v.Left) != 0 || safeFor(d).store.Local.Has(mcpName) {
		t.Fatalf("moved again: %v", leftOf(v))
	}
	if got := mcpFor(d).SharedIDs(); len(got) != 1 {
		t.Fatalf("shared: %v", got)
	}
}

// A machine that left its hub for good says that the person has to sign in again, and the sign-in made then is its own.
func TestASharedSignInOfAMachineWithoutItsHub(t *testing.T) {
	h, as := newMoveHub(), newOneTimeAS(t)
	d, _ := sharedSignIn(t, h, as)
	back(t, d, `{"to":"local"}`)
	h.set(func() { h.away = true })
	d = restarted(t, d)
	// While the hub is only away nothing is lost, so nobody is asked to sign in.
	if _, err := mcpFor(d).Authorize(context.Background(), mcpID); mcpconn.Reason(err) != "unreachable" {
		t.Fatalf("the hub away: %v", err)
	}
	link := filepath.Join(d.DataDir, "machine.json")
	if err := os.WriteFile(link, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	d = restarted(t, d)
	if _, err := mcpFor(d).Authorize(context.Background(), mcpID); mcpconn.Reason(err) != "unreachable" {
		t.Fatalf("a damaged link is no farewell: %v", err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	d = restarted(t, d)
	if _, err := mcpFor(d).Authorize(context.Background(), mcpID); mcpconn.Reason(err) != "signin-required" {
		t.Fatalf("in no hub: %v", err)
	}
	if srv, _ := mcpFor(d).Get(mcpID); srv.State != mcpconn.StateSignIn {
		t.Fatalf("the page says %s", srv.State)
	}
}

// A hub of before the leases: nothing of the services goes or comes, and one that is shared already is not renewed apart
// after the way back either.
func TestTheWayBackWithAHubWithoutLeases(t *testing.T) {
	h, as := newMoveHub(), newOneTimeAS(t)
	h.noLeases = true
	d := oldMachine(t, h)
	mcpBefore(t, d, mcpOAuth(), as.cred(1, time.Hour))
	if v := moved(t, d); len(v.Left) != 0 || v.Stays != 0 {
		t.Fatalf("left %v, stays %d", leftOf(v), v.Stays)
	}
	renews(t, mcpFor(d), mcpID, "at-2")
	back(t, d, `{"to":"local"}`)
	renews(t, mcpFor(d), mcpID, "at-3")
	if h.has(mcpName) != "" {
		t.Fatal("a sign-in went to a hub that cannot keep it one")
	}

	h, as = newMoveHub(), newOneTimeAS(t)
	d, _ = sharedSignIn(t, h, as)
	back(t, d, `{"to":"local"}`)
	h.set(func() { h.noLeases = true })
	if _, err := mcpFor(d).Reauthorize(context.Background(), mcpID); mcpconn.Reason(err) != "unreachable" {
		t.Fatalf("renewed without a lease: %v", err)
	}
	as.alive(t, 0)
	h.set(func() { h.noLeases = false })
	renews(t, mcpFor(d), mcpID, "at-2")
	as.alive(t, 1)
}

// A service with another key and address here than on the hub waits for the person, under its own name: this machine goes
// on with its own, the others with theirs, and no key goes to the other's address.
func TestAnMCPServiceWithTwoValuesWaitsForThePerson(t *testing.T) {
	for _, use := range []string{useHere, useHub} {
		t.Run(use, func(t *testing.T) {
			h := newMoveHub()
			d := oldMachine(t, h)
			mcpBefore(t, d, mcpDemo(mcpID), bearer("old-key"))
			moved(t, d)
			other := another(t, h)
			synced(t, mcpFor(d), other)
			back(t, d, `{"to":"local"}`)
			// The service moves, with a new key, while this machine is on its own.
			file := filepath.Join(d.DataDir, "mcp-connections.json")
			raw, _ := os.ReadFile(file)
			var list map[string]any
			_ = json.Unmarshal(raw, &list)
			one := list["servers"].([]any)[0].(map[string]any)
			one["url"], one["updatedAt"] = "https://new.example.com/mcp", time.Now().UTC()
			raw, _ = json.Marshal(list)
			if err := os.WriteFile(file, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			putSecret(t, d, mcpName, bearer("new-key"))

			v := moved(t, d)
			synced(t, mcpFor(d), other)
			if got := leftOf(v); len(got) != 1 || got[mcpName] != "clash here,hub" || v.Left[0].Name != "Calendar" {
				t.Fatalf("left %v %+v", got, v.Left)
			}
			signs(t, mcpFor(d), mcpID, "new-key")
			signs(t, other, mcpID, "old-key")
			if x, _ := other.Get(mcpID); x.URL != "https://mcp.example.com/mcp" {
				t.Fatalf("the other machine sends the old key to %s", x.URL)
			}
			here := mcpFor(d).SyncState().Here
			if len(here) != 1 || !strings.Contains(mcpLeftMessage(here[0], true), "Settings → Machines") {
				t.Fatalf("the list of the services: %+v", here)
			}
			d = restarted(t, d)
			signs(t, mcpFor(d), mcpID, "new-key")

			if !safePlaceItem(d).Free(use + ":" + mcpName) {
				t.Fatal("the setting does not take the choice")
			}
			if v := chosen(t, d, mcpName, use); len(v.Left) != 0 {
				t.Fatalf("still waits: %v", leftOf(v))
			}
			synced(t, mcpFor(d), other)
			key, url := "new-key", "https://new.example.com/mcp"
			if use == useHub {
				key, url = "old-key", "https://mcp.example.com/mcp"
			}
			for _, s := range []*mcpconn.Service{mcpFor(d), other} {
				if x, _ := s.Get(mcpID); x.URL != url {
					t.Fatalf("the address is %s", x.URL)
				}
			}
			time.Sleep(time.Millisecond)
			signs(t, another2(t, h), mcpID, key)
			signs(t, mcpFor(d), mcpID, key)
			if safeFor(d).store.Local.Has(mcpName) || len(mcpFor(d).SyncState().Here) != 0 {
				t.Fatal("something of the other value stays")
			}
		})
	}
}

// another2 is a machine that comes after the choice.
func another2(t *testing.T, h http.Handler) *mcpconn.Service {
	t.Helper()
	s := another(t, h)
	synced(t, s)
	return s
}

// A sign-in of the file whose past nobody knows is not renewed before the person chose: the hub's may be the one that
// followed it. The choice goes under the lease.
func TestASignInWithTwoValuesIsNotSpent(t *testing.T) {
	h, as := newMoveHub(), newOneTimeAS(t)
	d := oldMachine(t, h)
	mcpBefore(t, d, mcpOAuth(), as.cred(1, time.Hour))
	other := another(t, h)
	moved(t, d)
	synced(t, mcpFor(d), other)
	back(t, d, `{"to":"local"}`)
	putSecret(t, d, mcpName, as.cred(1, -time.Minute)) // as a version of before left it
	renews(t, other, mcpID, "at-2")
	if v := moved(t, d); leftOf(v)[mcpName] != "clash here,hub" {
		t.Fatalf("left %v", leftOf(v))
	}
	if _, err := mcpFor(d).Authorize(context.Background(), mcpID); mcpconn.Reason(err) != "unreachable" {
		t.Fatalf("a token nobody chose: %v", err)
	}
	as.alive(t, 1)
	chosen(t, d, mcpName, useHub)
	signs(t, mcpFor(d), mcpID, "at-2")
	renews(t, mcpFor(d), mcpID, "at-3")
	as.alive(t, 2)
}

// The answer to the write of the choice was lost: the person is told that it goes on by itself, it does, and the refresh
// token is spent by one machine, whether the list follows the person or not.
func TestAChoiceForAnMCPServiceCutShort(t *testing.T) {
	for _, sync := range []string{"on", "off"} {
		t.Run(sync, func(t *testing.T) {
			h, as := newMoveHub(), newOneTimeAS(t)
			d, other := sharedSignIn(t, h, as)
			back(t, d, `{"to":"local"}`)
			as.mu.Lock()
			as.n = 2 // the person signed in anew
			as.mu.Unlock()
			putSecret(t, d, mcpName, as.cred(2, time.Hour))
			if v := moved(t, d); leftOf(v)[mcpName] != "clash here,hub" {
				t.Fatalf("left %v", leftOf(v))
			}
			t.Setenv(mcpSyncEnv, sync)
			h.set(func() { h.lost = true })
			code, out, _ := placeCall(t, d, "POST", `{"name":"`+mcpName+`","use":"here"}`)
			if said, _ := out["message"].(string); code != http.StatusConflict || out["error"] != "unfinished" || strings.Contains(said, "Nothing here has changed") {
				t.Fatalf("%d %v", code, out)
			}
			d = restarted(t, d)
			_, _, v := placeCall(t, d, "GET", "")
			if leftOf(v)[mcpName] != "clash " || !strings.Contains(leftSays(v, mcpName), "by itself") {
				t.Fatalf("the page: %+v", v.Left)
			}
			if _, err := mcpFor(d).Reauthorize(context.Background(), mcpID); mcpconn.Reason(err) != "unreachable" {
				t.Fatalf("renewed while the hub may have it: %v", err)
			}
			as.alive(t, 1)
			h.set(func() { h.away = false })
			renews(t, mcpFor(d), mcpID, "at-3")
			renews(t, other, mcpID, "at-3")
			as.alive(t, 2)
			if _, _, v := placeCall(t, d, "GET", ""); len(v.Left) != 0 || safeFor(d).store.Local.Has(mcpName) {
				t.Fatalf("not finished: %v", leftOf(v))
			}
		})
	}
}

// A service only this machine ever had: what lies of it on the hub is what the machine left there itself. It is no second
// sign-in to choose, also while the list does not follow the person, and the one in use goes on being renewed.
func TestAServiceOfThisMachineAloneIsNoChoice(t *testing.T) {
	for _, c := range []struct {
		name          string
		off, noLeases bool
		away          bool // the hub, during the way back
	}{{name: "followed"}, {name: "sync off", off: true}, {name: "older hub", noLeases: true}, {name: "sync off, back without the hub", off: true, away: true},
		{name: "older hub, back without the hub", noLeases: true, away: true}} {
		t.Run(c.name, func(t *testing.T) {
			h, as := newMoveHub(), newOneTimeAS(t)
			h.noLeases = c.noLeases
			if c.off {
				t.Setenv(mcpSyncEnv, "off")
			}
			d := oldMachine(t, h)
			mcpBefore(t, d, mcpOAuth(), as.cred(1, time.Hour))
			moved(t, d)
			if err := safeFor(d).store.Local.Remove(mcpName); err != nil {
				t.Fatal(err)
			}
			d = restarted(t, d)
			h.put(mcpName, as.cred(1, time.Hour)) // signed in after the move
			if c.away {
				// The file has a copy of it, as the way back makes one before the hub stops answering.
				if _, _, err := safeFor(d).store.Local.Put(mcpName, as.cred(1, time.Hour)); err != nil {
					t.Fatal(err)
				}
				h.set(func() { h.away = true })
			}
			back(t, d, `{"to":"local","anyway":true}`)
			h.set(func() { h.away = false })
			if !c.away && h.has(mcpName) != "" {
				t.Fatal("the hub keeps a sign-in that is spent with the next renewal")
			}
			renews(t, mcpFor(d), mcpID, "at-2")
			if v := moved(t, d); len(v.Left) != 0 {
				t.Fatalf("a choice: %v", leftOf(v))
			}
			renews(t, mcpFor(d), mcpID, "at-3")
			d = restarted(t, d)
			renews(t, mcpFor(d), mcpID, "at-4")
			as.alive(t, 3)
		})
	}
}

// The key a service names in the safe is another secret on the person's other machines: neither gets the other's.
func TestAServiceThatNamesASecretOfThisMachineStays(t *testing.T) {
	h := newMoveHub()
	d := oldMachine(t, h)
	putSecret(t, d, "deploy", "here-deploy")
	h.put("deploy", "hub-deploy")
	mcpBefore(t, d, mcpDemo(mcpID), `{"header":"Bearer here-deploy","headerSafe":"deploy"}`)
	moved(t, d)
	other := another(t, h)
	synced(t, mcpFor(d), other)
	if list, _ := other.List(); len(list) != 0 || h.has(mcpName) != "" {
		t.Fatalf("it travelled: %+v", list)
	}
	here := mcpFor(d).SyncState().Here
	if len(here) != 1 || !strings.Contains(mcpLeftMessage(here[0], true), "deploy") {
		t.Fatalf("no reason: %+v", here)
	}
	signs(t, mcpFor(d), mcpID, "here-deploy")
	// Chosen, the secret is one everywhere, and the service goes.
	chosen(t, d, "deploy", useHere)
	synced(t, mcpFor(d), other)
	signs(t, other, mcpID, "here-deploy")
	signs(t, mcpFor(d), mcpID, "here-deploy")

	// The machine that takes a service looks too: its own secret of the name does not go to the service's address.
	d2 := oldMachine(t, h)
	putSecret(t, d2, "deploy", "unrelated")
	moved(t, d2)
	synced(t, mcpFor(d2))
	signs(t, mcpFor(d2), mcpID, "here-deploy")
	back(t, d2, `{"to":"local"}`)
	signs(t, mcpFor(d2), mcpID, "here-deploy")
	d2 = restarted(t, d2)
	signs(t, mcpFor(d2), mcpID, "here-deploy")
}

// Back without the hub, this machine's own secret of a name goes on being another one than the person's others have: it
// does not go to the address of a service that names theirs, neither while the hub is away nor after.
func TestTheWayBackWithoutTheHubKeepsNamesApart(t *testing.T) {
	h := newMoveHub()
	from := oldMachine(t, h)
	putSecret(t, from, "deploy", "hub-deploy")
	mcpBefore(t, from, mcpDemo(mcpID), `{"header":"Bearer hub-deploy","headerSafe":"deploy"}`)
	moved(t, from)
	synced(t, mcpFor(from))

	// one goes back without the hub and says what stays another one afterwards.
	one := func(t *testing.T, d deps, left string) deps {
		t.Helper()
		h.set(func() { h.away = false })
		synced(t, mcpFor(d))
		signs(t, mcpFor(d), mcpID, "hub-deploy")
		h.set(func() { h.away = true })
		if got := leftOf(back(t, d, `{"to":"local","anyway":true}`))["deploy"]; got != left {
			t.Fatalf("said of the name: %q", got)
		}
		d = restarted(t, d)
		signs(t, mcpFor(d), mcpID, "hub-deploy")
		h.set(func() { h.away = false })
		if err := mcpFor(d).Tend(); err != nil {
			t.Fatal(err)
		}
		signs(t, mcpFor(d), mcpID, "hub-deploy")
		return d
	}
	t.Run("nobody chose", func(t *testing.T) {
		d := oldMachine(t, h)
		putSecret(t, d, "deploy", "unrelated")
		moved(t, d)
		one(t, d, "differs ")
	})
	t.Run("the hub's was chosen", func(t *testing.T) {
		d := oldMachine(t, h)
		putSecret(t, d, "deploy", "unrelated")
		moved(t, d)
		chosen(t, d, "deploy", useHub)
		one(t, d, "differs ")
	})
	t.Run("put after the way back", func(t *testing.T) {
		d := oldMachine(t, h)
		moved(t, d)
		d = one(t, d, "")
		putSecret(t, d, "deploy", "unrelated")
		signs(t, mcpFor(d), mcpID, "hub-deploy")
	})
}

// On a machine that was somebody else's a service's credentials are told of in the list of the services, by its name and
// with what helps, and not as a secret with a raw name.
func TestAHandedOverMachineShowsNoRawNamesOfServices(t *testing.T) {
	h := newMoveHub()
	h.owner = agent.SafeAnswer{Person: "tag-ann", Handed: true, Since: time.Now().Add(time.Hour).UnixMilli()}
	d := oldMachine(t, h)
	mcpBefore(t, d, mcpDemo(mcpID), bearer("bob"))
	h.put("mcp-m00000000000f", bearer("hub"))
	if _, _, err := safeFor(d).store.Local.Put("mcp-m00000000000f", bearer("bob")); err != nil {
		t.Fatal(err)
	}
	putSecret(t, d, "plain", "bob")
	v := moved(t, d)
	if got := leftOf(v); len(got) != 1 || got["plain"] != "private " || v.Stays != 0 {
		t.Fatalf("left %v, stays %d", got, v.Stays)
	}
	synced(t, mcpFor(d))
	if here := mcpFor(d).SyncState().Here; len(here) != 1 || here[0].Name != "Calendar" || here[0].Reason != mcpconn.StayPrivate {
		t.Fatalf("the services: %+v", here)
	}
	if h.has(mcpName) != "" {
		t.Fatal("something of the former owner was sent")
	}
}

// A machine that went back and got another owner gives them nothing of the shared sign-ins.
func TestAReturnedMachineThatIsAnothersNow(t *testing.T) {
	h, as := newMoveHub(), newOneTimeAS(t)
	d, _ := sharedSignIn(t, h, as)
	as.on(nil, func() { h.set(func() { h.away = true }) })
	renews(t, mcpFor(d), mcpID, "at-2")
	as.on(nil, nil)
	back(t, d, `{"to":"local","anyway":true}`)
	h.set(func() {
		h.away = false
		h.owner = agent.SafeAnswer{Person: "tag-bob", Handed: true, Since: time.Now().UnixMilli()}
		clear(h.kv.Data)
	})
	d = restarted(t, d)
	if err := mcpFor(d).Tend(); err != nil {
		t.Fatal(err)
	}
	if hd, err := mcpFor(d).Authorize(context.Background(), mcpID); mcpconn.Reason(err) != "signin-required" {
		t.Fatalf("the new owner signs in with the former one's: %v %v", hd, err)
	}
	if h.has(mcpName) != "" {
		t.Fatal("it went to the new owner's safe")
	}
}
