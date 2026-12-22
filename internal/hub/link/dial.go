package link

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/ratelimit"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/safego"
)

var (
	errBadDial     = httpx.New(http.StatusUnauthorized, "unauthenticated", "Подпись не принята")
	errRevoked     = httpx.New(http.StatusForbidden, "forbidden", "Машина отозвана").With("reason", hubproto.RevokedReason)
	errDialFlooded = httpx.RateLimited(60)
	// errMachineBusy is a machine that signed more requests of one kind than the hub remembers: its own pause, not a
	// failed dial of its address, so the other machines behind the same address are not shut out.
	errMachineBusy = httpx.RateLimited(30)
	// errDisabled is a dial of a machine an administrator switched off: not a 403, which would make the agent stop
	// dialing until it is restarted; it keeps trying and gets in once the machine is switched on.
	errDisabled = httpx.New(http.StatusLocked, "machine_disabled", "Машина выключена администратором")
)

const (
	// maxNonces bounds what is remembered per machine: a legitimate agent dials a few times a minute at the very most.
	maxNonces = 256
	// failedDials is how many bad dials one address may make in failWindow.
	failedDials = 60
	failWindow  = 10 * time.Minute
)

// Hooks are what the hub does around a link. They run off the link's goroutines; Event hooks one at a time per link.
type Hooks struct {
	// Connected runs once the link is registered.
	Connected func(l *Link, m store.Machine)
	// Event runs for each event the agent sends, in order.
	Event func(l *Link, m store.Machine, ev Event)
	// Bulk names the events that may be dropped when the hub is behind (Link.Bulk); BulkLost runs after some were.
	Bulk     func(name string) bool
	BulkLost func(l *Link, m store.Machine)
	// Unlink runs when a machine asked, signed with its own key, to be removed (DELETE /agent/v1): the hub revokes it.
	Unlink func(r *http.Request, m store.Machine) error
	// Disconnected runs when the link ends; current says it was still the machine's link (not replaced by a newer one).
	Disconnected func(l *Link, m store.Machine, current bool)
}

// Dialer is the HTTP handler of GET /agent/v1: it checks the signed dial and runs the link.
type Dialer struct {
	DB      *store.DB
	Reg     *Registry
	Limiter *ratelimit.Limiter
	Log     *slog.Logger
	Now     func() time.Time
	Hooks   Hooks
	// Host is the host the agents dial, in the spelling of hubproto.DialHost (from the hub's public URL).
	Host string
	// MinAgentVersion refuses older agents (426); empty accepts all.
	MinAgentVersion string
	// ClientIP gives the address of whoever made a request, the trusted proxies applied.
	ClientIP func(r *http.Request) string

	mu     sync.Mutex
	nonces map[string]map[string]time.Time

	// serving counts the links being served and their Connected routines: Close waits for them, so what they write
	// (the hello, the last seen, the end of the link) is done before the hub's database closes.
	serving sync.WaitGroup
	stopMu  sync.Mutex
	// extra are the registries of other kinds of link this dialer serves (ServeDevice): Close ends them too.
	extraMu  sync.Mutex
	extra    []*Registry
	stopping bool
	// refusing is set by Refuse: new dials are answered 409 while the links already taken go on.
	refusing atomic.Bool
}

// enter counts a link about to be served; false once the dialer is closing.
func (d *Dialer) enter() bool {
	d.stopMu.Lock()
	defer d.stopMu.Unlock()
	if d.stopping {
		return false
	}
	d.serving.Add(1)
	return true
}

func (d *Dialer) closing() bool {
	d.stopMu.Lock()
	defer d.stopMu.Unlock()
	return d.stopping
}

// Close refuses new links, ends the ones open (Registry.CloseAll) and waits until their routines are done: the
// Connected hook of a fresh link and the Disconnected hook of an ended one.
func (d *Dialer) Close() {
	d.stopMu.Lock()
	d.stopping = true
	d.stopMu.Unlock()
	if d.Reg != nil {
		d.Reg.CloseAll()
	}
	d.extraMu.Lock()
	extra := d.extra
	d.extraMu.Unlock()
	for _, reg := range extra {
		reg.CloseAll()
	}
	d.serving.Wait()
}

func (d *Dialer) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d *Dialer) log() *slog.Logger {
	if d.Log != nil {
		return d.Log
	}
	return slog.Default()
}

// nonceCheck is what remember says of a nonce.
type nonceCheck int

const (
	nonceNew nonceCheck = iota
	// nonceReplayed was seen inside the memory: a replayed dial.
	nonceReplayed
	// nonceFull is a new nonce of a machine whose memory is full: too many signed requests, none replayed.
	nonceFull
)

// remember records a nonce of a machine.
func (d *Dialer) remember(machineID, nonce string, now time.Time) nonceCheck {
	return d.rememberUpTo(machineID, nonce, now, maxNonces)
}

// rememberUpTo is remember with a limit of its own: a kind of request that comes in bursts (the sources' commits) keeps
// more nonces than the dial needs.
func (d *Dialer) rememberUpTo(machineID, nonce string, now time.Time, limit int) nonceCheck {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.nonces == nil {
		d.nonces = map[string]map[string]time.Time{}
	}
	seen := d.nonces[machineID]
	if seen == nil {
		seen = map[string]time.Time{}
		d.nonces[machineID] = seen
	}
	for n, at := range seen {
		if now.Sub(at) > hubproto.NonceMemory {
			delete(seen, n)
		}
	}
	if _, replay := seen[nonce]; replay {
		return nonceReplayed
	}
	if len(seen) >= limit {
		return nonceFull
	}
	seen[nonce] = now
	return nonceNew
}

// Sweep forgets the nonces of machines that have not dialed lately; call it now and then.
func (d *Dialer) Sweep() {
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, seen := range d.nonces {
		for n, at := range seen {
			if now.Sub(at) > hubproto.NonceMemory {
				delete(seen, n)
			}
		}
		if len(seen) == 0 {
			delete(d.nonces, id)
		}
	}
}

func (d *Dialer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if d.refusing.Load() && !d.closing() {
		http.Error(w, "hub draining", http.StatusConflict)
		return
	}
	if !d.enter() {
		http.Error(w, "hub stopping", http.StatusServiceUnavailable)
		return
	}
	defer d.serving.Done()
	m, err := d.admit(r, hubproto.VerifyDial, true, "")
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	protocol, _ := strconv.Atoi(r.Header.Get("X-Harnessly-Protocol"))
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return // Accept has answered
	}
	l := New(conn, m.ID, d.log())
	l.AgentVersion, l.Protocol = strings.TrimSpace(r.Header.Get("X-Harnessly-Agent-Version")), protocol
	if protocol < hubproto.Version {
		d.log().Info("agent speaks an old protocol, closing", "machine", m.ID, "protocol", protocol)
		_ = conn.Close(websocket.StatusCode(hubproto.CloseProtocolOld), "protocol 2 required")
		return
	}
	l.Bulk = d.Hooks.Bulk
	if d.Hooks.BulkLost != nil {
		l.BulkLost = func() { d.Hooks.BulkLost(l, m) }
	}
	d.Reg.Add(l)
	if d.closing() {
		// Close ran between enter and Add: its CloseAll did not see this link.
		l.Close(websocket.StatusGoingAway, "hub restarting")
	}
	d.log().Info("agent linked", "machine", m.ID, "version", l.AgentVersion)
	if d.Hooks.Connected != nil {
		d.serving.Add(1)
		safego.Go("link connected", func() {
			defer d.serving.Done()
			d.Hooks.Connected(l, m)
		})
	}
	err = l.Serve(context.Background(), func(ev Event) {
		if d.Hooks.Event != nil {
			d.Hooks.Event(l, m, ev)
		}
	})
	current := d.Reg.Remove(l)
	d.log().Info("agent link ended", "machine", m.ID, "current", current, "reason", describe(err))
	if d.Hooks.Disconnected != nil {
		d.Hooks.Disconnected(l, m, current)
	}
}

// ServeUnlink is the handler of DELETE /agent/v1: the machine, proving itself with the signature of its own key,
// asks to be removed from the hub, which is what `harnessly-agent unlink` and the installer's --uninstall do. An
// answer of 204 means the machine is no longer the hub's; a machine already removed answers 403.
func (d *Dialer) ServeUnlink(w http.ResponseWriter, r *http.Request) {
	m, err := d.admit(r, hubproto.VerifyUnlink, false, "")
	if err == nil && d.Hooks.Unlink != nil {
		err = d.Hooks.Unlink(r, m)
	}
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.NoContent(w)
}

// AdmitSites checks the signed request of a machine for a publishing session (POST /agent/sites) and returns the
// machine. Like an unlink it needs no live link, only the machine's key.
func (d *Dialer) AdmitSites(r *http.Request) (store.Machine, error) {
	m, err := d.admit(r, hubproto.VerifySites, false, "")
	if err == nil && m.RevokedAt != nil {
		err = errRevoked
	}
	if err == nil {
		m = d.DB.S().AsPerson(r.Context(), m)
	}
	return m, err
}

// AdmitStore checks the signed request of a machine for a store session (POST /agent/store) and returns the machine.
// Its nonces are kept apart from the dial's. A machine switched off by an administrator gets no session.
func (d *Dialer) AdmitStore(r *http.Request) (store.Machine, error) {
	m, err := d.admit(r, hubproto.VerifyStore, false, "store:")
	return d.ownerless(r, m, err)
}

var (
	errRelink = httpx.New(http.StatusForbidden, hubproto.CodeRelinkRequired,
		"Машину передали другому человеку или зарегистрировали чужим кодом. Чтобы она получила личные данные владельца, он должен нажать «Принять машину» в хабе или переподключить её своим кодом: команда установки с --re-register")
	errOwnerOff = httpx.New(http.StatusForbidden, "owner_disabled", "Аккаунт владельца машины отключён")
)

// admitted is the last word on a request a machine makes in its owner's name: a switched off machine, an owner who did
// not accept the machine's keys and an owner whose account is off are all refused (store.MachinePerson). A machine
// nobody owns passes: the route says what it needs.
func (d *Dialer) admitted(r *http.Request, m store.Machine, err error) (store.Machine, error) {
	if err != nil {
		return m, err
	}
	if m.DisabledAt != nil {
		return m, errDisabled
	}
	st, err := d.DB.S().MachinePerson(r.Context(), m)
	switch {
	case err != nil:
		return m, err
	case st == store.PersonRelink:
		return m, errRelink
	case st == store.PersonDisabled:
		return m, errOwnerOff
	}
	return m, nil
}

// ownerless is admitted for a request that stands without a person: the machine passes, with no owner when its keys
// may not act for them.
func (d *Dialer) ownerless(r *http.Request, m store.Machine, err error) (store.Machine, error) {
	if err != nil {
		return m, err
	}
	if m.DisabledAt != nil {
		return m, errDisabled
	}
	return d.DB.S().AsPerson(r.Context(), m), nil
}

// AdmitSecrets checks the signed request of a machine to its safe (POST /agent/secrets), signed over body, and returns
// the machine. A machine switched off by an administrator reads no secrets either.
func (d *Dialer) AdmitSecrets(r *http.Request, body []byte) (store.Machine, error) {
	verify := func(pub ed25519.PublicKey, a hubproto.DialAuth, host string, now time.Time) error {
		return hubproto.VerifySecrets(pub, a, host, now, body)
	}
	m, err := d.admit(r, verify, false, "secrets:")
	return d.admitted(r, m, err)
}

// sourcesSpace keeps the nonces of /agent/sources apart, with a limit of their own (hubproto.SourcesNonces).
const sourcesSpace = "sources:"

// AdmitSources checks the signed request of a machine about its managed sources (POST /agent/sources), signed over
// body, and returns the machine. Its nonces are kept apart from every other kind, under a limit of their own, so a burst
// of commits never takes the beat's place nor the dial's.
func (d *Dialer) AdmitSources(r *http.Request, body []byte) (store.Machine, error) {
	verify := func(pub ed25519.PublicKey, a hubproto.DialAuth, host string, now time.Time) error {
		return hubproto.VerifySources(pub, a, host, now, body)
	}
	m, err := d.admit(r, verify, false, sourcesSpace)
	return d.admitted(r, m, err)
}

// AdmitConn checks the signed request of an agent about the connections the hub keeps (POST /agent/conn), signed over
// body, and returns the machine. Its nonces are kept apart: an agent's calls never take the beat's place nor the dial's.
func (d *Dialer) AdmitConn(r *http.Request, body []byte) (store.Machine, error) {
	verify := func(pub ed25519.PublicKey, a hubproto.DialAuth, host string, now time.Time) error {
		return hubproto.VerifyConn(pub, a, host, now, body)
	}
	m, err := d.admit(r, verify, false, "conn:")
	return d.admitted(r, m, err)
}

// AdmitAppToken checks the signed request of a machine for an app's token (POST /agent/app-token) over its body and
// returns the machine. Its nonces are kept apart from the dial's and the safe's.
func (d *Dialer) AdmitAppToken(r *http.Request, body []byte) (store.Machine, error) {
	verify := func(pub ed25519.PublicKey, a hubproto.DialAuth, host string, now time.Time) error {
		return hubproto.VerifyAppToken(pub, a, host, now, body)
	}
	m, err := d.admit(r, verify, false, "apptoken:")
	return d.admitted(r, m, err)
}

// AdmitPeers checks the signed request of a machine about messages between machines (POST /agent/peers/send and
// /agent/peers/directory) and returns the machine. Its nonces are kept apart from the dial's: a chatty machine must not
// fill the table its own link's dial needs.
func (d *Dialer) AdmitPeers(r *http.Request) (store.Machine, error) {
	m, err := d.admit(r, hubproto.VerifyPeers, false, "peers:")
	return d.ownerless(r, m, err)
}

// AdmitJobs checks the signed request of a machine about heavy jobs (POST /agent/jobs/...) and returns the machine. Its
// nonces are kept apart from the dial's and the messages'.
func (d *Dialer) AdmitJobs(r *http.Request) (store.Machine, error) {
	m, err := d.admit(r, hubproto.VerifyJobs, false, "jobs:")
	return d.admitted(r, m, err)
}

// AdmitMemory checks the signed request of a machine about its person's memory (POST /agent/memory/*) and returns the
// machine. Its nonces are kept apart from the dial's and the messages'.

// AdmitManagement verifies the signed batch or result request and checks the machine owner.
func (d *Dialer) AdmitManagement(r *http.Request, body []byte) (store.Machine, error) {
	verify := func(pub ed25519.PublicKey, a hubproto.DialAuth, host string, now time.Time) error {
		return hubproto.VerifyManagement(pub, a, host, now, body)
	}
	m, err := d.admit(r, verify, false, "management:")
	return d.admitted(r, m, err)
}

// AdmitRoutines checks the signed routines call of a machine (POST /agent/routines) and returns the machine.
func (d *Dialer) AdmitRoutines(r *http.Request) (store.Machine, error) {
	m, err := d.admit(r, hubproto.VerifyRoutines, false, "routines:")
	return d.admitted(r, m, err)
}

func (d *Dialer) AdmitMemory(r *http.Request) (store.Machine, error) {
	m, err := d.admit(r, hubproto.VerifyMemory, false, "memory:")
	return d.admitted(r, m, err)
}

// AdmitSettings checks the signed request of a machine about its person's settings (POST /agent/settings), signed over
// body, and returns the machine. Its nonces are kept apart from the other kinds'.
func (d *Dialer) AdmitSettings(r *http.Request, body []byte) (store.Machine, error) {
	verify := func(pub ed25519.PublicKey, a hubproto.DialAuth, host string, now time.Time) error {
		return hubproto.VerifySettings(pub, a, host, now, body)
	}
	m, err := d.admit(r, verify, false, "settings:")
	return d.admitted(r, m, err)
}

func (d *Dialer) AdmitHistory(r *http.Request) (store.Machine, error) {
	m, err := d.admit(r, hubproto.VerifyHistory, false, "history:")
	return d.admitted(r, m, err)
}

func describe(err error) string {
	if err == nil {
		return ""
	}
	if code := websocket.CloseStatus(err); code != -1 {
		return "closed " + strconv.Itoa(int(code))
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	return err.Error()
}

// admit checks the signed dial: the machine, its key, the time, the host and a nonce not seen before (in nonceSpace, a
// prefix of the machine's id that keeps a kind of request's nonces apart).
func (d *Dialer) admit(r *http.Request, verify func(ed25519.PublicKey, hubproto.DialAuth, string, time.Time) error, checkVersion bool, nonceSpace string) (store.Machine, error) {
	ip := ratelimit.IPKey(d.ClientIP(r))
	if ok, _ := d.Limiter.Peek("dialfail:"+ip, failedDials, failWindow); !ok {
		return store.Machine{}, errDialFlooded
	}
	bad := func(reason string) (store.Machine, error) {
		d.Limiter.Allow("dialfail:"+ip, failedDials, failWindow)
		d.log().Info("agent dial refused", "reason", reason, "ip", d.ClientIP(r))
		return store.Machine{}, errBadDial
	}
	a, err := hubproto.ParseDialHeader(r.Header.Get("Authorization"))
	if err != nil {
		return bad("header")
	}
	m, err := d.DB.S().MachineByID(r.Context(), a.MachineID)
	if errors.Is(err, store.ErrNotFound) {
		return bad("unknown machine")
	}
	if err != nil {
		return store.Machine{}, err
	}
	pub, err := base64.StdEncoding.DecodeString(m.KeyPub)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return bad("stored key")
	}
	now := d.now()
	if err := verify(ed25519.PublicKey(pub), a, d.Host, now); err != nil {
		return bad(err.Error())
	}
	// The signature is good: from here on it is the machine's owner talking, and what is said may be honest.
	if m.RevokedAt != nil {
		return store.Machine{}, errRevoked
	}
	if m.DisabledAt != nil && checkVersion {
		return store.Machine{}, errDisabled
	}
	limit := maxNonces
	if nonceSpace == sourcesSpace {
		limit = hubproto.SourcesNonces
	}
	switch d.rememberUpTo(nonceSpace+m.ID, a.Nonce, now, limit) {
	case nonceReplayed:
		return bad("replayed nonce")
	case nonceFull:
		d.log().Info("agent dial paused", "reason", "too many signed requests", "space", strings.TrimSuffix(nonceSpace, ":"), "machine", m.ID)
		return store.Machine{}, errMachineBusy
	}
	if v := strings.TrimSpace(r.Header.Get("X-Harnessly-Agent-Version")); checkVersion && d.MinAgentVersion != "" && OlderThan(v, d.MinAgentVersion) {
		return store.Machine{}, httpx.New(hubproto.StatusUpgradeAgent, "upgrade_required", "Обновите агента: нужна версия "+d.MinAgentVersion+" или новее")
	}
	return m, nil
}

// OlderThan says whether version a is older than min, comparing dotted numbers ("v1.4.2" and "1.4.2-dev" read as
// 1.4.2). A version that is not numbers (a "dev" build) is never older.
func OlderThan(a, min string) bool {
	av, ok1 := parseVersion(a)
	mv, ok2 := parseVersion(min)
	if !ok1 || !ok2 {
		return false
	}
	for i := range av {
		if av[i] != mv[i] {
			return av[i] < mv[i]
		}
	}
	return false
}

func parseVersion(s string) (v [3]int, ok bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if i := strings.IndexAny(s, "-+ "); i >= 0 {
		s = s[:i]
	}
	if s == "" {
		return v, false
	}
	parts := strings.Split(s, ".")
	if len(parts) > 3 {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

// AdmitDevices checks the signed request of a machine about its person's devices (POST /agent/devices/*)
// and returns the machine. Its nonces are kept apart from the dial's.
func (d *Dialer) AdmitDevices(r *http.Request) (store.Machine, error) {
	m, err := d.admit(r, hubproto.VerifyDevices, false, "devices:")
	return d.admitted(r, m, err)
}

// AdmitDevice checks the signed dial of a desktop shell (GET /device/v1): the device, its key, the time, the
// host and a fresh nonce. A revoked device is refused like a revoked machine.
func (d *Dialer) AdmitDevice(r *http.Request) (store.Device, error) {
	ip := ratelimit.IPKey(d.ClientIP(r))
	if ok, _ := d.Limiter.Peek("dialfail:"+ip, failedDials, failWindow); !ok {
		return store.Device{}, errDialFlooded
	}
	bad := func(reason string) (store.Device, error) {
		d.Limiter.Allow("dialfail:"+ip, failedDials, failWindow)
		d.log().Info("device dial refused", "reason", reason, "ip", d.ClientIP(r))
		return store.Device{}, errBadDial
	}
	a, err := hubproto.ParseDialHeader(r.Header.Get("Authorization"))
	if err != nil || !strings.HasPrefix(a.MachineID, hubproto.DeviceIDPrefix) {
		return bad("header")
	}
	dev, err := d.DB.S().DeviceByID(r.Context(), a.MachineID)
	if errors.Is(err, store.ErrNotFound) {
		return bad("unknown device")
	}
	if err != nil {
		return store.Device{}, err
	}
	pub, err := base64.StdEncoding.DecodeString(dev.PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return bad("stored key")
	}
	now := d.now()
	if err := hubproto.VerifyDeviceDial(ed25519.PublicKey(pub), a, d.Host, now); err != nil {
		return bad(err.Error())
	}
	if dev.RevokedAt != nil {
		return store.Device{}, errRevoked
	}
	switch d.rememberUpTo("device:"+dev.ID, a.Nonce, now, maxNonces) {
	case nonceReplayed:
		return bad("replayed nonce")
	case nonceFull:
		return store.Device{}, errMachineBusy
	}
	return dev, nil
}

// DeviceHooks are what the hub does with a desktop shell's link.
type DeviceHooks struct {
	// Allowed says whether devices are on for the device's person (the rollout switch); off answers 404.
	Allowed func(r *http.Request, dev store.Device) bool
	// Connected runs once the link is registered; Event for each event the shell sends, in order.
	Connected func(l *Link, dev store.Device)
	Event     func(l *Link, dev store.Device, ev Event)
	// Disconnected runs when the link ends.
	Disconnected func(l *Link, dev store.Device, current bool)
}

// ServeDevice runs the link of a desktop shell (GET /device/v1) in reg, a registry of devices apart from the machines'.
// It speaks protocol 2 like an agent: the hub calls the shell's tools, the shell sends its hello and its rights.
func (d *Dialer) ServeDevice(reg *Registry, hooks DeviceHooks) http.Handler {
	d.extraMu.Lock()
	d.extra = append(d.extra, reg)
	d.extraMu.Unlock()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.refusing.Load() && !d.closing() {
			http.Error(w, "hub draining", http.StatusConflict)
			return
		}
		if !d.enter() {
			http.Error(w, "hub stopping", http.StatusServiceUnavailable)
			return
		}
		defer d.serving.Done()
		dev, err := d.AdmitDevice(r)
		if err == nil && hooks.Allowed != nil && !hooks.Allowed(r, dev) {
			err = httpx.ErrNotFound
		}
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
		if err != nil {
			return
		}
		l := New(conn, dev.ID, d.log())
		l.AgentVersion = strings.TrimSpace(r.Header.Get("X-Harnessly-Shell-Version"))
		l.Protocol = hubproto.Version
		reg.Add(l)
		if d.closing() {
			l.Close(websocket.StatusGoingAway, "hub restarting")
		}
		d.log().Info("device linked", "device", dev.ID, "version", l.AgentVersion)
		if hooks.Connected != nil {
			d.serving.Add(1)
			safego.Go("device connected", func() {
				defer d.serving.Done()
				hooks.Connected(l, dev)
			})
		}
		err = l.Serve(context.Background(), func(ev Event) {
			if hooks.Event != nil {
				hooks.Event(l, dev, ev)
			}
		})
		current := reg.Remove(l)
		d.log().Info("device link ended", "device", dev.ID, "current", current, "reason", describe(err))
		if hooks.Disconnected != nil {
			hooks.Disconnected(l, dev, current)
		}
	})
}
