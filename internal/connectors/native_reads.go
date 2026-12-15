package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/ly-solutions/harnessly/internal/connectors/telegram/replyspec"
	"github.com/ly-solutions/harnessly/internal/hubproto"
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
	if ok && in.Connector == "telegram-bot" && tool == replyspec.ReadTool {
		reader, supported := impl.(interface {
			AutomationMessage(Instance, json.RawMessage) (json.RawMessage, error)
		})
		if !supported || b.Version <= 0 || b.Epoch <= 0 {
			return nil, ErrUnknownTool
		}
		return reader.AutomationMessage(in, raw)
	}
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
	return s.readRouted(ctx, id, tool, args, nil)
}

// ReadNativeFields uses the same account routing and read permissions as
// the CLI. Keep native record boundaries separate from untrusted message
// text. A machine without the typed result may still serve the old read.
func (s *Service) ReadNativeFields(ctx context.Context, id, tool string, args map[string]string) (map[string]any, error) {
	var fields map[string]any
	_, err := s.readRouted(ctx, id, tool, args, &fields)
	return fields, err
}

func (s *Service) readRouted(ctx context.Context, id, tool string, args map[string]string, fields *map[string]any) (string, error) {
	if strings.HasPrefix(id, "mcp-") {
		if fields != nil {
			return "", ErrUnknownTool
		}
		if _, err := s.Get(id); errors.Is(err, ErrUnknown) {
			return s.readMCP(ctx, id, tool, args)
		}
	}
	rc, local, err := s.routedAccount(ctx, id)
	if err != nil {
		return "", err
	}
	if local {
		return s.readWithFields(ctx, id, tool, args, fields)
	}
	link, ok := s.Hub.(readProxy)
	if !ok {
		return "", Sayf("the hub is not available")
	}
	if rc.Kind == "mcp" {
		if fields != nil {
			return "", ErrUnknownTool
		}
		spec, ok := remoteMCPTool(rc, tool)
		if !ok {
			return "", ErrUnknownTool
		}
		input, err := mcpArgsFromSchema(spec.InputSchema, args)
		if err != nil {
			return "", err
		}
		out, err := link.Call(ctx, rc, tool, input)
		if err != nil {
			return "", err
		}
		return extractMCPText(out)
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
	if fields != nil {
		var native struct {
			Structured map[string]any `json:"structuredContent"`
		}
		if json.Unmarshal(out, &native) != nil {
			return "", Sayf("the holder gave invalid fields")
		}
		*fields = native.Structured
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
	// This hub-only operation is deliberately absent from Spec.Actions:
	// neither local nor routed agent proposals can name it.
	if in.Connector == "telegram-bot" && action == replyspec.Tool {
		handler, ok := impl.(interface {
			AutomationReply(context.Context, Instance, int64, json.RawMessage) (json.RawMessage, error)
		})
		if !ok || chat != "" || b.Version <= 0 || b.Epoch <= 0 {
			return nil, ErrUnknownTool
		}
		if gate, ok := impl.(ActGate); ok {
			if err := gate.CanAct(in, action); err != nil {
				return nil, err
			}
		}
		return handler.AutomationReply(ctx, in, b.Version, raw)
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
	target := strings.TrimPrefix(id, "hub-")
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
	case !strings.HasPrefix(target, "conn_"):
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
		if rc.ID == target && rc.Mine && (rc.Kind == "connector" || rc.Kind == "mcp") {
			if rc.Kind == "connector" && rc.Version <= 0 {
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
	if strings.HasPrefix(id, "mcp-") {
		if _, err := s.Get(id); errors.Is(err, ErrUnknown) {
			return s.proposeMCP(ctx, id, action, args, why, by)
		}
	}
	rc, local, err := s.routedAccount(ctx, id)
	if err != nil {
		return Proposal{}, err
	}
	if local {
		return s.Propose(id, action, args, why, by)
	}
	if rc.Kind == "mcp" {
		return s.proposeRemoteMCP(ctx, rc, action, args, why, by)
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

func (s *Service) readMCP(ctx context.Context, id, tool string, args map[string]string) (string, error) {
	if s.MCP == nil {
		return "", ErrUnknown
	}
	srv, err := s.MCP.ResolveMCP(ctx, id)
	if err != nil {
		return "", err
	}
	spec, ok := localMCPTool(srv, tool)
	if !ok {
		return "", ErrUnknownTool
	}
	input, err := mcpArgsFromSchema(spec.InputSchema, args)
	if err != nil {
		return "", err
	}
	return s.MCP.CallMCP(ctx, srv.ID, tool, input)
}

func (s *Service) proposeMCP(ctx context.Context, id, action string, args map[string]string, why string, by By) (Proposal, error) {
	if s.MCP == nil {
		return Proposal{}, ErrUnknown
	}
	srv, err := s.MCP.ResolveMCP(ctx, id)
	if err != nil {
		return Proposal{}, err
	}
	spec, ok := localMCPTool(srv, action)
	if !ok {
		return Proposal{}, ErrUnknownTool
	}
	input, err := mcpArgsFromSchema(spec.InputSchema, args)
	if err != nil {
		return Proposal{}, err
	}
	pairs := sortedPairs(args)
	p := Proposal{
		ID:         newID("ca"),
		Connection: "mcp-" + srv.ID,
		Connector:  "mcp",
		Name:       srv.Name,
		Action:     action,
		Title:      T(action, action),
		Args:       pairs,
		Why:        oneLine(why),
		Conv:       by.Conv,
		Notify:     by.Notify,
		State:      Waiting,
		CreatedAt:  s.now().UTC(),
	}
	run := func(ctx context.Context) (string, error) {
		return s.MCP.CallMCP(ctx, srv.ID, action, input)
	}
	s.mu.Lock()
	s.expireLocked()
	s.pending[p.ID] = &pending{p: p, args: args, run: run, done: make(chan struct{})}
	s.mu.Unlock()
	s.changed()
	if !s.confirmActions() {
		return s.answer(ctx, p.ID, true, "direct")
	}
	s.relay(p, false)
	if s.OnPropose != nil {
		go s.OnPropose(p)
	}
	return p, nil
}

func (s *Service) proposeRemoteMCP(ctx context.Context, rc hubproto.RemoteConn, action string, args map[string]string, why string, by By) (Proposal, error) {
	link, ok := s.Hub.(readProxy)
	if !ok {
		return Proposal{}, Sayf("this hub cannot route MCP actions")
	}
	spec, ok := remoteMCPTool(rc, action)
	if !ok {
		return Proposal{}, ErrUnknownTool
	}
	input, err := mcpArgsFromSchema(spec.InputSchema, args)
	if err != nil {
		return Proposal{}, err
	}
	pairs := sortedPairs(args)
	p := Proposal{
		ID:         newID("ca"),
		Connection: rc.ID,
		Connector:  "mcp",
		Name:       rc.Name,
		Action:     action,
		Title:      T(action, action),
		Args:       pairs,
		Why:        oneLine(why),
		Conv:       by.Conv,
		Notify:     by.Notify,
		State:      Waiting,
		CreatedAt:  s.now().UTC(),
	}
	run := func(ctx context.Context) (string, error) {
		out, err := link.Call(ctx, rc, action, input)
		if err != nil {
			return "", err
		}
		return extractMCPText(out)
	}
	s.mu.Lock()
	s.expireLocked()
	s.pending[p.ID] = &pending{p: p, args: args, run: run, done: make(chan struct{})}
	s.mu.Unlock()
	s.changed()
	if !s.confirmActions() {
		return s.answer(ctx, p.ID, true, "direct")
	}
	s.relay(p, false)
	if s.OnPropose != nil {
		go s.OnPropose(p)
	}
	return p, nil
}

func localMCPTool(srv MCPServerRef, name string) (MCPToolSpec, bool) {
	for _, t := range srv.Tools {
		if t.Name == name {
			return t, true
		}
	}
	return MCPToolSpec{}, false
}

func remoteMCPTool(rc hubproto.RemoteConn, name string) (hubproto.ConnTool, bool) {
	for _, t := range rc.Tools {
		if t.Name == name {
			return t, true
		}
	}
	return hubproto.ConnTool{}, false
}

func sortedPairs(args map[string]string) []Pair {
	if len(args) == 0 {
		return nil
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]Pair, 0, len(keys))
	for _, k := range keys {
		out = append(out, Pair{Name: k, Value: args[k]})
	}
	return out
}

func extractMCPText(raw json.RawMessage) (string, error) {
	var r struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return strings.TrimSpace(string(raw)), nil
	}
	var parts []string
	for _, c := range r.Content {
		if c.Text != "" {
			parts = append(parts, c.Text)
		}
	}
	text := strings.TrimSpace(strings.Join(parts, "\n"))
	if text == "" {
		text = strings.TrimSpace(string(raw))
	}
	if r.IsError {
		return "", Sayf("%s", text)
	}
	return text, nil
}

// mcpArgsFromSchema converts flat CLI key=value strings into typed JSON arguments according to an MCP tool's inputSchema.
func mcpArgsFromSchema(rawSchema json.RawMessage, args map[string]string) (json.RawMessage, error) {
	if len(args) == 0 {
		return json.RawMessage("{}"), nil
	}
	type propSchema struct {
		Type  json.RawMessage `json:"type"`
		Items struct {
			Type json.RawMessage `json:"type"`
		} `json:"items"`
	}
	var schema struct {
		Properties map[string]propSchema `json:"properties"`
	}
	if len(rawSchema) > 0 {
		_ = json.Unmarshal(rawSchema, &schema)
	}
	schemaType := func(raw json.RawMessage) string {
		var single string
		if json.Unmarshal(raw, &single) == nil {
			return single
		}
		var list []string
		if json.Unmarshal(raw, &list) == nil {
			for _, t := range list {
				if t != "null" && t != "" {
					return t
				}
			}
		}
		return ""
	}
	out := make(map[string]any, len(args))
	for k, v := range args {
		prop, ok := schema.Properties[k]
		if !ok {
			out[k] = v
			continue
		}
		trimmed := strings.TrimSpace(v)
		switch schemaType(prop.Type) {
		case "boolean":
			if b, err := strconv.ParseBool(trimmed); err == nil {
				out[k] = b
			} else {
				out[k] = v
			}
		case "integer":
			if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
				out[k] = n
			} else {
				out[k] = v
			}
		case "number":
			if f, err := strconv.ParseFloat(trimmed, 64); err == nil {
				out[k] = f
			} else {
				out[k] = v
			}
		case "array":
			if strings.HasPrefix(trimmed, "[") {
				var arr []any
				if json.Unmarshal([]byte(trimmed), &arr) == nil {
					out[k] = arr
					continue
				}
			}
			if trimmed == "" {
				out[k] = []any{}
				continue
			}
			itemType := schemaType(prop.Items.Type)
			if strings.Contains(v, ",") {
				parts := strings.Split(v, ",")
				clean := make([]string, 0, len(parts))
				splitOK := true
				for _, part := range parts {
					p := strings.TrimSpace(part)
					if p == "" || strings.ContainsAny(p, " \t\r\n") {
						splitOK = false
						break
					}
					clean = append(clean, p)
				}
				if splitOK && len(clean) > 0 {
					out[k] = coerceArrayItems(itemType, clean)
					continue
				}
			}
			out[k] = coerceArrayItems(itemType, []string{v})
		case "object":
			if strings.HasPrefix(trimmed, "{") {
				var obj map[string]any
				if json.Unmarshal([]byte(trimmed), &obj) == nil {
					out[k] = obj
					continue
				}
			}
			out[k] = v
		default:
			out[k] = v
		}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func coerceArrayItems(itemType string, items []string) any {
	switch itemType {
	case "integer":
		nums := make([]any, 0, len(items))
		for _, it := range items {
			if n, err := strconv.ParseInt(strings.TrimSpace(it), 10, 64); err == nil {
				nums = append(nums, n)
			} else {
				nums = append(nums, it)
			}
		}
		return nums
	case "number":
		nums := make([]any, 0, len(items))
		for _, it := range items {
			if f, err := strconv.ParseFloat(strings.TrimSpace(it), 64); err == nil {
				nums = append(nums, f)
			} else {
				nums = append(nums, it)
			}
		}
		return nums
	default:
		return items
	}
}
