package sources_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/hub/api"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// The rig of the end-to-end tests of the protocol («Готово» of stage 1): a real hub (hubtest, SQLite or the
// Postgres of HUB_TEST_POSTGRES_URL) with the event bus, machines that dial it with sources.v1, and on each machine the
// runtime's connectors service running its managed path against the hub's real /agent/sources, signed with the
// machine's key. The source is a scripted feed (testfeed) whose items and failures a test sets.

// feed is a scripted source: items are numbered from 1, the cursor is the number of the last item read.
type feed struct {
	mu    sync.Mutex
	items int
	// perPoll makes each poll add that many items before it reads (a source that keeps growing).
	perPoll int
	// bumpCursor makes each poll move the cursor without an item (an empty frame).
	bumpCursor bool
	// needKey makes each poll read the connection's key and fail without "tok-<connection>".
	needKey bool
	fail    error
	block   chan struct{} // a poll waits here while it is not nil
	polls   atomic.Int64
	started chan struct{} // told of every poll that began
}

var (
	feedsMu sync.Mutex
	feeds   = map[string]*feed{}
)

func newFeed(t *testing.T) (string, *feed) {
	feedsMu.Lock()
	defer feedsMu.Unlock()
	name := fmt.Sprintf("f%d", len(feeds)+1)
	f := &feed{started: make(chan struct{}, 1000)}
	feeds[name] = f
	return name, f
}

func (f *feed) add(n int) {
	f.mu.Lock()
	f.items += n
	f.mu.Unlock()
}

func (f *feed) set(fn func(f *feed)) {
	f.mu.Lock()
	fn(f)
	f.mu.Unlock()
}

type testFeed struct{}

func init() { connectors.Register(testFeed{}) }

func (testFeed) Spec() connectors.Spec {
	return connectors.Spec{ID: "testfeed", Kind: connectors.Feed, Title: connectors.T("Test feed", "Тестовая лента"),
		Summary: connectors.T("A scripted feed", "Лента по сценарию"), Events: []string{"feed.item"},
		Fields: []connectors.Field{{ID: "feed", Type: connectors.FieldText, Label: connectors.T("Feed", "Лента")}}}
}

func (testFeed) Check(context.Context, connectors.Instance) (connectors.Account, error) {
	return connectors.Account{Label: "test"}, nil
}

func (testFeed) Interval(connectors.Instance) time.Duration { return time.Minute }

func (testFeed) Poll(ctx context.Context, in connectors.Instance, from connectors.Cursor) ([]connectors.Event, connectors.Cursor, error) {
	feedsMu.Lock()
	f := feeds[in.Config["feed"]]
	feedsMu.Unlock()
	if f == nil {
		return nil, from, errors.New("no such feed")
	}
	f.polls.Add(1)
	select {
	case f.started <- struct{}{}:
	default:
	}
	f.mu.Lock()
	block := f.block
	f.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, from, ctx.Err()
		}
	}
	f.mu.Lock()
	needKey := f.needKey
	f.mu.Unlock()
	if needKey {
		if key, err := in.Secret("key"); err != nil || key != "tok-"+in.ID {
			return nil, from, fmt.Errorf("no key: %q %v", key, err)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, from, f.fail
	}
	f.items += f.perPoll
	last, _ := strconv.Atoi(string(from))
	var evs []connectors.Event
	for i := last + 1; i <= f.items; i++ {
		evs = append(evs, connectors.Event{Type: "feed.item", ID: "item-" + strconv.Itoa(i), Ref: "item id=" + strconv.Itoa(i)})
	}
	next := strconv.Itoa(f.items)
	if f.bumpCursor && len(evs) == 0 {
		next = string(from) + "+"
		if n, err := strconv.Atoi(string(from)); err == nil {
			next = strconv.Itoa(n) + ".1"
		}
	}
	return evs, connectors.Cursor(next), nil
}

type rig struct {
	t     *testing.T
	s     *hubtest.Stack
	owner *hubtest.Person
	space string
	svc   *sources.Service
	// prep sets up a machine's managed path before it starts (its caller of tools, its tools, its keys).
	prep func(mc *machine)
	// secrets is each machine's own safe (nil: none, as a machine without keys).
	secrets func() connectors.Secrets
	// oauthAllow is the machines' list of hosts for the hub's OAuth requests; oauthTLS their trust of the provider.
	oauthAllow connectors.OAuthAllow
	oauthTLS   *tls.Config
	// oauthHook, when set, runs a machine's oauth.refresh instead (a test that loses the answer).
	oauthHook func(mc *machine, p hubproto.OAuthPost) (any, error)
}

func newRig(t *testing.T, opts ...hubtest.Option) *rig {
	t.Helper()
	opts = append([]hubtest.Option{hubtest.Env("HUB_EVENT_BUS", "on"), hubtest.WithOptions(func(o *api.Options) { o.SourcesManual = true })}, opts...)
	s := hubtest.New(t, opts...)
	return rigOn(t, s)
}

func rigOn(t *testing.T, s *hubtest.Stack) *rig {
	owner := s.SignIn("owner@example.com")
	space, _ := owner.NewSpace("Home")
	r := &rig{t: t, s: s, owner: owner, space: space, svc: s.Hub.Sources}
	if r.svc == nil {
		t.Fatal("the hub has no sources service")
	}
	// The hub has led for long: the count after its own downtime is not in the way.
	r.svc.LeadSince(s.Clock.Now().Add(-time.Hour))
	return r
}

// connection makes a managed connection of the owner with one approved source of the feed.
func (r *rig) connection(feedName string) (sources.Connection, sources.Source) {
	return r.connectionWith(map[string]string{"connector": "testfeed"}, `{"config":{"feed":"`+feedName+`"}}`)
}

// connectionWith makes a managed connection of kind connector with this config and one source of this spec, approved.
func (r *rig) connectionWith(config map[string]string, spec string) (sources.Connection, sources.Source) {
	r.t.Helper()
	ctx := context.Background()
	c, err := r.svc.CreateConnection(ctx, sources.Connection{Owner: r.owner.ID, Kind: "connector", Name: "a feed", Config: config})
	if err != nil {
		r.t.Fatal(err)
	}
	src, err := r.svc.AddSource(ctx, c.ID, "")
	if err != nil {
		r.t.Fatal(err)
	}
	hash, err := r.svc.ProposeVersion(ctx, src.ID, json.RawMessage(spec), nil)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := r.svc.ApproveVersion(ctx, src.ID, hash, r.owner.ID); err != nil {
		r.t.Fatal(err)
	}
	if err := r.svc.SetManaged(ctx, c.ID, true); err != nil {
		r.t.Fatal(err)
	}
	return c, src
}

// signedHub is a machine's /agent/sources: the batch signed with its key, with faults a test turns on.
type signedHub struct {
	r  *rig
	ag *hubtest.Agent
	// base is the replica the requests go to (the stack's own by default).
	base       string
	mu         sync.Mutex
	down       bool   // nothing reaches the hub
	loseSource string // drop the next successful reply carrying events from this source
	sent       []hubproto.SourcesBatch
	errs       []string
}

func (h *signedHub) Send(ctx context.Context, b hubproto.SourcesBatch) (hubproto.SourcesAnswer, error) {
	h.mu.Lock()
	down := h.down
	h.mu.Unlock()
	if down {
		return hubproto.SourcesAnswer{}, errors.New("the hub is away")
	}
	ans, status, err := h.post(ctx, b)
	if err != nil {
		return ans, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sent = append(h.sent, b)
	if status != http.StatusOK {
		h.errs = append(h.errs, strconv.Itoa(status))
		return ans, fmt.Errorf("the hub answered %d", status)
	}
	if h.loseSource != "" {
		for _, commit := range b.Commits {
			if commit.Source == h.loseSource && len(commit.Events) > 0 {
				h.loseSource = ""
				return hubproto.SourcesAnswer{}, errors.New("the answer was lost")
			}
		}
	}
	return ans, nil
}

func (h *signedHub) post(ctx context.Context, b hubproto.SourcesBatch) (hubproto.SourcesAnswer, int, error) {
	var ans hubproto.SourcesAnswer
	body, _ := json.Marshal(b)
	host, err := hubproto.DialHost(h.r.s.Cfg.AgentURL)
	if err != nil {
		return ans, 0, err
	}
	auth, err := hubproto.SignSources(h.ag.Priv, h.ag.MachineID, h.r.s.Clock.Now(), host, body)
	if err != nil {
		return ans, 0, err
	}
	base := h.base
	if base == "" {
		base = h.r.s.URL
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+hubproto.SourcesPath, bytes.NewReader(body))
	req.Header.Set("Authorization", auth)
	req.Header.Set("Content-Type", "application/json")
	req.Host = host
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return ans, 0, err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode == http.StatusOK {
		_ = json.Unmarshal(raw, &ans)
	}
	return ans, res.StatusCode, nil
}

func (h *signedHub) setDown(v bool) { h.mu.Lock(); h.down = v; h.mu.Unlock() }

func (h *signedHub) commits() []hubproto.Commit {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []hubproto.Commit
	for _, b := range h.sent {
		out = append(out, b.Commits...)
	}
	return out
}

// machine is one machine of the owner: its agent's link and its runtime's managed connections.
type machine struct {
	r      *rig
	ag     *hubtest.Agent
	dir    string
	svc    *connectors.Service
	m      *connectors.Managed
	hub    *signedHub
	cancel context.CancelFunc
	every  time.Duration // the sources' interval (20 ms when 0)
}

// machine registers a machine of the owner that speaks sources.v1 and starts its runtime on dir ("" a new one).
func (r *rig) machine(dir string) *machine { return r.machineVia(dir, "") }

// machineVia is machine whose batches go to the replica at base ("" the stack's own).
func (r *rig) machineVia(dir, base string) *machine {
	r.t.Helper()
	var mc *machine
	ag := r.s.NewAgent(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		// The machine's runtime as the tunnels reach it: the large answers of calls.
		if strings.HasPrefix(req.URL.Path, hubproto.CallStreamPath+"/") && mc != nil {
			mc.m.ServeStream(w, req)
			return
		}
		http.NotFound(w, req)
	}))
	ag.Flow = true // a real agent keeps to a tunnel's window
	ag.Hello.Features = append(append([]string{}, ag.Hello.Features...), hubproto.FeatureSources)
	if res := ag.Register(r.owner.NewCode(r.space, "dir"), hubproto.ProfileDir, hubproto.ViaCommand); res.Code != http.StatusCreated {
		r.t.Fatalf("register: %s", res)
	}
	mc = &machine{r: r, ag: ag, hub: &signedHub{r: r, ag: ag, base: base}}
	mc.start(dir)
	ag.Connect()
	r.s.Eventually("the machine is an executor", func() bool {
		var n int
		_ = r.s.DB.QueryRow(context.Background(), `SELECT COUNT(*) FROM executor_beats WHERE machine_id = ?`, ag.MachineID).Scan(&n)
		return n == 1
	})
	return mc
}

// start starts the runtime's connectors on dir, its managed path wired to the agent's link and the hub.
func (mc *machine) start(dir string) {
	if dir == "" {
		dir = mc.r.t.TempDir()
	}
	mc.dir = dir
	var safe connectors.Secrets
	if mc.r.secrets != nil {
		safe = mc.r.secrets()
	}
	mc.svc = connectors.New(dir, safe, http.DefaultClient)
	mc.m = mc.svc.Managed()
	if mc.hub == nil {
		mc.hub = &signedHub{r: mc.r, ag: mc.ag}
	}
	mc.m.Hub = mc.hub
	mc.m.Now = mc.r.s.Clock.Now
	mc.m.Every = mc.every
	if mc.m.Every == 0 {
		mc.m.Every = 20 * time.Millisecond
	}
	mc.m.SendEvery = 20 * time.Millisecond
	mc.m.Caps = []string{}
	if mc.r.prep != nil {
		mc.r.prep(mc)
	}
	ctx, cancel := context.WithCancel(context.Background())
	mc.cancel = cancel
	mc.m.Start(ctx)
	m := mc.m
	mc.ag.Handle(hubproto.OpConnBind, func(c hubtest.Call) (any, error) {
		var b hubproto.Binding
		raw, _ := json.Marshal(c.Params)
		if err := json.Unmarshal(raw, &b); err != nil {
			return nil, err
		}
		m.Bind(b)
		return map[string]bool{"ok": true}, nil
	})
	mc.ag.Handle(hubproto.OpConnCall, func(c hubtest.Call) (any, error) {
		var call hubproto.ConnCall
		raw, _ := json.Marshal(c.Params)
		if err := json.Unmarshal(raw, &call); err != nil {
			return nil, err
		}
		return m.Call(context.Background(), call), nil
	})
	mc.m.OAuthNet = func(dial func(ctx context.Context, network, addr string) (net.Conn, error)) *http.Transport {
		return &http.Transport{DialContext: dial, TLSClientConfig: mc.r.oauthTLS}
	}
	mc.ag.Handle(hubproto.OpOAuthRefresh, func(c hubtest.Call) (any, error) {
		var p hubproto.OAuthPost
		raw, _ := json.Marshal(c.Params)
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if mc.r.oauthHook != nil {
			return mc.r.oauthHook(mc, p)
		}
		return m.OAuth(context.Background(), p, mc.r.oauthAllow), nil
	})
	mc.ag.Handle(hubproto.OpOAuthAbort, func(c hubtest.Call) (any, error) {
		var a hubproto.OAuthAbort
		raw, _ := json.Marshal(c.Params)
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, err
		}
		m.OAuthAbort(a)
		return map[string]bool{"ok": true}, nil
	})
	mc.ag.Handle(hubproto.OpConnSync, func(c hubtest.Call) (any, error) {
		var l hubproto.BindingList
		raw, _ := json.Marshal(c.Params)
		if err := json.Unmarshal(raw, &l); err != nil {
			return nil, err
		}
		m.Sync(&l)
		return map[string]bool{"ok": true}, nil
	})
	mc.ag.Handle(hubproto.OpConnSpool, func(c hubtest.Call) (any, error) {
		m.SpoolNudge()
		return map[string]bool{"ok": true}, nil
	})
	mc.ag.Handle(hubproto.OpConnHook, func(c hubtest.Call) (any, error) {
		var d hubproto.HookDelivery
		raw, _ := json.Marshal(c.Params)
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, err
		}
		return m.Hook(context.Background(), d), nil
	})
	mc.r.t.Cleanup(func() { cancel(); m.Wait() })
}

// crash stops the runtime at once, as a killed process: whatever is on its disk stays.
func (mc *machine) crash() {
	mc.cancel()
	mc.m.Wait()
}

// beat sends a batch with the beat now, as the sender does each minute.
func (mc *machine) beat() hubproto.SourcesAnswer {
	mc.r.t.Helper()
	mc.hub.mu.Lock()
	from := len(mc.hub.sent)
	mc.hub.mu.Unlock()
	mc.m.Woke()
	mc.r.s.Eventually("a beat went", func() bool {
		mc.hub.mu.Lock()
		defer mc.hub.mu.Unlock()
		for _, b := range mc.hub.sent[min(from, len(mc.hub.sent)):] {
			if b.Beat != nil {
				return true
			}
		}
		return false
	})
	return hubproto.SourcesAnswer{}
}

// events are the owner's journaled events of a connection.
func (r *rig) events(connection string) []eventbus.Event {
	r.t.Helper()
	var out []eventbus.Event
	after := int64(0)
	for {
		evs, err := r.s.Hub.Bus.List(context.Background(), eventbus.Query{Owner: r.owner.ID, After: after, Limit: 500})
		if err != nil {
			r.t.Fatal(err)
		}
		if len(evs) == 0 {
			return out
		}
		for _, e := range evs {
			after = e.Seq
			if e.Connection == connection {
				out = append(out, e)
			}
		}
	}
}

// ownerEvents are all the owner's journaled events, whatever connection or path told them.
func (r *rig) ownerEvents() []eventbus.Event {
	r.t.Helper()
	var out []eventbus.Event
	after := int64(0)
	for {
		evs, err := r.s.Hub.Bus.List(context.Background(), eventbus.Query{Owner: r.owner.ID, After: after, Limit: 500})
		if err != nil {
			r.t.Fatal(err)
		}
		if len(evs) == 0 {
			return out
		}
		for _, e := range evs {
			after = e.Seq
			out = append(out, e)
		}
	}
}

// exts are the ids of the events, counted.
func exts(evs []eventbus.Event) map[string]int {
	out := map[string]int{}
	for _, e := range evs {
		out[e.Ext]++
	}
	return out
}

func (r *rig) binding(connection string) sources.BindingRow {
	r.t.Helper()
	b, err := r.svc.Binding(context.Background(), connection)
	if err != nil {
		r.t.Fatal(err)
	}
	return b
}

func (r *rig) tick() {
	r.t.Helper()
	if err := r.svc.Tick(context.Background()); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) state(source string) hubproto.SourceState {
	r.t.Helper()
	st, err := r.svc.State(context.Background(), source)
	if err != nil {
		r.t.Fatal(err)
	}
	return st
}

// eventually waits longer than the stack's own Eventually: a poll, a frame and a commit each take a tick.
func (r *rig) eventually(what string, cond func() bool) {
	r.t.Helper()
	r.eventuallyFor(90*time.Second, what, cond) // a loaded runner with Postgres is slow
}

func (r *rig) eventuallyFor(d time.Duration, what string, cond func() bool) {
	r.t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.t.Fatalf("timed out waiting for %s", what)
}

// freshBeat makes the machine beat until the hub holds a beat whose attempt of the source is at or after at.
func (r *rig) freshBeat(mc *machine, source string, at time.Time) {
	r.t.Helper()
	r.eventually("a fresh beat in the hub", func() bool {
		mc.beat()
		var raw string
		_ = r.s.DB.QueryRow(context.Background(), `SELECT beat FROM executor_beats WHERE machine_id = ?`, mc.ag.MachineID).Scan(&raw)
		var b hubproto.Beat
		_ = json.Unmarshal([]byte(raw), &b)
		for _, s := range b.Sources {
			if s.Source == source && s.LastAttempt >= at.UnixMilli() {
				return true
			}
		}
		return false
	})
}
