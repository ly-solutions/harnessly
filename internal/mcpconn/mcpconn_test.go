package mcpconn

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// memSecrets is the safe in memory.
type memSecrets struct {
	mu sync.Mutex
	m  map[string]string
}

func newSecrets() *memSecrets { return &memSecrets{m: map[string]string{}} }

func (m *memSecrets) Put(name, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.m[name] = value
	return nil
}

func (m *memSecrets) Reveal(name string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.m[name]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (m *memSecrets) Remove(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.m[name]; !ok {
		return ErrNotFound
	}
	delete(m.m, name)
	return nil
}

// fakeMCP answers streamable HTTP MCP at /mcp.
type fakeMCP struct {
	t *testing.T
	// allow says whether a request is signed in; nil allows all.
	allow func(r *http.Request) bool
	// challenge is the WWW-Authenticate of a 401.
	challenge string
	// sse answers requests with an event stream instead of JSON.
	sse bool
}

func (f *fakeMCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if f.allow != nil && !f.allow(r) {
		if f.challenge != "" {
			w.Header().Set("WWW-Authenticate", f.challenge)
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var msg struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			Cursor string `json:"cursor"`
		} `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
		http.Error(w, "bad", http.StatusBadRequest)
		return
	}
	if !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		f.t.Errorf("Accept = %q", r.Header.Get("Accept"))
	}
	var result any
	switch msg.Method {
	case "initialize":
		w.Header().Set("Mcp-Session-Id", "sess-1")
		result = map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "fake", "title": "Fake Server", "version": "1"},
		}
	case "notifications/initialized":
		if r.Header.Get("Mcp-Session-Id") != "sess-1" {
			f.t.Errorf("initialized without session id")
		}
		w.WriteHeader(http.StatusAccepted)
		return
	case "tools/list":
		if r.Header.Get("Mcp-Session-Id") != "sess-1" {
			f.t.Errorf("tools/list without session id")
		}
		if r.Header.Get("MCP-Protocol-Version") != protocolVersion {
			f.t.Errorf("tools/list protocol version %q", r.Header.Get("MCP-Protocol-Version"))
		}
		switch msg.Params.Cursor {
		case "":
			result = map[string]any{"tools": []map[string]any{
				{"name": "search", "description": "Search things.\nMore lines here."},
				{"name": "read", "description": "Read one thing."},
			}, "nextCursor": "p2"}
		case "p2":
			result = map[string]any{"tools": []map[string]any{{"name": "write", "description": "Write one thing."}}}
		default:
			f.t.Errorf("cursor %q", msg.Params.Cursor)
		}
	case "tools/call":
		// The test server reports the account actually seen at its endpoint, not the requested connection ID.
		result = map[string]string{"account": strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")}
	default:
		f.t.Errorf("unexpected method %q", msg.Method)
		return
	}
	reply, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
	if f.sse {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, ": comment\n\nevent: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\",\"params\":{}}\n\n")
		fmt.Fprintf(w, "event: message\ndata: %s\n\n", reply)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(reply)
}

// fakeAS is an authorization server with dynamic registration, PKCE and refresh.
type fakeAS struct {
	t *testing.T
	// base is the server's URL, set once it listens.
	base string
	// noRegister leaves registration out of the metadata.
	noRegister bool
	// openID serves only /.well-known/openid-configuration.
	openID bool
	// pathPrefix is the issuer's path ("" or "/tenant").
	pathPrefix string
	// expiresIn of issued tokens: first for the code exchange, then for refreshes.
	expiresIn, refreshExpiresIn int64
	resource                    string
	// issueSecret makes registration hand out a client secret.
	issueSecret bool

	mu         sync.Mutex
	registered int
	clients    map[string]string // id → secret
	codes      map[string]codeGrant
	access     map[string]bool
	refresh    map[string]bool
	refreshes  atomic.Int32
	n          int
	codeN      int
}

type codeGrant struct {
	challenge, redirect, resource, clientID string
}

func newAS(t *testing.T) *fakeAS {
	return &fakeAS{t: t, expiresIn: 3600, refreshExpiresIn: 3600, clients: map[string]string{}, codes: map[string]codeGrant{},
		access: map[string]bool{}, refresh: map[string]bool{}}
}

func (a *fakeAS) issuer() string { return a.base + a.pathPrefix }

func (a *fakeAS) metadata() map[string]any {
	m := map[string]any{
		"issuer":                           a.issuer(),
		"authorization_endpoint":           a.base + a.pathPrefix + "/authorize",
		"token_endpoint":                   a.base + a.pathPrefix + "/token",
		"code_challenge_methods_supported": []string{"S256"},
	}
	if !a.noRegister {
		m["registration_endpoint"] = a.base + a.pathPrefix + "/register"
	}
	return m
}

func (a *fakeAS) mount(mux *http.ServeMux) {
	writeJSON := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	if a.openID {
		mux.HandleFunc("GET /.well-known/openid-configuration"+a.pathPrefix, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, 200, a.metadata())
		})
	} else {
		mux.HandleFunc("GET /.well-known/oauth-authorization-server"+a.pathPrefix, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, 200, a.metadata())
		})
	}
	mux.HandleFunc("POST "+a.pathPrefix+"/register", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ClientName   string   `json:"client_name"`
			RedirectURIs []string `json:"redirect_uris"`
			GrantTypes   []string `json:"grant_types"`
			AuthMethod   string   `json:"token_endpoint_auth_method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.ClientName != "harnessly" || len(in.RedirectURIs) != 1 || in.AuthMethod != "none" || len(in.GrantTypes) != 2 {
			a.t.Errorf("registration %+v", in)
		}
		a.mu.Lock()
		a.registered++
		id := fmt.Sprintf("client-%d", a.registered)
		out := map[string]any{"client_id": id}
		if a.issueSecret {
			a.clients[id] = "shh-" + id
			out["client_secret"] = a.clients[id]
			out["token_endpoint_auth_method"] = "client_secret_post"
		} else {
			a.clients[id] = ""
		}
		a.mu.Unlock()
		writeJSON(w, 201, out)
	})
	mux.HandleFunc("POST "+a.pathPrefix+"/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		a.mu.Lock()
		defer a.mu.Unlock()
		fail := func(code string) { writeJSON(w, 400, map[string]string{"error": code}) }
		clientID := r.PostForm.Get("client_id")
		secret, known := a.clients[clientID]
		if !known || r.PostForm.Get("client_secret") != secret {
			writeJSON(w, 401, map[string]string{"error": "invalid_client"})
			return
		}
		if r.PostForm.Get("resource") != a.resource {
			a.t.Errorf("token resource %q, want %q", r.PostForm.Get("resource"), a.resource)
		}
		var expires int64
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			g, ok := a.codes[r.PostForm.Get("code")]
			delete(a.codes, r.PostForm.Get("code"))
			if !ok {
				fail("invalid_grant")
				return
			}
			sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
				a.t.Errorf("code_verifier does not match the challenge")
				fail("invalid_grant")
				return
			}
			if g.redirect != r.PostForm.Get("redirect_uri") || g.clientID != clientID {
				a.t.Errorf("redirect or client changed")
			}
			expires = a.expiresIn
		case "refresh_token":
			rt := r.PostForm.Get("refresh_token")
			if !a.refresh[rt] {
				fail("invalid_grant")
				return
			}
			delete(a.refresh, rt)
			a.refreshes.Add(1)
			expires = a.refreshExpiresIn
		default:
			fail("unsupported_grant_type")
			return
		}
		a.n++
		at, rt := fmt.Sprintf("at-%d", a.n), fmt.Sprintf("rt-%d", a.n)
		a.access[at], a.refresh[rt] = true, true
		writeJSON(w, 200, map[string]any{"access_token": at, "token_type": "Bearer", "expires_in": expires, "refresh_token": rt})
	})
}

// authorize plays the person signing in at the authorization URL: it checks the request and answers a code.
func (a *fakeAS) authorize(authURL string) (state, code string) {
	u, err := url.Parse(authURL)
	if err != nil {
		a.t.Fatal(err)
	}
	q := u.Query()
	if u.Path != a.pathPrefix+"/authorize" || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" {
		a.t.Fatalf("authorize URL %s", authURL)
	}
	if len(q.Get("code_challenge")) != 43 || len(q.Get("state")) < 40 {
		a.t.Fatalf("challenge or state too short in %s", authURL)
	}
	if q.Get("resource") != a.resource {
		a.t.Fatalf("resource %q, want %q", q.Get("resource"), a.resource)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.clients[q.Get("client_id")]; !ok {
		a.t.Fatalf("unknown client %q", q.Get("client_id"))
	}
	a.codeN++
	code = fmt.Sprintf("code-%d", a.codeN)
	a.codes[code] = codeGrant{challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri"), resource: q.Get("resource"), clientID: q.Get("client_id")}
	return q.Get("state"), code
}

func (a *fakeAS) valid(r *http.Request) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
}

func newService(t *testing.T) (*Service, *memSecrets) {
	t.Helper()
	sec := newSecrets()
	return New(t.TempDir(), sec, nil), sec
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return c
}

// oauthServer is an MCP server at /mcp with its protected resource metadata and authorization server on one origin.
func oauthServer(t *testing.T, as *fakeAS) *httptest.Server {
	mux := http.NewServeMux()
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	as.base = ts.URL
	as.resource = ts.URL + "/mcp"
	as.mount(mux)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"resource": ts.URL + "/mcp", "authorization_servers": []string{as.issuer()}, "scopes_supported": []string{"read", "write"},
		})
	})
	mux.Handle("/mcp", &fakeMCP{t: t, allow: as.valid, challenge: `Bearer realm="mcp"`})
	return ts
}

func TestProbeNone(t *testing.T) {
	ts := httptest.NewServer(&fakeMCP{t: t})
	defer ts.Close()
	s, _ := newService(t)
	p, err := s.Probe(ctx(t), ts.URL+"/mcp#frag")
	if err != nil {
		t.Fatal(err)
	}
	if p.Auth != AuthNone || p.Transport != HTTP || p.Name != "Fake Server" || p.URL != ts.URL+"/mcp" {
		t.Fatalf("probe %+v", p)
	}
}

func TestProbeHeader(t *testing.T) {
	ts := httptest.NewServer(&fakeMCP{t: t, allow: func(*http.Request) bool { return false }})
	defer ts.Close()
	s, _ := newService(t)
	p, err := s.Probe(ctx(t), ts.URL+"/mcp")
	if err != nil {
		t.Fatal(err)
	}
	if p.Auth != AuthHeader || p.HeaderName != "Authorization" || p.OAuthUnavailable {
		t.Fatalf("probe %+v", p)
	}
}

func TestProbeOAuthViaChallenge(t *testing.T) {
	as := newAS(t)
	as.pathPrefix = "/tenant"
	asMux := http.NewServeMux()
	asSrv := httptest.NewServer(asMux)
	defer asSrv.Close()
	as.base = asSrv.URL
	as.mount(asMux)

	mux := http.NewServeMux()
	ts := httptest.NewServer(mux)
	defer ts.Close()
	mux.HandleFunc("GET /meta/prm", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"resource": ts.URL, "authorization_servers": []string{as.issuer()}})
	})
	mux.Handle("/mcp", &fakeMCP{t: t, allow: as.valid,
		challenge: `Bearer realm="x", resource_metadata="` + ts.URL + `/meta/prm", scope="files:read"`})

	s, _ := newService(t)
	p, err := s.Probe(ctx(t), ts.URL+"/mcp")
	if err != nil {
		t.Fatal(err)
	}
	if p.Auth != AuthOAuth || p.oauth == nil {
		t.Fatalf("probe %+v", p)
	}
	d := p.oauth
	if d.AuthServer != as.issuer() || d.Token != as.issuer()+"/token" || d.Register != as.issuer()+"/register" {
		t.Fatalf("discovery %+v", d)
	}
	// The PRM's resource is the origin, which covers /mcp; the scope comes from the challenge.
	if d.Resource != ts.URL || d.Scope != "files:read" {
		t.Fatalf("resource %q scope %q", d.Resource, d.Scope)
	}
}

func TestProbeOAuthViaWellKnownOnly(t *testing.T) {
	as := newAS(t)
	as.openID = true
	ts := oauthServer(t, as)
	s, _ := newService(t)
	p, err := s.Probe(ctx(t), ts.URL+"/mcp")
	if err != nil {
		t.Fatal(err)
	}
	if p.Auth != AuthOAuth || p.oauth.Resource != ts.URL+"/mcp" || p.oauth.Scope != "read write" {
		t.Fatalf("probe %+v %+v", p, p.oauth)
	}
}

func TestProbeLegacyOriginFallback(t *testing.T) {
	as := newAS(t)
	mux := http.NewServeMux()
	ts := httptest.NewServer(mux)
	defer ts.Close()
	as.base = ts.URL
	as.mount(mux)
	mux.Handle("/mcp", &fakeMCP{t: t, allow: as.valid, challenge: "Bearer"})
	s, _ := newService(t)
	p, err := s.Probe(ctx(t), ts.URL+"/mcp")
	if err != nil {
		t.Fatal(err)
	}
	if p.Auth != AuthOAuth || p.oauth.AuthServer != ts.URL || p.oauth.Authorize != ts.URL+"/authorize" {
		t.Fatalf("probe %+v %+v", p, p.oauth)
	}
}

func TestProbeNoDCR(t *testing.T) {
	as := newAS(t)
	as.noRegister = true
	ts := oauthServer(t, as)
	s, _ := newService(t)
	p, err := s.Probe(ctx(t), ts.URL+"/mcp")
	if err != nil {
		t.Fatal(err)
	}
	if p.Auth != AuthHeader || !p.OAuthUnavailable || p.HeaderName != "Authorization" {
		t.Fatalf("probe %+v", p)
	}
}

func TestProbeBadURL(t *testing.T) {
	s, _ := newService(t)
	for _, raw := range []string{"ftp://x", "not a url", "https://user:pw@example.com/mcp"} {
		if _, err := s.Probe(ctx(t), raw); !errors.Is(err, ErrBadRequest) {
			t.Errorf("%s: %v", raw, err)
		}
	}
}

func TestProbeNotMCP(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<html></html>")
	}))
	defer ts.Close()
	s, _ := newService(t)
	if _, err := s.Probe(ctx(t), ts.URL); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("err %v", err)
	}
}

// legacySSE is an MCP 2024-11-05 server: GET /sse streams, POST /messages?session=1 answers on the stream.
func legacySSE(t *testing.T) *httptest.Server {
	var mu sync.Mutex
	sessions := map[string]chan string{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /sse", func(w http.ResponseWriter, r *http.Request) {
		out := make(chan string, 16)
		mu.Lock()
		id := fmt.Sprint(len(sessions) + 1)
		sessions[id] = out
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		fmt.Fprintf(w, "event: endpoint\ndata: /messages?session=%s\n\n", id)
		fl.Flush()
		for {
			select {
			case msg := <-out:
				fmt.Fprintf(w, "event: message\ndata: %s\n\n", msg)
				fl.Flush()
			case <-r.Context().Done():
				return
			}
		}
	})
	mux.HandleFunc("POST /sse", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "method", http.StatusMethodNotAllowed)
	})
	mux.HandleFunc("POST /messages", func(w http.ResponseWriter, r *http.Request) {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&msg)
		mu.Lock()
		out, ok := sessions[r.URL.Query().Get("session")]
		mu.Unlock()
		if !ok {
			http.Error(w, "no session", http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		var result any
		switch msg.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2024-11-05", "serverInfo": map[string]any{"name": "legacy"}}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{"name": "ping", "description": "Ping."}}}
		default:
			return
		}
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
		out <- string(raw)
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func TestLegacySSE(t *testing.T) {
	ts := legacySSE(t)
	s, _ := newService(t)
	p, err := s.Probe(ctx(t), ts.URL+"/sse")
	if err != nil {
		t.Fatal(err)
	}
	if p.Transport != SSE || p.Auth != AuthNone || p.Name != "legacy" {
		t.Fatalf("probe %+v", p)
	}
	srv, start, err := s.Add(ctx(t), AddInput{URL: ts.URL + "/sse"})
	if err != nil || start != nil {
		t.Fatalf("add %v %+v", err, start)
	}
	if srv.State != StateOK || len(srv.Tools) != 1 || srv.Tools[0].Name != "ping" || srv.Transport != SSE {
		t.Fatalf("server %+v", srv)
	}
}

func TestAddNoneChecksToolsJSONAndSSE(t *testing.T) {
	for _, sse := range []bool{false, true} {
		t.Run(fmt.Sprint("sse=", sse), func(t *testing.T) {
			ts := httptest.NewServer(&fakeMCP{t: t, sse: sse})
			defer ts.Close()
			s, _ := newService(t)
			srv, start, err := s.Add(ctx(t), AddInput{URL: ts.URL + "/mcp"})
			if err != nil || start != nil {
				t.Fatalf("add %v %+v", err, start)
			}
			if srv.State != StateOK || srv.Name != "Fake Server" || srv.Slug != "fake-server" || !srv.Enabled {
				t.Fatalf("server %+v", srv)
			}
			want := []Tool{{"search", "Search things."}, {"read", "Read one thing."}, {"write", "Write one thing."}}
			if fmt.Sprint(srv.Tools) != fmt.Sprint(want) {
				t.Fatalf("tools %+v", srv.Tools)
			}
			again, err := s.Check(ctx(t), srv.ID)
			if err != nil || again.State != StateOK || len(again.Tools) != 3 {
				t.Fatalf("check %v %+v", err, again)
			}
		})
	}
}

func TestHeaderAuth(t *testing.T) {
	ts := httptest.NewServer(&fakeMCP{t: t, allow: func(r *http.Request) bool { return r.Header.Get("Authorization") == "Bearer good" }})
	defer ts.Close()
	s, sec := newService(t)

	if _, _, err := s.Add(ctx(t), AddInput{URL: ts.URL + "/mcp", Header: &HeaderInput{Value: "bad"}}); !errors.Is(err, ErrDenied) {
		t.Fatalf("bad token: %v", err)
	}
	if list, _ := s.List(); len(list) != 0 {
		t.Fatalf("a refused server was kept: %+v", list)
	}

	srv, start, err := s.Add(ctx(t), AddInput{URL: ts.URL + "/mcp"})
	if err != nil || start == nil || start.Auth != AuthHeader || srv.State != StateSignIn {
		t.Fatalf("add %v %+v %+v", err, start, srv)
	}
	if _, err := s.Authorize(ctx(t), srv.ID); !errors.Is(err, ErrSignInRequired) {
		t.Fatalf("authorize before header: %v", err)
	}
	if _, err := s.SetHeader(ctx(t), srv.ID, "", "bad"); !errors.Is(err, ErrDenied) {
		t.Fatalf("set bad header: %v", err)
	}
	srv, err = s.SetHeader(ctx(t), srv.ID, "", "good")
	if err != nil || srv.State != StateOK || len(srv.Tools) != 3 || srv.HeaderName != "Authorization" {
		t.Fatalf("set header %v %+v", err, srv)
	}
	h, err := s.Authorize(ctx(t), srv.ID)
	if err != nil || h.Get("Authorization") != "Bearer good" {
		t.Fatalf("authorize %v %v", err, h)
	}
	if _, err := s.SetHeader(ctx(t), srv.ID, "Host", "x"); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("host header: %v", err)
	}
	if err := s.Remove(srv.ID); err != nil {
		t.Fatal(err)
	}
	if len(sec.m) != 0 {
		t.Fatalf("secrets left: %v", sec.m)
	}
}

func TestAnotherAccountAtSameEndpoint(t *testing.T) {
	ts := httptest.NewServer(&fakeMCP{t: t, allow: func(r *http.Request) bool {
		auth := r.Header.Get("Authorization")
		return auth == "Bearer first" || auth == "Bearer second"
	}})
	defer ts.Close()
	s, _ := newService(t)
	ctx := ctx(t)
	url := ts.URL + "/mcp"
	first, _, err := s.Add(ctx, AddInput{URL: url, Name: "Personal", Header: &HeaderInput{Value: "first"}})
	if err != nil {
		t.Fatal(err)
	}
	base := AddInput{AnotherAccountOf: first.ID, Name: "Work", Header: &HeaderInput{Value: "second"}}
	withURL := base
	withURL.URL = url
	if _, _, err := s.Add(ctx, withURL); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("caller supplied endpoint: %v", err)
	}
	refused := base
	refused.Header = &HeaderInput{Value: "refused"}
	if _, _, err := s.Add(ctx, refused); !errors.Is(err, ErrDenied) || len(mustList(t, s)) != 1 {
		t.Fatalf("refused credential created an account: %v", err)
	}
	second, start, err := s.Add(ctx, base)
	if err != nil || start != nil || !second.SeparateAccount || second.ID == first.ID || second.URL != first.URL {
		t.Fatalf("second account = %+v, start = %+v, err = %v", second, start, err)
	}
	if _, _, err := s.Add(ctx, AddInput{URL: url}); !errors.Is(err, ErrAccountRequired) {
		t.Fatalf("URL selected an account silently: %v", err)
	}
	// The second scan used to collapse the pair after the first scan marked the existing server as discovered.
	found := []Found{{Name: "remote", From: "test", URL: url, Transport: HTTP}}
	for range 2 {
		if _, err := s.SyncAgents(found, nil); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(mustList(t, s)); n != 2 {
		t.Fatalf("found %d accounts after rescan, want 2", n)
	}
	for id, want := range map[string]string{first.ID: "first", second.ID: "second"} {
		out, err := s.CallToolExact(ctx, id, "read", nil)
		var got map[string]string
		if err != nil || json.Unmarshal(out, &got) != nil || got["account"] != want {
			t.Fatalf("call %s: got %s (%v), want account %s", id, out, err, want)
		}
	}
}

func TestHeaderOf(t *testing.T) {
	for _, c := range []struct{ name, value, wantName, wantValue string }{
		{"", "tok", "Authorization", "Bearer tok"},
		{"authorization", "Token abc", "Authorization", "Token abc"},
		{"X-Api-Key", "k", "X-Api-Key", "k"},
		{"CONTEXT7_API_KEY", "k", "Context7_api_key", "k"},
	} {
		n, v, err := headerOf(c.name, c.value)
		if err != nil || n != c.wantName || v != c.wantValue {
			t.Errorf("headerOf(%q, %q) = %q %q %v", c.name, c.value, n, v, err)
		}
	}
	for _, bad := range [][2]string{{"Bad Name", "v"}, {"X", "a\nb"}, {"Cookie", "v"}, {"X", " "}} {
		if _, _, err := headerOf(bad[0], bad[1]); !errors.Is(err, ErrBadRequest) {
			t.Errorf("headerOf(%q) = %v", bad, err)
		}
	}
}

const redirect = "https://app.example.com/api/platform/mcp/callback"

// signIn adds the server and runs a whole sign-in.
func signIn(t *testing.T, s *Service, as *fakeAS, ts *httptest.Server) Server {
	t.Helper()
	srv, start, err := s.Add(ctx(t), AddInput{URL: ts.URL + "/mcp"})
	if err != nil || start == nil || start.Auth != AuthOAuth || srv.State != StateSignIn || srv.Auth != AuthOAuth {
		t.Fatalf("add %v %+v %+v", err, start, srv)
	}
	authURL, err := s.StartSignIn(ctx(t), srv.ID, redirect)
	if err != nil {
		t.Fatal(err)
	}
	q, _ := url.Parse(authURL)
	if q.Query().Get("redirect_uri") != redirect || q.Query().Get("scope") != "read write" {
		t.Fatalf("authorize URL %s", authURL)
	}
	state, code := as.authorize(authURL)
	srv, err = s.FinishSignIn(ctx(t), state, code, "")
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

func TestSignIn(t *testing.T) {
	for _, secret := range []bool{false, true} {
		t.Run(fmt.Sprint("secret=", secret), func(t *testing.T) {
			as := newAS(t)
			as.issueSecret = secret
			ts := oauthServer(t, as)
			s, sec := newService(t)
			srv := signIn(t, s, as, ts)
			if srv.State != StateOK || len(srv.Tools) != 3 {
				t.Fatalf("server %+v", srv)
			}
			if !slices.Equal(srv.Scopes, []string{"read", "write"}) {
				t.Fatalf("scopes = %v, want [read write]", srv.Scopes)
			}
			var c cred
			if err := json.Unmarshal([]byte(sec.m["mcp-"+srv.ID]), &c); err != nil || c.OAuth == nil {
				t.Fatalf("cred %v", err)
			}
			if c.OAuth.AccessToken != "at-1" || c.OAuth.RefreshToken != "rt-1" || c.OAuth.Resource != ts.URL+"/mcp" || c.OAuth.TokenEndpoint != ts.URL+"/token" {
				t.Fatalf("oauth cred %+v", c.OAuth)
			}
			if secret && (c.OAuth.ClientSecret == "" || c.OAuth.AuthMethod != authPost) {
				t.Fatalf("client secret not kept: %+v", c.OAuth)
			}
			// The file holds no token.
			raw, _ := os.ReadFile(filepath.Join(filepath.Dir(s.file), "mcp-connections.json"))
			if strings.Contains(string(raw), "at-1") || strings.Contains(string(raw), "shh-") {
				t.Fatalf("a secret is in the file: %s", raw)
			}
			if st, _ := os.Stat(s.file); st.Mode().Perm() != 0o600 {
				t.Fatalf("file mode %v", st.Mode())
			}
			h, err := s.Authorize(ctx(t), srv.ID)
			if err != nil || h.Get("Authorization") != "Bearer at-1" {
				t.Fatalf("authorize %v %v", err, h)
			}
			// A second sign-in reuses the registration.
			if _, err := s.StartSignIn(ctx(t), srv.ID, redirect); err != nil {
				t.Fatal(err)
			}
			if as.registered != 1 {
				t.Fatalf("registered %d times", as.registered)
			}
		})
	}
}

func TestSignInStateOnceAndExpiry(t *testing.T) {
	as := newAS(t)
	ts := oauthServer(t, as)
	s, _ := newService(t)
	srv := signIn(t, s, as, ts)

	authURL, err := s.StartSignIn(ctx(t), srv.ID, redirect)
	if err != nil {
		t.Fatal(err)
	}
	state, code := as.authorize(authURL)
	if _, err := s.FinishSignIn(ctx(t), state, code, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishSignIn(ctx(t), state, code, ""); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("reused state: %v", err)
	}
	if _, err := s.FinishSignIn(ctx(t), "made-up", "x", ""); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("unknown state: %v", err)
	}

	authURL, _ = s.StartSignIn(ctx(t), srv.ID, redirect)
	state, code = as.authorize(authURL)
	s.now = func() time.Time { return time.Now().Add(flowTTL + time.Minute) }
	if _, err := s.FinishSignIn(ctx(t), state, code, ""); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("expired state: %v", err)
	}
	s.now = time.Now

	authURL, _ = s.StartSignIn(ctx(t), srv.ID, redirect)
	state, _ = as.authorize(authURL)
	got, err := s.FinishSignIn(ctx(t), state, "", "access_denied")
	if !errors.Is(err, ErrDenied) || got.ID != srv.ID {
		t.Fatalf("declined: %v %+v", err, got)
	}
}

func TestRefreshOnExpiry(t *testing.T) {
	as := newAS(t)
	as.expiresIn = 30 // inside the 60 s skew: the first use refreshes
	ts := oauthServer(t, as)
	s, _ := newService(t)
	srv := signIn(t, s, as, ts)

	var wg sync.WaitGroup
	tokens := make([]string, 8)
	for i := range tokens {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h, err := s.Authorize(ctx(t), srv.ID)
			if err != nil {
				t.Error(err)
				return
			}
			tokens[i] = h.Get("Authorization")
		}()
	}
	wg.Wait()
	if n := as.refreshes.Load(); n != 1 {
		t.Fatalf("refreshed %d times", n)
	}
	for _, tok := range tokens {
		if tok != "Bearer at-2" {
			t.Fatalf("tokens %v", tokens)
		}
	}
	// The MCP server takes the refreshed token.
	got, err := s.Check(ctx(t), srv.ID)
	if err != nil || got.State != StateOK {
		t.Fatalf("check %v %+v", err, got)
	}
	// A forced refresh rotates again.
	h, err := s.Reauthorize(ctx(t), srv.ID)
	if err != nil || h.Get("Authorization") != "Bearer at-3" {
		t.Fatalf("reauthorize %v %v", err, h)
	}
}

func TestInvalidGrantNeedsSignIn(t *testing.T) {
	as := newAS(t)
	as.expiresIn = 1
	ts := oauthServer(t, as)
	s, _ := newService(t)
	srv := signIn(t, s, as, ts)
	as.mu.Lock()
	clear(as.refresh)
	as.mu.Unlock()
	if _, err := s.Authorize(ctx(t), srv.ID); !errors.Is(err, ErrSignInRequired) {
		t.Fatalf("authorize: %v", err)
	}
	got, _ := s.Get(srv.ID)
	if got.State != StateSignIn {
		t.Fatalf("state %s", got.State)
	}
	if list := s.Enabled(); len(list) != 0 {
		t.Fatalf("enabled lists a server waiting for sign-in: %+v", list)
	}
	got, err := s.Check(ctx(t), srv.ID)
	if err != nil || got.State != StateSignIn {
		t.Fatalf("check %v %+v", err, got)
	}
}

func TestCheckRevokedTokenRefreshes(t *testing.T) {
	as := newAS(t)
	ts := oauthServer(t, as)
	s, _ := newService(t)
	srv := signIn(t, s, as, ts)
	as.mu.Lock()
	clear(as.access)
	as.mu.Unlock()
	got, err := s.Check(ctx(t), srv.ID)
	if err != nil || got.State != StateOK || as.refreshes.Load() != 1 {
		t.Fatalf("check %v %+v refreshes %d", err, got, as.refreshes.Load())
	}
}

func TestSlugsRenameEnable(t *testing.T) {
	ts := httptest.NewServer(&fakeMCP{t: t})
	defer ts.Close()
	s, _ := newService(t)
	a, _, err := s.Add(ctx(t), AddInput{URL: ts.URL + "/a", Name: "My Server!"})
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := s.Add(ctx(t), AddInput{URL: ts.URL + "/b", Name: "my server"})
	if err != nil {
		t.Fatal(err)
	}
	if a.Slug != "my-server" || b.Slug != "my-server-2" {
		t.Fatalf("slugs %q %q", a.Slug, b.Slug)
	}
	same, _, err := s.Add(ctx(t), AddInput{URL: ts.URL + "/a"})
	if err != nil || same.ID != a.ID {
		t.Fatalf("re-adding the same URL: %v %+v", err, same)
	}
	b, err = s.Rename(b.ID, "Другое имя ✓ Tools")
	if err != nil || b.Slug != "tools" {
		t.Fatalf("rename %v %+v", err, b)
	}
	if _, err := s.Rename(b.ID, "  "); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("empty rename: %v", err)
	}
	if _, err := s.SetEnabled(a.ID, false); err != nil {
		t.Fatal(err)
	}
	if en := s.Enabled(); len(en) != 1 || en[0].ID != b.ID {
		t.Fatalf("enabled %+v", en)
	}
	if _, err := s.Get("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get: %v", err)
	}
	if err := s.Remove(a.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.List(); len(list) != 1 {
		t.Fatalf("list %+v", list)
	}
}

func TestReadEventsMultiline(t *testing.T) {
	var got []string
	err := readEvents(strings.NewReader("event: message\r\ndata: {\"a\":\r\ndata: 1}\r\n\r\ndata: tail"), func(event, data string) (bool, error) {
		got = append(got, event+"|"+data)
		return false, nil
	})
	if err != nil || len(got) != 2 || got[0] != "message|{\"a\":\n1}" || got[1] != "|tail" {
		t.Fatalf("%v %q", err, got)
	}
}

func TestAppAccessHelpers(t *testing.T) {
	if got := CatalogKind("linear"); got != "tasks" {
		t.Errorf("linear is in %q", got)
	}
	if CatalogKind("nope") != "" || !KnownKind("mail") || KnownKind("nope") {
		t.Error("kinds")
	}
	for _, c := range []struct {
		id, method, path string
		want             bool
	}{
		{"yandex-tracker", "GET", "/issues", true}, {"anything", "", "/x", true}, {"anything", "head", "/x", true},
		{"yandex-tracker", "POST", "/issues/_search", true}, {"yandex-tracker", "post", "issues/_search?x=1", true},
		{"yandex-tracker", "POST", "/issues", false}, {"yandex-tracker", "POST", "/issues/_search/x", false},
		{"yandex-tracker", "DELETE", "/issues/A-1", false}, {"binance", "POST", "/issues/_search", false},
	} {
		if got := APIReads(c.id, c.method, c.path); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

func TestOnChangeHearsWrites(t *testing.T) {
	s, _ := newService(t)
	heard := 0
	stop := s.OnChange(func() { heard++ })
	if err := s.writeAll(stored{}); err != nil || heard != 1 {
		t.Fatalf("%v %d", err, heard)
	}
	stop()
	_ = s.writeAll(stored{})
	if heard != 1 {
		t.Fatalf("heard after stopping: %d", heard)
	}
}

// Expiry on page two must restart discovery at page one. Neither a refresh
// grant nor replay of an already-dispatched tool is needed to do that.
func TestSessionLossDuringDiscovery(t *testing.T) {
	for _, path := range []string{"hub", "check", "holder"} {
		t.Run(path, func(t *testing.T) {
			var starts, calls atomic.Int32
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var msg struct {
					ID     json.RawMessage
					Method string
					Params struct{ Cursor string }
				}
				if json.NewDecoder(r.Body).Decode(&msg) != nil {
					t.Error("bad request")
					w.WriteHeader(400)
					return
				}
				sid := r.Header.Get("Mcp-Session-Id")
				w.Header().Set("Content-Type", "application/json")
				var result any
				switch msg.Method {
				case "initialize":
					if sid != "" {
						t.Error("reused a lost session during initialize")
					}
					w.Header().Set("Mcp-Session-Id", fmt.Sprint(starts.Add(1)))
					result = map[string]any{"protocolVersion": protocolVersion}
				case "notifications/initialized":
					if sid == "" {
						t.Error("initialized without session")
					}
					w.WriteHeader(202)
					return
				case "tools/list":
					if r.Header.Get("MCP-Protocol-Version") != protocolVersion {
						t.Error("missing negotiated version")
					}
					switch {
					case sid == "1" && msg.Params.Cursor == "":
						result = map[string]any{"tools": []Tool{{Name: "obsolete"}}, "nextCursor": "expired-page"}
					case sid == "1" && msg.Params.Cursor == "expired-page":
						http.Error(w, "expired", 404)
						return
					case sid == "2" && msg.Params.Cursor == "":
						result = map[string]any{"tools": []Tool{{Name: "current"}}}
					default:
						t.Errorf("unexpected discovery session %q, cursor %q", sid, msg.Params.Cursor)
						w.WriteHeader(400)
						return
					}
				case "tools/call":
					calls.Add(1)
					http.Error(w, "lost", 404)
					return
				default:
					t.Errorf("unexpected request %q", msg.Method)
					w.WriteHeader(400)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
			}))
			defer ts.Close()
			s, _ := newService(t)
			id := "session"
			c := ctx(t)
			srv, err := s.keep(Server{ID: id, Name: "Example", Transport: HTTP, Auth: AuthOAuth, Enabled: true, State: StateOK, URL: ts.URL + "/mcp"})
			if err != nil {
				t.Fatal(err)
			}
			if err = s.writeCred(id, cred{OAuth: &oauthCred{AccessToken: "fixture"}}); err != nil {
				t.Fatal(err)
			}
			call := s.CallTool
			var got []Tool
			switch path {
			case "check":
				x, e := s.Check(c, id)
				got, err = x.Tools, e
			case "holder":
				b, e := s.BindRemote(id, srv.Name, srv.URL, func(context.Context) (*HeaderInput, error) { return nil, nil })
				if e != nil {
					t.Fatal(e)
				}
				got, err = toolSummaries(b.ToolSpecs(c, id))
				call = b.CallTool
			default:
				got, err = toolSummaries(s.ToolSpecs(c, id))
			}
			if err != nil || len(got) != 1 || got[0].Name != "current" || starts.Load() != 2 {
				t.Fatalf("discovery = %+v, %v, starts = %d", got, err, starts.Load())
			}
			if _, err = call(c, id, "write", nil); !errors.Is(err, ErrOutcomeUnknown) || calls.Load() != 1 || starts.Load() != 3 {
				t.Fatalf("outcome = %v, calls = %d, starts = %d", err, calls.Load(), starts.Load())
			}
		})
	}
}

func TestSchemaLifecycle(t *testing.T) {
	var revision atomic.Int32
	var lists atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg rpcMsg
		_ = json.NewDecoder(r.Body).Decode(&msg)
		w.Header().Set("Content-Type", "application/json")
		var result any
		switch msg.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": protocolVersion}
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/call":
			w.WriteHeader(http.StatusBadRequest)
			return
		case "tools/list":
			lists.Add(1)
			v := revision.Load()
			if v < 0 {
				w.WriteHeader(503)
				return
			}
			result = map[string]any{"tools": []any{map[string]any{"name": fmt.Sprintf("lookup%d", v), "inputSchema": map[string]string{"type": "object"}, "annotations": map[string]bool{"readOnlyHint": v == 0}}}}
		default:
			t.Error("unexpected dispatch")
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
	}))
	defer ts.Close()
	s, _ := newService(t)
	x, err := s.keep(Server{ID: "svc", Name: "Example", Enabled: true, Transport: HTTP, Auth: AuthNone, State: StateOK, URL: ts.URL,
		Aliases: []string{"old"}, Tools: []Tool{{Name: "lookup0"}}})
	if err != nil {
		t.Fatal(err)
	}
	c := ctx(t)
	specs, err := s.ToolSpecs(c, "old")
	if err != nil || len(specs) != 1 || specs[0].Annotations == nil || specs[0].Annotations.ReadOnlyHint == nil {
		t.Fatalf("schema: %+v %v", specs, err)
	}
	*specs[0].Annotations.ReadOnlyHint = false
	specs[0].InputSchema[0] = '!'
	if a, e := s.AppTools(c, x.ID); e != nil || len(a) != 1 || !a[0].ReadOnly || !json.Valid(a[0].InputSchema) || lists.Load() != 1 {
		t.Fatalf("cached app schema: %+v %v, lists %d", a, e, lists.Load())
	}
	other, _ := newService(t)
	if _, e := other.ToolSpecs(c, x.ID); !errors.Is(e, ErrNotFound) {
		t.Fatalf("schema crossed service boundary: %v", e)
	}
	revision.Store(1)
	if _, err := s.CallTool(c, "old", "lookup0", nil); err == nil {
		t.Fatal("expected a rejected tool call")
	}
	if fresh, err := s.ToolSpecs(c, x.ID); err != nil || len(fresh) != 1 || fresh[0].Name != "lookup1" || lists.Load() != 2 {
		t.Fatalf("rejected alias kept stale schema: %+v %v, lists %d", fresh, err, lists.Load())
	}
	if _, err = s.Check(c, x.ID); err != nil {
		t.Fatal(err)
	}
	if a, e := s.AppTools(c, "old"); e != nil || len(a) != 1 || a[0].ReadOnly || a[0].Name != "lookup1" {
		t.Fatalf("legacy alias: %+v %v", a, e)
	}
	if a, e := s.ToolSpecs(c, x.ID); e != nil || len(a) != 1 || a[0].Name != "lookup1" {
		t.Fatalf("stale hub schema: %+v %v", a, e)
	}
	if _, err = s.SetEnabled(x.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AppTools(c, "old"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("off: %v", err)
	}
	if _, err = s.SetEnabled(x.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err = s.updateCheck(c, x, func(*Server) error { return nil }); !errors.Is(err, ErrAccountChanged) {
		t.Fatalf("old check accepted: %v", err)
	}
	revision.Store(-1)
	if failed, e := s.Check(c, x.ID); e != nil || failed.State != StateUnreachable || len(failed.Tools) != 0 {
		t.Fatalf("failed check: %v %+v", e, failed)
	}
	revision.Store(2)
	if _, err = s.ToolSpecsExact(c, x.ID); err != nil {
		t.Fatal(err)
	}
	if recovered, e := s.Get(x.ID); e != nil || recovered.State != StateOK || len(recovered.Tools) != 1 || recovered.Tools[0].Name != "lookup2" {
		t.Fatalf("stale discovery: %v %+v", e, recovered)
	}
	if err = s.Remove(x.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ToolSpecs(c, "old"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed: %v", err)
	}
}

// The hub's HTTP entry point must rediscover a rejected alias before the
// agent asks for a schema. A schema-only test would miss stale search results.
func TestHubRediscoveryAfterAliasSessionLoss(t *testing.T) {
	for _, first := range []string{"search_tools", "connections"} {
		t.Run(first, func(t *testing.T) {
			s, _ := newService(t)
			var starts, calls, lists atomic.Int32
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var m struct {
					ID     json.RawMessage
					Method string
					Params struct{ Cursor string }
				}
				if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
					t.Error(err)
					return
				}
				sid := r.Header.Get("Mcp-Session-Id")
				w.Header().Set("Content-Type", "application/json")
				var result any
				switch m.Method {
				case "initialize":
					if sid != "" {
						t.Error("old session re-used for initialize")
					}
					w.Header().Set("Mcp-Session-Id", fmt.Sprint(starts.Add(1)))
					result = map[string]any{"protocolVersion": protocolVersion}
				case "notifications/initialized":
					w.WriteHeader(http.StatusAccepted)
					return
				case "tools/call":
					calls.Add(1)
					if sid != "2" {
						t.Error("the call was replayed")
					}
					http.Error(w, "private-upstream-body", http.StatusNotFound)
					return
				case "tools/list":
					lists.Add(1)
					switch {
					case sid == "1" && m.Params.Cursor == "":
						result = map[string]any{"tools": []ToolSpec{{Name: "lookup_legacy"}}}
					case sid == "3" && m.Params.Cursor == "":
						result = map[string]any{"tools": []ToolSpec{{Name: "lookup_partial"}}, "nextCursor": "expired-page"}
					case sid == "3" && m.Params.Cursor == "expired-page":
						http.Error(w, "expired", http.StatusNotFound)
						return
					case sid == "4" && m.Params.Cursor == "":
						result = map[string]any{"tools": []ToolSpec{{Name: "lookup_current", InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}}}`)}}}
					case sid == "5" && m.Params.Cursor == "":
						// Replace the sign-in while the old list is in flight.
						// The tool name stays the same, only its schema changes.
						for _, enabled := range []bool{false, true} {
							if _, err := s.SetEnabled("canonical", enabled); err != nil {
								t.Error(err)
								w.WriteHeader(500)
								return
							}
						}
						result = map[string]any{"tools": []ToolSpec{{Name: "lookup_current", InputSchema: json.RawMessage(`{"type":"object","properties":{"old_field":{"type":"number"}}}`)}}}
					case sid == "6" && m.Params.Cursor == "":
						result = map[string]any{"tools": []ToolSpec{{Name: "lookup_current", InputSchema: json.RawMessage(`{"type":"object","properties":{"new_field":{"type":"string"}}}`)}}}
					default:
						t.Errorf("unexpected list, session %s cursor %s", sid, m.Params.Cursor)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
				default:
					t.Errorf("unexpected upstream method %s", m.Method)
					w.WriteHeader(400)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result})
			}))
			defer ts.Close()
			srv, err := s.keep(Server{ID: "canonical", Name: "Example", URL: ts.URL + "/mcp", Enabled: true, State: StateOK, Auth: AuthNone, Transport: HTTP, Aliases: []string{"retired"}, Tools: []Tool{{Name: "lookup_legacy"}}})
			if err != nil {
				t.Fatal(err)
			}
			c := ctx(t)
			if old, e := s.AppTools(c, srv.ID); e != nil || len(old) != 1 || old[0].Name != "lookup_legacy" {
				t.Fatalf("warm: %v %v", old, e)
			}
			if _, err := s.CallTool(c, "retired", "lookup_legacy", nil); !errors.Is(err, ErrOutcomeUnknown) {
				t.Fatalf("lost response: %v", err)
			}
			h := &Hub{S: s}
			request := func(name, args string) string {
				t.Helper()
				body := fmt.Sprintf(`{"jsonrpc":"2.0","id":"a&<b>","method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, args)
				r := httptest.NewRequest(http.MethodPost, "/api/cli/mcp-hub", strings.NewReader(body)).WithContext(c)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				var out struct {
					ID     string
					Result struct {
						IsError bool
						Content []struct{ Text string }
					}
				}
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.ID != "a&<b>" || out.Result.IsError || len(out.Result.Content) == 0 {
					t.Fatalf("invalid %s reply, status %d", name, w.Code)
				}
				return out.Result.Content[0].Text
			}
			for _, name := range []string{first, "connections", "search_tools", "tool_schema"} {
				args := `{"query":"lookup"}`
				if name == "tool_schema" {
					args = `{"connection":"retired","tool":"lookup_current"}`
				}
				got := request(name, args)
				if !strings.Contains(got, "lookup_current") || strings.Contains(got, "lookup_legacy") || strings.Contains(got, "lookup_partial") || strings.Contains(got, "private-upstream-body") {
					t.Fatalf("%s reported a stale catalog", name)
				}
				if name == "tool_schema" && !strings.Contains(got, "properties") {
					t.Fatal("schema missing after refresh")
				}
			}
			if starts.Load() != 4 || lists.Load() != 4 || calls.Load() != 1 {
				t.Fatalf("starts=%d lists=%d calls=%d", starts.Load(), lists.Load(), calls.Load())
			}
			if late, e := s.ToolSpecsExact(c, srv.ID); !errors.Is(e, ErrAccountChanged) || len(late) != 0 {
				t.Fatalf("old session returned a schema across reconnect: %v", e)
			}
			got := request("tool_schema", `{"connection":"retired","tool":"lookup_current"}`)
			if !strings.Contains(got, "new_field") || strings.Contains(got, "old_field") || starts.Load() != 6 || lists.Load() != 6 || calls.Load() != 1 {
				t.Fatalf("wrong post-reconnect schema or replay, starts=%d lists=%d calls=%d", starts.Load(), lists.Load(), calls.Load())
			}
		})
	}
}

// A list begun before a tool rejection cannot republish its old schema.
// A second search while the replacement is loading must not start another
// discovery or return the old name from disk.
func TestHubRediscoveryFencesLatePages(t *testing.T) {
	s, _ := newService(t)
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	entered := make(chan int32, 2)
	release := make(chan struct{}, 2)
	var lists atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m rpcMsg
		_ = json.NewDecoder(r.Body).Decode(&m)
		w.Header().Set("Content-Type", "application/json")
		var result any
		switch m.Method {
		case "initialize":
			result = map[string]string{"protocolVersion": protocolVersion}
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/call":
			w.WriteHeader(400)
			return
		case "tools/list":
			n := lists.Add(1)
			if n > 2 {
				t.Error("duplicate discovery")
				w.WriteHeader(400)
				return
			}
			entered <- n
			select {
			case <-release:
			case <-c.Done():
				return
			}
			name := "fresh_lookup"
			if n == 1 {
				name = "late_lookup"
			}
			result = map[string]any{"tools": []ToolSpec{{Name: name}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result})
	}))
	defer ts.Close()
	defer cancel()
	srv, err := s.keep(Server{ID: "account", Name: "Lookup", URL: ts.URL, Transport: HTTP, Auth: AuthNone, State: StateOK, Enabled: true, Tools: []Tool{{Name: "old_lookup"}}, Aliases: []string{"legacy"}})
	if err != nil {
		t.Fatal(err)
	}
	awaitPage := func(n int32) {
		t.Helper()
		select {
		case got := <-entered:
			if got != n {
				t.Fatalf("page %d, want %d", got, n)
			}
		case <-c.Done():
			t.Fatal("discovery stalled")
		}
	}
	finished := make(chan error, 1)
	go func() { _, e := s.ToolSpecsExact(c, srv.ID); finished <- e }()
	awaitPage(1)
	if _, err := s.CallTool(c, "legacy", "old_lookup", nil); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("unexpected refusal %v", err)
	}
	release <- struct{}{}
	if err := <-finished; !errors.Is(err, ErrAccountChanged) {
		t.Fatalf("accepted obsolete discovery: %v", err)
	}
	h := &Hub{S: s}
	search := make(chan string, 1)
	go func() { search <- h.searchTools(c, "lookup", 10) }()
	awaitPage(2)
	if found := h.find(c, "lookup"); strings.Contains(found, "old_lookup") || strings.Contains(found, "late_lookup") {
		t.Fatal("stale list during discovery")
	}
	release <- struct{}{}
	if !strings.Contains(<-search, "fresh_lookup") || lists.Load() != 2 {
		t.Fatal("did not publish the replacement")
	}
}

func TestOverlappingListsKeepNewSchemaWhenNameIsUnchanged(t *testing.T) {
	s, _ := newService(t)
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	entered, release := make(chan struct{}), make(chan struct{})
	var reads atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg rpcMsg
		_ = json.NewDecoder(r.Body).Decode(&msg)
		w.Header().Set("Content-Type", "application/json")
		var result any
		switch msg.Method {
		case "initialize":
			result = map[string]string{"protocolVersion": protocolVersion}
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/list":
			field := "new"
			if reads.Add(1) == 1 {
				close(entered)
				select {
				case <-release:
				case <-c.Done():
					return
				}
				field = "old"
			}
			result = map[string]any{"tools": []ToolSpec{{Name: "lookup", InputSchema: json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{"%s":{"type":"string"}}}`, field))}}}
		default:
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
	}))
	defer ts.Close()
	defer cancel()
	srv, err := s.keep(Server{ID: "lookups", Name: "Lookup", URL: ts.URL, Transport: HTTP, Auth: AuthNone, State: StateOK, Enabled: true, Tools: []Tool{{Name: "lookup"}}})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, e := s.ToolSpecsExact(c, srv.ID); done <- e }()
	select {
	case <-entered:
	case <-c.Done():
		t.Fatal("initial read stalled")
	}
	if _, err := s.ToolSpecsExact(c, srv.ID); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; !errors.Is(err, ErrAccountChanged) {
		t.Fatalf("stale read accepted: %v", err)
	}
	got, err := s.ToolSpecs(c, srv.ID)
	if err != nil || len(got) != 1 || !strings.Contains(string(got[0].InputSchema), `"new"`) || reads.Load() != 2 {
		t.Fatalf("schema: %+v, %v, reads %d", got, err, reads.Load())
	}
}
