package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/envsetup"
	"github.com/ly-solutions/harnessly/internal/extproviders"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hub/installation"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

const machineDocument = `schemaVersion: 1
providers:
  - id: company-gateway
    title: {en: Company gateway, ru: Шлюз компании}
    description: {en: For work code, ru: Для рабочего кода}
    preset: company-gateway
    api: openai
    baseUrl: https://llm.example.com/v1
    key: company-llm-key
    defaultModel: code-large
    models: [{id: code-small}, {id: code-large, label: Code Large, window: 200000}]
providerPresets:
  - {id: company-gateway, title: {en: Company gateway, ru: Шлюз компании}, description: {en: Ours, ru: Наш}, api: openai, baseUrl: "https://llm.example.com/v1", models: [a, b], defaultModel: b}
  - {id: openrouter, hidden: true}
  - {id: groq, title: Groq for us}
`

// installed is a machine that holds the installation's list, as the hub makes it and the agent keeps it.
type installed struct {
	t      *testing.T
	a      *loopbackAgent
	d      deps
	h      *hubDefaults
	runner *envsetup.Runner
	allow  hubproto.EnvAllow
}

func newInstalled(t *testing.T) *installed {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "claude"))
	t.Setenv("RUNTIME_LOCALE", "en")
	t.Cleanup(func() { _ = extproviders.SetConfigured(nil) })
	m := &installed{t: t, a: newLoopbackAgent(t, dir), allow: hubproto.EnvAllow{Setup: true, PolicyFile: "/etc/harnessly/policy.toml"}}
	m.a.machine(t, false)
	m.h = startedDefaults(t, dir)
	m.d = m.a.deps()
	m.runner = envSetupRunners(m.d, "", "")[0]
	return m
}

// holds writes the list with a document's providers; state is what the hub says of each, "" is sent.
func (m *installed) holds(document, state string) {
	m.t.Helper()
	items := []hubproto.EnvItem{}
	var block *hubproto.InstallationBlock
	if document != "" {
		doc, ps := installation.Parse([]byte(document), "installation.yaml")
		if len(ps) > 0 {
			m.t.Fatal(ps)
		}
		block = doc.Block(installation.Served{})
		for _, p := range doc.MachineProviders() {
			if state == "" || state == hubproto.ProviderSent {
				state = hubproto.ProviderSent
				items = append(items, hubproto.EnvItem{ItemID: hubproto.InstallationItemPrefix + p.ID,
					Kind: hubproto.EnvKindProvider, Name: p.Title.Ru, Source: p.Source})
			}
			block.Providers = append(block.Providers, hubproto.InstallationProvider{ID: p.ID, Title: p.Title, Locked: p.Locked, State: state})
		}
		if err := block.Validate(); err != nil {
			m.t.Fatal(err)
		}
	}
	raw, _ := json.Marshal(map[string]any{"rev": 1, "hash": hubproto.EnvHash(items), "items": items, "installation": block})
	m.a.write(m.t, "environment.json", string(raw))
	allow, _ := json.Marshal(m.allow)
	m.a.write(m.t, hubproto.EnvAllowFile, string(allow))
}

func (m *installed) get(routes []gate.Route, path string) string {
	m.t.Helper()
	q, r := httptest.NewRequest("GET", path, nil), httptest.NewRecorder()
	for _, rt := range routes {
		if rt.Match(q) {
			rt.Handler.ServeHTTP(r, q)
			break
		}
	}
	if r.Code != 200 || r.Body.Len() == 0 {
		m.t.Fatalf("%s: %d %s", path, r.Code, r.Body)
	}
	return r.Body.String()
}

func (m *installed) registry() string {
	m.t.Helper()
	return m.get(extProviderRoutes(m.d), platformAPI+"/ext-providers")
}

func (m *installed) explained() (installationProvider, string) {
	m.t.Helper()
	body := m.get(machineCheckRoutes(m.d, nil), platformAPI+"/machine/config")
	var st defaultsState
	if err := json.Unmarshal([]byte(body), &st); err != nil {
		m.t.Fatal(err)
	}
	if len(st.Providers) != 1 {
		return installationProvider{}, body
	}
	return st.Providers[0], body
}

type registryAnswer struct {
	Providers []extproviders.View   `json:"providers"`
	Presets   []extproviders.Preset `json:"presets"`
}

func (m *installed) answer() registryAnswer {
	m.t.Helper()
	var out registryAnswer
	if err := json.Unmarshal([]byte(m.registry()), &out); err != nil {
		m.t.Fatal(err)
	}
	return out
}

func presetIDs(list []extproviders.Preset) []string {
	var out []string
	for _, p := range list {
		out = append(out, p.ID)
	}
	return out
}

// The golden is the answer of the version before the document had these sections.
func TestTheRegistryWithoutADocumentIsAsBefore(t *testing.T) {
	m := newInstalled(t)
	golden, err := os.ReadFile("testdata/ext-provider-presets-golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var flat bytes.Buffer
	if err := json.Compact(&flat, golden); err != nil {
		t.Fatal(err)
	}
	want := `{"accounts":true,"launch":true,"presets":` + flat.String() + `,"providers":[]}`
	if got := strings.TrimSpace(m.registry()); got != want {
		t.Errorf("no list at all:\n%s\nwant\n%s", got, want)
	}
	m.a.list(t, hubBlock())
	m.h.apply()
	if got := strings.TrimSpace(m.registry()); got != want {
		t.Errorf("a hub without a document:\n%s", got)
	}
	if _, body := m.explained(); strings.Contains(body, "providers") {
		t.Errorf("a hub without a document speaks of providers: %s", body)
	}
}

// A document with one provider and one hidden template: the machine has the provider with the model's label and window,
// the form has no OpenRouter. The person's own account stays the default one, and the missing secret is asked for once.
func TestAnInstallationProviderComesToTheMachine(t *testing.T) {
	m := newInstalled(t)
	svc := extProvidersFor(m.d)
	m.holds(machineDocument, "")
	if !m.h.apply() && len(extproviders.Presets()) == len(extproviders.BuiltinPresets()) {
		t.Fatal("the list was not noticed")
	}
	if p, _ := m.explained(); p.State != providerPending {
		t.Errorf("before the setup: %+v", p)
	}
	// An account of the same provider the person made from the form before the setup got there.
	own, err := svc.Create(extproviders.Input{Name: "Mine", BaseURL: "https://llm.example.com/v1", API: extproviders.APIOpenAI, Preset: "company-gateway", Key: "own-" + "key"})
	if err != nil {
		t.Fatal(err)
	}
	m.runner.Tick(context.Background())

	got := m.answer()
	i := slices.IndexFunc(got.Providers, func(v extproviders.View) bool { return v.Managed })
	if len(got.Providers) != 2 || i < 0 || got.Providers[0].Group != got.Providers[1].Group {
		t.Fatalf("providers: %+v", got.Providers)
	}
	v := got.Providers[i]
	if v.Name != "Company gateway" || v.Description != "For work code" || v.Texts == nil || v.Texts.Title.Ru != "Шлюз компании" || len(v.Models) != 2 ||
		v.Models[0].ID != "code-large" || v.Models[0].Label != "Code Large" || v.Models[0].Window != 200000 {
		t.Errorf("the provider: %+v", v)
	}
	for _, p := range got.Providers {
		if p.Default != (p.ID == own.ID) {
			t.Errorf("the default account: %s default=%v", p.ID, p.Default)
		}
	}
	presets := presetIDs(got.Presets)
	if presets[0] != "company-gateway" || slices.Contains(presets, "openrouter") || len(presets) != len(extproviders.BuiltinPresets()) {
		t.Errorf("the form: %v", presets)
	}
	if p := got.Presets[0]; p.Source != extproviders.SourceInstallation || p.Description != "Ours" || p.Texts == nil || p.Texts.Description.Ru != "Наш" || len(p.Models) == 0 || p.Models[0].ID != "b" {
		t.Errorf("the template: %+v", p)
	}

	asks := safeFor(m.d).asks
	open := asks.Pending()
	if len(open) != 1 || open[0].Name != "company-llm-key" || open[0].Origin != "https://llm.example.com" || open[0].Why != "The installation: the provider «Company gateway» (https://llm.example.com)" {
		t.Fatalf("the request: %+v", open)
	}
	if p, _ := m.explained(); p.State != providerWaiting || !slices.Equal(p.Secrets, []string{"company-llm-key"}) || p.Title.En != "Company gateway" {
		t.Errorf("waiting: %+v", p)
	}
	doc, _ := installation.Parse([]byte(machineDocument), "installation.yaml")
	for range 3 {
		if _, waiting, _, err := m.runner.Providers.Apply(hubproto.InstallationItemPrefix+"company-gateway", "Шлюз компании", doc.MachineProviders()[0].Source); err != nil || len(waiting) != 1 {
			t.Fatal(waiting, err)
		}
	}
	if again := asks.Pending(); len(again) != 1 || again[0].ID != open[0].ID {
		t.Errorf("asked again: %+v", again)
	}

	// The person puts the secret for that server: the provider works, and nothing shows the value.
	value := "company-" + "value-0001"
	if _, _, err := safeFor(m.d).store.PutAsked(open[0], value); err != nil {
		t.Fatal(err)
	}
	m.runner.Tick(context.Background())
	p, body := m.explained()
	if p.State != providerApplied || len(p.Secrets) != 0 {
		t.Errorf("applied: %+v", p)
	}
	if registry := m.registry(); strings.Contains(body+registry, value) {
		t.Error("a value of a secret is in an answer")
	}

	// The provider switched off by its person leaves, the secret and the own account stay.
	m.holds(machineDocument, hubproto.ProviderOff)
	m.h.apply()
	m.runner.Tick(context.Background())
	if p, _ := m.explained(); p.State != providerOff {
		t.Errorf("switched off: %+v", p)
	}
	if got := m.answer(); len(got.Providers) != 1 || got.Providers[0].ID != own.ID || !safeFor(m.d).store.Has("company-llm-key") {
		t.Errorf("after the switch: %+v", got.Providers)
	}

	// An account made from a template of the document outlives the document.
	made, err := svc.Create(extproviders.Input{Name: "By template", BaseURL: "https://llm.example.com/v1", API: extproviders.APIOpenAI, Preset: "company-gateway", Key: "own-" + "key2"})
	if err != nil {
		t.Fatal(err)
	}
	m.holds("", "")
	m.h.apply()
	m.runner.Tick(context.Background())
	got = m.answer()
	if !slices.Equal(presetIDs(got.Presets), presetIDs(extproviders.BuiltinPresets())) || !slices.ContainsFunc(got.Providers, func(v extproviders.View) bool { return v.ID == made.ID && v.Name == "By template" }) {
		t.Errorf("the document is gone: %v %+v", presetIDs(got.Presets), got.Providers)
	}
	if _, err := svc.Update(made.ID, extproviders.Patch{Name: ptrTo("Renamed")}); err != nil {
		t.Errorf("the account cannot be changed any more: %v", err)
	}
}

// A machine whose policy does not allow the setup applies nothing, whatever is in its list, and says why.
func TestThePolicyKeepsTheProvidersOut(t *testing.T) {
	m := newInstalled(t)
	m.allow.Setup, m.allow.Unmentioned = false, []string{hubproto.PolicyKeySetup}
	for _, state := range []string{hubproto.ProviderSent, hubproto.ProviderNotSent} {
		m.holds(machineDocument, state)
		m.h.apply()
		m.runner.Tick(context.Background())
		if list, _ := extProvidersFor(m.d).List(); len(list) != 0 {
			t.Fatalf("%s: applied: %+v", state, list)
		}
		if p, _ := m.explained(); p.State != providerPolicy || !p.PolicyUnset {
			t.Errorf("%s: %+v", state, p)
		}
		if len(safeFor(m.d).asks.Pending()) != 0 {
			t.Error("a secret was asked for")
		}
	}
	m.allow = hubproto.EnvAllow{Setup: true}
	m.holds(machineDocument, hubproto.ProviderNotSent)
	m.h.apply()
	if p, _ := m.explained(); p.State != providerOldHere {
		t.Errorf("not sent though the policy allows it: %+v", p)
	}
}

// Templates of a file somebody damaged leave the form as it was.
func TestBadTemplatesLeaveTheForm(t *testing.T) {
	m := newInstalled(t)
	m.holds(machineDocument, "")
	m.h.apply()
	before := m.registry()
	m.a.list(t, &hubproto.InstallationBlock{DocumentHash: "3f9c1a2b", ProviderPresets: []hubproto.InstallationPreset{{ID: "no-such", Hidden: true}, {ID: "x"}}})
	m.h.apply()
	if m.registry() != before {
		t.Error("the form changed")
	}
}
