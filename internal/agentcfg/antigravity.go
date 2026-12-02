package agentcfg

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// Antigravity keeps its settings in ~/.gemini/antigravity-cli/settings.json and its OAuth sign-in in
// ~/.gemini/antigravity-cli/antigravity-oauth-token.

var antigravityKey = map[wire.AgentOptionKey][]string{
	wire.OptModel:          {"model"},
	wire.OptEffort:         {"effort"},
	wire.OptPermissionMode: {"toolPermission"},
}

func (s *Store) readAntigravity() (wire.AgentSettings, error) {
	path, err := s.file(wire.ProviderAntigravity)
	if err != nil {
		return wire.AgentSettings{}, err
	}
	raw, err := readFile(path)
	if err != nil {
		return wire.AgentSettings{}, err
	}
	o, err := jsonObject(raw)
	if err != nil {
		return wire.AgentSettings{}, err
	}
	values := make(map[wire.AgentOptionKey]any, len(antigravityKey))
	for key, kp := range antigravityKey {
		if v, ok := dig(o, kp...); ok {
			values[key] = v
		}
	}
	return wire.AgentSettings{
		Provider: wire.ProviderAntigravity,
		Path:     s.display(path),
		Rev:      revOf(raw),
		Account:  s.antigravityAccount(),
		Options:  options(wire.ProviderAntigravity, values),
		Mcp:      s.antigravityMcp(o),
	}, nil
}

func (s *Store) patchAntigravity(rev string, patch wire.AgentSettingsPatch) (wire.AgentSettings, error) {
	path, err := s.file(wire.ProviderAntigravity)
	if err != nil {
		return wire.AgentSettings{}, err
	}
	raw, err := readFile(path)
	if err != nil {
		return wire.AgentSettings{}, err
	}
	if revOf(raw) != rev {
		return wire.AgentSettings{}, wire.ErrAgentSettingsConflict
	}
	o, err := jsonObject(raw)
	if err != nil {
		return wire.AgentSettings{}, err
	}
	for _, opt := range patch.Options {
		kp, ok := antigravityKey[opt.Key]
		if !ok {
			continue
		}
		if opt.Value == nil {
			drop(o, kp...)
		} else {
			put(o, opt.Value, kp...)
		}
	}
	if err := writeFile(path, append(jsvalue.Stringify(o, "  "), '\n')); err != nil {
		return wire.AgentSettings{}, err
	}
	return s.readAntigravity()
}

func (s *Store) antigravityAccount() wire.AgentAccount {
	tokenPath := filepath.Join(s.cfg.AntigravityDir, "antigravity-oauth-token")
	if b, err := os.ReadFile(tokenPath); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		m := wire.AccountSubscription
		return wire.AgentAccount{SignedIn: true, Method: &m}
	}
	return wire.AgentAccount{}
}

func (s *Store) antigravityMcp(o *jsvalue.Object) []wire.AgentMcp {
	servers := map[string]wire.AgentMcp{}
	collect := func(m *jsvalue.Object) {
		if m == nil {
			return
		}
		for _, name := range m.Keys() {
			srv := m.Object(name)
			if srv == nil {
				continue
			}
			kind := wire.McpStdio
			target := srv.String("command")
			if target == "" {
				if u := srv.String("url"); u != "" {
					kind = wire.McpHTTP
					target = u
				} else if u := srv.String("serverUrl"); u != "" {
					kind = wire.McpHTTP
					target = u
				}
			}
			if target == "" {
				continue
			}
			v, _ := srv.Get("disabled")
			disabled, _ := v.(bool)
			servers[name] = wire.AgentMcp{Name: name, Kind: kind, Target: target, Enabled: !disabled}
		}
	}
	if s.cfg.Home != "" {
		if raw, err := readFile(filepath.Join(s.cfg.Home, ".gemini", "config", "mcp.json")); err == nil && len(raw) > 0 {
			if cfg, err := jsonObject(raw); err == nil {
				collect(cfg.Object("mcpServers"))
			}
		}
	}
	collect(o.Object("mcpServers"))
	names := make([]string, 0, len(servers))
	for n := range servers {
		names = append(names, n)
	}
	slices.Sort(names)
	out := make([]wire.AgentMcp, 0, len(names))
	for _, n := range names {
		out = append(out, servers[n])
	}
	return out
}
