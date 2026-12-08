package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"strings"
)

// NativeReadTools publishes the connector's declared reads, never its outward actions.
func NativeReadTools(b hubproto.Binding) []hubproto.ConnTool {
	if b.Kind != "connector" || b.Config[hubproto.ConfigOriginID] == "" {
		return nil
	}
	c, ok := Lookup(b.Config["connector"])
	if !ok {
		return nil
	}
	if _, ok := c.(Reader); !ok {
		return nil
	}
	var out []hubproto.ConnTool
	for _, tool := range c.Spec().Tools {
		props := map[string]any{}
		var required []string
		for _, a := range tool.Args {
			props[a.Name] = map[string]string{"type": "string", "description": a.Summary}
			if a.Required {
				required = append(required, a.Name)
			}
		}
		schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
		if len(required) > 0 {
			schema["required"] = required
		}
		raw, _ := json.Marshal(schema)
		out = append(out, hubproto.ConnTool{Name: tool.Name, Description: tool.Summary, InputSchema: raw, Annotations: json.RawMessage(`{"readOnlyHint":true}`)})
	}
	return out
}

// NativeRead uses only the instance materialized by this holder's active binding. A caller
// cannot supply a path, account, credential or connector definition in place of that binding.
func (m *Managed) NativeRead(ctx context.Context, b hubproto.Binding, tool string, raw json.RawMessage) (json.RawMessage, error) {
	in, impl, ok := m.nativeInstance(b)
	if !ok || !hasTool(impl.Spec(), tool) {
		return nil, ErrUnknownTool
	}
	r, ok := impl.(Reader)
	if !ok {
		return nil, ErrUnknownTool
	}
	args := map[string]string{}
	if len(raw) > 0 && json.Unmarshal(raw, &args) != nil {
		return nil, ErrBadArgs
	}
	res, err := r.Read(ctx, in, tool, args)
	if err != nil {
		return nil, err
	}
	text := res.agentText(Conn{Name: b.Name, Connector: in.Connector})
	out := map[string]any{"content": []map[string]string{{"type": "text", "text": text}}}
	if len(res.Structured) != 0 {
		out["structuredContent"] = res.Structured
	}
	return json.Marshal(out)
}

// WithRemoteReads adds the owner's remote source connections to CLI discovery without
// copying their config or keys. Use the exact hub ID for dispatch, never a service name.
func (s *Service) WithRemoteReads(ctx context.Context, local []Conn) []Conn {
	cat, _ := s.hubCatalog(ctx)
	seen := map[string]bool{}
	for _, c := range local {
		seen[c.HubID] = true
	}
	for _, rc := range cat {
		if seen[rc.ID] || !rc.Mine || rc.Kind != "connector" || rc.Connector == "" {
			continue
		}
		impl, ok := Lookup(rc.Connector)
		if !ok {
			continue
		}
		routing := "portable"
		if rc.Class == hubproto.ClassExclusive || rc.OriginOnly {
			routing = "exclusive"
		}
		local = append(local, Conn{RemoteOnly: true, ID: rc.ID, HubID: rc.ID, Connector: rc.Connector, Kind: impl.Spec().Kind, Name: rc.Name, Hub: &HubView{SourceRouting: routing, Auth: rc.Auth, Epoch: rc.Epoch, LastOK: rc.LastOK, Connection: rc.ID, Managed: true, Machine: rc.Machine, MachineName: rc.MachineName, Here: rc.Held, Online: rc.Online, Waiting: rc.Waiting}})
	}
	return local
}

type readProxy interface {
	Call(context.Context, hubproto.RemoteConn, string, json.RawMessage) (json.RawMessage, error)
}

func (s *Service) ReadRouted(ctx context.Context, id, tool string, args map[string]string) (string, error) {
	rc, local, err := s.routedAccount(ctx, id)
	if err != nil {
		return "", err
	}
	if local {
		return s.Read(ctx, id, tool, args)
	}
	link, ok := s.Hub.(readProxy)
	if !ok {
		return "", Sayf("the hub is not available")
	}
	impl, ok := Lookup(rc.Connector)
	if !ok || !hasTool(impl.Spec(), tool) {
		return "", ErrUnknownTool
	}
	input, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	out, err := link.Call(ctx, rc, tool, input)
	if err != nil {
		return "", err
	}
	var answer struct{ Content []struct{ Type, Text string } }
	if json.Unmarshal(out, &answer) != nil || len(answer.Content) != 1 || answer.Content[0].Type != "text" {
		return "", Sayf("the holder gave an invalid read result")
	}
	return answer.Content[0].Text, nil
}

func (m *Managed) nativeInstance(b hubproto.Binding) (Instance, Connector, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.conns[b.Connection]
	if c == nil || b.Config[hubproto.ConfigOriginID] == "" || b.Kind != "connector" || c.b.Kind != b.Kind || c.b.Epoch != b.Epoch || c.b.Version != b.Version || len(c.srcs) != 1 {
		return Instance{}, nil, false
	}
	for _, src := range c.srcs {
		in := src.in
		// Install the durable writer while holding the same epoch/version check as the instance.
		in.Store = m.memoWriter(c.ctx, src)
		impl, ok := Lookup(in.Connector)
		return in, impl, ok && in.Connector == b.Config["connector"]
	}
	return Instance{}, nil, false
}

// NativeAct is not exposed as a tool. Only the authenticated, version-pinned action op runs it.
func (m *Managed) NativeAct(ctx context.Context, b hubproto.Binding, chat, action string, raw json.RawMessage) (json.RawMessage, error) {
	in, impl, ok := m.nativeInstance(b)
	if !ok {
		return nil, ErrUnknown
	}
	a, ok := actionOf(impl.Spec(), action)
	if !ok {
		return nil, ErrUnknownTool
	}
	actor, ok := impl.(Actor)
	if !ok {
		return nil, ErrUnknownTool
	}
	var args map[string]string
	if json.Unmarshal(raw, &args) != nil {
		return nil, ErrBadArgs
	}
	kept, _, err := actionArguments(a, args)
	if err != nil {
		return nil, err
	}
	if gate, ok := impl.(ActGate); ok {
		if err := gate.CanAct(in, action); err != nil {
			return nil, err
		}
	}
	in.Conv = chat
	res, err := actor.Act(ctx, in, action, kept)
	if err != nil {
		return nil, err
	}
	return json.Marshal(res.Text)
}

func (s *Service) routedAccount(ctx context.Context, id string) (hubproto.RemoteConn, bool, error) {
	var none hubproto.RemoteConn
	target := id
	local, err := s.Get(id)
	switch {
	case err == nil:
		if local.HubPending {
			return none, false, Sayf("the connection is waiting for hub storage")
		}
		if local.HubID == "" {
			return none, true, nil
		}
		target = local.HubID
	case !errors.Is(err, ErrUnknown):
		return none, false, err
	case !strings.HasPrefix(id, "conn_"):
		return none, false, ErrUnknown
	}
	if s.Hub == nil {
		return none, false, Sayf("the hub is unavailable")
	}
	cat, err := s.Hub.Catalog(ctx)
	if err != nil {
		return none, false, err
	}
	for _, rc := range cat {
		if rc.ID == target && rc.Mine && rc.Kind == "connector" {
			if rc.Version <= 0 {
				return none, false, Sayf("the hub did not supply the connection revision")
			}
			return rc, false, nil
		}
	}
	return none, false, ErrUnknown
}

type actionProxy interface {
	ApprovedAction(context.Context, hubproto.RemoteConn, string, string, string, map[string]string) (string, error)
}

// ProposeRouted keeps the exact arguments, chosen account revision and confirmation on the
// calling chat's machine. No agent-facing tool can enter the approved-action protocol.
func (s *Service) ProposeRouted(ctx context.Context, id, action string, args map[string]string, why string, by By) (Proposal, error) {
	rc, local, err := s.routedAccount(ctx, id)
	if err != nil {
		return Proposal{}, err
	}
	if local {
		return s.Propose(id, action, args, why, by)
	}
	impl, ok := Lookup(rc.Connector)
	if !ok {
		return Proposal{}, ErrUnknown
	}
	a, ok := actionOf(impl.Spec(), action)
	if !ok {
		return Proposal{}, ErrUnknownTool
	}
	proxy, ok := s.Hub.(actionProxy)
	if !ok {
		return Proposal{}, Sayf("this hub cannot route actions")
	}
	kept, pairs, err := actionArguments(a, args)
	if err != nil {
		return Proposal{}, err
	}
	p := Proposal{ID: newID("ca"), Connection: rc.ID, Connector: rc.Connector, Name: rc.Name, Action: action, Title: a.Title, Args: pairs, Why: oneLine(why), Conv: by.Conv, Notify: by.Notify, Recipients: recipientKeys(a, kept), State: Waiting, CreatedAt: s.now().UTC()}
	run := func(ctx context.Context) (string, error) {
		return proxy.ApprovedAction(ctx, rc, p.ID, p.Conv, action, kept)
	}
	s.mu.Lock()
	s.expireLocked()
	s.pending[p.ID] = &pending{p: p, args: kept, run: run, done: make(chan struct{})}
	s.mu.Unlock()
	s.changed()
	if a.Direct || !s.confirmActions() {
		return s.answer(ctx, p.ID, true, "direct")
	}
	if s.allTrusted(rc.ID, p.Recipients) {
		return s.answer(ctx, p.ID, true, "trusted")
	}
	s.relay(p, false)
	if s.OnPropose != nil {
		go s.OnPropose(p)
	}
	return p, nil
}
