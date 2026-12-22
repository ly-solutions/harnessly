package env_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/env"
	"github.com/ly-solutions/harnessly/internal/hub/installation"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

const checksDocument = `schemaVersion: 1
checks:
  - id: vpn
    title: Company VPN
    platforms: [linux]
    check: echo look-marker; exit 1
    fix: {button: Connect, script: echo fix-marker}
  - {id: keychain, title: Keychain, platforms: [darwin], check: security-tool show}
`

// Scripts go only to a machine that said it may run them; the others are told that something waits for the policy.
func TestChecksGoOnlyWhereScriptsMayRun(t *testing.T) {
	a := newAcme(t)
	doc, ps := installation.Parse([]byte(checksDocument), "installation.yaml")
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	block := func(context.Context, string) (*hubproto.InstallationBlock, error) {
		return doc.Block(installation.Served{}), nil
	}
	hub := told{t, a, env.PushDeps{Installation: block}}
	agent := append([]string{hubproto.FeatureEnvInstallChecks}, providersAgent...)
	for _, c := range []struct {
		name     string
		features []string
		checks   bool
	}{
		{"an agent whose policy allows setup", agent, true},
		{"an agent of the version before", without(agent, hubproto.FeatureEnvInstallChecks), false},
		{"an agent whose policy does not", without(agent, hubproto.FeatureEnvInstallChecks, hubproto.FeatureEnvSetup), false},
		{"one that names the part without the setup", without(agent, hubproto.FeatureEnvSetup), false},
	} {
		m := a.anna.Machine(a.tenant, nil).MachineID
		link := hub.push(m, c.features)
		if link.count() != 1 {
			t.Fatalf("%s: %d lists", c.name, link.count())
		}
		set := link.sent[0]
		raw, _ := json.Marshal(set)
		if got := strings.Contains(string(raw), "marker"); got != c.checks || (len(set.Installation.Checks) == 1) != c.checks {
			t.Errorf("%s: scripts %v, %d checks", c.name, got, len(set.Installation.Checks))
		}
		if strings.Contains(string(raw), "security-tool") {
			t.Errorf("%s: a check of another system was sent", c.name)
		}
		if strings.Join(set.Installation.NeedsSetup, " ") != hubproto.NeedsChecks {
			t.Errorf("%s: needsSetup %v", c.name, set.Installation.NeedsSetup)
		}
		if set.Hash != hubproto.EnvSetHashWith(hubproto.EnvHash(set.Items), set.AppsConsent, set.Links, set.Installation) || set.Installation.Validate() != nil {
			t.Errorf("%s: the machine would refuse the list", c.name)
		}
		current, forget := env.DeliveryFor(t, a.s.DB, a.org, a.tenant, m, c.features, block)
		if !current(set.Hash) {
			t.Errorf("%s: its list is not called current", c.name)
		}
		forget()
		if !current(set.Hash) {
			t.Errorf("%s: not called current before the machine's hello", c.name)
		}
	}
	// A document without checks says nothing new, and an agent without the part holds the hash it held.
	plain, _ := installation.Parse([]byte("schemaVersion: 1\n"), "installation.yaml")
	hub.deps.Installation = func(context.Context, string) (*hubproto.InstallationBlock, error) {
		return plain.Block(installation.Served{}), nil
	}
	with := hub.push(a.anna.Machine(a.tenant, nil).MachineID, agent).sent[0]
	old := hub.push(a.anna.Machine(a.tenant, nil).MachineID, without(agent, hubproto.FeatureEnvInstallChecks)).sent[0]
	if raw, _ := json.Marshal(with.Installation); with.Hash != old.Hash || strings.Contains(string(raw), "needsSetup") || strings.Contains(string(raw), "checks") {
		t.Errorf("a document without checks changed the list: %s", raw)
	}
}

// The providers of the document need the policy as well; one its owner switched off does not.
func TestProvidersNeedTheSetup(t *testing.T) {
	a := newAcme(t)
	doc, providers := providersOf(t)
	hub := told{t, a, env.PushDeps{Providers: providers, Installation: func(context.Context, string) (*hubproto.InstallationBlock, error) {
		return doc.Block(installation.Served{}), nil
	}}}
	set := hub.push(a.anna.Machine(a.tenant, nil).MachineID, without(providersAgent, hubproto.FeatureEnvSetup)).sent[0]
	if strings.Join(set.Installation.NeedsSetup, " ") != hubproto.NeedsProviders || len(set.Items) != 0 {
		t.Errorf("%+v", set)
	}
}
