package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
)

// The cutover of this machine's connections to the hub (stage 3, docs/hub/sources.md «Переезд»): the page's
// switch «Хаб управляет», the consent to keep keys in the hub's safe, a merge with the same account from another machine,
// and the sign-in of an OAuth connection through the hub.

// hubLink is the hub's side of the cutover through this machine's agent: /agent/conn and the owner's safe.
type hubLink struct {
	conn agent.LocalConn
	safe agent.LocalSafe
}

func (h hubLink) Cutover(ctx context.Context, c hubproto.Cutover) (hubproto.CutoverAnswer, error) {
	ans, err := h.conn.Do(ctx, hubproto.ConnRequest{Op: hubproto.ConnOpCutover, Cutover: &c})
	if err != nil {
		return hubproto.CutoverAnswer{}, err
	}
	if ans.Cutover == nil {
		return hubproto.CutoverAnswer{}, errors.New("the hub gave no answer to the cutover")
	}
	return *ans.Cutover, nil
}

func (h hubLink) Release(ctx context.Context, connection string) (hubproto.Release, error) {
	ans, err := h.conn.Do(ctx, hubproto.ConnRequest{Op: hubproto.ConnOpRelease, Connection: connection})
	if err != nil {
		return hubproto.Release{}, err
	}
	if ans.Release == nil {
		return hubproto.Release{}, errors.New("the hub gave no state back")
	}
	return *ans.Release, nil
}

// Move binds a managed connection of the person to this machine (stage 5, «Перенести сюда»).
func (h hubLink) Move(ctx context.Context, connection string) error {
	_, err := h.conn.Do(ctx, hubproto.ConnRequest{Op: hubproto.ConnOpMove, Connection: connection})
	return err
}

func (h hubLink) PutSecret(ctx context.Context, name, value string) error {
	return h.safe.Write(ctx, name, map[string]string{"value": value})
}

func (h hubLink) Catalog(ctx context.Context) ([]hubproto.RemoteConn, error) {
	ans, err := h.conn.Do(ctx, hubproto.ConnRequest{Op: hubproto.ConnOpTools})
	if err != nil {
		return nil, err
	}
	return ans.Connections, nil
}

// wireCutover gives the connectors service its hub, when this runtime has a machine agent with one, and the address and
// key of a recipe's MCP server.
func wireCutover(d deps, s *connectors.Service, header string) {
	if _, err := os.Stat(filepath.Join(d.DataDir, "agent.json")); err != nil {
		return
	}
	s.Hub = hubLink{conn: agent.LocalConn{DataDir: d.DataDir, TokenHeader: header}, safe: agent.LocalSafe{DataDir: d.DataDir, TokenHeader: header}}
	s.MCPServer = func(ctx context.Context, id string) (connectors.MCPServerInfo, error) {
		if strings.HasPrefix(id, mcpconn.RecipeAccountPrefix) {
			// The legacy cutover identifies recipe accounts by URL, not by the selected account.
			return connectors.MCPServerInfo{}, connectors.Sayf("This trigger stays on this machine until the hub can keep its exact account binding")
		}
		svc := mcpFor(d)
		srv, err := svc.Get(id)
		if err != nil {
			return connectors.MCPServerInfo{}, err
		}
		info := connectors.MCPServerInfo{URL: srv.URL}
		if srv.Transport == mcpconn.Stdio || srv.Transport == mcpconn.API || !strings.HasPrefix(srv.URL, "https://") {
			info.URL = "" // a server on this machine, or one the other machines cannot be told to reach
			return info, nil
		}
		switch srv.Auth {
		case mcpconn.AuthHeader:
			h, err := svc.Authorize(ctx, id)
			if err != nil {
				return info, err
			}
			name := srv.HeaderName
			if name == "" {
				name = "Authorization"
			}
			info.HeaderName, info.HeaderValue = name, h.Get(name)
		case mcpconn.AuthOAuth:
			info.OAuth = true
		}
		return info, nil
	}
}

// hubSignin begins the sign-in of a connection the hub keeps through the hub: the endpoints discovered here (the hub
// never fetches metadata), set on the hub's connection, then the provider's page.
func hubSignin(ctx context.Context, d deps, s *connectors.Service, id string) (string, error) {
	c, err := s.Get(id)
	if err != nil {
		return "", err
	}
	if c.HubID == "" || s.Hub == nil {
		return "", errors.New("the hub does not run this connection")
	}
	link, ok := s.Hub.(hubLink)
	if !ok {
		return "", errors.New("this machine has no hub that keeps connections")
	}
	addr := ""
	if c.Connector == "mcp-recipe" {
		if srv, err := mcpFor(d).Get(c.Config["server"]); err == nil {
			addr = srv.URL
		}
	}
	if addr == "" {
		return "", errors.New("the connection does not sign in with OAuth")
	}
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	probe, err := mcpFor(d).Probe(pctx, addr)
	cancel()
	if err != nil {
		return "", err
	}
	ep, ok := probe.OAuthEndpoints()
	if !ok {
		return "", errors.New("the server does not sign in with OAuth")
	}
	if _, err := link.conn.Do(ctx, hubproto.ConnRequest{Op: hubproto.ConnOpOAuthSet, Connection: c.HubID, OAuth: &hubproto.OAuthSettings{
		AuthorizeEndpoint: ep.Authorize, TokenEndpoint: ep.Token, RegisterEndpoint: ep.Register, Scope: ep.Scope, Resource: ep.Resource}}); err != nil {
		return "", err
	}
	ans, err := link.conn.Do(ctx, hubproto.ConnRequest{Op: hubproto.ConnOpOAuthStart, Connection: c.HubID})
	if err != nil {
		return "", err
	}
	return ans.URL, nil
}

// hubRefusal answers what the cutover refused in words the page acts on.
func hubRefusal(w http.ResponseWriter, err error) {
	var consent *connectors.NeedConsent
	var merge *connectors.MergeOffer
	var ce *agent.ConnError
	switch {
	case errors.As(err, &consent):
		secretJSON(w, http.StatusConflict, map[string]any{"error": "consent_needed", "message": err.Error(), "secrets": consent.Fields})
	case errors.As(err, &merge):
		secretJSON(w, http.StatusConflict, map[string]any{"error": "merge_proposed", "message": err.Error(), "existing": map[string]string{
			"connection": merge.Proposal.Connection, "name": merge.Proposal.Name, "machineName": merge.Proposal.MachineName}})
	case errors.Is(err, connectors.ErrNotMovable):
		secretJSON(w, http.StatusConflict, map[string]string{"error": "not_movable", "message": err.Error()})
	case errors.As(err, &ce):
		secretJSON(w, http.StatusBadGateway, map[string]string{"error": "hub", "message": ce.Error()})
	default:
		connectorRefusal(w, err)
	}
}

// hubAuto hands a new connection to the hub when it may go without asking: a cursor source with no keys to move. One
// with keys stays here until the owner agrees on the page (the switch's card); a bot (ack) or a session, a folder
// (exclusive) moves only by the person's switch.
func hubAuto(s *connectors.Service, c connectors.Conn) {
	if s.Hub == nil || !connectors.Movable(c) || connectors.ClassOf(c) != hubproto.ClassCursor || len(c.Secrets) > 0 ||
		os.Getenv("RUNTIME_HUB_CUTOVER_NEW") == "off" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if !s.HubAvailable(ctx) {
			return
		}
		if _, err := s.ToHub(ctx, c.ID, false); err != nil {
			slog.Info("a new connection stays on this machine", "connection", c.ID, "error", err)
		}
	}()
}
