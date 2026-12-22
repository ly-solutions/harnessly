package api_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/api"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/secrets/secretstest"
)

// installed connects a machine that keeps the installation's settings to a hub with these variables and gives the
// block of the first list it was sent.
func installed(t *testing.T, opts ...hubtest.Option) *hubproto.InstallationBlock {
	t.Helper()
	s := hubtest.New(t, opts...)
	anna := s.SignIn("anna@example.com")
	space, _ := anna.NewSpace("Дом")
	a := s.NewAgent(nil)
	a.Hello.Features = append(append([]string{}, a.Hello.Features...), hubproto.FeatureEnvironment, hubproto.FeatureEnvInstallation)
	a.Handle(hubproto.OpEnvSet, func(c hubtest.Call) (any, error) {
		return hubproto.EnvState{Rev: 1, Hash: c.Str("hash"), Applied: []hubproto.EnvApplied{}}, nil
	})
	if r := a.Register(anna.NewCode(space, "dir"), hubproto.ProfileDir, hubproto.ViaCommand); r.Code != 201 {
		t.Fatalf("register: %s", r)
	}
	a.Connect()
	s.Eventually("env.set", func() bool { return len(a.Calls(hubproto.OpEnvSet)) > 0 })
	raw, _ := json.Marshal(a.Calls(hubproto.OpEnvSet)[0].Params)
	var set hubproto.EnvSet
	if err := json.Unmarshal(raw, &set); err != nil || set.Installation == nil {
		t.Fatalf("no block in %s (%v)", raw, err)
	}
	if err := set.Installation.Validate(); err != nil {
		t.Fatal(err)
	}
	return set.Installation
}

// `auto` becomes what the hub serves: the safe with its server and the flag, memory and messages with their variables.
func TestInstallationAutoIsWhatTheHubServes(t *testing.T) {
	safe := hubtest.WithOptions(func(o *api.Options) { o.SafeKV = secretstest.New() })
	for _, c := range []struct {
		name                   string
		opts                   []hubtest.Option
		safe, memory, messages string
	}{
		{"nothing", nil, "local", "off", "off"},
		{"a safe without the flag", []hubtest.Option{safe}, "local", "off", "off"},
		{"the flag without a safe", []hubtest.Option{hubtest.Env("HUB_FEATURES_FORCE", "secrets.vault")}, "local", "off", "off"},
		{"everything", []hubtest.Option{safe, hubtest.Env("HUB_PEERS", "on"), hubtest.Env("HUB_MEMORY_SYNC", "on"),
			hubtest.Env("HUB_INSTALLATION", "schemaVersion: 1\nfeatures: {secrets.vault: on}\n")}, "hub", "on", "on"},
	} {
		b := installed(t, c.opts...)
		if b.Defaults["safe"].Value != c.safe || b.Defaults["memory"].Value != c.memory || b.Defaults["messages"].Value != c.messages || b.Defaults["profile"].Value != "off" {
			t.Errorf("%s: %+v", c.name, b.Defaults)
		}
		for key, d := range b.Defaults {
			if d.ApplyTo != "new" || d.From != "builtin" || (d.Reason == "not_served") != (key != "profile" && (d.Value == "off" || d.Value == "local")) {
				t.Errorf("%s: %s = %+v", c.name, key, d)
			}
		}
	}
}

// The machine next to the hub links before anybody owns it. It is told the installation's values as soon as it is taken
// into a space, not with the next round of the pusher.
func TestTheHubsOwnMachineIsToldWhenItIsClaimed(t *testing.T) {
	file := filepath.Join(t.TempDir(), "code")
	s := hubtest.New(t, hubtest.Env("HUB_LOCAL_CODE_FILE", file), hubtest.Env("HUB_PEERS", "on"))
	anna := s.SignIn("anna@example.com")
	space, _ := anna.NewSpace("Дом")
	if err := s.Hub.Machines.EnsureLocalCode(t.Context()); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	code := strings.TrimSpace(string(raw))
	a := s.NewAgent(nil)
	a.Hello.Features = append(append([]string{}, a.Hello.Features...), hubproto.FeatureEnvironment, hubproto.FeatureEnvInstallation)
	a.Handle(hubproto.OpEnvSet, func(c hubtest.Call) (any, error) {
		return hubproto.EnvState{Rev: 1, Hash: c.Str("hash"), Applied: []hubproto.EnvApplied{}}, nil
	})
	if r := a.Register(code, hubproto.ProfileContainer, hubproto.ViaLocal); r.Code != 201 {
		t.Fatalf("register: %s", r)
	}
	a.Connect()
	if r := anna.Do("POST", "/api/spaces/"+space+"/machines/local", map[string]any{}); r.Code != 200 {
		t.Fatal(r)
	}
	// The claim ends the link that was nobody's; the agent dials again, as the machine of its owner.
	a.WaitClosed()
	a.Connect()
	s.Eventually("env.set", func() bool { return len(a.Calls(hubproto.OpEnvSet)) > 0 })
}

// A machine of a space without an organization gets the document's providers and templates over the real link, and no
// value of a secret travels: only names.
func TestTheProvidersOfTheDocumentOverTheLink(t *testing.T) {
	s := hubtest.New(t, hubtest.Env("HUB_INSTALLATION", `schemaVersion: 1
providers:
  - {id: company-gateway, title: Company gateway, api: openai, baseUrl: "https://llm.example.com/v1", key: "vault:shared/llm/gateway#key", secretEnv: {EXTRA_TOKEN: company-extra-token},
     models: [{id: code-large, label: Code Large, window: 200000}]}
providerPresets:
  - {id: openrouter, hidden: true}
`))
	anna := s.SignIn("anna@example.com")
	space, _ := anna.NewSpace("Дом")
	a := s.NewAgent(nil)
	a.Hello.Features = append(append([]string{}, a.Hello.Features...), hubproto.FeatureEnvironment, hubproto.FeatureEnvSetup, hubproto.FeatureEnvProviders,
		hubproto.FeatureEnvProvidersV2, hubproto.FeatureEnvInstallation, hubproto.FeatureEnvInstallPresets)
	a.Handle(hubproto.OpEnvSet, func(c hubtest.Call) (any, error) {
		return hubproto.EnvState{Rev: 1, Hash: c.Str("hash"), Applied: []hubproto.EnvApplied{}}, nil
	})
	if r := a.Register(anna.NewCode(space, "dir"), hubproto.ProfileDir, hubproto.ViaCommand); r.Code != 201 {
		t.Fatalf("register: %s", r)
	}
	a.Connect()
	s.Eventually("env.set", func() bool { return len(a.Calls(hubproto.OpEnvSet)) > 0 })
	raw, _ := json.Marshal(a.Calls(hubproto.OpEnvSet)[0].Params)
	var set hubproto.EnvSet
	if err := json.Unmarshal(raw, &set); err != nil || len(set.Items) != 1 || set.Items[0].ItemID != "builtin-installation-company-gateway" || set.Installation == nil {
		t.Fatalf("%v: %s", err, raw)
	}
	if set.Hash != hubproto.EnvSetHashWith(hubproto.EnvHash(set.Items), set.AppsConsent, set.Links, set.Installation) {
		t.Error("the agent refuses the list: another hash")
	}
	if p := set.Installation.ProviderPresets; len(p) != 1 || p[0].ID != "openrouter" || !p[0].Hidden || set.Installation.Providers[0].State != "sent" {
		t.Errorf("the block: %+v", set.Installation)
	}
	for _, name := range []string{"vault:shared/llm/gateway#key", "company-extra-token", `"window":200000`} {
		if !strings.Contains(string(raw), name) {
			t.Errorf("no %s in %s", name, raw)
		}
	}
}
