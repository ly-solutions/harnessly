package mcpconn

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// The hub routes a managed account through its current holder, even when the caller runs on that same machine.
// The holder does not create a local MCP registration for the account.

// RemoteConnections reaches the hub's managed connections: their catalog and a call through their holder.
type RemoteConnections interface {
	Catalog(ctx context.Context) ([]hubproto.RemoteConn, error)
	Call(ctx context.Context, connection hubproto.RemoteConn, tool string, args json.RawMessage) (json.RawMessage, error)
}

// remoteRef is how an agent names a remote connection: hub-<id>.
const remotePrefix = "hub-"

func remoteSlug(c hubproto.RemoteConn) string { return remotePrefix + c.ID }

func (h *Hub) remotes(ctx context.Context) []hubproto.RemoteConn {
	list := h.managed(ctx)
	if h.S == nil {
		return list
	}
	// So is one another machine of the person publishes and this machine has too, by the sync of the services.
	here, _ := h.S.List()
	return slices.DeleteFunc(list, func(c hubproto.RemoteConn) bool {
		_, ok := serverByID(here, c.OriginID)
		return ok && c.Mine && c.Local == hubproto.LocalMCP
	})
}

// managed is remotes with those this machine has by the sync: a reference by the hub's id still finds them.
func (h *Hub) managed(ctx context.Context) []hubproto.RemoteConn {
	if h.Remote == nil {
		return nil
	}
	list, _ := h.Remote.Catalog(ctx)
	// This machine's own connections published for the person's other machines are already here as
	// themselves: their copy in the hub would show them twice.
	// A copy is filtered: the catalog may keep the list it gave.
	return slices.DeleteFunc(slices.Clone(list), func(c hubproto.RemoteConn) bool { return c.Held && c.Local != "" })
}

// resolveToolAccount gives exact IDs priority. A display name or catalog service is usable only when it names one
// account; eligibility does not change because that account's holder is offline or its sign-in has expired.
func (h *Hub) resolveToolAccount(ctx context.Context, ref string) (Server, hubproto.RemoteConn, error) {
	return h.resolveAccount(ctx, ref, false)
}

func (h *Hub) resolveAccount(ctx context.Context, ref string, includeInactive bool) (Server, hubproto.RemoteConn, error) {
	ref = strings.TrimSpace(ref)
	managed := strings.HasPrefix(ref, remotePrefix) || strings.HasPrefix(ref, "conn_")
	if managed {
		for _, c := range h.managed(ctx) {
			if ref == remoteSlug(c) || ref == c.ID {
				return Server{}, c, nil
			}
		}
		// The managed namespace never falls back to a local record, even if the hub is offline.
		return Server{}, hubproto.RemoteConn{}, fmt.Errorf("managed account %q is not available; call connections to see its status", ref)
	}
	if !h.StrictAccounts {
		srv, err := h.server(ref)
		if err == nil {
			return srv, hubproto.RemoteConn{}, nil
		}
		for _, c := range h.remotes(ctx) {
			if !c.Held && strings.EqualFold(c.Name, ref) {
				return Server{}, c, nil
			}
		}
		return Server{}, hubproto.RemoteConn{}, err
	}
	local, err := h.S.List()
	if err != nil {
		return Server{}, hubproto.RemoteConn{}, fmt.Errorf("the local account catalog is unavailable")
	}
	id, qualified := strings.CutPrefix(ref, "mcp-")
	for _, s := range local {
		if s.Owner == "" && s.ID == id {
			return localAccount(s, includeInactive)
		}
	}
	if qualified {
		return Server{}, hubproto.RemoteConn{}, fmt.Errorf("local account %q is not available; call connections to see its status", ref)
	}
	var remotes []hubproto.RemoteConn
	if h.Remote != nil {
		catalog := h.Remote.Catalog
		if cached, ok := h.Remote.(*CachedRemote); ok {
			// Discovery may be cached, but a stale snapshot cannot prove that a name is unique.
			catalog = cached.R.Catalog
		}
		remotes, err = catalog(ctx)
		if err != nil {
			return Server{}, hubproto.RemoteConn{}, fmt.Errorf("the managed account catalog is unavailable; use an exact local account reference")
		}
	}
	var srv Server
	var remote hubproto.RemoteConn
	var ids []string
	if ref != "" {
		for _, s := range local {
			if s.Owner == "" && (s.Slug == ref || s.CatalogID == ref || strings.EqualFold(s.Name, ref)) {
				ids = append(ids, "mcp-"+s.ID)
				srv = s
			}
		}
		for _, c := range remotes {
			if strings.EqualFold(c.Name, ref) {
				ids = append(ids, remoteSlug(c))
				remote = c
			}
		}
	}
	switch len(ids) {
	case 0:
		return Server{}, hubproto.RemoteConn{}, fmt.Errorf("no connection %q is turned on; call connections to see them", ref)
	case 1:
		if remote.ID != "" {
			return Server{}, remote, nil
		}
		return localAccount(srv, includeInactive)
	default:
		return Server{}, hubproto.RemoteConn{}, fmt.Errorf("more than one account matches %q; choose an exact account ID: %s", ref, strings.Join(ids, ", "))
	}
}

func localAccount(srv Server, includeInactive bool) (Server, hubproto.RemoteConn, error) {
	if !includeInactive && (!srv.Enabled || srv.State == StateSignIn || srv.State == StateDenied) {
		return Server{}, hubproto.RemoteConn{}, fmt.Errorf("account %q is off or needs sign-in; open Settings → Connections", "mcp-"+srv.ID)
	}
	return srv, hubproto.RemoteConn{}, nil
}

// remoteHits are the tools of remote connections matching the words, as search_tools lists them.
func (h *Hub) remoteHits(ctx context.Context, ws []string, limit int) string {
	type hit struct {
		c     hubproto.RemoteConn
		t     hubproto.ConnTool
		score int
	}
	var hits []hit
	for _, c := range h.remotes(ctx) {
		base := scoreOf(ws, c.Name)
		for _, t := range c.Tools {
			if sc := scoreOf(ws, t.Name, t.Description); sc > 0 || base > 0 {
				hits = append(hits, hit{c, t, sc*2 + base})
			}
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	var b strings.Builder
	for i, x := range hits {
		if i == limit {
			fmt.Fprintf(&b, "… %d more on other machines; narrow the query\n", len(hits)-limit)
			break
		}
		d := x.t.Description
		if utf8.RuneCountInString(d) > 140 {
			d = string([]rune(d)[:140]) + "…"
		}
		note := " [managed]"
		if x.c.Held {
			note = " [held here]"
		} else if !x.c.Online {
			note = " [no online holder]"
		}
		fmt.Fprintf(&b, "%s.%s%s — %s\n", remoteSlug(x.c), x.t.Name, note, d)
	}
	return b.String()
}

// remoteLines name the remote connections for connections(query).
func (h *Hub) remoteLines(ctx context.Context, ws []string) string {
	var b strings.Builder
	for _, c := range h.remotes(ctx) {
		names := make([]string, 0, len(c.Tools))
		top := scoreOf(ws, c.Name)
		for _, t := range c.Tools {
			names = append(names, t.Name)
			top = max(top, scoreOf(ws, t.Name, t.Description))
		}
		if len(ws) > 0 && top == 0 {
			continue
		}
		state := "another holder"
		if c.Held {
			state = "held on this machine"
		} else if c.MachineName != "" {
			state = "holder: " + c.MachineName
		}
		if !c.Online {
			state += "; no online route"
		}
		fmt.Fprintf(&b, "%s (%s, %s): %s\n", remoteSlug(c), c.Name, state, strings.Join(names, ", "))
	}
	return b.String()
}

// remoteSchema is tool_schema of a remote connection.
func remoteSchema(c hubproto.RemoteConn, tool string) map[string]any {
	for _, t := range c.Tools {
		if t.Name == tool {
			b, _ := json.MarshalIndent(t, "", " ")
			return textResult(string(b), false)
		}
	}
	names := make([]string, 0, len(c.Tools))
	for _, t := range c.Tools {
		names = append(names, t.Name)
	}
	return textResult(fmt.Sprintf("%s has no tool %q; its tools: %s", remoteSlug(c), tool, strings.Join(names, ", ")), true)
}

// CachedRemote keeps the catalog of a RemoteConnections for a while, so each search does not ask the hub.
type CachedRemote struct {
	R   RemoteConnections
	TTL time.Duration

	mu   sync.Mutex
	at   time.Time
	list []hubproto.RemoteConn
	err  error
}

// Catalog is the catalog, asked again after TTL (30 s when 0).
func (c *CachedRemote) Catalog(ctx context.Context) ([]hubproto.RemoteConn, error) {
	ttl := c.TTL
	if ttl == 0 {
		ttl = 30 * time.Second
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.at.IsZero() && time.Since(c.at) < ttl {
		return c.list, c.err
	}
	list, err := c.R.Catalog(ctx)
	c.err, c.at = err, time.Now()
	if err != nil {
		// Keep stale entries for explicit lookup, but do not mistake them for a complete catalog when deciding ambiguity.
		return c.list, err
	}
	c.list = list
	return list, nil
}

// Call calls through the hub.
func (c *CachedRemote) Call(ctx context.Context, connection hubproto.RemoteConn, tool string, args json.RawMessage) (json.RawMessage, error) {
	return c.R.Call(ctx, connection, tool, args)
}
