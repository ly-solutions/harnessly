package remotemcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/history"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Send the standalone SSE connection to a different process than the
// subscribe POST, as happens behind a load balancer without sticky sessions.
type splitTransport struct{ peer *url.URL }

func (tr splitTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodGet {
		req = req.Clone(req.Context())
		req.URL.Host, req.Host = tr.peer.Host, tr.peer.Host
	}
	return http.DefaultTransport.RoundTrip(req)
}

func (c *client) open(t *testing.T, version string, updates chan string) *mcp.ClientSession {
	t.Helper()
	opts := &mcp.ClientOptions{}
	if updates != nil {
		opts.ResourceUpdatedHandler = func(_ context.Context, r *mcp.ResourceUpdatedNotificationRequest) {
			select {
			case updates <- r.Params.URI:
			default:
			}
		}
	}
	cli := mcp.NewClient(&mcp.Implementation{Name: "fixture", Version: "1"}, opts)
	transport := &mcp.StreamableClientTransport{Endpoint: c.s.URL + "/mcp", HTTPClient: &http.Client{Transport: &oauth2.Transport{
		Source: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: c.access, TokenType: "Bearer"}),
	}}, DisableStandaloneSSE: updates == nil, MaxRetries: -1}
	if updates != nil && version == "2025-11-25" {
		second := hubtest.New(t, hubtest.WithDB(c.s.DB), hubtest.Env("HUB_PUBLIC_URL", c.s.URL), hubtest.Env("HUB_EVENT_BUS", "on"))
		peer, err := url.Parse(second.URL)
		if err != nil {
			t.Fatal(err)
		}
		transport.HTTPClient.Transport.(*oauth2.Transport).Base = splitTransport{peer: peer}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	cs, err := cli.Connect(ctx, transport, &mcp.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if cs.InitializeResult().ProtocolVersion != version {
		t.Fatalf("negotiated %s", cs.InitializeResult().ProtocolVersion)
	}
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args obj) obj {
	t.Helper()
	out, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	if out.IsError {
		t.Fatalf("tool %s: %v", name, out.Content[0].(*mcp.TextContent).Text)
	}
	var data obj
	if err := json.Unmarshal([]byte(out.Content[0].(*mcp.TextContent).Text), &data); err != nil {
		t.Fatal(err)
	}
	return data
}

func refused(t *testing.T, cs *mcp.ClientSession, name string, args obj) {
	t.Helper()
	out, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err == nil && !out.IsError {
		t.Fatalf("unexpected success for %s", name)
	}
}

func appendEvent(t *testing.T, s *hubtest.Stack, owner, ext, typ string) eventbus.Event {
	t.Helper()
	e, _, err := s.Hub.Bus.Append(t.Context(), eventbus.Event{Owner: owner, Type: typ, Source: "tracker", Connection: "account1", Thread: "test", Ext: ext, Via: []string{eventbus.ViaConnector}})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestRemoteMCPStreams(t *testing.T) {
	for _, version := range []string{"2025-11-25", "2026-07-28"} {
		t.Run(version, func(t *testing.T) {
			s, p := setup(t)
			c := connect(t, p, "events")
			updates := make(chan string, 8)
			cs := c.open(t, version, updates)
			lst, err := cs.ListTools(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, tool := range lst.Tools {
				if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
					t.Errorf("write tool advertised: %s", tool.Name)
				}
			}
			refused(t, cs, "send_message", obj{"id": "tab-1", "text": "stop", "clientId": "m1"})
			if version == "2025-11-25" {
				other := connect(t, p)
				res := s.Browser().Do("POST", "/mcp", obj{"jsonrpc": "2.0", "method": "tools/list", "id": 9},
					"Authorization", "Bearer "+other.access, "Accept", "application/json, text/event-stream", "Mcp-Session-Id", cs.ID())
				if res.Code != 403 {
					t.Fatalf("session not grant-bound: %d", res.Code)
				}
			}
			const uri = "harnessly://me/events"
			if err := cs.Subscribe(t.Context(), &mcp.SubscribeParams{URI: uri}); err != nil {
				t.Fatal(err)
			}
			ev := appendEvent(t, s, p.ID, "first", "issue.assigned")
			select {
			case got := <-updates:
				if got != uri {
					t.Fatal("wrong resource")
				}
			case <-time.After(7 * time.Second):
				t.Fatal("no live resource update")
			}
			r, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri})
			if err != nil || len(r.Contents) != 1 || !strings.Contains(r.Contents[0].Text, ev.ID) {
				t.Fatalf("resource not refreshed: %v", err)
			}
			if err = cs.Unsubscribe(t.Context(), &mcp.UnsubscribeParams{URI: uri}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRemoteMCPReplayAndAlerts(t *testing.T) {
	s, p := setup(t)
	other := s.SignIn("elsewhere@example.com")
	c := connect(t, p, "events", "notify")
	cs := c.open(t, "2025-11-25", nil)
	first := appendEvent(t, s, p.ID, "e1", "issue.assigned")
	priv := appendEvent(t, s, other.ID, "hidden", "issue.assigned")
	row := call(t, cs, "read_events", obj{})
	if row["nextAfter"] != float64(first.Seq) || len(row["events"].([]any)) != 1 {
		t.Fatal("wrong snapshot")
	}
	skipped := appendEvent(t, s, p.ID, "e2", "chat.message")
	last := appendEvent(t, s, p.ID, "e3", "issue.assigned")
	page := call(t, cs, "read_events", obj{"after": row["nextAfter"], "types": []string{"issue.*"}, "limit": 1})
	if page["nextAfter"] != float64(skipped.Seq) || page["more"] != true || len(page["events"].([]any)) != 0 {
		t.Fatal("filtered cursor lost")
	}
	next := call(t, cs, "read_events", obj{"after": page["nextAfter"]})
	if next["nextAfter"] != float64(last.Seq) || next["events"].([]any)[0].(obj)["id"] == priv.ID {
		t.Fatal("cross-owner replay")
	}
	refused(t, cs, "read_events", obj{"after": 0, "before": 3})
	refused(t, cs, "read_events", obj{"owner": other.ID})
	params := obj{"slot": 1, "type": "issue.assigned", "source": "tracker"}
	alert := call(t, cs, "create_alert", params)
	if alert["id"] != call(t, cs, "create_alert", params)["id"] {
		t.Fatal("duplicate alert")
	}
	cs2 := connect(t, p, "events", "notify").open(t, "2025-11-25", nil)
	refused(t, cs2, "remove_alert", obj{"id": alert["id"]})
	if err := cs.Close(); err != nil {
		t.Fatal(err)
	}
	_ = cs2.Close()
	s.Restart()
	appendEvent(t, s, other.ID, "other", "issue.assigned")
	appendEvent(t, s, p.ID, "no", "chat.message")
	appendEvent(t, s, p.ID, "yes", "issue.assigned")
	s.Hub.Bus.Pass(t.Context())
	items, err := s.Hub.Notices.Notices.Store.Items(t.Context(), p.ID, 10)
	if err != nil || len(items) != 1 || !strings.Contains(string(items[0].Doc), "issue.assigned") {
		t.Fatalf("expected one persisted notification, got %d: %v", len(items), err)
	}
	cs = c.open(t, "2025-11-25", nil)
	if len(call(t, cs, "list_alerts", obj{})["alerts"].([]any)) != 1 {
		t.Fatal("lost alert")
	}
	n := obj{"clientId": "notice1", "title": "Ready", "text": "Results"}
	if call(t, cs, "notify_me", n)["created"] != true || call(t, cs, "notify_me", n)["created"] != false {
		t.Fatal("repeated notice")
	}
	call(t, cs, "remove_alert", obj{"id": alert["id"]})
	appendEvent(t, s, p.ID, "after", "issue.assigned")
	s.Hub.Bus.Pass(t.Context())
	if items, err = s.Hub.Notices.Notices.Store.Items(t.Context(), p.ID, 10); err != nil || len(items) != 2 {
		t.Fatal("removed alert fired")
	}
}

func TestRemoteMCPChats(t *testing.T) {
	s, p := setup(t)
	space, _ := p.NewSpace("Workshop")
	machine := s.NewAgent(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"r":"accepted","ch":"c","seq":1}`))
	}))
	if res := machine.Register(p.NewCode(space, "dir"), hubproto.ProfileDir, hubproto.ViaCommand); res.Code != 201 {
		t.Fatal("register machine", res.Code)
	}
	machine.Connect()
	owner := history.Owner{UserID: p.ID, MachineID: machine.MachineID}
	seed := func(channel, body string) {
		t.Helper()
		if err := history.ApplyBackfill(t.Context(), s.DB, owner, hubproto.HistoryBackfill{Ch: channel, Events: []json.RawMessage{json.RawMessage(body)}}, s.Clock.Now()); err != nil {
			t.Fatal(err)
		}
	}
	seed("convs", `{"type":"conversation_upsert","conv":{"id":"tab-a","rev":1,"title":"Report","cwd":"/work/shop","provider":"codex","lastPromptAt":5,"createdAt":1,"machineId":"local","state":{"k":"ready","since":3},"seenAt":1,"lastTurn":{"id":"turn-1","status":"done","startedAt":1,"endedAt":2,"toolCount":0,"snippet":"ready"}}}`)
	seed("conv:tab-a", `{"type":"feed_reset","turns":[{"id":"turn-1","startedAt":1,"endedAt":2,"status":"done","answerEntryId":"a1"}],"entries":[{"id":"turn-1","turnId":"turn-1","at":1,"t":"user","text":"Report please"},{"id":"a1","turnId":"turn-1","at":2,"t":"say","md":"Report ready"}],"beforeTurnId":null,"history":{"from":""}}`)
	cs := connect(t, p, "prompt").open(t, "2025-11-25", nil)
	if len(call(t, cs, "list_chats", obj{"filter": "attention"})["chats"].([]any)) != 1 {
		t.Fatal("missing chat")
	}
	if len(call(t, cs, "search", obj{"query": "Report"})["results"].([]any)) != 1 {
		t.Fatal("search")
	}
	if !strings.Contains(call(t, cs, "fetch", obj{"id": "tab-a"})["text"].(string), "Report ready") {
		t.Fatal("fetch")
	}
	refused(t, cs, "read_events", obj{})
	refused(t, cs, "start_chat", obj{"machineId": machine.MachineID, "cwd": "/outside", "text": "test", "provider": "codex", "clientId": "a"})
	if out := call(t, cs, "send_message", obj{"id": "tab-a", "text": "next", "clientId": "m1"}); out["delivery"] != "delivered" {
		t.Fatal("send")
	}
	another := s.SignIn("other@example.com")
	if err := s.Hub.Switches.Set(t.Context(), "client-api", another.Email, "*", true, "", "test"); err != nil {
		t.Fatal(err)
	}
	cs2 := connect(t, another, "prompt").open(t, "2025-11-25", nil)
	refused(t, cs2, "get_chat", obj{"id": "tab-a"})
	refused(t, cs2, "send_message", obj{"id": "tab-a", "text": "next", "clientId": "m2"})
}
