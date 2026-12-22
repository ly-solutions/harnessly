package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http/httpproxy"

	"github.com/ly-solutions/harnessly/internal/agentnet"
	"github.com/ly-solutions/harnessly/internal/agentproblem"
	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/cliversion"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/preflight"
	"github.com/ly-solutions/harnessly/internal/providers"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// What may keep an installed agent from working, as the machine sees it without starting one:
//
//	agent_login_<cli>    nobody is signed in: no agent of the machine can answer. One signed-out agent beside a
//	                     signed-in one is the person's choice, not a fault: the check says so and stays in order.
//	agent_cli_old_<cli>  the CLI is older than the oldest version the screen reading was checked against.
//	agent_cli_new_<cli>  the CLI is newer than the newest one: always in order, the page only mentions it.
//	agent_network_<cli>, agent_proxy_<cli>, agent_blocked_<cli>
//	                     the model's API does not answer from here: no way to it, the proxy refuses, or a page of
//	                     somebody else's answers instead. One of them at most.
//
// None of them may call a working agent broken. The network is looked at the way the agent goes (the login shell's
// environment, its env files, its settings), only for an agent that goes to its vendor's own address, and never for one
// that has just answered.

// loginCommands sign an agent in from the machine's terminal (the page has the same: features/composer/agents.ts).
var loginCommands = map[string]string{"claude": "claude auth login", "codex": "codex login", "antigravity": "agy acp --login"}

// agentAnsweredLately is how long a finished turn proves that the way to the model is open.
const agentAnsweredLately = 15 * time.Minute

// agentNetTime bounds the look at the network: the page waits for the checks.
const agentNetTime = 9 * time.Second

// agentNetFor is how long one look serves the pages that open meanwhile.
const agentNetFor = 20 * time.Second

func agentNetworkCheckOn() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("RUNTIME_AGENT_NETWORK_CHECK"))) {
	case "off", "0", "false":
		return false
	}
	return true
}

type installedAgent struct {
	cli, name string
	signedIn  bool
	version   string
}

func installedAgents(r preflight.Result, antigravity bool) []installedAgent {
	version := func(v *string) string {
		if v == nil {
			return ""
		}
		return *v
	}
	var out []installedAgent
	if r.Claude.Installed {
		out = append(out, installedAgent{"claude", "Claude Code", r.Claude.LoggedIn, version(r.Claude.Version)})
	}
	if r.Codex.Installed {
		out = append(out, installedAgent{"codex", "Codex", r.Codex.LoggedIn, version(r.Codex.Version)})
	}
	if antigravity && r.Antigravity.Installed {
		// A probe that could not tell counts as signed in, like the other two's.
		out = append(out, installedAgent{"antigravity", "Antigravity", r.Antigravity.LoggedIn || r.Antigravity.Uncertain,
			version(r.Antigravity.Version)})
	}
	return out
}

// loginChecks: with every installed agent signed out and no connection of the person's own, no chat gets an answer.
func (p machineProbe) loginChecks(list []installedAgent) []machineCheck {
	usable := p.Connected != nil && p.Connected()
	for _, a := range list {
		usable = usable || a.signedIn
	}
	var out []machineCheck
	for _, a := range list {
		c := machineCheck{ID: "agent_login_" + a.cli, OK: a.signedIn || usable, Title: a.name}
		if !c.OK {
			c.FixCommand = loginCommands[a.cli]
		}
		out = append(out, c)
	}
	return out
}

// versionChecks: a version outside the checked ones. An older one is put right by an update; a newer one works in the
// typist's cautious mode and is no fault of the machine.
func versionChecks(list []installedAgent) []machineCheck {
	var out []machineCheck
	for _, a := range list {
		from, to, side := cliversion.Outside(a.cli, a.version)
		switch side {
		case cliversion.Older:
			out = append(out, machineCheck{ID: "agent_cli_old_" + a.cli, Title: a.name, Detail: a.version + " < " + from, Fixable: true})
		case cliversion.Newer:
			out = append(out, machineCheck{ID: "agent_cli_new_" + a.cli, OK: true, Title: a.name, Detail: a.version + " > " + to})
		}
	}
	return out
}

// agentWay is how an agent reaches its model: through which proxy, and whether to its vendor's address at all.
type agentWay struct {
	proxy, noProxy string
	// plain is HTTP_PROXY, which Claude Code uses for https too when there is no proxy for it.
	plain string
	// own: it goes somewhere else (a gateway, a cloud), which this check knows nothing about.
	own bool
	// ca: it trusts certificates of its own, which this process does not.
	ca bool
}

const wayScript = `printf '%s\n' "https=${HTTPS_PROXY:-${https_proxy:-}}" "http=${HTTP_PROXY:-${http_proxy:-}}" "all=${ALL_PROXY:-${all_proxy:-}}" "no=${NO_PROXY:-${no_proxy:-}}" \
"claude=${ANTHROPIC_BASE_URL:-}${CLAUDE_CODE_USE_BEDROCK:-}${CLAUDE_CODE_USE_VERTEX:-}${CLAUDE_CODE_USE_FOUNDRY:-}" "codex=${OPENAI_BASE_URL:-}" \
"ca=${NODE_EXTRA_CA_CERTS:-}${SSL_CERT_FILE:-}${CODEX_CA_CERTIFICATE:-}"`

// wayOf reads the way of an agent from the environment a chat starts it in and from its own settings.
func (p machineProbe) wayOf(ctx context.Context, cli string) (agentWay, error) {
	res, err := p.RunLogin(ctx, agents.EnvSourcePrefix(p.EnvDir, cli)+wayScript)
	if err != nil {
		return agentWay{}, err
	}
	if res.Exit != 0 {
		return agentWay{}, fmt.Errorf("the environment was not read (exit %d)", res.Exit)
	}
	var w agentWay
	all := ""
	for _, line := range strings.Split(res.Stdout, "\n") {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch name {
		case "https":
			w.proxy = value
		case "http":
			w.plain = value
		case "all":
			all = value
		case "no":
			w.noProxy = value
		case "ca":
			w.ca = value != ""
		case cli:
			w.own = value != ""
		}
	}
	switch cli {
	case "claude":
		p.claudeWay(&w)
		if w.proxy == "" {
			w.proxy = w.plain
		}
	case "codex":
		if w.proxy == "" {
			w.proxy = all
		}
		raw, _ := p.ReadFile(filepath.Join(providers.CodexHome(p.Home), "config.toml"))
		w.own = w.own || strings.Contains(string(raw), "model_provider") || strings.Contains(string(raw), "_base_url")
	}
	return w, nil
}

// claudeWay adds what Claude Code's settings files say: their env wins over the shell's.
func (p machineProbe) claudeWay(w *agentWay) {
	for _, file := range []string{filepath.Join(p.Home, ".claude", "settings.json"), "/etc/claude-code/managed-settings.json"} {
		raw, err := p.ReadFile(file)
		if err != nil {
			continue
		}
		var s struct {
			Env map[string]any `json:"env"`
		}
		if json.Unmarshal(raw, &s) != nil {
			w.own = true // Settings nobody can read may send it anywhere.
			continue
		}
		for name, v := range s.Env {
			value, _ := v.(string)
			switch name {
			case "HTTPS_PROXY", "https_proxy":
				w.proxy = value
			case "HTTP_PROXY", "http_proxy":
				w.plain = value
			case "NO_PROXY", "no_proxy":
				w.noProxy = value
			case "NODE_EXTRA_CA_CERTS":
				w.ca = w.ca || value != ""
			case "ANTHROPIC_BASE_URL", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY":
				w.own = w.own || value != ""
			}
		}
	}
}

// agentAddress is the address an agent's turns go to: only that one. A sign-in page that does not open is no reason
// to call an agent that answers broken.
func agentAddress(cli string, chatgpt bool) (host string, light bool) {
	switch {
	case cli == "claude":
		return "api.anthropic.com", true
	case cli == "codex" && chatgpt:
		// No request there: the site's shield asks a program without a session to prove itself, which says nothing of
		// the network.
		return "chatgpt.com", false
	case cli == "codex":
		return "api.openai.com", true
	}
	return "", false
}

// networkCheck looks whether the model's API answers one agent from this machine; nil when there is nothing to say.
func (p machineProbe) networkCheck(ctx context.Context, a installedAgent) *machineCheck {
	host, light := agentAddress(a.cli, a.cli == "codex" && p.Exists(filepath.Join(providers.CodexHome(p.Home), "auth.json")) && codexOnPlan(p))
	if host == "" || !a.signedIn || p.RunLogin == nil || p.ReadFile == nil || p.Net == nil ||
		p.Answered != nil && p.Answered(a.cli, time.Now().Add(-agentAnsweredLately)) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, agentNetTime)
	defer cancel()
	w, err := p.wayOf(ctx, a.cli)
	if err != nil || w.own {
		return nil
	}
	var proxy *agentnet.ProxyURL
	// The agents take a list with spaces as well.
	noProxy := strings.Join(strings.FieldsFunc(w.noProxy, func(r rune) bool { return r == ',' || r == ' ' }), ",")
	via, err := (&httpproxy.Config{HTTPSProxy: w.proxy, NoProxy: noProxy}).ProxyFunc()(&url.URL{Scheme: "https", Host: host})
	if err == nil && via != nil {
		parsed, err := agentnet.ParseProxy(via.String())
		if err != nil {
			return nil // A proxy the agent may understand and this check does not.
		}
		proxy = &parsed
	}
	got := p.Net(ctx, a.cli, host, light, proxy)
	kind, detail := netProblem(got, w.ca, proxy)
	if kind == "" {
		return nil
	}
	return &machineCheck{ID: "agent_" + kind + "_" + a.cli, Title: a.name, Detail: detail}
}

// codexOnPlan: Codex is signed in with a ChatGPT plan, whose turns go to chatgpt.com, and not with a key.
func codexOnPlan(p machineProbe) bool {
	raw, err := p.ReadFile(filepath.Join(providers.CodexHome(p.Home), "auth.json"))
	if err != nil {
		return false
	}
	var auth struct {
		Tokens json.RawMessage `json:"tokens"`
	}
	return json.Unmarshal(raw, &auth) == nil && len(auth.Tokens) > 0 && string(auth.Tokens) != "null"
}

// netProblem is the trouble a look at the network found, "" for none: an answer of the vendor's own, a refusal that is
// about the vendor's service and not about this machine, and a certificate the agent may well trust are none.
func netProblem(got hubproto.ProviderCheck, ca bool, proxy *agentnet.ProxyURL) (kind, detail string) {
	if got.Detail != nil {
		detail = got.Host + ": " + *got.Detail
	}
	switch got.Verdict {
	case hubproto.VerdictNetwork:
		if got.Detail == nil || ca && strings.HasPrefix(*got.Detail, "certificate") {
			return "", ""
		}
		if proxy != nil && strings.Contains(*got.Detail, "the proxy") {
			return "proxy", detail
		}
		if proxy != nil && len(got.Hosts) > 0 && !got.Hosts[0].TCP {
			// No tunnel: it is the proxy that did not answer, not the model's address.
			return "proxy", proxy.HostPort() + ": " + *got.Detail
		}
		return "network", detail
	case hubproto.VerdictRejected:
		if got.Status == nil {
			return "", ""
		}
		said := fmt.Sprintf("status %d ", *got.Status)
		if got.Detail != nil {
			said += *got.Detail
		}
		switch agentproblem.Read(said).Kind {
		case agentproblem.Proxy:
			return "proxy", fmt.Sprintf("%s: %d", got.Host, *got.Status)
		case agentproblem.Blocked, agentproblem.Denied:
			// The API answers a request without a key 401; a 403 is about the address it came from. Its status is all
			// the person can use: the page may be somebody else's HTML.
			return "blocked", fmt.Sprintf("%s: %d", got.Host, *got.Status)
		}
	}
	return "", ""
}

// agentNet makes the look for real and keeps it for the pages that open in the next seconds.
type agentNet struct {
	mu   sync.Mutex
	kept map[string]keptNet
}

type keptNet struct {
	at  time.Time
	got hubproto.ProviderCheck
}

func (n *agentNet) look(ctx context.Context, cli, host string, light bool, proxy *agentnet.ProxyURL) hubproto.ProviderCheck {
	key := cli + " " + host
	if proxy != nil {
		key += " " + proxy.URL().String()
	}
	n.mu.Lock()
	k, ok := n.kept[key]
	n.mu.Unlock()
	if ok && time.Since(k.at) < agentNetFor {
		return k.got
	}
	c := agentnet.Checker{Hosts: map[string][]string{cli: {host}}}
	got := c.CheckHosts(ctx, cli, proxy)
	if light && got.Verdict == hubproto.VerdictOK {
		got = c.Check(ctx, cli, proxy)
	}
	n.mu.Lock()
	n.kept[key] = keptNet{time.Now(), got}
	n.mu.Unlock()
	return got
}

func agentNetLook() func(ctx context.Context, cli, host string, light bool, proxy *agentnet.ProxyURL) hubproto.ProviderCheck {
	if !agentNetworkCheckOn() {
		return nil
	}
	return (&agentNet{kept: map[string]keptNet{}}).look
}

// networkChecks looks at the agents' networks side by side.
func (p machineProbe) networkChecks(ctx context.Context, list []installedAgent) []machineCheck {
	found := make([]*machineCheck, len(list))
	var wg sync.WaitGroup
	for i, a := range list {
		wg.Go(func() { found[i] = p.networkCheck(ctx, a) })
	}
	wg.Wait()
	var out []machineCheck
	for _, c := range found {
		if c != nil {
			out = append(out, *c)
		}
	}
	return out
}

// connectedModels: the person has a connection of their own (a vendor's key, a provider), so a chat can answer without
// any agent's account. What cannot be read counts as one.
func connectedModels(d deps) func() bool {
	return func() bool {
		if list, err := extProvidersFor(d).Store.List(); err != nil || len(list) > 0 {
			return true
		}
		store := voiceStore(d.DataDir)
		for _, preset := range providers.Presets() {
			if store.Ready(preset.ID) {
				return true
			}
		}
		return false
	}
}

func answeredLately(d deps) func(cli string, since time.Time) bool {
	if d.Answered == nil {
		return nil
	}
	return func(cli string, since time.Time) bool { return d.Answered(wire.Provider(cli), since) }
}
