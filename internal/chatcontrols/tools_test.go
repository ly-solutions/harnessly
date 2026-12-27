package chatcontrols

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/mcpserver"
	"github.com/ly-solutions/harnessly/internal/wire"
)

type fake struct {
	c        wire.Conversation
	agents   []wire.MachineAgent
	writes   []wire.Command
	account  string
	provider wire.Provider
}

func (f *fake) Record(id string) (wire.Conversation, bool) { return f.c, id == f.c.ID }
func (f *fake) ConvOfSession(s string) string {
	if s == f.c.Session {
		return "tab-local"
	}
	return ""
}
func (f *fake) Do(_ context.Context, _ string, cmd wire.Command) wire.CmdResult {
	f.writes = append(f.writes, cmd)
	switch c := cmd.(type) {
	case wire.ConversationRenameCmd:
		f.c.Title, f.c.TitleSource = c.Title, wire.TitleFromUser
	case wire.ConversationPinCmd:
		f.c.Pinned = c.Pinned
	default:
		return wire.Refused(wire.RefuseBadRequest)
	}
	return wire.Accepted(wire.ChannelConvs, 1)
}
func fixture() (Tools, *fake) {
	e := wire.EffortHigh
	m := wire.AgentModel{ID: "first", Label: "private label", Hint: "private hint", Fast: true, Efforts: []wire.Effort{e}, DefaultEffort: &e}
	f := &fake{c: wire.Conversation{ID: "tab-local", MachineID: "local", Session: "private session", Person: "owner@example.com", Cwd: "private path", Provider: wire.ProviderCodex, Model: &wire.Model{ID: m.ID}, RunsIn: wire.PermissionAsk, Title: "before", LastPromptAt: 21},
		agents: []wire.MachineAgent{
			{Provider: wire.ProviderCodex, CanSwitchModel: true, Status: wire.InstallReady, Models: []wire.AgentModel{m, {ID: "invalid model"}}, DefaultPermission: wire.PermissionAsk, ModelCatalog: &wire.ModelCatalog{Source: "models-cache", Warnings: []string{"private warning"}}},
			{Provider: wire.ProviderClaude, CanSwitchModel: true, Status: wire.InstallLoginRequired, DefaultPermission: wire.PermissionAsk, Models: []wire.AgentModel{m}, Profiles: []wire.ProfileOffer{
				{ID: "other", Label: "private label", Configured: true, Models: []wire.AgentModel{{ID: "vendor/Chat-A", Efforts: []wire.Effort{wire.EffortMax}}}},
				{ID: "inactive", Models: []wire.AgentModel{m}},
			}},
		}}
	return Tools{Runtime: f, Caller: f.c.ID, MachineID: "local", Owner: "OWNER@example.com", Allowed: func(wire.Conversation) bool { return true },
		Agents: func(context.Context) ([]wire.MachineAgent, error) { return f.agents, nil },
		Switch: func(_ context.Context, _ wire.Conversation, p wire.Provider, profile string, cmd wire.ModelCmd) wire.CmdResult {
			f.writes = append(f.writes, cmd)
			f.account, f.provider = profile, p
			f.c.PendingModel = &wire.PendingModel{ID: cmd.Model, Effort: cmd.Effort}
			return wire.Accepted(wire.ChannelConvs, 2)
		}}, f
}

func call(t *testing.T, tools Tools, name string, fail bool, args ...any) string {
	t.Helper()
	r := tools.Call(t.Context(), name, jsvalue.NewObject(args...))
	text := r.Array("content")[0].(*jsvalue.Object).String("text")
	if r.Has("isError") != fail {
		t.Fatalf("%s: %s", name, text)
	}
	if strings.Contains(text, "private") || strings.Contains(text, "@example.com") {
		t.Fatalf("private metadata in %s", name)
	}
	return text
}

func TestCurrentChatPendingAccount(t *testing.T) {
	for _, tt := range []struct {
		data    string
		p       wire.Provider
		profile string
	}{
		{`{}`, wire.ProviderCodex, "previous"},
		{`{"provider":"claude"}`, wire.ProviderClaude, ""},
		{`{"provider":"codex","profile":"other"}`, wire.ProviderCodex, "other"},
		{`{"profile":"other"}`, wire.ProviderCodex, "other"},
	} {
		var request wire.PendingModel
		if err := json.Unmarshal([]byte(tt.data), &request); err != nil {
			t.Fatal(err)
		}
		p, profile := pendingAccount(&request, wire.ProviderCodex, "previous")
		if p != tt.p || profile != tt.profile {
			t.Fatalf("pending account %s: %s %s", tt.data, p, profile)
		}
	}
}

func TestCurrentChatScope(t *testing.T) {
	for _, alter := range []func(*Tools, *fake){
		func(x *Tools, f *fake) { x.Caller = "tab-other" },
		func(x *Tools, f *fake) { x.Caller = "" },
		func(x *Tools, f *fake) { f.c.Session = "" },
		func(x *Tools, f *fake) { f.c.Person = "different@example.com" },
		func(x *Tools, f *fake) { x.Owner = "" },
		func(x *Tools, f *fake) { f.c.MachineID = "remote" },
		func(x *Tools, f *fake) { f.c.Apps = []string{"wall"} },
		func(x *Tools, f *fake) { x.Allowed = func(wire.Conversation) bool { return false } },
	} {
		x, f := fixture()
		alter(&x, f)
		call(t, x, Settings, true)
		call(t, x, Catalog, true)
		call(t, x, Change, true, "user_requested", true, "title", "other")
		if len(f.writes) != 0 {
			t.Fatal("out of scope write")
		}
	}
}

func TestCurrentChatToolsRPC(t *testing.T) {
	x, f := fixture()
	s := mcpserver.Server{Name: "fixture", Sets: []mcpserver.Toolset{x}}
	req, _ := jsvalue.Parse([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	_, body := s.Handle(t.Context(), req)
	for _, n := range []string{Settings, Catalog, Change, Pin} {
		if !strings.Contains(string(body), n) {
			t.Fatal(n)
		}
	}
	req, _ = jsvalue.Parse([]byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"request_chat_change","arguments":{"user_requested":true,"title":"  New chat  "}}}`))
	_, body = s.Handle(t.Context(), req)
	if !strings.Contains(string(body), "applied") || len(f.writes) != 1 {
		t.Fatalf("rename: %s", body)
	}
	m := f.writes[0].(wire.ConversationRenameCmd)
	if m.ID != f.c.ID || m.Title != "New chat" || m.OpID == "" {
		t.Fatal(m)
	}
	if !strings.Contains(call(t, x, Settings, false), `"title_source":"user"`) {
		t.Fatal("source")
	}
}

func TestCurrentChatCatalogAndRouting(t *testing.T) {
	x, f := fixture()
	text := call(t, x, Catalog, false)
	for _, part := range []string{"models-cache", "other", "vendor/Chat-A", "max", "login-required", "not-configured"} {
		if !strings.Contains(text, part) {
			t.Fatal(part)
		}
	}
	if strings.Contains(text, "invalid model") {
		t.Fatal("unsafe model")
	}
	if strings.Contains(call(t, x, Catalog, false, "provider", "codex"), "vendor/Chat-A") {
		t.Fatal("wrong provider")
	}
	params := []any{"user_requested", true, "provider", "claude", "profile", "other", "agent_model", "vendor/Chat-A", "effort", "max"}
	if out := call(t, x, Change, false, params...); !strings.Contains(out, "queued") {
		t.Fatal(out)
	}
	m := f.writes[0].(wire.ModelCmd)
	if m.ID != f.c.ID || m.Model != "vendor/Chat-A" || m.Permission != nil || m.Fast != nil || m.Ultracode != nil || m.Effort == nil || *m.Effort != wire.EffortMax || f.account != "other" || f.provider != wire.ProviderClaude {
		t.Fatal(m)
	}
	var snapshot map[string]any
	if err := json.Unmarshal([]byte(call(t, x, Settings, false)), &snapshot); err != nil || snapshot["agent_model"] != "first" || snapshot["pending"] == nil {
		t.Fatal(snapshot)
	}
	call(t, x, Change, true, params...)
	if len(f.writes) != 1 {
		t.Fatal("replaced existing pending change")
	}
	f.c.PendingModel = nil
	call(t, x, Change, false, params...)
	if f.writes[1].OpKey() != m.OpID {
		t.Fatal("unstable retry")
	}
	f.c.PendingModel = nil
	f.c.LastPromptAt++
	call(t, x, Change, false, params...)
	if f.writes[2].OpKey() == m.OpID {
		t.Fatal("retry leaked across user turns")
	}
}

func TestCurrentChatRefusals(t *testing.T) {
	x, f := fixture()
	call(t, x, Settings, true, "id", "tab-local")
	call(t, x, Catalog, true, "provider", "unknown")
	call(t, x, Change, true, "title", "not requested")
	for _, params := range [][]any{
		{"title", "  "}, {"title", "first\nsecond"}, {"title", "x", "effort", "high"},
		{"title", "x", "id", "tab-local"}, {"title", "x", "opId", "forge"},
		{"model", "first"}, {"agent_model", "not-in-catalog"}, {"agent_model", "invalid model"},
		{"effort", "ultracode"}, {"effort", "ultra"}, {"effort", nil}, {"permission", "bypass"},
		{"fast", "true"}, {"ultracode", true}, {"provider", "claude", "agent_model", "first"},
		{"provider", "claude", "profile", "", "agent_model", "first"},
		{"provider", "claude", "profile", "inactive", "agent_model", "first"},
		{"profile", "other", "agent_model", "vendor/Chat-A"}, {"profile", "other"},
		{"provider", "claude", "profile", "other", "agent_model", "vendor/Chat-A", "fast", true},
	} {
		call(t, x, Change, true, append([]any{"user_requested", true}, params...)...)
	}
	f.agents[0].DefaultPermission = wire.PermissionBypass
	call(t, x, Change, true, "user_requested", true, "effort", "high")
	f.agents[0].DefaultPermission = wire.PermissionAsk
	x.Agents = func(context.Context) ([]wire.MachineAgent, error) { f.c.Session = ""; return f.agents, nil }
	call(t, x, Change, true, "user_requested", true, "effort", "high")
	f.c.Session = "private session"
	x.Agents = func(context.Context) ([]wire.MachineAgent, error) { return nil, errors.New("private upstream error") }
	call(t, x, Catalog, true)
	if len(f.writes) != 0 {
		t.Fatal(f.writes)
	}
}

func TestCurrentChatModesAndFailures(t *testing.T) {
	x, f := fixture()
	call(t, x, Change, false, "user_requested", true, "effort", "high")
	m := f.writes[0].(wire.ModelCmd)
	if m.Model != "first" || m.Effort == nil || *m.Effort != wire.EffortHigh || m.Fast != nil || m.Permission != nil {
		t.Fatal(m)
	}
	f.c.PendingModel = nil
	call(t, x, Change, false, "user_requested", true, "fast", true)
	if m := f.writes[1].(wire.ModelCmd); m.Fast == nil || !*m.Fast {
		t.Fatal(m)
	}
	f.c.PendingModel = nil
	x.Switch = func(context.Context, wire.Conversation, wire.Provider, string, wire.ModelCmd) wire.CmdResult {
		return wire.Refused(wire.RefuseConflict)
	}
	call(t, x, Change, true, "user_requested", true, "fast", false)
	x.Switch = nil
	call(t, x, Change, true, "user_requested", true, "fast", false)
}

func TestCurrentChatPinIsScopedAndVerified(t *testing.T) {
	x, f := fixture()
	call(t, x, Pin, true, "pinned", true)
	call(t, x, Pin, true, "user_requested", true, "pinned", "false")
	call(t, x, Pin, true, "user_requested", true, "pinned", true, "id", "tab-other")
	if len(f.writes) != 0 {
		t.Fatal("unscoped pin")
	}
	for _, p := range []bool{true, true, false} {
		if !strings.Contains(call(t, x, Pin, false, "user_requested", true, "pinned", p), "applied") || f.c.Pinned != p {
			t.Fatal(p)
		}
	}
	if len(f.writes) != 2 || f.writes[0].(wire.ConversationPinCmd).ID != f.c.ID || !strings.Contains(call(t, x, Settings, false), `"pinned":false`) {
		t.Fatal(f.writes)
	}
}
