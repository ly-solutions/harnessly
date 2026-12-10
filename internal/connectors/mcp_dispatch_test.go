package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

type fakeMCPDispatch struct {
	servers map[string]MCPServerRef
	calls   []struct {
		id   string
		tool string
		args json.RawMessage
	}
	reply string
	err   error
}

func (f *fakeMCPDispatch) ResolveMCP(_ context.Context, ref string) (MCPServerRef, error) {
	if srv, ok := f.servers[ref]; ok {
		return srv, nil
	}
	return MCPServerRef{}, ErrUnknown
}

func (f *fakeMCPDispatch) CallMCP(_ context.Context, id, tool string, args json.RawMessage) (string, error) {
	f.calls = append(f.calls, struct {
		id   string
		tool string
		args json.RawMessage
	}{id: id, tool: tool, args: args})
	if f.err != nil {
		return "", f.err
	}
	return f.reply, nil
}

func TestConnectorActAndReadRouteMCPConnections(t *testing.T) {
	s := newSvc(t, t.TempDir(), &memSafe{m: map[string]string{}})
	mailSchema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"to": {"type": "array", "items": {"type": "string"}},
			"subject": {"type": "string"},
			"body": {"type": "string"},
			"urgent": {"type": "boolean"},
			"priority": {"type": "integer"}
		}
	}`)
	listSchema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"limit": {"type": "integer"}
		}
	}`)
	mcp := &fakeMCPDispatch{
		servers: map[string]MCPServerRef{
			"mcp-m123456789abc": {
				ID:   "m123456789abc",
				Slug: "devplatform-mail",
				Name: "DevPlatform Mail",
				Tools: []MCPToolSpec{
					{Name: "send_email", Description: "Send an email", InputSchema: mailSchema},
					{Name: "list_messages", Description: "List emails", InputSchema: listSchema},
				},
			},
		},
		reply: "message sent: id=42",
	}
	s.MCP = mcp

	ctx := context.Background()
	p, err := s.ProposeRouted(ctx, "mcp-m123456789abc", "send_email", map[string]string{
		"to":       "a@example.com,b@example.com",
		"subject":  "Hello",
		"body":     "Test mail",
		"urgent":   "true",
		"priority": "2",
	}, "user asked to send email", By{Conv: "conv-1"})
	if err != nil {
		t.Fatalf("ProposeRouted mcp: %v", err)
	}
	if p.State != Done || p.Result != "message sent: id=42" || p.Connection != "mcp-m123456789abc" || p.Connector != "mcp" {
		t.Fatalf("unexpected proposal: %+v", p)
	}
	if len(mcp.calls) != 1 || mcp.calls[0].id != "m123456789abc" || mcp.calls[0].tool != "send_email" {
		t.Fatalf("unexpected mcp calls: %+v", mcp.calls)
	}
	var gotArgs map[string]any
	if err := json.Unmarshal(mcp.calls[0].args, &gotArgs); err != nil {
		t.Fatalf("unmarshal args: %v", err)
	}
	if gotArgs["subject"] != "Hello" || gotArgs["urgent"] != true || gotArgs["priority"] != float64(2) {
		t.Fatalf("unexpected typed args: %+v", gotArgs)
	}
	toList, ok := gotArgs["to"].([]any)
	if !ok || len(toList) != 2 || toList[0] != "a@example.com" || toList[1] != "b@example.com" {
		t.Fatalf("unexpected to array: %+v", gotArgs["to"])
	}
	journal, err := s.Journal(10)
	if err != nil || len(journal) != 1 || !journal[0].OK || journal[0].ApprovedBy != "direct" {
		t.Fatalf("unexpected journal: %+v %v", journal, err)
	}

	// ReadRouted also routes mcp-<id> and coerces integer args.
	mcp.reply = "5 messages"
	text, err := s.ReadRouted(ctx, "mcp-m123456789abc", "list_messages", map[string]string{"limit": "5"})
	if err != nil || text != "5 messages" {
		t.Fatalf("ReadRouted mcp: %q %v", text, err)
	}
	if len(mcp.calls) != 2 || !strings.Contains(string(mcp.calls[1].args), `"limit":5`) {
		t.Fatalf("unexpected read args: %s", mcp.calls[1].args)
	}

	// Unknown mcp connection and unknown tool return proper sentinel errors.
	if _, err := s.ProposeRouted(ctx, "mcp-missing", "send_email", nil, "", By{}); !errors.Is(err, ErrUnknown) {
		t.Fatalf("missing mcp: got %v, want ErrUnknown", err)
	}
	if _, err := s.ProposeRouted(ctx, "mcp-m123456789abc", "no_such_tool", nil, "", By{}); !errors.Is(err, ErrUnknownTool) {
		t.Fatalf("unknown tool: got %v, want ErrUnknownTool", err)
	}
}

type fakeRemoteMCPHub struct {
	defaultHub
	calledTool string
	calledArgs json.RawMessage
}

func (h *fakeRemoteMCPHub) Catalog(context.Context) ([]hubproto.RemoteConn, error) {
	return []hubproto.RemoteConn{{
		ID:   "conn_mail",
		Mine: true,
		Name: "DevPlatform Mail",
		Kind: "mcp",
		Tools: []hubproto.ConnTool{{
			Name:        "send_email",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"to":{"type":"string"}}}`),
		}},
	}}, nil
}

func (h *fakeRemoteMCPHub) Call(_ context.Context, _ hubproto.RemoteConn, tool string, args json.RawMessage) (json.RawMessage, error) {
	h.calledTool = tool
	h.calledArgs = args
	return json.RawMessage(`{"content":[{"type":"text","text":"sent remotely"}]}`), nil
}

func TestConnectorActRoutesRemoteMCP(t *testing.T) {
	s := newSvc(t, t.TempDir(), nil)
	h := &fakeRemoteMCPHub{}
	s.Hub = h
	p, err := s.ProposeRouted(context.Background(), "hub-conn_mail", "send_email", map[string]string{"to": "a@example.com"}, "send", By{Conv: "c1"})
	if err != nil || p.State != Done || p.Result != "sent remotely" {
		t.Fatalf("remote mcp act: %+v %v", p, err)
	}
	if h.calledTool != "send_email" || !strings.Contains(string(h.calledArgs), `"to":"a@example.com"`) {
		t.Fatalf("remote mcp call: tool=%s args=%s", h.calledTool, h.calledArgs)
	}
}
