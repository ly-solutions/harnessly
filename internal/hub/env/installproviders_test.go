package env_test

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/env"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hub/installation"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

const providersDocument = `schemaVersion: 1
providers:
  - id: company-gateway
    title: {en: Company gateway, ru: Шлюз компании}
    preset: company-gateway
    api: openai
    baseUrl: https://llm.example.com/v1
    key: company-llm-key
    defaultModel: code-large
    models: [{id: code-large, label: Code Large, window: 200000}]
  - {id: compliance-llm, title: Compliance, mode: locked, api: anthropic, baseUrl: "https://compliance.example.com"}
providerPresets:
  - {id: company-gateway, title: Company gateway, api: openai, baseUrl: "https://llm.example.com/v1"}
  - {id: openrouter, hidden: true}
`

const (
	gatewayItem    = "builtin-installation-company-gateway"
	complianceItem = "builtin-installation-compliance-llm"
)

var providersAgent = []string{hubproto.FeatureEnvironment, hubproto.FeatureEnvSetup, hubproto.FeatureEnvApps, hubproto.FeatureEnvProviders,
	hubproto.FeatureEnvProvidersV2, hubproto.FeatureEnvInstallation, hubproto.FeatureEnvInstallPresets}

func without(features []string, gone ...string) []string {
	return slices.DeleteFunc(slices.Clone(features), func(f string) bool { return slices.Contains(gone, f) })
}

func providersOf(t *testing.T) (*installation.Document, []env.InstallationProvider) {
	t.Helper()
	doc, ps := installation.Parse([]byte(providersDocument), "installation.yaml")
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	var out []env.InstallationProvider
	for _, v := range doc.MachineProviders() {
		out = append(out, env.InstallationProvider{ID: v.ID, Title: v.Title, Locked: v.Locked, Place: v.Place, Source: v.Source})
	}
	return doc, out
}

// told is a hub that sends lists to one machine at a time.
type told struct {
	t    *testing.T
	a    acme
	deps env.PushDeps
}

func (h told) push(machineID string, features []string) *fakeLink {
	h.t.Helper()
	return h.pushTo(&fakeLink{id: machineID, status: "ok"}, features, "")
}

func (h told) pushTo(link *fakeLink, features []string, held string) *fakeLink {
	h.t.Helper()
	d := h.deps
	d.DB, d.Reg, d.Now, d.Every = h.a.s.DB, link, h.a.s.Clock.Now, time.Hour
	p := env.NewPusher(d)
	defer p.Close()
	p.Connected(link.id, hubproto.Hello{Features: features, EnvHash: held})
	if err := p.Push(context.Background()); err != nil {
		h.t.Fatal(err)
	}
	return link
}

func ids(set hubproto.EnvSet) string {
	var out []string
	for _, it := range set.Items {
		out = append(out, it.ItemID)
	}
	return strings.Join(out, " ")
}

func states(set hubproto.EnvSet) string {
	if set.Installation == nil {
		return "no block"
	}
	var out []string
	for _, p := range set.Installation.Providers {
		out = append(out, p.ID+"="+p.State)
	}
	return strings.Join(out, " ")
}

func TestAllHasEveryPart(t *testing.T) {
	v := reflect.ValueOf(env.All)
	for i := range v.NumField() {
		if v.Field(i).Kind() == reflect.Bool && !v.Field(i).Bool() {
			t.Errorf("All lacks %s: the sandbox and the machines this process has not heard from miss it", v.Type().Field(i).Name)
		}
	}
}

// The installation's providers reach the machines of every space, and bring nothing else of the environment with them.
func TestInstallationProvidersReachEveryMachine(t *testing.T) {
	a := newAcme(t)
	skill := a.item(t, "skill", "Ревью кода", map[string]any{"body": "Пиши коротко."})
	if code, _ := a.entry(t, a.anna, "org", a.org, skill, nil); code != 201 {
		t.Fatalf("entry: %d", code)
	}
	loose, _ := a.mallory.NewSpace("Без организации")
	doc, providers := providersOf(t)
	block := func(context.Context, string) (*hubproto.InstallationBlock, error) {
		return doc.Block(installation.Served{}), nil
	}
	both := gatewayItem + " " + complianceItem
	for _, c := range []struct {
		name, space, want string
		on                []string
	}{
		{"an organization with the environment", a.tenant, both + " " + skill, []string{"env"}},
		{"an organization without the environment", a.tenant, both, nil},
		{"a space without an organization", loose, both, []string{"env"}},
	} {
		who := a.anna
		if c.space == loose {
			who = a.mallory
		}
		hub := told{t, a, env.PushDeps{Features: env.StaticFeatures(c.on), Recommended: true, Apps: env.BuiltInApps(env.BuiltInAppSource{}, env.BuiltInAppSource{}),
			Installation: block, Providers: providers}}
		if c.space == loose {
			hub.deps.Install = env.InstallValues("https://boards.example.com", "") // the platform's apps are for organizations
		}
		link := hub.push(who.Machine(c.space, nil).MachineID, providersAgent)
		if link.count() != 1 {
			t.Errorf("%s: %d lists", c.name, link.count())
			continue
		}
		set := link.sent[0]
		got := map[string]hubproto.EnvItem{}
		for _, it := range set.Items {
			got[it.ItemID] = it
		}
		for _, id := range strings.Fields(c.want) {
			if _, ok := got[id]; !ok {
				t.Errorf("%s: no %s in %s", c.name, id, ids(set))
			}
			delete(got, id)
		}
		for id := range got {
			t.Errorf("%s: %s came too", c.name, id)
		}
		if set.Hash != hubproto.EnvSetHashWith(hubproto.EnvHash(set.Items), "", nil, set.Installation) {
			t.Errorf("%s: the hash is not the list's", c.name)
		}
		if states(set) != "company-gateway=sent compliance-llm=sent" || len(set.Installation.ProviderPresets) != 2 {
			t.Errorf("%s: the block: %s, %+v", c.name, states(set), set.Installation.ProviderPresets)
		}
		if err := set.Installation.Validate(); err != nil {
			t.Errorf("%s: a machine refuses the block: %v", c.name, err)
		}
		wire, _ := json.Marshal(set)
		if !strings.Contains(string(wire), `"key":"company-llm-key"`) || !strings.Contains(string(wire), `"modelInfo"`) {
			t.Errorf("%s: %s", c.name, wire)
		}

		// A machine whose policy does not allow the setup, or whose agent does not keep providers, gets none of them; one
		// that reads the block is told so.
		for _, features := range [][]string{without(providersAgent, hubproto.FeatureEnvProviders), without(providersAgent, hubproto.FeatureEnvSetup),
			{hubproto.FeatureEnvironment}, {hubproto.FeatureEnvironment, hubproto.FeatureEnvSetup}} {
			link := hub.push(who.Machine(c.space, nil).MachineID, features)
			for _, set := range link.sent {
				if strings.Contains(ids(set), "builtin-installation") {
					t.Errorf("%s, %v: %s", c.name, features, ids(set))
				}
				if s := states(set); s != "no block" && s != "company-gateway=notSent compliance-llm=notSent" {
					t.Errorf("%s, %v: %s", c.name, features, s)
				}
			}
		}
	}
}

// An agent of the first version gets a source it knows all of, under the hash it computes.
func TestAnOlderAgentGetsTheProviderWithoutTheNewKeys(t *testing.T) {
	a := newAcme(t)
	doc, providers := providersOf(t)
	block := func(context.Context, string) (*hubproto.InstallationBlock, error) {
		return doc.Block(installation.Served{}), nil
	}
	hub := told{t, a, env.PushDeps{Features: env.StaticFeatures(nil), Installation: block, Providers: providers}}
	link := hub.push(a.anna.Machine(a.tenant, nil).MachineID, without(providersAgent, hubproto.FeatureEnvProvidersV2, hubproto.FeatureEnvInstallPresets))
	if link.count() != 1 {
		t.Fatalf("%d lists", link.count())
	}
	set := link.sent[0]
	for _, it := range set.Items {
		if it.ItemID == gatewayItem && string(it.Source) != `{"api":"openai","baseUrl":"https://llm.example.com/v1","key":"company-llm-key","models":["code-large"]}` {
			t.Errorf("source: %s", it.Source)
		}
	}
	if set.Installation == nil || set.Installation.ProviderPresets != nil || set.Installation.Providers != nil {
		t.Errorf("the block has parts the agent does not know: %+v", set.Installation)
	}
	if set.Hash != hubproto.EnvSetHashWith(hubproto.EnvHash(set.Items), "", nil, set.Installation) {
		t.Error("the hash is of other sources than the sent ones")
	}
	// An organization's own provider says nothing new: its source travels as it is.
	own := a.item(t, "provider", "Шлюз", map[string]any{"api": "openai", "baseUrl": "https://own.example.com", "preset": "openrouter", "models": []string{"b", "a"}})
	if code, _ := a.entry(t, a.anna, "org", a.org, own, nil); code != 201 {
		t.Fatal(code)
	}
	var sources []string
	for _, features := range [][]string{providersAgent, without(providersAgent, hubproto.FeatureEnvProvidersV2, hubproto.FeatureEnvInstallPresets)} {
		hub := told{t, a, env.PushDeps{Features: env.StaticFeatures([]string{"env"})}}
		link := hub.push(a.anna.Machine(a.tenant, nil).MachineID, features)
		sources = append(sources, string(link.sent[0].Items[0].Source))
	}
	if sources[0] != sources[1] || sources[0] != `{"api":"openai","baseUrl":"https://own.example.com","models":["b","a"],"preset":"openrouter"}` {
		t.Errorf("an organization's provider: %v", sources)
	}
}

// Without a document the lists are what they were, for the newest agent too.
func TestWithoutADocumentNothingIsAdded(t *testing.T) {
	a := newAcme(t)
	loose, _ := a.mallory.NewSpace("Без организации")
	hub := told{t, a, env.PushDeps{Features: env.StaticFeatures([]string{"env"})}}
	if link := hub.push(a.mallory.Machine(loose, nil).MachineID, providersAgent); link.count() != 0 {
		t.Errorf("a space without an organization got %+v", link.sent[0])
	}
	if link := hub.push(a.anna.Machine(a.tenant, nil).MachineID, providersAgent); link.count() != 0 {
		t.Errorf("an empty organization got %+v", link.sent[0])
	}
	var none *installation.Document
	hub.deps.Installation = func(context.Context, string) (*hubproto.InstallationBlock, error) {
		return none.Block(installation.Served{}), nil
	}
	now := hub.push(a.anna.Machine(a.tenant, nil).MachineID, providersAgent)
	before := hub.push(a.anna.Machine(a.tenant, nil).MachineID, without(providersAgent, hubproto.FeatureEnvProvidersV2, hubproto.FeatureEnvInstallPresets))
	if now.sent[0].Hash != before.sent[0].Hash {
		t.Error("the new features alone change the hash")
	}
}

// A provider the document dropped is taken off the machines; the items an organization once gave are never taken off so.
func TestADroppedProviderLeavesTheMachine(t *testing.T) {
	a := newAcme(t)
	loose, _ := a.mallory.NewSpace("Без организации")
	_, providers := providersOf(t)
	for _, features := range [][]string{providersAgent, without(providersAgent, hubproto.FeatureEnvInstallation, hubproto.FeatureEnvInstallPresets)} {
		for _, space := range []string{loose, a.tenant} {
			who := a.anna
			if space == loose {
				who = a.mallory
			}
			hub := told{t, a, env.PushDeps{Features: env.StaticFeatures(nil), Providers: providers}}
			link := hub.push(who.Machine(space, nil).MachineID, features)
			if link.count() != 1 || len(link.sent[0].Items) != 2 {
				t.Fatalf("with the document: %+v", link.sent)
			}
			hub.deps.Providers = providers[1:]
			if hub.pushTo(link, features, link.sent[0].Hash); link.count() != 2 || ids(link.sent[1]) != complianceItem {
				t.Fatalf("one provider dropped: %+v", link.sent)
			}
			hub.deps.Providers = nil
			if hub.pushTo(link, features, link.sent[1].Hash); link.count() != 3 || len(link.sent[2].Items) != 0 {
				t.Fatalf("the section dropped: %+v", link.sent)
			}
			if hub.pushTo(link, features, link.sent[2].Hash); link.count() != 3 {
				t.Fatal("an empty list was sent again")
			}
		}
	}

	skill := a.item(t, "skill", "Ревью", map[string]any{"body": "Пиши коротко."})
	if code, _ := a.entry(t, a.anna, "org", a.org, skill, nil); code != 201 {
		t.Fatal(code)
	}
	hub := told{t, a, env.PushDeps{Features: env.StaticFeatures([]string{"env"})}}
	link := hub.push(a.anna.Machine(a.tenant, nil).MachineID, providersAgent)
	hub.deps.Features, hub.deps.Providers = env.StaticFeatures(nil), providers
	if hub.pushTo(link, providersAgent, link.sent[0].Hash); link.count() != 1 {
		t.Fatalf("the organization's items were taken away with the environment: %+v", link.sent[1])
	}
}

// A platform's app on the machine is not an organization's item: without the address of its service the machine still
// hears what the document says now, and lets go of what it dropped.
func TestAWithdrawnAppDoesNotStopTheDocument(t *testing.T) {
	a := newAcme(t)
	_, providers := providersOf(t)
	checks := true
	block := func(context.Context, string) (*hubproto.InstallationBlock, error) {
		text := "schemaVersion: 1\nmachines: {memory: on}\n"
		if checks {
			text += "checks: [{id: vpn, title: VPN, check: 'exit 0'}]\n"
		}
		doc, ps := installation.Parse([]byte(text), "installation.yaml")
		if len(ps) > 0 {
			t.Fatal(ps)
		}
		return doc.Block(installation.Served{Memory: true}), nil
	}
	features := append(slices.Clone(providersAgent), hubproto.FeatureEnvInstallChecks)
	hub := told{t, a, env.PushDeps{Features: env.StaticFeatures(nil), Installation: block, Providers: providers,
		Apps: env.BuiltInApps(env.BuiltInAppSource{}, env.BuiltInAppSource{}), Install: env.InstallValues("https://boards.example.com", "")}}
	link := hub.push(a.anna.Machine(a.tenant, nil).MachineID, features)
	if link.count() != 1 || !strings.Contains(ids(link.sent[0]), "builtin-app-boards") || len(link.sent[0].Installation.Checks) != 1 {
		t.Fatalf("with the app: %+v", link.sent)
	}
	hub.deps.Install, hub.deps.Providers, checks = nil, providers[1:], false
	if hub.pushTo(link, features, link.sent[0].Hash); link.count() != 2 || ids(link.sent[1]) != complianceItem || len(link.sent[1].Installation.Checks) != 0 {
		t.Fatalf("without the address and one provider: %+v", link.sent[1:])
	}

	hub.deps.Install, hub.deps.Providers, checks = env.InstallValues("https://boards.example.com", ""), providers, true
	link = hub.push(a.anna.Machine(a.tenant, nil).MachineID, features)
	hub.deps.Install, hub.deps.Providers, checks = nil, nil, false
	if hub.pushTo(link, features, link.sent[0].Hash); link.count() != 2 || ids(link.sent[1]) != "" || len(link.sent[1].Installation.Checks) != 0 {
		t.Fatalf("without the address, providers and checks: %+v", link.sent[1:])
	}
}

func TestDeliveryKnowsTheInstallationProviders(t *testing.T) {
	a := newAcme(t)
	m := a.anna.Machine(a.tenant, nil)
	doc, providers := providersOf(t)
	block := func(context.Context, string) (*hubproto.InstallationBlock, error) {
		return doc.Block(installation.Served{}), nil
	}
	hub := told{t, a, env.PushDeps{Features: env.StaticFeatures([]string{"env"}), Installation: block, Providers: providers}}
	first := without(providersAgent, hubproto.FeatureEnvProvidersV2, hubproto.FeatureEnvInstallPresets)
	for _, features := range [][]string{providersAgent, first, without(first, hubproto.FeatureEnvInstallation), without(first, hubproto.FeatureEnvProviders)} {
		hash := hub.push(m.MachineID, features).sent[0].Hash
		current, forget := env.DeliveryFor(t, a.s.DB, a.org, a.tenant, m.MachineID, features, block, providers...)
		if !current(hash) {
			t.Errorf("%v: the list the hub sends is not called current", features)
		}
		if forget(); !current(hash) {
			t.Errorf("%v: nor of a machine this process has not heard from", features)
		}
	}
	current, _ := env.DeliveryFor(t, a.s.DB, a.org, a.tenant, m.MachineID, providersAgent, block, providers...)
	if err := a.s.DB.S().SetEnvBuiltinOff(context.Background(), a.anna.ID, gatewayItem, true, a.s.Clock.Now()); err != nil {
		t.Fatal(err)
	}
	after, _ := env.DeliveryFor(t, a.s.DB, a.org, a.tenant, m.MachineID, providersAgent, block, providers...)
	hash := hub.push(m.MachineID, providersAgent).sent[0].Hash
	if current(hash) || !after(hash) {
		t.Error("the owner's switch is not a part of what the machine should hold")
	}
}

// A person switches a provider off once: it leaves all their machines, in every space, and stays on everybody else's.
func TestAPersonSwitchesAnInstallationProviderOff(t *testing.T) {
	a := newAcme(t, hubtest.Env("HUB_INSTALLATION", providersDocument), hubtest.Env("HUB_BOARDS_URL", "https://boards.example"),
		hubtest.Env("HUB_BOARDS_TOKEN", "boards-token"), hubtest.Env("HUB_ENV_RECOMMENDED", "on"))
	doc, providers := providersOf(t)
	block := func(context.Context, string) (*hubproto.InstallationBlock, error) {
		return doc.Block(installation.Served{}), nil
	}
	hub := told{t, a, env.PushDeps{Features: env.StaticFeatures([]string{"env"}), Installation: block, Providers: providers}}
	loose, _ := a.vera.NewSpace("Своё")
	mine := map[string]string{"team": a.vera.Machine(a.tenant, nil).MachineID, "second": a.vera.Machine(a.tenant, nil).MachineID, "loose": a.vera.Machine(loose, nil).MachineID}
	his := a.boris.Machine(a.tenant, nil).MachineID
	holds := func(machine string) (hubproto.EnvSet, bool) {
		t.Helper()
		link := hub.push(machine, providersAgent)
		if link.count() == 0 {
			t.Fatal("nothing was sent")
		}
		return link.sent[0], strings.Contains(ids(link.sent[0]), gatewayItem)
	}

	var me env.MeResponse
	a.vera.Do("GET", "/api/me/env?space="+a.tenant, nil).JSON(&me)
	seen := map[string]env.MeItem{}
	for _, it := range me.Items {
		seen[it.ItemID] = it
	}
	if g, c := seen[gatewayItem], seen[complianceItem]; !g.CanToggle || g.Off || g.Name != "Шлюз компании" || c.CanToggle || !c.Pinned {
		t.Fatalf("the person's environment: %+v, %+v", g, c)
	}

	put := func(p *hubtest.Person, item, space string, off bool) hubtest.Resp {
		return p.Do("PUT", "/api/me/env/"+item+"?space="+space, map[string]any{"off": off})
	}
	if r := put(a.vera, gatewayItem, a.tenant, true); r.Code != 200 || !strings.Contains(r.String(), `"off":true`) {
		t.Fatalf("off: %s", r)
	}
	for name, id := range mine {
		if set, on := holds(id); on || states(set) != "company-gateway=off compliance-llm=sent" {
			t.Errorf("her machine %s still holds it: %s", name, states(set))
		}
	}
	if _, on := holds(his); !on {
		t.Error("another person's machine lost it")
	}
	a.vera.Do("GET", "/api/me/env?space="+a.tenant, nil).JSON(&me)
	for _, it := range me.Items {
		if it.ItemID == gatewayItem && (!it.Off || !it.CanToggle) {
			t.Errorf("switched off: %+v", it)
		}
	}
	// Back on from a space where there is no environment to look at: the choice is the person's, not a space's.
	if r := put(a.vera, gatewayItem, loose, false); r.Code != 200 {
		t.Fatalf("on: %s", r)
	}
	for name, id := range mine {
		if _, on := holds(id); !on {
			t.Errorf("her machine %s did not get it back", name)
		}
	}

	for _, space := range []string{a.tenant, loose} {
		if r := put(a.vera, complianceItem, space, true); r.Code != 409 || r.Detail("reason") != "locked" {
			t.Errorf("a locked provider: %s", r)
		}
	}
	if r := put(a.vera, "builtin-installation-no-such", loose, true); r.Code != 404 {
		t.Errorf("a provider the document does not have: %s", r)
	}
	if r := put(a.vera, gatewayItem, "no-such-space", true); r.Code != 404 {
		t.Errorf("an unknown space: %s", r)
	}
	// The other built-in items are switched elsewhere, and the refusal says where.
	if r := put(a.vera, "builtin-app-boards", a.tenant, true); r.Code != 409 || r.Detail("reason") != "built_in" || !strings.Contains(r.String(), "в «Приложениях»") {
		t.Errorf("an app: %s", r)
	}
	if r := put(a.vera, "builtin-context7", a.tenant, true); r.Code != 409 || r.Detail("reason") != "built_in" || strings.Contains(r.String(), "Приложениях") || !strings.Contains(r.String(), "групп") {
		t.Errorf("a plugin of the platform's group: %s", r)
	}
}

// The organization sees the installation's providers in its layer and changes nothing of them.
func TestTheOrganizationReadsTheInstallationProviders(t *testing.T) {
	a := newAcme(t, hubtest.Env("HUB_INSTALLATION", providersDocument))
	var row env.EntryItem
	for _, it := range layer(a.layers(t, a.anna, ""), "org", a.org).Items {
		if it.ItemID == complianceItem {
			row = it
		}
	}
	if row.LockedReason == nil || *row.LockedReason != "built_in" || !row.Pinned || row.Kind != "provider" {
		t.Fatalf("row: %+v", row)
	}
	if r := a.anna.Do("PATCH", a.url("/catalog/"+gatewayItem), map[string]any{"name": "Наш"}); r.Code != 409 {
		t.Errorf("renamed: %s", r)
	}
	if code, _ := a.entry(t, a.dina, "tenant", a.tenant, gatewayItem, map[string]any{"enabled": false}); code != 409 {
		t.Errorf("switched off for a tenant: %d", code)
	}
	// An organization's provider may name a template of the document, and only one there is.
	src := map[string]any{"api": "openai", "baseUrl": "https://llm.example.com/v1", "preset": "company-gateway", "models": []string{"small", "large"},
		"defaultModel": "large", "modelInfo": []any{map[string]any{"id": "large", "window": 100000}}, "texts": map[string]any{"title": map[string]any{"en": "Ours"}}}
	id := a.item(t, "provider", "Наш шлюз", src)
	src["preset"] = "no-such"
	if r := a.anna.Do("POST", a.url("/catalog"), map[string]any{"kind": "provider", "name": "X", "source": src}); r.Code != 400 || r.Detail("field") != "source.preset" {
		t.Errorf("an unknown template: %s", r)
	}
	src["preset"], src["order"] = "", 1
	if r := a.anna.Do("POST", a.url("/catalog"), map[string]any{"kind": "provider", "name": "X", "source": src}); r.Code != 400 || r.Detail("field") != "source.order" {
		t.Errorf("a place among the installation's: %s", r)
	}
	if id == "" {
		t.Error("no item")
	}
}

// «Проверить» tries the whole list of a layer: the providers are in it.
func TestTheSandboxHasTheProviders(t *testing.T) {
	a := newAcme(t, hubtest.Env("HUB_INSTALLATION", providersDocument))
	ok := "ok"
	box := setupAgent(t, a, a.anna, a.tenant, withSetup, &ok)
	if r := a.anna.Do("POST", a.url("/env/try"), map[string]any{"layer": "org", "scopeId": a.org}); r.Code != 202 {
		t.Fatalf("try: %s", r)
	}
	calls := box.Calls(hubproto.OpEnvRun)
	raw, _ := json.Marshal(calls[0].Params)
	if len(calls) != 1 || !strings.Contains(string(raw), gatewayItem) || !strings.Contains(string(raw), complianceItem) {
		t.Fatalf("the run: %s", raw)
	}
}
