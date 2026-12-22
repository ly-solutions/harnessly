package mcpconn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/secrets/secretstest"
)

// world is one person's hub, the services they use and the machines they have.
type world struct {
	t   *testing.T
	hub *secretstest.MemKV

	mu  sync.Mutex
	now time.Time
	// The service with one-time refresh tokens: refresh is the only one it takes, and one that was spent before ends
	// the whole sign-in, as RFC 9700 asks.
	refresh, access string
	n, spends       int
	revoked         bool
	// onToken runs before the service answers a renewal, answered after it.
	onToken, answered func()
	tokenDown         bool
	// probed runs once, when somebody asks an MCP server how it signs in.
	probed func()
}

func newWorld(t *testing.T) *world {
	w := &world{t: t, hub: secretstest.New(), now: time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC), refresh: "rt-1", access: "at-1", n: 1}
	w.hub.Now = w.clock
	return w
}

func (w *world) clock() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.now
}

func (w *world) pass(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = w.now.Add(d)
}

func (w *world) counts() (spends int, revoked bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.spends, w.revoked
}

func (w *world) serve(rw http.ResponseWriter, r *http.Request) {
	if about := map[string]map[string]any{
		"/.well-known/oauth-protected-resource/mcp": {"resource": "https://" + r.URL.Host + "/mcp", "authorization_servers": []string{"https://as.example.com"}},
		"/.well-known/oauth-authorization-server": {"issuer": "https://as.example.com", "authorization_endpoint": "https://as.example.com/authorize",
			"token_endpoint": "https://as.example.com/token", "registration_endpoint": "https://as.example.com/register", "code_challenge_methods_supported": []string{"S256"}},
	}[r.URL.Path]; about != nil && (r.URL.Host == "as.example.com") == (about["issuer"] != nil) {
		w.mu.Lock()
		hook := w.probed
		w.probed = nil
		w.mu.Unlock()
		if hook != nil {
			hook()
		}
		rw.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(rw).Encode(about)
		return
	}
	if r.URL.Host != "as.example.com" {
		(&fakeMCP{t: w.t, allow: func(r *http.Request) bool {
			w.mu.Lock()
			defer w.mu.Unlock()
			a := r.Header.Get("Authorization")
			return a == "Bearer "+w.access && !w.revoked || a == "Bearer typed" || a == "Bearer other"
		}}).ServeHTTP(rw, r)
		return
	}
	_ = r.ParseForm()
	w.mu.Lock()
	hook, after := w.onToken, w.answered
	w.mu.Unlock()
	if hook != nil {
		hook()
	}
	w.mu.Lock()
	defer func() {
		w.mu.Unlock()
		if after != nil {
			after()
		}
	}()
	rw.Header().Set("Content-Type", "application/json")
	switch {
	case w.tokenDown:
		rw.WriteHeader(http.StatusBadGateway)
	case w.revoked || r.PostForm.Get("refresh_token") != w.refresh:
		w.revoked = true
		rw.WriteHeader(http.StatusBadRequest)
		_, _ = rw.Write([]byte(`{"error":"invalid_grant"}`))
	default:
		w.spends++
		w.n++
		w.refresh, w.access = fmt.Sprintf("rt-%d", w.n), fmt.Sprintf("at-%d", w.n)
		_ = json.NewEncoder(rw).Encode(map[string]any{"access_token": w.access, "refresh_token": w.refresh, "token_type": "bearer", "expires_in": 3600})
	}
}

// machine is one machine of the person: its own file, and the way to the hub, which can break for it alone.
type machine struct {
	w      *world
	dir    string
	person string
	handed bool
	since  time.Time
	older  bool
	// left: the machine is in no hub any more.
	left bool
	// local: the safe of the machine is its own file.
	local bool

	mu    sync.Mutex
	files map[string]string
	away  bool
	// noHold: the disk refuses the note of a renewal.
	noHold bool
	// cached is what Reveal answers of a secret instead of the hub: the runtime keeps one for half a minute.
	cached map[string]string
	// swap runs instead of the write under a lease, when it is set.
	swap func(do func() error) error
	svc  *Service
}

func (w *world) machine(person string) *machine {
	m := &machine{w: w, dir: w.t.TempDir(), person: person, files: map[string]string{}}
	m.restart()
	return m
}

// restart is the runtime of the machine started anew: only the files stay.
func (m *machine) restart() {
	s := New(m.dir, m, nil)
	s.now = m.w.clock
	s.pause = func(ctx context.Context, _ time.Duration) error { time.Sleep(time.Millisecond); return ctx.Err() }
	s.http.Client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		m.w.serve(rec, r)
		res := rec.Result()
		res.Request = r
		return res, nil
	})}
	s.MachineName = func() string { return "box-" + filepath.Base(m.dir) }
	if m.local {
		s.SetLeased(m)
	} else {
		s.SetShared(m)
	}
	m.svc = s
}

func (m *machine) setAway(on bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.away = on
}

func (m *machine) reach() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.away {
		return &secrets.Refusal{Reason: secrets.ReasonUnavailable, Err: errors.New("no way to the hub")}
	}
	return nil
}

func (m *machine) path(name string) string { return m.person + "/" + name }

func (m *machine) hubRead(name string) (string, error) {
	if m.left {
		return "", ErrLeft
	}
	if err := m.reach(); err != nil {
		return "", err
	}
	d, err := m.w.hub.Read(context.Background(), m.path(name))
	if secrets.ReasonOf(err) == secrets.ReasonNotFound {
		return "", ErrNotFound
	}
	return d["value"], err
}

func (m *machine) hubWrite(name, value string) error {
	if err := m.reach(); err != nil {
		return err
	}
	return m.w.hub.Write(context.Background(), m.path(name), map[string]string{"value": value})
}

func (m *machine) Put(name, value string) error {
	if m.local {
		return m.PutFile(name, value)
	}
	if err := m.hubWrite(name, value); err != nil {
		return err
	}
	return m.DropFile(name)
}

func (m *machine) Reveal(name string) (string, error) {
	if m.local {
		return m.ReadFile(name)
	}
	if v, ok := m.cached[name]; ok {
		return v, nil
	}
	v, err := m.hubRead(name)
	if errors.Is(err, ErrNotFound) {
		return m.ReadFile(name)
	}
	return v, err
}

func (m *machine) Remove(name string) error {
	if m.InFile(name) {
		return m.DropFile(name)
	}
	return m.Forget(name)
}

func (m *machine) Who() (Owner, error) {
	if m.left {
		return Owner{}, ErrLeft
	}
	if m.older {
		return Owner{}, ErrOlderHub
	}
	return Owner{Person: m.person, Handed: m.handed, Since: m.since}, m.reach()
}

func (m *machine) ReadIndex(person string) (string, error) {
	v, err := m.hubRead(secrets.SysMCP)
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	return v, err
}
func (m *machine) WriteIndex(person, v string) error { return m.hubWrite(secrets.SysMCP, v) }

func (m *machine) Kept() (map[string]bool, error) {
	if err := m.reach(); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	names, err := m.w.hub.List(context.Background(), m.person)
	if secrets.ReasonOf(err) == secrets.ReasonNotFound {
		return out, nil
	}
	for _, n := range names {
		out[n] = true
	}
	return out, err
}
func (m *machine) Fresh(name string) (string, error) { return m.hubRead(name) }

func (m *machine) Read(name string) (string, error) {
	if v, ok := m.cached[name]; ok {
		return v, nil
	}
	return m.hubRead(name)
}

// Common: a name that is in the machine's file as well is its own.
func (m *machine) Common(name string) bool {
	_, err := m.hubRead(name)
	return err == nil && !m.InFile(name)
}

func (m *machine) Raise(person, name string) error {
	v, err := m.ReadFile(name)
	if err != nil {
		return ErrHeld
	}
	return m.Put(name, v)
}

func (m *machine) Forget(name string) error {
	if err := m.reach(); err != nil {
		return err
	}
	return m.w.hub.Delete(context.Background(), m.path(name))
}

// leases refuses as a hub of before them does.
func (m *machine) leases() error {
	if m.older {
		return &secrets.Refusal{Reason: secrets.ReasonFailed, Err: errors.New("unknown operation")}
	}
	return m.reach()
}

func (m *machine) Lease(person, name, holder string, force bool) (string, error) {
	if err := m.leases(); err != nil {
		return "", err
	}
	return m.w.hub.Lease(context.Background(), m.path(name), holder, force)
}

func (m *machine) Swap(person, name, holder, value string) error {
	do := func() error {
		if err := m.leases(); err != nil {
			return err
		}
		err := m.w.hub.Swap(context.Background(), m.path(name), holder, map[string]string{"value": value})
		if secrets.ReasonOf(err) == secrets.ReasonLeaseLost {
			return ErrLeaseLost
		}
		return err
	}
	if m.swap != nil {
		return m.swap(do)
	}
	return do()
}

func (m *machine) Release(person, name, holder string) error {
	if err := m.leases(); err != nil {
		return err
	}
	return m.w.hub.Release(context.Background(), m.path(name), holder)
}

func (m *machine) InFile(name string) bool { _, err := m.ReadFile(name); return err == nil }
func (m *machine) ReadFile(name string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.files[name]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (m *machine) PutFile(name, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.files[name] = value
	return nil
}

func (m *machine) DropFile(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.files, name)
	return nil
}

func (m *machine) Hold(id, value string) error {
	if m.noHold {
		return errors.New("disk full")
	}
	return m.PutFile("held/"+id, value)
}

func (m *machine) Held(id string) (string, error) {
	v, err := m.ReadFile("held/" + id)
	if err != nil {
		return "", nil
	}
	return v, nil
}
func (m *machine) Unhold(id string) error { return m.DropFile("held/" + id) }

func (m *machine) sync() {
	m.w.t.Helper()
	if err := m.svc.Sync(); err != nil {
		m.w.t.Fatal(err)
	}
}

// put keeps a server with its credentials as the page would have made it.
func (m *machine) put(x Server, c *cred) Server {
	m.w.t.Helper()
	if x.ID == "" {
		x.ID = newID()
	}
	if x.Name == "" {
		x.Name = "Demo"
	}
	if x.State == "" {
		x.State = StateOK
	}
	x.Enabled, x.CreatedAt = true, m.w.clock()
	if c != nil {
		if err := m.svc.writeCred(x.ID, *c); err != nil {
			m.w.t.Fatal(err)
		}
	}
	x, err := m.svc.keep(x)
	if err != nil {
		m.w.t.Fatal(err)
	}
	return x
}

func (w *world) signedIn() *cred {
	w.mu.Lock()
	defer w.mu.Unlock()
	return &cred{OAuth: &oauthCred{ClientID: "c", AccessToken: w.access, RefreshToken: w.refresh, ExpiresAt: w.now.Add(time.Hour),
		TokenEndpoint: "https://as.example.com/token", AuthServer: "https://as.example.com"}}
}

const demoURL = "https://mcp.example.com/mcp"

// pair is two machines with one signed-in service on both.
func pair(t *testing.T) (*world, *machine, *machine, string) {
	w := newWorld(t)
	a, b := w.machine("ann"), w.machine("ann")
	x := a.put(Server{URL: demoURL, Transport: HTTP, Auth: AuthOAuth}, w.signedIn())
	a.sync()
	b.sync()
	if got, err := b.svc.Get(x.ID); err != nil || got.URL != demoURL || got.State != StateUnreachable {
		t.Fatalf("the service on the other machine: %+v %v", got, err)
	}
	if got := token(t, b, x.ID); got != "at-1" {
		t.Fatalf("its sign-in there: %s", got)
	}
	return w, a, b, x.ID
}

func token(t *testing.T, m *machine, id string) string {
	t.Helper()
	h, err := m.svc.Authorize(ctx(t), id)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	return strings.TrimPrefix(h.Get("Authorization"), "Bearer ")
}

func state(t *testing.T, m *machine, id string) State {
	t.Helper()
	x, err := m.svc.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return x.State
}

func (m *machine) record() sharedRecord {
	m.w.t.Helper()
	raw, err := m.hubRead(secrets.SysMCP)
	if errors.Is(err, ErrNotFound) {
		return sharedRecord{}
	}
	rec, perr := parseShared(raw)
	if err != nil || perr != nil {
		m.w.t.Fatal(err, perr)
	}
	return rec
}

func (m *machine) hubCred(id string) *oauthCred {
	raw, err := m.hubRead(secretName(id))
	if err != nil {
		return nil
	}
	c, _ := parseCred(raw)
	return c.OAuth
}

func reasons(list []Left) map[string]string {
	out := map[string]string{}
	for _, l := range list {
		out[l.Name] = l.Reason
	}
	return out
}

// Both machines find the token run out at the same moment: one spends the refresh token, the other takes what it got.
func TestSharedRenewalAtOnce(t *testing.T) {
	w, a, b, id := pair(t)
	w.pass(2 * time.Hour)
	waiting := make(chan struct{})
	var once sync.Once
	for _, m := range []*machine{a, b} {
		m.svc.pause = func(ctx context.Context, _ time.Duration) error {
			once.Do(func() { close(waiting) }) // the other one was told to wait
			time.Sleep(time.Millisecond)
			return ctx.Err()
		}
	}
	w.onToken = func() { <-waiting }
	got := make([]string, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i, m := range []*machine{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h, err := m.svc.Authorize(context.Background(), id)
			got[i], errs[i] = h.Get("Authorization"), err
		}()
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || got[0] != "Bearer at-2" || got[1] != "Bearer at-2" {
		t.Fatalf("got %q %v", got, errs)
	}
	if spends, revoked := w.counts(); spends != 1 || revoked {
		t.Fatalf("spent %d times, revoked %v", spends, revoked)
	}
	// Turn by turn it goes on, on either machine.
	w.onToken = nil
	for i, m := range []*machine{b, a, a, b} {
		w.pass(2 * time.Hour)
		if got, want := token(t, m, id), fmt.Sprintf("at-%d", i+3); got != want {
			t.Fatalf("round %d: %s, want %s", i, got, want)
		}
	}
}

// A service that ends the previous token at each renewal: the refused machine takes the newer token and spends nothing.
func TestSharedRefusedTokenTakesTheNewerOne(t *testing.T) {
	w, a, b, id := pair(t)
	token(t, a, id)
	if _, err := b.svc.Reauthorize(ctx(t), id); err != nil {
		t.Fatal(err)
	}
	h, err := a.svc.Reauthorize(ctx(t), id)
	if spends, _ := w.counts(); err != nil || h.Get("Authorization") != "Bearer at-2" || spends != 1 {
		t.Fatalf("%v %v, spent %d", h, err, spends)
	}
	// Refused with the newest one: now it is renewed.
	if h, err = a.svc.Reauthorize(ctx(t), id); err != nil || h.Get("Authorization") != "Bearer at-3" {
		t.Fatalf("%v %v", h, err)
	}
}

// Without the hub nothing is spent: a good token goes on, one that ran out waits, and nobody is told to sign in.
func TestSharedRenewalWhileTheHubIsAway(t *testing.T) {
	w, a, b, id := pair(t)
	a.setAway(true)
	if got := token(t, a, id); got != "at-1" {
		t.Fatalf("a good token without the hub: %s", got)
	}
	w.pass(2 * time.Hour)
	if _, err := a.svc.Authorize(ctx(t), id); !errors.Is(err, ErrUnreachable) || errors.Is(err, ErrSignInRequired) {
		t.Fatalf("a token that ran out: %v", err)
	}
	if x, err := a.svc.Check(ctx(t), id); err != nil || x.State != StateOK {
		t.Fatalf("checked without the hub: %s %v", x.State, err)
	}
	if spends, _ := w.counts(); spends != 0 {
		t.Fatal("spent a refresh token without the hub")
	}
	// A machine that started without the hub does not know the credential, and says so.
	a.restart()
	if _, err := a.svc.Authorize(ctx(t), id); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("after a restart: %v", err)
	}
	if token(t, b, id) != "at-2" {
		t.Fatal("the other machine does not go on")
	}
	a.setAway(false)
	if token(t, a, id) != "at-2" {
		t.Fatal("back, it does not take the new token")
	}
}

// The hub goes away after the service answered. The new token is on the machine alone: it works there, outlives a
// restart, goes to the safe once the hub is back, and the other machine never spends the old one meanwhile.
func TestSharedRenewalIsNotLostToAnOutage(t *testing.T) {
	w, a, b, id := pair(t)
	w.pass(2 * time.Hour)
	w.answered = func() { a.setAway(true) }
	if got := token(t, a, id); got != "at-2" {
		t.Fatal(got)
	}
	w.mu.Lock()
	w.answered = nil
	w.mu.Unlock()
	if b.hubCred(id).RefreshToken != "rt-1" {
		t.Fatal("the safe has the new one already")
	}
	if got := token(t, a, id); got != "at-2" {
		t.Fatalf("again, without the hub: %s", got)
	}
	if _, err := b.svc.Authorize(ctx(t), id); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("the other machine: %v", err)
	}
	a.restart()
	if got := token(t, a, id); got != "at-2" {
		t.Fatalf("after a restart: %s", got)
	}
	// The lease has run out, and the machine that took it still has a while to come back.
	w.pass(secretstest.LeaseTTL + time.Second)
	if _, err := b.svc.Authorize(ctx(t), id); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("the other machine, the lease run out: %v", err)
	}
	a.setAway(false)
	a.sync()
	if got := b.hubCred(id); got.RefreshToken != "rt-2" {
		t.Fatalf("the safe has %s", got.RefreshToken)
	}
	if len(a.files) != 0 {
		t.Fatalf("left in the file: %d", len(a.files))
	}
	if got := token(t, b, id); got != "at-2" {
		t.Fatalf("the other machine: %s", got)
	}
	if spends, revoked := w.counts(); spends != 1 || revoked {
		t.Fatalf("spent %d times, revoked %v", spends, revoked)
	}
}

// A write whose answer was lost: the safe has the token, and the machine finds that out instead of writing again.
func TestSharedRenewalWrittenWithoutAnAnswer(t *testing.T) {
	w, a, b, id := pair(t)
	w.pass(2 * time.Hour)
	a.swap = func(do func() error) error { _ = do(); return errors.New("connection reset") }
	token(t, a, id)
	a.swap = nil
	if !a.InFile("held/" + id) {
		t.Fatal("not written down")
	}
	w.pass(2 * time.Hour)
	if token(t, b, id) != "at-3" || token(t, a, id) != "at-3" || a.InFile("held/"+id) {
		t.Fatal("the later renewal of the other machine does not win")
	}
}

type died struct{}

// The machine dies after the service answered and before the write to the hub.
func TestSharedRenewalOfAMachineThatDied(t *testing.T) {
	dies := func(m *machine, id string) {
		t.Helper()
		m.swap = func(func() error) error { panic(died{}) }
		func() {
			defer func() {
				if _, ok := recover().(died); !ok {
					t.Fatal("it did not die")
				}
			}()
			_, _ = m.svc.Authorize(context.Background(), id)
		}()
		m.swap = nil
	}
	t.Run("and starts again", func(t *testing.T) {
		w, a, b, id := pair(t)
		w.pass(2 * time.Hour)
		dies(a, id)
		a.restart()
		if token(t, a, id) != "at-2" || token(t, b, id) != "at-2" {
			t.Fatal("the renewal is lost")
		}
		if spends, revoked := w.counts(); spends != 1 || revoked {
			t.Fatalf("spent %d times, revoked %v", spends, revoked)
		}
	})
	t.Run("for good", func(t *testing.T) {
		w, a, b, id := pair(t)
		w.pass(2 * time.Hour)
		dies(a, id)
		if _, err := b.svc.Authorize(ctx(t), id); !errors.Is(err, ErrUnreachable) {
			t.Fatalf("at once: %v", err)
		}
		w.pass(secretstest.LeaseTTL + time.Second)
		if _, err := b.svc.Authorize(ctx(t), id); !errors.Is(err, ErrUnreachable) {
			t.Fatalf("just after the lease: %v", err)
		}
		if _, revoked := w.counts(); revoked {
			t.Fatal("a spent token was sent while its machine could come back")
		}
		w.pass(abandonedWait + time.Second)
		// The new token went down with the machine: a strict service needs the person, and the page says so.
		if _, err := b.svc.Authorize(ctx(t), id); !errors.Is(err, ErrSignInRequired) || state(t, b, id) != StateSignIn {
			t.Fatalf("later: %v %s", err, state(t, b, id))
		}
	})
	t.Run("before the service took the token", func(t *testing.T) {
		w, a, b, id := pair(t)
		w.pass(2 * time.Hour)
		if st, err := a.Lease("ann", secretName(id), "gone", false); err != nil || st != hubproto.LeaseGranted {
			t.Fatal(st, err)
		}
		_, _ = b.svc.Authorize(ctx(t), id)
		w.pass(secretstest.LeaseTTL + time.Second)
		_, _ = b.svc.Authorize(ctx(t), id)
		w.pass(abandonedWait + time.Second)
		if got := token(t, b, id); got != "at-2" {
			t.Fatalf("the other machine does not take over: %s", got)
		}
	})
}

// Another machine has the lease: a token that is still good is used meanwhile, one that is not waits in plain words.
func TestSharedRenewalWithTheLeaseRefused(t *testing.T) {
	w, a, b, id := pair(t)
	if _, err := a.Lease("ann", secretName(id), "other", false); err != nil {
		t.Fatal(err)
	}
	w.pass(time.Hour - 30*time.Second) // within refreshSkew of the end
	if got := token(t, b, id); got != "at-1" {
		t.Fatalf("still good: %s", got)
	}
	w.pass(time.Minute)
	if _, err := b.svc.Authorize(ctx(t), id); !errors.Is(err, errRenewing) || errors.Is(err, ErrSignInRequired) {
		t.Fatalf("run out: %v", err)
	}
	if spends, _ := w.counts(); spends != 0 || state(t, b, id) == StateSignIn {
		t.Fatal("spent without the lease, or told to sign in")
	}
	if err := a.Release("ann", secretName(id), "other"); err != nil {
		t.Fatal(err)
	}
	if got := token(t, b, id); got != "at-2" {
		t.Fatal(got)
	}
	// The hub refuses the lease itself: nothing is spent either.
	w.pass(2 * time.Hour)
	w.hub.Down = true
	if _, err := b.svc.Authorize(ctx(t), id); !errors.Is(err, ErrUnreachable) {
		t.Fatal(err)
	}
}

// The person signs in anew on one machine while the other renews the old sign-in: the person's is the one that stays.
func TestSharedNewSignInWinsOverARenewal(t *testing.T) {
	w, a, b, id := pair(t)
	w.pass(2 * time.Hour)
	mine := &cred{OAuth: &oauthCred{ClientID: "c", AccessToken: "new-at", RefreshToken: "new-rt", ExpiresAt: w.clock().Add(time.Hour), TokenEndpoint: "https://as.example.com/token"}}
	w.onToken = func() {
		if err := b.svc.writeCred(id, *mine); err != nil {
			t.Errorf("signed in: %v", err)
		}
	}
	token(t, a, id)
	w.onToken = nil
	if got := a.hubCred(id); got.RefreshToken != "new-rt" || a.InFile("held/"+id) {
		t.Fatalf("the safe has %s", got.RefreshToken)
	}
	if token(t, a, id) != "new-at" || token(t, b, id) != "new-at" {
		t.Fatal("the machines do not use the person's sign-in")
	}
	// A new sign-in without the hub is refused rather than lost.
	b.setAway(true)
	if err := b.svc.writeCred(id, *mine); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("signed in without the hub: %v", err)
	}
}

// The service ends the sign-in on one machine: only that machine says so, and the others find out for themselves.
func TestSharedSignOutStaysOnItsMachine(t *testing.T) {
	w, a, b, id := pair(t)
	w.mu.Lock()
	w.refresh = "rt-other"
	w.mu.Unlock()
	if _, err := a.svc.Reauthorize(ctx(t), id); !errors.Is(err, ErrSignInRequired) {
		t.Fatal(err)
	}
	a.sync()
	b.sync()
	if state(t, a, id) != StateSignIn || state(t, b, id) == StateSignIn || len(a.record().Servers) != 1 {
		t.Fatalf("states %s %s", state(t, a, id), state(t, b, id))
	}
	if token(t, b, id) != "at-1" {
		t.Fatal("the other machine lost a token that is still good")
	}
	// An endpoint that is away says nothing of the sign-in.
	w.mu.Lock()
	w.tokenDown = true
	w.mu.Unlock()
	w.pass(2 * time.Hour)
	if _, err := b.svc.Authorize(ctx(t), id); !errors.Is(err, ErrUnreachable) || state(t, b, id) == StateSignIn {
		t.Fatalf("%v %s", err, state(t, b, id))
	}
}

func TestSharedChangesAndRemoval(t *testing.T) {
	w, a, b, id := pair(t)
	w.pass(time.Minute)
	if _, err := b.svc.Rename(id, "Team calendar"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.svc.SetEnabled(id, false); err != nil {
		t.Fatal(err)
	}
	b.sync()
	a.sync()
	if x, _ := a.svc.Get(id); x.Name != "Team calendar" || x.Slug != "team-calendar" || x.Enabled {
		t.Fatalf("the change did not come: %+v", x)
	}
	before, _ := a.hubRead(secrets.SysMCP)
	w.pass(time.Hour)
	b.sync()
	a.sync()
	if after, _ := a.hubRead(secrets.SysMCP); after != before {
		t.Fatal("rounds without a change rewrite the record")
	}

	// Removed while the hub is away: this machine forgets it at once, the others with the next sync.
	a.setAway(true)
	if err := a.svc.Remove(id); err != nil {
		t.Fatal(err)
	}
	if _, err := a.svc.Get(id); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	a.setAway(false)
	a.sync()
	if a.hubCred(id) != nil {
		t.Fatal("the credentials stay in the safe")
	}
	b.sync()
	if _, err := b.svc.Get(id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("still on the other machine: %v", err)
	}
	b.sync()
	a.sync()
	if list, _ := a.svc.List(); len(list) != 0 || len(a.record().Servers) != 0 {
		t.Fatal("it came back")
	}
}

// Switched off, a removal is this machine's alone, and the renewals still go one at a time.
func TestSharedSwitchedOff(t *testing.T) {
	w, a, b, id := pair(t)
	a.svc.SetFollowing(func() bool { return false })
	w.pass(2 * time.Hour)
	if token(t, a, id) != "at-2" || token(t, b, id) != "at-2" {
		t.Fatal("the renewal did not go under the lease")
	}
	if err := a.svc.Remove(id); err != nil {
		t.Fatal(err)
	}
	b.sync()
	if token(t, b, id) != "at-2" {
		t.Fatal("the other machine lost the service")
	}
}

func TestSharedStaysOnItsMachine(t *testing.T) {
	w := newWorld(t)
	a, b := w.machine("ann"), w.machine("ann")
	claude := "sk-ant-oat01-" + strings.Repeat("x", 20)
	a.put(Server{Name: "Loop", URL: "http://127.0.0.1:9000/mcp", Transport: HTTP, Auth: AuthNone}, nil)
	a.put(Server{Name: "Found", URL: "https://found.example.com/mcp", Transport: HTTP, Auth: AuthNone, Agent: &AgentOrigin{Key: "url:x", Present: true}}, nil)
	a.put(Server{Name: "Tool", Transport: Stdio, URL: "stdio:custom-tool", CatalogID: "custom-tool", Custom: &CustomMeta{}, Command: []string{"npx", "tool"}, Auth: AuthNone}, nil)
	a.put(Server{Name: "Sub", URL: "https://sub.example.com/mcp", Transport: HTTP, Auth: AuthHeader, HeaderName: "Authorization"}, &cred{Header: "Bearer " + claude})
	a.put(Server{Name: "Claude", URL: "https://mcp.claude.ai/v1", Transport: HTTP, Auth: AuthOAuth}, w.signedIn())
	a.put(Server{Name: "Waits", URL: "https://waits.example.com/mcp", Transport: HTTP, Auth: AuthOAuth, State: StateSignIn}, nil)
	a.put(Server{Name: "Api", URL: "https://{HOST}/v1", Transport: API, CatalogID: "custom-api", Custom: &CustomMeta{}, Auth: AuthEnv, Env: []EnvField{{Name: "HOST"}}}, &cred{Env: map[string]string{"HOST": "localhost:8080"}})
	stdio := catalogStdio(t)
	a.put(Server{Name: "File", URL: "stdio:" + stdio.ID, Transport: Stdio, CatalogID: stdio.ID, Auth: AuthEnv, Command: stdio.Command}, &cred{Env: map[string]string{"KEY": "/home/me/key.json"}})
	open := a.put(Server{Name: "Open", URL: "https://open.example.com/mcp", Transport: HTTP, Auth: AuthNone}, nil)
	a.sync()
	want := map[string]string{"Loop": StayAddress, "Found": StayAgent, "Tool": StayProgram, "Sub": StayClaude, "Claude": StayClaude,
		"Waits": StaySignIn, "Api": StayAddress, "File": StayFile}
	if got := reasons(a.svc.SyncState().Here); !sameJSON(got, want) {
		t.Fatalf("stays: %v", got)
	}
	if rec := a.record(); len(rec.Servers) != 1 || rec.Servers[0].ID != open.ID {
		t.Fatalf("the record: %v", serverIDs(rec.Servers))
	}
	for name, d := range w.hub.Data {
		if strings.Contains(d["value"], claude) {
			t.Fatalf("a sign-in of Claude is on the hub as %s", name)
		}
	}
	// The other machine is told what it does not have, whose it is and why.
	b.sync()
	left := b.svc.SyncState().Waiting
	if got := reasons(left); !sameJSON(got, want) || left[0].Machine != "box-"+filepath.Base(a.dir) {
		t.Fatalf("told: %+v", left)
	}
	if list, _ := b.svc.List(); len(list) != 1 {
		t.Fatalf("came: %v", serverIDs(list))
	}
	// A key of Claude typed over a shared server is refused; the server keeps what it has.
	if err := a.svc.writeCred(open.ID, cred{Header: "Bearer " + claude}); !errors.Is(err, ErrBadRequest) {
		t.Fatal(err)
	}
}

func catalogStdio(t *testing.T) CatalogEntry {
	t.Helper()
	for _, e := range catalog {
		if e.Transport == Stdio && len(e.Env) > 0 && !strings.HasPrefix(e.Command[0], "uv") {
			return e
		}
	}
	t.Fatal("no local server in the catalog")
	return CatalogEntry{}
}

// A program of the catalog comes with its keys and this machine's own command; without the program the page says so.
func TestSharedCatalogProgram(t *testing.T) {
	w := newWorld(t)
	a, b := w.machine("ann"), w.machine("ann")
	e := catalogStdio(t)
	x := a.put(Server{Name: e.Name, URL: "stdio:" + e.ID, Transport: Stdio, CatalogID: e.ID, Auth: AuthEnv,
		Command: []string{"/opt/elsewhere/run"}, Env: slices.Clone(e.Env)}, &cred{Env: map[string]string{e.Env[0].Name: "value"}})
	a.sync()
	if r := a.record().Servers[0]; len(r.Command) != 0 || r.URL != "" {
		t.Fatalf("a command in the record: %+v", r)
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	b.sync()
	got, err := b.svc.Get(x.ID)
	if err != nil || !slices.Equal(got.Command, e.Command) || got.URL != "stdio:"+e.ID {
		t.Fatalf("%+v %v", got, err)
	}
	if _, found := findInstalled(e.Command[0]); !found {
		if l := b.svc.SyncState().Waiting; len(l) != 1 || l[0].Reason != StayNoProgram || l[0].Program != e.Command[0] {
			t.Fatalf("told: %+v", l)
		}
	}
	// What a record says of a program or a service this version does not know is not taken.
	rec := a.record()
	rec.Servers = append(rec.Servers,
		Server{ID: "m1", Name: "Later", CatalogID: "from-the-future", Transport: HTTP, URL: demoURL, CreatedAt: w.clock()},
		Server{ID: "m2", Name: "Command", CatalogID: "custom-c", Custom: &CustomMeta{}, Transport: Stdio, Command: []string{"sh"}, CreatedAt: w.clock()})
	raw, _ := json.Marshal(rec)
	if err := a.WriteIndex("ann", string(raw)); err != nil {
		t.Fatal(err)
	}
	b.sync()
	if got := reasons(b.svc.SyncState().Waiting); got["Later"] != StayNewer || got["Command"] != StayProgram {
		t.Fatalf("told: %v", got)
	}
	if list, _ := b.svc.List(); len(list) != 1 || len(b.record().Servers) != 3 {
		t.Fatal("taken, or lost from the record")
	}
}

// Two machines that connected one service on their own keep their own, and both say so.
func TestSharedClash(t *testing.T) {
	w, a, b, id := pair(t)
	c := w.machine("ann")
	own := c.put(Server{Name: "Mine", URL: demoURL, Transport: HTTP, Auth: AuthHeader, HeaderName: "Authorization"}, &cred{Header: "Bearer typed"})
	c.sync()
	st := c.svc.SyncState()
	if reasons(st.Here)["Mine"] != StayClash || reasons(st.Waiting)["Demo"] != StayClash {
		t.Fatalf("%+v", st)
	}
	if list, _ := c.svc.List(); len(list) != 1 || len(a.record().Servers) != 1 {
		t.Fatal("a second one of the same service")
	}
	if err := c.svc.Remove(own.ID); err != nil {
		t.Fatal(err)
	}
	c.sync()
	if _, err := c.svc.Get(id); err != nil {
		t.Fatalf("one removed, the other does not come: %v", err)
	}
	// An agent's own entry of the same address is no rival: the shared one takes it in and none of its keys.
	b.put(Server{Name: "In config", URL: demoURL, Transport: HTTP, Auth: AuthHeader, HeaderName: "Authorization", Agent: &AgentOrigin{Key: "url:" + demoURL, Names: []string{"x"}, From: []string{"codex"}, Present: true}}, &cred{Header: "Bearer literal"})
	if _, err := b.svc.SyncAgents([]Found{{Name: "x", From: "codex", Transport: HTTP, URL: demoURL}}, nil); err != nil {
		t.Fatal(err)
	}
	list, _ := b.svc.List()
	if len(list) != 1 || list[0].ID != id || !list[0].Agent.Adopted || b.hubCred(id) == nil {
		t.Fatalf("%+v", list)
	}
	b.sync()
	if len(b.record().Servers) != 1 {
		t.Fatal("the shared one left the record")
	}
}

// A machine that came from somebody else gives away nothing of theirs, not even when it renews what they left.
func TestSharedOfAMachineHandedOver(t *testing.T) {
	w := newWorld(t)
	m := w.machine("bob")
	x := Server{ID: newID(), Name: "Old", URL: demoURL, Transport: HTTP, Auth: AuthOAuth, State: StateOK}
	raw, _ := json.Marshal(w.signedIn())
	_ = m.PutFile(secretName(x.ID), string(raw))
	m.put(x, nil)
	w.pass(24 * time.Hour)
	m.person, m.handed, m.since = "ann", true, w.clock()
	// Before the first round nobody knows yet that it is not hers.
	if token(t, m, x.ID) != "at-2" || m.hubCred(x.ID) != nil {
		t.Fatal("a previous owner's sign-in went to the new one's safe")
	}
	m.sync()
	other := w.machine("ann")
	other.sync()
	if rec := m.record(); len(rec.Servers) != 0 || len(other.svc.SyncState().Waiting) != 0 {
		t.Fatalf("told to the others: %+v", rec)
	}
	if reasons(m.svc.SyncState().Here)["Old"] != StayPrivate {
		t.Fatalf("%+v", m.svc.SyncState().Here)
	}
	w.pass(2 * time.Hour)
	if token(t, m, x.ID) != "at-3" || m.hubCred(x.ID) != nil {
		t.Fatal("a private sign-in was renewed into the hub")
	}
	// What she connects herself is hers everywhere.
	w.pass(time.Minute)
	m.put(Server{Name: "New", URL: "https://new.example.com/mcp", Transport: HTTP, Auth: AuthNone}, nil)
	m.sync()
	other.sync()
	if list, _ := other.svc.List(); len(list) != 1 || list[0].Name != "New" {
		t.Fatalf("%+v", list)
	}
	if err := m.svc.Remove(x.ID); err != nil || m.InFile(secretName(x.ID)) {
		t.Fatalf("removed: %v", err)
	}
}

// With a hub of before the leases nothing goes or comes, and the machine's own services work as they did.
func TestSharedNeedsLeases(t *testing.T) {
	w := newWorld(t)
	a := w.machine("ann")
	a.older = true
	x := a.put(Server{URL: demoURL, Transport: HTTP, Auth: AuthOAuth}, w.signedIn())
	if err := a.svc.Sync(); !errors.Is(err, ErrOlderHub) {
		t.Fatal(err)
	}
	w.pass(2 * time.Hour)
	if token(t, a, x.ID) != "at-2" || len(a.record().Servers) != 0 {
		t.Fatal("a sign-in of this machine alone is not renewed")
	}
	// Once the hub is newer the service goes with its present sign-in.
	a.older = false
	a.sync()
	b := w.machine("ann")
	b.sync()
	if token(t, b, x.ID) != "at-2" {
		t.Fatal("not shared after the upgrade")
	}
}

// What came is tried by the loop, and the loop ends with its context.
func TestSharedRunTriesWhatCame(t *testing.T) {
	w := newWorld(t)
	a, b := w.machine("ann"), w.machine("ann")
	x := a.put(Server{URL: demoURL, Transport: HTTP, Auth: AuthHeader, HeaderName: "Authorization"}, &cred{Header: "Bearer typed"})
	a.sync()
	run, stop := context.WithCancel(context.Background())
	tried := make(chan struct{}, 1)
	b.svc.OnChange(func() {
		select {
		case tried <- struct{}{}:
		default:
		}
	})
	done := make(chan struct{})
	go func() { b.svc.Run(run); close(done) }()
	for {
		<-tried
		if got, err := b.svc.Get(x.ID); err == nil && got.State == StateOK {
			break
		}
	}
	stop()
	<-done
	if got, _ := b.svc.Get(x.ID); len(got.Tools) == 0 {
		t.Fatal("its tools are not known")
	}
}

// Files and lists of the sync hold no credential.
func TestSharedRecordHasNoSecrets(t *testing.T) {
	_, a, b, _ := pair(t)
	raw, _ := a.hubRead(secrets.SysMCP)
	for _, m := range []*machine{a, b} {
		file, err := os.ReadFile(m.svc.file)
		if err != nil || strings.Contains(string(file)+raw, "at-1") || strings.Contains(string(file)+raw, "rt-1") {
			t.Fatalf("a credential outside the safe: %v", err)
		}
	}
	if u, err := url.Parse(demoURL); err != nil || !strings.Contains(raw, u.Host) {
		t.Fatal("the record has no address")
	}
}
