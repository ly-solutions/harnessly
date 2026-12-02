package sources_test

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/hub/api"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Stage 2, OAuth in the hub (docs/hub/sources.md «OAuth в хабе»): a provider on TLS that registers clients, exchanges
// codes and rotates refresh tokens, counting what it is asked; a hub that reaches it directly or not (the loopback is a
// private address); machines that reach it through their own list.

type provider struct {
	srv *httptest.Server
	mu  sync.Mutex
	// refresh is the refresh token it takes now; each refresh gives a new one (rotation), the old one stays good for
	// one more use (the reuse window).
	refresh, prev string
	n             int
	refreshes     atomic.Int64
	exchanges     atomic.Int64
	registers     atomic.Int64
	// block makes the next refresh wait here (once).
	block chan struct{}
	got   chan struct{}
	ttl   int64
}

func newProvider(t *testing.T) *provider {
	p := &provider{got: make(chan struct{}, 100), ttl: 3600}
	p.srv = httptest.NewTLSServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *provider) url(path string) string { return p.srv.URL + path }

func (p *provider) host() string { u, _ := url.Parse(p.srv.URL); return u.Host }

func (p *provider) pool() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(p.srv.Certificate())
	return pool
}

func (p *provider) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/register":
		p.registers.Add(1)
		var in struct {
			RedirectURIs []string `json:"redirect_uris"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if len(in.RedirectURIs) != 1 {
			w.WriteHeader(400)
			return
		}
		_, _ = w.Write([]byte(`{"client_id":"cl-1","token_endpoint_auth_method":"none"}`))
	case "/token":
		_ = r.ParseForm()
		if r.Form.Get("client_id") != "cl-1" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":"invalid_client"}`))
			return
		}
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			p.exchanges.Add(1)
			if r.Form.Get("code") != "code-1" || r.Form.Get("code_verifier") == "" {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
				return
			}
			p.mu.Lock()
			p.n++
			p.refresh = "r" + strconv.Itoa(p.n)
			body := fmt.Sprintf(`{"access_token":"a%d","refresh_token":"%s","expires_in":%d,"token_type":"Bearer"}`, p.n, p.refresh, p.ttl)
			p.mu.Unlock()
			_, _ = w.Write([]byte(body))
		case "refresh_token":
			p.refreshes.Add(1)
			p.got <- struct{}{}
			p.mu.Lock()
			block := p.block
			p.block = nil
			p.mu.Unlock()
			if block != nil {
				<-block
			}
			p.mu.Lock()
			defer p.mu.Unlock()
			rt := r.Form.Get("refresh_token")
			if rt != p.refresh && rt != p.prev {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
				return
			}
			p.n++
			p.prev, p.refresh = rt, "r"+strconv.Itoa(p.n)
			_, _ = fmt.Fprintf(w, `{"access_token":"a%d","refresh_token":"%s","expires_in":%d,"token_type":"Bearer"}`, p.n, p.refresh, p.ttl)
		}
	default:
		http.NotFound(w, r)
	}
}

// oauthRig is a rig whose hub reaches the provider directly when direct, and whose machines may reach it when listed.
func oauthRig(t *testing.T, p *provider, direct bool, opts ...hubtest.Option) *rig {
	env := "off"
	if direct {
		env = "on"
	}
	opts = append([]hubtest.Option{hubtest.Env("HUB_OAUTH_ALLOW_PRIVATE", env),
		hubtest.WithOptions(func(o *api.Options) { o.OAuthRootCAs = p.pool() })}, opts...)
	r := newRig(t, opts...)
	r.oauthTLS = p.srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	r.oauthAllow = connectors.OAuthAllow{Private: []string{p.host()}}
	return r
}

// oauthConnection makes a managed OAuth connection of the owner with a feed source and signs the owner in: the client
// registered, the code exchanged.
func (r *rig) oauthConnection(p *provider, svc *sources.Service) sources.Connection {
	r.t.Helper()
	name, _ := newFeed(r.t)
	c, _ := r.connection(name)
	ctx := context.Background()
	if err := svc.SetOAuth(ctx, c.ID, sources.OAuthConfig{AuthorizeEndpoint: p.url("/authorize"), TokenEndpoint: p.url("/token"),
		RegisterEndpoint: p.url("/register"), Scope: "read"}); err != nil {
		r.t.Fatal(err)
	}
	r.signIn(svc, c.ID)
	return c
}

// signIn goes through the sign-in as a browser would: the provider's page, then its redirect to the hub's callback.
func (r *rig) signIn(svc *sources.Service, id string) {
	r.t.Helper()
	ctx := context.Background()
	u, err := svc.StartOAuth(ctx, sources.Caller{User: r.owner.ID}, id)
	if err != nil {
		r.t.Fatal(err)
	}
	pu, _ := url.Parse(u)
	q := pu.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("client_id") != "cl-1" || !strings.HasSuffix(q.Get("redirect_uri"), sources.CallbackPath) {
		r.t.Fatalf("authorize URL %s", u)
	}
	res, err := http.Get(r.s.URL + sources.CallbackPath + "?state=" + url.QueryEscape(q.Get("state")) + "&code=code-1")
	if err != nil {
		r.t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		r.t.Fatalf("callback: %d %s", res.StatusCode, body)
	}
	// The state is used once.
	res, _ = http.Get(r.s.URL + sources.CallbackPath + "?state=" + url.QueryEscape(q.Get("state")) + "&code=code-1")
	res.Body.Close()
	if res.StatusCode == http.StatusOK {
		r.t.Fatal("a sign-in was taken twice")
	}
}

func oauthCode(err error) string {
	var oe *sources.OAuthError
	if errors.As(err, &oe) {
		return oe.Code
	}
	return ""
}

// The hub signs in and refreshes directly; the holder gets the access token, another machine does not; a rebound
// connection's new holder gets it without signing in again; two refreshes at once ask the provider once.
func TestOAuthInTheHubRefreshesOnceAndFollowsTheBinding(t *testing.T) {
	p := newProvider(t)
	r := oauthRig(t, p, true)
	a := r.machine("")
	b := r.machine("")
	c := r.oauthConnection(p, r.svc)
	ctx := context.Background()
	if p.registers.Load() != 1 || p.exchanges.Load() != 1 {
		t.Fatalf("register %d exchange %d", p.registers.Load(), p.exchanges.Load())
	}
	st, _ := r.svc.OAuth(ctx, c.ID)
	if st.Status != "ok" || st.RouteNow != hubproto.OAuthRouteDirect {
		t.Fatalf("state %+v", st)
	}
	if _, err := r.svc.Bind(ctx, c.ID, a.ag.MachineID, "test"); err != nil {
		t.Fatal(err)
	}
	if code, e := r.safeCall(a.ag, hubproto.SecretsRequest{Op: hubproto.SecretsConn, Name: c.ID}); code != http.StatusOK {
		t.Fatalf("the holder's access token: %d %s", code, e)
	}
	if code, _ := r.safeCall(b.ag, hubproto.SecretsRequest{Op: hubproto.SecretsConn, Name: c.ID}); code != http.StatusForbidden {
		t.Fatalf("another machine got the token: %d", code)
	}
	if l := mustList(t, r, a); len(l.Bindings) != 1 || l.Bindings[0].Auth == nil || l.Bindings[0].Auth.Kind != hubproto.AuthOAuth2Code {
		t.Fatalf("binding %+v", l)
	}

	// The token is about to end: two machines' requests at once — one request to the provider.
	r.s.Clock.Advance(59*time.Minute + 30*time.Second)
	var wg sync.WaitGroup
	toks := make([]string, 4)
	for i := range toks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, _, err := r.svc.OAuthAccess(ctx, c.ID)
			if err != nil {
				t.Errorf("access %d: %v", i, err)
			}
			toks[i] = tok
		}()
	}
	wg.Wait()
	if n := p.refreshes.Load(); n != 1 {
		t.Fatalf("the provider was asked %d times, want once", n)
	}
	for _, tok := range toks {
		if tok != "a2" {
			t.Fatalf("tokens %v, want all a2", toks)
		}
	}

	// Rebound to b: b gets the token, nobody signs in again; a refresh works for it.
	if _, err := r.svc.Bind(ctx, c.ID, b.ag.MachineID, "test"); err != nil {
		t.Fatal(err)
	}
	if code, e := r.safeCall(b.ag, hubproto.SecretsRequest{Op: hubproto.SecretsConn, Name: c.ID}); code != http.StatusOK {
		t.Fatalf("the new holder's access token: %d %s", code, e)
	}
	if code, _ := r.safeCall(a.ag, hubproto.SecretsRequest{Op: hubproto.SecretsConn, Name: c.ID}); code != http.StatusForbidden {
		t.Fatalf("the old holder still gets the token: %d", code)
	}
	if err := r.svc.RefreshNow(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if tok, _, _ := r.svc.OAuthAccess(ctx, c.ID); tok != "a3" || p.exchanges.Load() != 1 {
		t.Fatalf("after the move: token %q, exchanges %d", tok, p.exchanges.Load())
	}
}

// The provider is not reachable from the hub (a private address, cloud hub): the refresh goes through the owner's
// machine; a machine whose list lacks the host refuses, and the provider is not asked.
func TestOAuthThroughTheMachineAndItsList(t *testing.T) {
	p := newProvider(t)
	r := oauthRig(t, p, false)
	a := r.machine("")
	c := r.oauthConnection(p, r.svc)
	ctx := context.Background()
	st, _ := r.svc.OAuth(ctx, c.ID)
	if st.Status != "ok" || st.RouteNow != hubproto.OAuthRouteViaMachine {
		t.Fatalf("state %+v, want ok through the machine", st)
	}
	r.bound(c, a)
	if err := r.svc.RefreshNow(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if tok, _, _ := r.svc.OAuthAccess(ctx, c.ID); tok != "a2" {
		t.Fatalf("token %q", tok)
	}
	r.eventually("the machine's spool emptied", func() bool { return a.m.SpoolLen() == 0 })

	// The machine's list without the provider: refused by the machine, nothing reaches the provider.
	r.oauthAllow = connectors.OAuthAllow{Hosts: []string{"example.com"}}
	before := p.refreshes.Load()
	err := r.svc.RefreshNow(ctx, c.ID)
	if oauthCode(err) != hubproto.OAuthNoPath || !strings.Contains(err.Error(), "отказалась") {
		t.Fatalf("refresh with the host off the list: %v", err)
	}
	if p.refreshes.Load() != before {
		t.Fatal("the provider was asked though the machine refused")
	}
	if tok, _, _ := r.svc.OAuthAccess(ctx, c.ID); tok != "a2" {
		t.Fatalf("the good token was lost: %q", tok)
	}
}

// No direct path and no machine: 401 «no network path», nothing lost; once a machine is there, the leader's retry
// refreshes.
func TestOAuthNoPathRecoversWithAMachine(t *testing.T) {
	p := newProvider(t)
	r := oauthRig(t, p, false)
	a := r.machine("")
	c := r.oauthConnection(p, r.svc)
	ctx := context.Background()
	r.bound(c, a)
	a.ag.Close()
	r.eventually("the machine is offline", func() bool { return r.s.Hub.Registry.Get(a.ag.MachineID) == nil })
	err := r.svc.RefreshNow(ctx, c.ID)
	if oauthCode(err) != hubproto.OAuthNoPath {
		t.Fatalf("refresh without a path: %v", err)
	}
	if code, e := r.safeCall(a.ag, hubproto.SecretsRequest{Op: hubproto.SecretsConn, Name: c.ID}); code != http.StatusOK {
		t.Fatalf("the token that still lives: %d %s", code, e) // a1 lives an hour
	}
	r.s.Clock.Advance(61 * time.Minute)
	if code, e := r.safeCall(a.ag, hubproto.SecretsRequest{Op: hubproto.SecretsConn, Name: c.ID}); code != http.StatusUnauthorized || e != hubproto.OAuthNoPath {
		t.Fatalf("an ended token without a path: %d %s, want 401 no_network_path", code, e)
	}
	a.ag.Connect()
	r.eventually("the machine is back", func() bool { return r.s.Hub.Registry.Get(a.ag.MachineID) != nil })
	r.s.Clock.Advance(2 * time.Minute)
	r.tick()
	r.eventually("the leader refreshed through the machine", func() bool {
		st, _ := r.svc.OAuth(ctx, c.ID)
		return st.Status == "ok" && st.Refreshes == 2
	})
	if p.exchanges.Load() != 1 {
		t.Fatal("signed in again")
	}
}

// The link breaks in the middle of a refresh through the machine: the machine has the answer in its spool and gives it
// when it is back; the rotated refresh token is not lost and nobody signs in again.
func TestOAuthAnswerFromTheSpoolAfterTheLinkBroke(t *testing.T) {
	p := newProvider(t)
	r := oauthRig(t, p, false)
	a := r.machine("")
	c := r.oauthConnection(p, r.svc)
	ctx := context.Background()
	r.bound(c, a)
	a.hub.setDown(true) // the spool waits until the machine is «back»
	var lost atomic.Bool
	r.oauthHook = func(mc *machine, post hubproto.OAuthPost) (any, error) {
		rep := mc.m.OAuth(context.Background(), post, mc.r.oauthAllow)
		if post.Lease != 0 && lost.CompareAndSwap(false, true) {
			go mc.ag.Close() // the link drops before the answer goes
			time.Sleep(200 * time.Millisecond)
			return nil, errors.New("link gone")
		}
		return rep, nil
	}
	err := r.svc.RefreshNow(ctx, c.ID)
	if oauthCode(err) != hubproto.OAuthWaiting {
		t.Fatalf("refresh whose answer was lost: %v, want waiting", err)
	}
	if a.m.SpoolLen() != 1 || p.refreshes.Load() != 1 {
		t.Fatalf("spool %d, provider asked %d", a.m.SpoolLen(), p.refreshes.Load())
	}
	st, _ := r.svc.OAuth(ctx, c.ID)
	if !st.Pending || st.Status != "pending" {
		t.Fatalf("state %+v, want pending", st)
	}
	// No other refresh starts meanwhile, and the connection does not move on demand.
	if err := r.svc.RefreshNow(ctx, c.ID); oauthCode(err) != hubproto.OAuthWaiting || p.refreshes.Load() != 1 {
		t.Fatalf("a second refresh while waiting: %v, provider asked %d", err, p.refreshes.Load())
	}
	// Back: the link and the batches.
	a.ag.Connect()
	a.hub.setDown(false)
	r.eventually("the answer taken from the spool", func() bool {
		st, _ := r.svc.OAuth(ctx, c.ID)
		return st.Status == "ok" && !st.Pending && st.Refreshes == 2
	})
	r.eventually("the spool emptied", func() bool { return a.m.SpoolLen() == 0 })
	if tok, _, _ := r.svc.OAuthAccess(ctx, c.ID); tok != "a2" {
		t.Fatalf("token %q, want the spooled a2", tok)
	}
	// The refresh token from the spool is the one the provider takes now.
	if err := r.svc.RefreshNow(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if p.exchanges.Load() != 1 || p.refreshes.Load() != 2 {
		t.Fatalf("exchanges %d refreshes %d", p.exchanges.Load(), p.refreshes.Load())
	}
}

// Two replicas of the hub: refreshing at once asks the provider once; a replica whose answer came after its lease was
// taken over writes nothing.
func TestOAuthTwoReplicasAndAZombie(t *testing.T) {
	p := newProvider(t)
	const secret, key = "secretsecretsecretsecret", "keykeykeykeykeykeykeykeykeykeykeykey"
	common := []hubtest.Option{hubtest.Env("HUB_REPLICAS", "on"), hubtest.Env("HUB_REPLICA_SECRET", secret), hubtest.Env("HUB_SECRET_KEY", key),
		hubtest.Env("HUB_EVENT_BUS", "on"), hubtest.Env("HUB_OAUTH_ALLOW_PRIVATE", "on"),
		hubtest.WithOptions(func(o *api.Options) { o.SourcesManual = true; o.OAuthRootCAs = p.pool() })}
	a := hubtest.New(t, common...)
	b := hubtest.New(t, append([]hubtest.Option{hubtest.WithDB(a.DB), hubtest.Env("HUB_PUBLIC_URL", a.URL)}, common...)...)
	r := rigOn(t, a)
	c := r.oauthConnection(p, a.Hub.Sources)
	ctx := context.Background()
	sa, sb := a.Hub.Sources, b.Hub.Sources

	// The token is about to end on both replicas' clocks.
	a.Clock.Advance(59*time.Minute + 30*time.Second)
	b.Clock.Advance(59*time.Minute + 30*time.Second)
	var wg sync.WaitGroup
	for _, s := range []*sources.Service{sa, sb, sa, sb} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := s.OAuthAccess(ctx, c.ID); err != nil {
				t.Errorf("access: %v", err)
			}
		}()
	}
	wg.Wait()
	if n := p.refreshes.Load(); n != 1 {
		t.Fatalf("two replicas asked the provider %d times, want once", n)
	}

	// A's request hangs past its lease; B takes the lease over and refreshes; A's late answer is dropped.
	release := make(chan struct{})
	p.mu.Lock()
	p.block = release
	p.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- sa.RefreshNow(ctx, c.ID) }()
	<-p.got // the first refresh above
	<-p.got // A's, now hanging
	a.Clock.Advance(3 * time.Minute)
	b.Clock.Advance(3 * time.Minute)
	if err := sb.RefreshNow(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	tokB, _, _ := sb.OAuthAccess(ctx, c.ID)
	close(release)
	if err := <-done; err == nil {
		t.Fatal("the zombie's refresh was taken")
	}
	if tok, _, _ := sa.OAuthAccess(ctx, c.ID); tok != tokB {
		t.Fatalf("the zombie overwrote the token: %q, want %q", tok, tokB)
	}
	st, _ := sa.OAuth(ctx, c.ID)
	if st.Status != "ok" || st.Pending {
		t.Fatalf("state %+v", st)
	}
}

// An answer of 50 MiB goes as a stream of the link's tunnel: the caller gets it whole, and the link stays up meanwhile.
func TestALargeAnswerStreamsWithoutDroppingTheLink(t *testing.T) {
	r := newRig(t)
	big := make([]byte, 50<<20)
	for i := range big {
		big[i] = 'a' + byte(i%26)
	}
	result, _ := json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": string(big)}}})
	r.prep = func(mc *machine) {
		mc.m.ListTools = func(context.Context, hubproto.Binding) ([]hubproto.ConnTool, error) {
			return []hubproto.ConnTool{{Name: "dump"}, {Name: "echo"}}, nil
		}
		mc.m.Caller = func(_ context.Context, _ hubproto.Binding, tool string, _ json.RawMessage) (json.RawMessage, error) {
			if tool == "dump" {
				return result, nil
			}
			return json.RawMessage(`{"content":[{"type":"text","text":"ok"}]}`), nil
		}
	}
	name, _ := newFeed(t)
	c, _ := r.connection(name)
	a := r.machine("")
	r.bound(c, a)
	b := r.machine("")
	// While the stream goes, small calls through the same link keep being answered.
	stop := make(chan struct{})
	var small atomic.Int64
	var bg sync.WaitGroup
	bg.Add(1)
	go func() {
		defer bg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			if code, _, _ := r.connPost(b.ag, hubproto.ConnRequest{Op: hubproto.ConnOpCall, Call: &hubproto.ConnCall{CallID: fmt.Sprintf("s-%d", i), Connection: c.ID, Tool: "echo"}}); code == http.StatusOK {
				small.Add(1)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	status, head, body := r.connRaw(b.ag, hubproto.ConnRequest{Op: hubproto.ConnOpCall, Call: &hubproto.ConnCall{CallID: "big-1", Connection: c.ID, Tool: "dump"}})
	close(stop)
	bg.Wait()
	if status != http.StatusOK || head.Get(hubproto.ConnStreamOutcome) != hubproto.CallOK {
		t.Fatalf("status %d outcome %q", status, head.Get(hubproto.ConnStreamOutcome))
	}
	want, got := sha256.Sum256(result), sha256.Sum256(body)
	if len(body) != len(result) || hex.EncodeToString(want[:]) != hex.EncodeToString(got[:]) {
		t.Fatalf("got %d bytes, want %d whole", len(body), len(result))
	}
	if r.s.Hub.Registry.Get(a.ag.MachineID) == nil {
		t.Fatal("the holder's link dropped")
	}
	if small.Load() == 0 {
		t.Fatal("no small call was answered while the stream went")
	}
	calls, err := r.svc.Calls(context.Background(), c.ID, 500)
	if err != nil {
		t.Fatal(err)
	}
	for _, cr := range calls {
		if cr.CallID == "big-1" && (cr.Outcome != hubproto.CallOK || cr.ResultBytes != int64(len(result))) {
			t.Fatalf("journal %+v", cr)
		}
	}
}

// connRaw is connPost that gives the answer's headers and body as they came.
func (r *rig) connRaw(ag *hubtest.Agent, req hubproto.ConnRequest) (int, http.Header, []byte) {
	r.t.Helper()
	body, _ := json.Marshal(req)
	host, _ := hubproto.DialHost(r.s.Cfg.AgentURL)
	auth, _ := hubproto.SignConn(ag.Priv, ag.MachineID, r.s.Clock.Now(), host, body)
	hr, _ := http.NewRequest(http.MethodPost, r.s.URL+hubproto.ConnPath, strings.NewReader(string(body)))
	hr.Header.Set("Authorization", auth)
	hr.Header.Set("Content-Type", "application/json")
	hr.Host = host
	res, err := http.DefaultClient.Do(hr)
	if err != nil {
		r.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		for _, l := range strings.Split(r.s.Logs.String(), "\n") {
			if strings.Contains(l, "large") || strings.Contains(l, "tunnel") || strings.Contains(l, "panic") {
				r.t.Log(l)
			}
		}
		r.t.Fatal(err)
	}
	return res.StatusCode, res.Header, raw
}
