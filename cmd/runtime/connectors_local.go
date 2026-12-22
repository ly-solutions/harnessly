package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/connections"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
)

// The connections of this machine published to the hub with their keys left here (docs/hub/sources.md
// «Подключения машины для других машин»): the agents of the person's other machines call them through the hub, and this
// machine answers with its own MCP server or its own tracker or wiki. Only the machine they came from answers them: the
// hub pins them here, and a binding that says otherwise is refused.

// localHere says the binding is a published local connection of this very machine.
func localHere(b hubproto.Binding) error {
	if !b.OnOrigin || b.Config[hubproto.ConfigOriginID] == "" {
		return connectors.Sayf("this connection's keys are on the machine it was published from")
	}
	return nil
}

var (
	readOnly  = json.RawMessage(`{"readOnlyHint":true}`)
	readWrite = json.RawMessage(`{"readOnlyHint":false,"destructiveHint":false}`)
)

func localTools(ctx context.Context, d deps, b hubproto.Binding) ([]hubproto.ConnTool, error) {
	if err := localHere(b); err != nil {
		return nil, err
	}
	id := b.Config[hubproto.ConfigOriginID]
	switch b.Config[hubproto.ConfigLocal] {
	case hubproto.LocalMCP:
		ms := mcpFor(d)
		srv, err := ms.GetExact(id)
		if err != nil {
			return nil, err
		}
		var specs []mcpconn.ToolSpec
		if srv.Transport == mcpconn.API {
			specs = mcpconn.APIPollTools(srv)
		} else {
			specs, err = ms.ToolSpecsExact(ctx, id)
		}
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
	case hubproto.LocalConn:
		svc := connectionsFor(d)
		c, err := svc.Get(id)
		if err != nil {
			return nil, err
		}
		tools := svc.Tools(c)
		out := make([]hubproto.ConnTool, 0, len(tools))
		for _, t := range tools {
			ann := readWrite
			if t.ReadOnly {
				ann = readOnly
			}
			out = append(out, hubproto.ConnTool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema, Annotations: ann})
		}
		return out, nil
	}
	return nil, nil
}

func callLocal(ctx context.Context, d deps, b hubproto.Binding, tool string, args json.RawMessage) (json.RawMessage, error) {
	if err := localHere(b); err != nil {
		return nil, err
	}
	id := b.Config[hubproto.ConfigOriginID]
	switch b.Config[hubproto.ConfigLocal] {
	case hubproto.LocalMCP:
		ms := mcpFor(d)
		srv, err := ms.GetExact(id)
		if err != nil {
			return nil, err
		}
		if srv.Transport == mcpconn.API {
			ctx, err := ms.WithPinnedAccount(ctx, id)
			if err != nil {
				return nil, err
			}
			return ms.CallAPIPoll(ctx, srv, tool, args)
		}
		out, err := ms.CallToolExact(ctx, id, tool, args)
		if errors.Is(err, mcpconn.ErrOutcomeUnknown) {
			return nil, &connectors.Said{Message: mcpconn.ErrOutcomeUnknown.Error()}
		}
		return out, err
	case hubproto.LocalConn:
		svc := connectionsFor(d)
		c, err := svc.Get(id)
		if err != nil {
			return nil, connectors.Sayf("the connection is no longer on its machine")
		}
		text, err := svc.CallTool(ctx, c, tool, args)
		if err != nil {
			return json.Marshal(map[string]any{"isError": true, "content": []map[string]string{{"type": "text", "text": err.Error()}}})
		}
		return json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": text}}})
	}
	return nil, &connectors.Said{Message: "this connection has no tools to call"}
}

// PublishLocal asks the hub to keep one of this machine's connections for the person's other machines.
func (h hubLink) PublishLocal(ctx context.Context, p hubproto.PublishLocal) (string, error) {
	ans, err := h.conn.Do(ctx, hubproto.ConnRequest{Op: hubproto.ConnOpPublishLocal, Publish: &p})
	if err != nil {
		return "", err
	}
	return ans.Published, nil
}

// localPublishable is what this machine offers the person's other machines: its own MCP servers (not an app's
// sign-in) and its trackers and wikis (not the deployment's), by kind and id. A connection that came from the person's
// record is on those machines too, or is offered by the one it was made on; one that was here before the machine was
// this person's is not theirs to offer.
func localPublishable(d deps) map[[2]string]string {
	out := map[[2]string]string{}
	if list, err := mcpFor(d).List(); err == nil {
		for _, s := range list {
			if taken, private := mcpFor(d).Marked(s.ID); taken || private {
				continue
			}
			if s.Owner == "" && s.Enabled {
				out[[2]string{hubproto.LocalMCP, s.ID}] = s.Name
			}
		}
	}
	if list, err := connectionsFor(d).List(); err == nil {
		for _, c := range list {
			if taken, private := connectionsFor(d).Marked(c.ID); taken || private {
				continue
			}
			if !c.Env && (c.Has(connections.Issues) || c.Has(connections.Pages)) {
				out[[2]string{hubproto.LocalConn, c.ID}] = c.Name
			}
		}
	}
	return out
}

// publishLocalOnce brings the hub's copies in line with what is here: publishes the new ones and releases those no
// longer here. Off for the person (the hub's switch connections-local-tools), it does nothing and says so.
func publishLocalOnce(ctx context.Context, d deps, h hubLink) (off bool, err error) {
	want := localPublishable(d)
	for k, name := range want {
		publish := hubproto.PublishLocal{Origin: k[1], Kind: k[0], Name: name}
		if publish.Kind == hubproto.LocalMCP {
			srv, err := mcpFor(d).GetExact(publish.Origin)
			if err != nil {
				continue
			}
			publish.AuthRevision = srv.AuthRevision
		}
		if _, err := h.PublishLocal(ctx, publish); err != nil {
			var ce *agent.ConnError
			if errors.As(err, &ce) && ce.Code == "local_tools_off" {
				return true, nil
			}
			return false, err
		}
	}
	list, err := h.Catalog(ctx)
	if err != nil {
		return false, err
	}
	for _, rc := range list {
		if !rc.Held || rc.Local == "" || !rc.Mine {
			continue
		}
		if _, ok := want[[2]string{rc.Local, rc.OriginID}]; !ok {
			if _, err := h.Release(ctx, rc.ID); err != nil {
				return false, err
			}
		}
	}
	return false, nil
}

// publishLocalLoop keeps the hub's copies in line: at start, when an MCP server changes and every few minutes (a
// tracker or a wiki added); while the person's switch is off, it asks again rarely.
func publishLocalLoop(d deps, h hubLink) {
	kick := make(chan struct{}, 1)
	mcpFor(d).OnChange(func() {
		select {
		case kick <- struct{}{}:
		default:
		}
	})
	wait := 5 * time.Second
	for {
		select {
		case <-kick:
		case <-time.After(wait):
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		off, err := publishLocalOnce(ctx, d, h)
		cancel()
		switch {
		case off:
			wait = 10 * time.Minute
		case err != nil:
			fmt.Fprintf(os.Stderr, "runtime: publish local connections: %v\n", err)
			wait = time.Minute
		default:
			wait = 3 * time.Minute
		}
	}
}
