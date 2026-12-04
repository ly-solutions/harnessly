package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/connectors/mcprecipe"
	"github.com/ly-solutions/harnessly/internal/egress"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/sameorigin"
)

// The connections the hub keeps and binds to this machine (docs/hub/sources.md): the machine agent passes the
// hub's conn.bind, conn.unbind and conn.sync here, and the connectors' managed path sends its batches back through the
// agent. A connection that is not managed is untouched by all of it.

// startManaged wires the managed path of the runtime's connectors: batches through the machine agent, the MCP server a
// recipe of an MCP connection calls made on this machine, the keys of held connections from the hub's safe, and the
// tools and calls of held MCP connections for the agents of other machines (stage 2).
func startManaged(d deps, s *connectors.Service, header string) {
	m := s.Managed()
	m.Hub = agent.LocalSources{DataDir: d.DataDir, TokenHeader: header}
	safe := agent.LocalSafe{DataDir: d.DataDir, TokenHeader: header}
	m.ConnSecret = safe.ConnSecret
	m.ConnField = safe.ConnField
	m.LocalTools = true
	m.Materialize = managedMaterialize
	m.BindingContext = func(ctx context.Context, b hubproto.Binding) context.Context {
		return managedBindingContext(ctx, d, safe.BoundConnSecret, b)
	}
	m.Caller = func(ctx context.Context, b hubproto.Binding, tool string, args json.RawMessage) (json.RawMessage, error) {
		if b.Config[hubproto.ConfigLocal] != "" {
			if _, err := safe.BoundConnSecret(ctx, b); err != nil {
				return nil, connectors.Sayf("the hub did not authorize this holder")
			}
			return callLocal(ctx, d, b, tool, args)
		}
		if b.Kind == "connector" {
			if _, err := safe.BoundConnSecret(ctx, b); err != nil {
				return nil, connectors.Sayf("the hub did not authorize this holder")
			}
			return m.NativeRead(ctx, b, tool, args)
		}
		if b.Kind != "mcp" {
			return nil, &connectors.Said{Message: "this connection has no tools to call"}
		}
		svc, err := boundMCP(d, safe.BoundConnSecret, b)
		if err != nil {
			return nil, err
		}
		out, err := svc.CallTool(ctx, b.Connection, tool, args)
		if errors.Is(err, mcpconn.ErrOutcomeUnknown) {
			return nil, &connectors.Said{Message: mcpconn.ErrOutcomeUnknown.Error()}
		}
		return out, err
	}
	m.ListTools = func(ctx context.Context, b hubproto.Binding) ([]hubproto.ConnTool, error) {
		if b.Config[hubproto.ConfigLocal] != "" {
			return localTools(ctx, d, b)
		}
		if b.Kind == "connector" {
			return connectors.NativeReadTools(b), nil
		}
		if b.Kind != "mcp" {
			return nil, nil
		}
		svc, err := boundMCP(d, safe.BoundConnSecret, b)
		if err != nil {
			return nil, err
		}
		specs, err := svc.ToolSpecs(ctx, b.Connection)
		if err != nil {
			return nil, err
		}
		out := make([]hubproto.ConnTool, 0, len(specs))
		for _, t := range specs {
			ct := hubproto.ConnTool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema}
			if t.Annotations != nil {
				ct.Annotations, _ = json.Marshal(t.Annotations)
			}
			out = append(out, ct)
		}
		return out, nil
	}
	// The hub's OAuth requests through this machine go with its network: the company's proxy, CA and client
	// certificate (internal/egress), around the managed path's own resolution and checks.
	m.OAuthNet = func(dial func(ctx context.Context, network, addr string) (net.Conn, error)) *http.Transport {
		p := egress.Current()
		return &http.Transport{Proxy: p.ProxyFunc(), TLSClientConfig: p.TLSConfig(), DialContext: dial, TLSHandshakeTimeout: 10 * time.Second,
			ResponseHeaderTimeout: hubproto.OAuthTimeout}
	}
	m.Start(context.Background())
}

// oauthAllow is this machine's list of hosts the hub's OAuth requests may go to: the hosts its administrator put in
// the local policy (admin, private addresses allowed), of the connections made here (private allowed: they are this
// machine's own), and of the catalog.
func oauthAllow(d deps, admin []string) connectors.OAuthAllow {
	a := connectors.OAuthAllow{Private: append([]string{}, admin...)}
	host := func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" {
			return ""
		}
		if u.Port() != "" && u.Port() != "443" {
			return net.JoinHostPort(u.Hostname(), u.Port())
		}
		return u.Hostname()
	}
	svc := mcpFor(d)
	if servers, err := svc.List(); err == nil {
		for _, srv := range servers {
			if h := host(srv.URL); h != "" {
				a.Private = append(a.Private, h)
			}
		}
	}
	for _, e := range svc.Catalog() {
		if h := host(e.URL); h != "" {
			a.Hosts = append(a.Hosts, h)
		}
	}
	return a
}

// managedHeader is the header a held MCP connection signs in with: its key read from the hub's safe now (nil without
// keys).
type bindingSecret func(context.Context, hubproto.Binding) (map[string]string, error)

func managedHeader(ctx context.Context, read bindingSecret, b hubproto.Binding) (*mcpconn.HeaderInput, error) {
	data, err := read(ctx, b)
	if err != nil {
		return nil, &connectors.Said{Message: "the hub did not authorize this holder to use the connection"}
	}
	if b.Auth == nil || b.Auth.Kind == hubproto.AuthNone {
		if data["kind"] != hubproto.AuthNone {
			return nil, errors.New("the managed connection's sign-in changed")
		}
		return nil, nil
	}
	kind := b.Auth.Kind
	if kind == hubproto.AuthOAuth2Code {
		kind = hubproto.AuthBearer
		if data["oauth"] != "1" {
			return nil, errors.New("the managed connection's sign-in changed")
		}
	}
	if data["kind"] != kind {
		return nil, errors.New("the managed connection's sign-in changed")
	}
	value := data["value"]
	if value == "" {
		return nil, errors.New("the hub gave no key for the connection")
	}
	switch b.Auth.Kind {
	case hubproto.AuthBearer, hubproto.AuthOAuth2Code:
		return &mcpconn.HeaderInput{Name: "Authorization", Value: "Bearer " + value}, nil
	case hubproto.AuthHeader:
		name := data["header"]
		if name == "" {
			name = b.Auth.Header
		}
		return &mcpconn.HeaderInput{Name: name, Value: value}, nil
	}
	return nil, fmt.Errorf("auth %q is not run on this machine yet", b.Auth.Kind)
}

func boundMCP(d deps, read bindingSecret, b hubproto.Binding) (*mcpconn.BoundRemote, error) {
	return mcpFor(d).BindRemote(b.Connection, b.Name, b.Config["url"], func(ctx context.Context) (*mcpconn.HeaderInput, error) {
		return managedHeader(ctx, read, b)
	})
}

// A local bridge, private address, or URL carrying query credentials is never exported as
// a portable server, even when it uses HTTPS. Keep its exact account on the origin instead.
func portableRecipeURL(address string) bool {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsGlobalUnicast() && !ip.IsPrivate()
	}
	return strings.Contains(host, ".") && !strings.HasSuffix(host, ".localhost") && !strings.HasSuffix(host, ".local")
}

func managedBindingContext(ctx context.Context, d deps, read bindingSecret, b hubproto.Binding) context.Context {
	if b.Config[hubproto.ConfigLocal] == hubproto.LocalMCP && b.OnOrigin {
		return mcprecipe.WithMCP(ctx, mcpFor(d))
	}
	if b.Kind != "mcp" || b.Config[hubproto.ConfigLocal] != "" {
		if b.Kind == "connector" && b.OnOrigin && b.SourceClass == hubproto.ClassExclusive && b.Config[hubproto.ConfigLocalAccount] != "" {
			return mcprecipe.WithMCP(ctx, mcpFor(d))
		}
		return mcprecipe.WithMCP(ctx, nil)
	}
	svc, err := boundMCP(d, read, b)
	if err != nil {
		return mcprecipe.WithMCP(ctx, nil)
	}
	return mcprecipe.WithMCP(ctx, svc)
}

// managedMaterialize builds a recipe against the binding's exact ID, not a locally connected server of the same URL.
func managedMaterialize(ctx context.Context, b hubproto.Binding, src hubproto.BoundSource) (string, map[string]string, error) {
	local := b.Config[hubproto.ConfigLocal]
	if local != "" && (local != hubproto.LocalMCP || !b.OnOrigin || b.SourceClass != hubproto.ClassExclusive) {
		return "", nil, errors.New("this published local connection cannot run a recipe")
	}
	if b.Kind != "mcp" {
		id, cfg, err := connectors.DefaultMaterialize(ctx, b, src)
		if err != nil || id != mcprecipe.ID {
			return id, cfg, err
		}
		ref := b.Config[hubproto.ConfigLocalAccount]
		if b.Kind != "connector" || b.Config["connector"] != id || !b.OnOrigin || b.SourceClass != hubproto.ClassExclusive || !strings.HasPrefix(ref, mcpconn.RecipeAccountPrefix) || ref == mcpconn.RecipeAccountPrefix {
			return "", nil, errors.New("the recipe requires its exact account on the original machine")
		}
		cfg["server"] = ref
		return id, cfg, nil
	}
	var spec connectors.SourceSpec
	if err := json.Unmarshal(src.Spec, &spec); err != nil || len(spec.Recipe) == 0 {
		return "", nil, errors.New("the source of an MCP connection is a recipe")
	}
	ref := b.Connection
	if local == hubproto.LocalMCP {
		ref = b.Config[hubproto.ConfigLocalAccount]
		if !strings.HasPrefix(ref, mcpconn.RecipeAccountPrefix) || ref == mcpconn.RecipeAccountPrefix {
			return "", nil, errors.New("a published local recipe needs its exact account")
		}
	}
	cfg := map[string]string{"server": ref, "recipe": string(spec.Recipe)}
	for k, v := range spec.Config {
		if k != "server" && k != "recipe" {
			cfg[k] = v
		}
	}
	return mcprecipe.ID, cfg, nil
}

// managedRoutes is POST <platform>/connectors-managed {op, params} from the machine agent: conn.bind, conn.unbind or
// conn.sync of the hub.
func managedRoutes(d deps) []gate.Route {
	handle := func(w http.ResponseWriter, r *http.Request) {
		if sameorigin.Refuse(w, r) {
			return
		}
		// A page session (even the owner's) is not a dispatch or a confirmed proposal.
		if d.MachineAgent == nil || !d.MachineAgent(r) {
			secretJSON(w, http.StatusForbidden, map[string]string{"error": "Forbidden"})
			return
		}
		if r.Method != http.MethodPost {
			secretJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method-not-allowed"})
			return
		}
		var in struct {
			Op     string          `json:"op"`
			Params json.RawMessage `json:"params"`
			Allow  []string        `json:"allow"`
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, hubproto.MaxSourcesBody))
		if err != nil || json.Unmarshal(raw, &in) != nil {
			secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request"})
			return
		}
		m := connectorsFor(d).Managed()
		switch in.Op {
		case hubproto.OpConnBind:
			var b hubproto.Binding
			if json.Unmarshal(in.Params, &b) != nil || b.Connection == "" {
				secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-binding"})
				return
			}
			m.Bind(b)
		case hubproto.OpConnUnbind:
			var u hubproto.ConnUnbind
			if json.Unmarshal(in.Params, &u) != nil {
				secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request"})
				return
			}
			m.Unbind(u)
		case hubproto.OpConnCall, hubproto.OpConnApprovedAction, hubproto.OpConnCallPinned:
			var c hubproto.ConnCall
			if json.Unmarshal(in.Params, &c) != nil || c.Connection == "" ||
				in.Op != hubproto.OpConnCall && (c.Epoch <= 0 || c.Version <= 0) {
				secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-call"})
				return
			}
			if in.Op == hubproto.OpConnApprovedAction {
				safe := agent.LocalSafe{DataDir: d.DataDir, TokenHeader: os.Getenv("RUNTIME_AGENT_TOKEN_HEADER")}
				res := m.CallApproved(r.Context(), c, func(ctx context.Context, b hubproto.Binding, action string, args json.RawMessage) (json.RawMessage, error) {
					if _, err := safe.BoundConnSecret(ctx, b); err != nil {
						return nil, connectors.Sayf("the hub did not authorize this holder")
					}
					return m.NativeAct(ctx, b, c.Chat, action, args)
				})
				secretJSON(w, http.StatusOK, res)
				return
			}
			secretJSON(w, http.StatusOK, m.Call(r.Context(), c))
			return
		case hubproto.OpConnHook:
			var hd hubproto.HookDelivery
			if json.Unmarshal(in.Params, &hd) != nil || hd.Connection == "" {
				secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-hook"})
				return
			}
			secretJSON(w, http.StatusOK, m.Hook(r.Context(), hd))
			return
		case hubproto.OpConnSpool:
			m.SpoolNudge()
		case hubproto.OpOAuthRefresh:
			var p hubproto.OAuthPost
			if json.Unmarshal(in.Params, &p) != nil {
				secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request"})
				return
			}
			secretJSON(w, http.StatusOK, m.OAuth(r.Context(), p, oauthAllow(d, in.Allow)))
			return
		case hubproto.OpOAuthAbort:
			var a hubproto.OAuthAbort
			if json.Unmarshal(in.Params, &a) != nil {
				secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request"})
				return
			}
			m.OAuthAbort(a)
		case hubproto.OpConnSync:
			var l hubproto.BindingList
			if json.Unmarshal(in.Params, &l) != nil {
				secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-list"})
				return
			}
			m.Sync(&l)
		default:
			secretJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown-op"})
			return
		}
		secretJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
	// The answer of a call too large for a frame, for the hub through a tunnel: its token is the right to read it.
	stream := func(w http.ResponseWriter, r *http.Request) { connectorsFor(d).Managed().ServeStream(w, r) }
	streamPath := func(r *http.Request) bool {
		return strings.HasPrefix(r.URL.Path, hubproto.CallStreamPath+"/") || strings.HasPrefix(r.URL.Path, platformAPI+"/connectors-managed/result/")
	}
	return []gate.Route{
		{Match: func(r *http.Request) bool { return pathIs(r, platformAPI+"/connectors-managed") }, Handler: http.HandlerFunc(handle)},
		{Match: streamPath, Handler: http.HandlerFunc(stream)},
	}
}

// hubConnections are the person's connections the hub keeps on their other machines, as the hub's MCP tools reach them
// (stage 2): the catalog and a call through the holder, both through this machine's agent.
type hubConnections struct {
	c       agent.LocalConn
	callers *callerCache
}

func (h hubConnections) Catalog(ctx context.Context) ([]hubproto.RemoteConn, error) {
	ans, err := h.c.Do(ctx, hubproto.ConnRequest{Op: hubproto.ConnOpTools})
	if err != nil {
		return nil, err
	}
	return ans.Connections, nil
}

func (h hubConnections) Call(ctx context.Context, connection hubproto.RemoteConn, tool string, args json.RawMessage) (json.RawMessage, error) {
	id := make([]byte, 12)
	_, _ = rand.Read(id)
	call := hubproto.ConnCall{CallID: hex.EncodeToString(id), Connection: connection.ID, Version: connection.Version, Tool: tool, Args: args, ViaHolder: true}
	if request, _ := ctx.Value(hubRequestKey{}).(*http.Request); request != nil && h.callers != nil {
		call.Chat, _ = h.callers.of(request)
	}

	op := hubproto.ConnOpCall
	if call.Version > 0 {
		op = hubproto.ConnOpCallPinned
	}
	ans, err := h.c.Do(ctx, hubproto.ConnRequest{Op: op, Call: &call})
	if err != nil {
		return nil, err
	}
	if ans.Call == nil {
		return nil, errors.New("the hub gave no answer to the call")
	}
	switch ans.Call.Outcome {
	case hubproto.CallOK:
		return ans.Call.Result, nil
	case hubproto.CallTooLarge:
		return nil, errors.New("the tool's answer is larger than 128 MiB: ask for less")
	case hubproto.CallNotHolder:
		return nil, errors.New("the connection is moving between machines: call again in a minute")
	}
	if ans.Call.Error != "" {
		return nil, errors.New(ans.Call.Error)
	}
	return nil, errors.New("the call failed on the connection's machine")
}

// newHubConnections is nil when this runtime has no machine agent with a hub; otherwise the hub's connections, the
// catalog kept for 30 s.
func newHubConnections(d deps, callers ...*callerCache) mcpconn.RemoteConnections {
	if _, err := os.Stat(filepath.Join(d.DataDir, "agent.json")); err != nil {
		return nil
	}
	h := hubConnections{c: agent.LocalConn{DataDir: d.DataDir, TokenHeader: os.Getenv("RUNTIME_AGENT_TOKEN_HEADER")}}
	if len(callers) > 0 {
		h.callers = callers[0]
	}
	return &mcpconn.CachedRemote{R: h}
}
