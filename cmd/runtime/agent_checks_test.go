package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/agentnet"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/preflight"
)

// bothInstalled is a machine with the two agents of the vendors installed.
func bothInstalled(claude, codex bool) func() preflight.Result {
	return func() preflight.Result {
		v := "2.1.330"
		return preflight.Result{Claude: preflight.Claude{Installed: true, LoggedIn: claude, Version: &v},
			Codex: preflight.Codex{Installed: true, LoggedIn: codex}}
	}
}

func TestSignInIsMissingOnlyWhenNoAgentCanAnswer(t *testing.T) {
	p, _ := fakeProbe(t)
	p.Tools = bothInstalled(false, false)
	got := checksByID(p.run(context.Background()))
	if c := got["agent_login_claude"]; c.OK || c.FixCommand != "claude auth login" {
		t.Errorf("claude: %+v", c)
	}
	if c := got["agent_login_codex"]; c.OK || c.FixCommand != "codex login" {
		t.Errorf("codex: %+v", c)
	}
	p.Tools = bothInstalled(false, true)
	if c := checksByID(p.run(context.Background()))["agent_login_claude"]; !c.OK {
		t.Errorf("one signed-out agent beside a signed-in one is no fault: %+v", c)
	}
	p.Tools, p.Connected = bothInstalled(false, false), func() bool { return true }
	if c := checksByID(p.run(context.Background()))["agent_login_claude"]; !c.OK {
		t.Errorf("the person's own connection answers without an account: %+v", c)
	}
}

func TestAntigravityAloneIsAnAgent(t *testing.T) {
	p, _ := fakeProbe(t)
	p.Tools = func() preflight.Result {
		return preflight.Result{Antigravity: preflight.Antigravity{Installed: true, Uncertain: true}}
	}
	t.Setenv("RUNTIME_ANTIGRAVITY_NATIVE", "on")
	got := checksByID(p.run(context.Background()))
	if !got["agent_cli"].OK || !got["agent_login_antigravity"].OK {
		t.Errorf("a machine with Antigravity has an agent, and a probe that could not tell is no lost sign-in: %+v", got)
	}
	t.Setenv("RUNTIME_ANTIGRAVITY_NATIVE", "off")
	if checksByID(p.run(context.Background()))["agent_cli"].OK {
		t.Error("switched off it is none")
	}
}

func TestVersionsOutsideTheCheckedOnes(t *testing.T) {
	p, _ := fakeProbe(t)
	at := func(v string) map[string]machineCheck {
		p.Tools = func() preflight.Result {
			return preflight.Result{Claude: preflight.Claude{Installed: true, LoggedIn: true, Version: &v}}
		}
		return checksByID(p.run(context.Background()))
	}
	if c, ok := at("2.0.1")["agent_cli_old_claude"]; !ok || c.OK || !c.Fixable {
		t.Errorf("too old: %+v", c)
	}
	if c, ok := at("9.0.0")["agent_cli_new_claude"]; !ok || !c.OK || c.Fixable {
		t.Errorf("a newer one is told, not alarmed about: %+v", c)
	}
	for id := range at("2.1.330") {
		if strings.HasPrefix(id, "agent_cli_old") || strings.HasPrefix(id, "agent_cli_new") {
			t.Errorf("a checked version says %s", id)
		}
	}
}

// netProbe is a machine whose Claude Code is signed in, with the environment env a chat starts in.
func netProbe(t *testing.T, env string, got hubproto.ProviderCheck) (machineProbe, *[]string) {
	t.Helper()
	p, _ := fakeProbe(t)
	asked := &[]string{}
	p.Tools = func() preflight.Result {
		return preflight.Result{Claude: preflight.Claude{Installed: true, LoggedIn: true}}
	}
	p.ReadFile = func(name string) ([]byte, error) {
		if strings.HasPrefix(name, p.Home) {
			return os.ReadFile(name)
		}
		return nil, os.ErrNotExist
	}
	p.RunLogin = func(context.Context, string, ...string) (preflight.LoginResult, error) {
		return preflight.LoginResult{Stdout: env}, nil
	}
	p.Net = func(_ context.Context, _, host string, _ bool, proxy *agentnet.ProxyURL) hubproto.ProviderCheck {
		way := host
		if proxy != nil {
			way += " via " + proxy.HostPort()
			got.Via = "proxy"
		}
		*asked = append(*asked, way)
		got.Host = host
		return got
	}
	return p, asked
}

func netVerdict(verdict string, status int, detail string) hubproto.ProviderCheck {
	c := hubproto.ProviderCheck{Verdict: verdict, Detail: &detail}
	if status != 0 {
		c.Status = &status
	}
	return c
}

func TestTheNetworkIsNamedByItsTrouble(t *testing.T) {
	const direct, proxied = "https=\nclaude=\n", "https=http://proxy.example.org:3128\nno=\nclaude=\n"
	noTunnel := netVerdict(hubproto.VerdictNetwork, 0, "connection refused")
	noTunnel.Hosts = []hubproto.HostCheck{{Host: "api.anthropic.com"}}
	for name, c := range map[string]struct {
		env  string
		got  hubproto.ProviderCheck
		want string
	}{
		"in order":        {direct, netVerdict(hubproto.VerdictOK, 401, ""), ""},
		"no way":          {direct, netVerdict(hubproto.VerdictNetwork, 0, "no such host"), "agent_network_claude"},
		"refused proxy":   {proxied, netVerdict(hubproto.VerdictNetwork, 0, "the proxy refused the CONNECT to api.anthropic.com:443: 407 Proxy Authentication Required"), "agent_proxy_claude"},
		"dead proxy":      {proxied, noTunnel, "agent_proxy_claude"},
		"behind a proxy":  {proxied, netVerdict(hubproto.VerdictNetwork, 0, "timeout"), "agent_network_claude"},
		"a shield's page": {direct, netVerdict(hubproto.VerdictRejected, 403, "<html><title>Blocked</title></html>"), "agent_blocked_claude"},
		"their address":   {direct, netVerdict(hubproto.VerdictRejected, 403, `{"error":{"type":"forbidden","message":"Request not allowed"}}`), "agent_blocked_claude"},
		"their outage":    {direct, netVerdict(hubproto.VerdictRejected, 503, "upstream"), ""},
		"own certificate": {direct + "ca=/etc/ssl/example.pem\n", netVerdict(hubproto.VerdictNetwork, 0, "certificate: x509: unknown authority"), ""},
	} {
		p, _ := netProbe(t, c.env, c.got)
		found := ""
		for _, check := range p.run(context.Background()) {
			for _, kind := range []string{"agent_network", "agent_proxy", "agent_blocked"} {
				if strings.HasPrefix(check.ID, kind) {
					found = check.ID
					if check.OK || strings.Contains(check.Detail, "<") {
						t.Errorf("%s: %+v", name, check)
					}
				}
			}
		}
		if found != c.want {
			t.Errorf("%s: %q, want %q", name, found, c.want)
		}
	}
}

func TestTheNetworkIsLookedAtTheWayTheAgentGoes(t *testing.T) {
	bad := netVerdict(hubproto.VerdictNetwork, 0, "timeout")
	ask := func(env, settings string) []string {
		p, asked := netProbe(t, env, bad)
		if settings != "" {
			if err := os.MkdirAll(p.Home+"/.claude", 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p.Home+"/.claude/settings.json", []byte(settings), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		p.run(context.Background())
		return *asked
	}
	if got := ask("https=http://proxy.example.org:3128\nno=.anthropic.com\nclaude=\n", ""); len(got) != 1 || got[0] != "api.anthropic.com" {
		t.Errorf("an address the proxy is not for goes direct: %v", got)
	}
	if got := ask("https=http://proxy.example.org:3128\nno=localhost .anthropic.com\nclaude=\n", ""); len(got) != 1 || got[0] != "api.anthropic.com" {
		t.Errorf("a list with spaces is a list: %v", got)
	}
	if got := ask("https=\nhttp=http://proxy.example.org:3128\nall=http://all.example.org:1\nclaude=\n", ""); len(got) != 1 || got[0] != "api.anthropic.com via proxy.example.org:3128" {
		t.Errorf("Claude Code goes through HTTP_PROXY and not through ALL_PROXY: %v", got)
	}
	if got := ask("https=\nclaude=\n", `{"env":{"HTTPS_PROXY":"http://other.example.org:8080"}}`); len(got) != 1 || got[0] != "api.anthropic.com via other.example.org:8080" {
		t.Errorf("Claude's own settings win: %v", got)
	}
	if got := ask("https=\nhttp=http://proxy.example.org:3128\nclaude=\n", `{"env":{"HTTP_PROXY":"http://other.example.org:8080"}}`); len(got) != 1 || got[0] != "api.anthropic.com via other.example.org:8080" {
		t.Errorf("its settings win for HTTP_PROXY too: %v", got)
	}
	for name, got := range map[string][]string{
		"a gateway in the shell":    ask("https=\nclaude=https://llm.example.org\n", ""),
		"a gateway in the settings": ask("https=\nclaude=\n", `{"env":{"ANTHROPIC_BASE_URL":"https://llm.example.org"}}`),
	} {
		if len(got) != 0 {
			t.Errorf("%s: the vendor's address was asked: %v", name, got)
		}
	}
}

// An agent that has just answered is never called cut off, whatever a probe says.
func TestAnAgentThatAnsweredIsNotLookedAt(t *testing.T) {
	p, asked := netProbe(t, "https=\nclaude=\n", netVerdict(hubproto.VerdictNetwork, 0, "timeout"))
	p.Answered = func(cli string, since time.Time) bool {
		return cli == "claude" && time.Since(since) >= agentAnsweredLately
	}
	if c, ok := checksByID(p.run(context.Background()))["agent_network_claude"]; ok || len(*asked) != 0 {
		t.Errorf("%+v, asked %v", c, *asked)
	}
}
