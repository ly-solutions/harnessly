package hubproto

import (
	"encoding/json"
	"strings"
	"testing"
)

func block() *InstallationBlock {
	return &InstallationBlock{Source: "installation.yaml", DocumentHash: "3f9c1a2b", Defaults: map[string]MachineDefault{
		DefaultSafe:     {Value: ValueHub, From: FromBuiltin, ApplyTo: ApplyNew},
		DefaultMessages: {Value: ValueOn, From: FromInstallation, ApplyTo: ApplyNew, Approve: ApproveOthers},
	}}
}

// The values are those of the version before the block: a machine that gets none keeps the hash it holds.
func TestEnvSetHashWithoutInstallationIsAsBefore(t *testing.T) {
	items := EnvHash([]EnvItem{{ItemID: "i1", Kind: "skill", Name: "n", Layer: "org", Source: json.RawMessage(`{"body":"x"}`)}})
	const plain, full = "2607d6d37f87361128a27ad68083f70db8040487375a36354a41256f28b5f689", "7d9b2fdb5f8fb6fb3c945bfd0d5bf58e9f90c51bc96ae035a46aafd11c5c2933"
	for _, empty := range []*InstallationBlock{nil, {}, {Source: "installation.yaml", DocumentHash: "3f9c1a2b"}} {
		if got := EnvSetHashWith(items, "", nil, empty); got != plain {
			t.Errorf("the hash of a plain list moved: %s", got)
		}
		if got := EnvSetHashWith(items, AppsConsentAuto, &LinkSettings{StandDomain: "preview.example.com"}, empty); got != full {
			t.Errorf("the hash of a list with the rule and the links moved: %s", got)
		}
	}
	raw, _ := json.Marshal(EnvSet{Rev: 1, Hash: plain, Items: []EnvItem{}})
	if string(raw) != `{"rev":1,"hash":"`+plain+`","items":[]}` {
		t.Errorf("the message of a list without the block: %s", raw)
	}
}

func TestEveryFieldOfTheInstallationIsInTheHash(t *testing.T) {
	seen := map[string]string{EnvSetHashWith("abc", "", nil, nil): "no block", EnvSetHashWith("abc", "", nil, block()): "the block"}
	change := func(name string, f func(b *InstallationBlock, d *MachineDefault)) {
		b := block()
		d := b.Defaults[DefaultMessages]
		f(b, &d)
		b.Defaults[DefaultMessages] = d
		h := EnvSetHashWith("abc", "", nil, b)
		if other, dup := seen[h]; dup {
			t.Errorf("%s does not change the hash of %s", name, other)
		}
		seen[h] = name
	}
	change("source", func(b *InstallationBlock, _ *MachineDefault) { b.Source = "other.yaml" })
	change("documentHash", func(b *InstallationBlock, _ *MachineDefault) { b.DocumentHash = "00000000" })
	change("value", func(_ *InstallationBlock, d *MachineDefault) { d.Value = ValueOff })
	change("from", func(_ *InstallationBlock, d *MachineDefault) { d.From = FromBuiltin })
	change("locked", func(_ *InstallationBlock, d *MachineDefault) { d.Locked = true })
	change("applyTo", func(_ *InstallationBlock, d *MachineDefault) { d.ApplyTo = ApplyAll })
	change("approve", func(_ *InstallationBlock, d *MachineDefault) { d.Approve = ApproveNone })
	change("reason", func(_ *InstallationBlock, d *MachineDefault) { d.Reason = ReasonNotServed })
	change("a key", func(b *InstallationBlock, _ *MachineDefault) { delete(b.Defaults, DefaultSafe) })
}

func providersBlock() *InstallationBlock {
	order := 5
	return &InstallationBlock{Source: "installation.yaml", DocumentHash: "3f9c1a2b",
		ProviderPresets: []InstallationPreset{
			{ID: "regional-llm", Title: Text{En: "Regional LLM", Ru: "Региональная LLM"}, Description: Text{En: "In the region"}, Order: &order,
				API: "openai", BaseURL: "https://llm.region.example.com/v1", KeyURL: "https://llm.region.example.com/keys", DefaultModel: "region-1",
				Models: []ModelInfo{{ID: "region-1", Label: "Region 1", Window: 200000, Efforts: []string{"low"}, EffortKnown: true, DefaultEffort: "low", InPrice: 1, OutPrice: 2}}},
			{ID: "openrouter", Hidden: true},
		},
		Providers: []InstallationProvider{{ID: "company-gateway", Title: Text{En: "Company gateway"}, State: ProviderSent}}}
}

// Every field that travels is in the hash, however deep it is: one that is not would never reach a machine that holds
// the list already.
func TestEveryFieldOfTheProvidersIsInTheHash(t *testing.T) {
	seen := map[string]string{EnvSetHashWith("abc", "", nil, providersBlock()): "the block"}
	change := func(name string, f func(b *InstallationBlock)) {
		b := providersBlock()
		f(b)
		h := EnvSetHashWith("abc", "", nil, b)
		if other, dup := seen[h]; dup {
			t.Errorf("%s does not change the hash of %s", name, other)
		}
		seen[h] = name
	}
	zero := 0
	change("no presets", func(b *InstallationBlock) { b.ProviderPresets = nil })
	change("no providers", func(b *InstallationBlock) { b.Providers = nil })
	change("preset.id", func(b *InstallationBlock) { b.ProviderPresets[0].ID = "x" })
	change("preset.hidden", func(b *InstallationBlock) { b.ProviderPresets[0].Hidden = true })
	change("preset.title.en", func(b *InstallationBlock) { b.ProviderPresets[0].Title.En = "x" })
	change("preset.title.ru", func(b *InstallationBlock) { b.ProviderPresets[0].Title.Ru = "x" })
	change("preset.description", func(b *InstallationBlock) { b.ProviderPresets[0].Description.Ru = "x" })
	change("preset.order", func(b *InstallationBlock) { b.ProviderPresets[0].Order = nil })
	change("preset.order 0", func(b *InstallationBlock) { b.ProviderPresets[0].Order = &zero })
	change("preset.api", func(b *InstallationBlock) { b.ProviderPresets[0].API = "anthropic" })
	change("preset.baseUrl", func(b *InstallationBlock) { b.ProviderPresets[0].BaseURL = "x" })
	change("preset.keyUrl", func(b *InstallationBlock) { b.ProviderPresets[0].KeyURL = "x" })
	change("preset.defaultModel", func(b *InstallationBlock) { b.ProviderPresets[0].DefaultModel = "x" })
	change("model.id", func(b *InstallationBlock) { b.ProviderPresets[0].Models[0].ID = "x" })
	change("model.label", func(b *InstallationBlock) { b.ProviderPresets[0].Models[0].Label = "x" })
	change("model.window", func(b *InstallationBlock) { b.ProviderPresets[0].Models[0].Window = 1 })
	change("model.efforts", func(b *InstallationBlock) { b.ProviderPresets[0].Models[0].Efforts = nil })
	change("model.effortKnown", func(b *InstallationBlock) { b.ProviderPresets[0].Models[0].EffortKnown = false })
	change("model.defaultEffort", func(b *InstallationBlock) { b.ProviderPresets[0].Models[0].DefaultEffort = "" })
	change("model.inPrice", func(b *InstallationBlock) { b.ProviderPresets[0].Models[0].InPrice = 3 })
	change("model.outPrice", func(b *InstallationBlock) { b.ProviderPresets[0].Models[0].OutPrice = 3 })
	change("provider.id", func(b *InstallationBlock) { b.Providers[0].ID = "x" })
	change("provider.title", func(b *InstallationBlock) { b.Providers[0].Title.Ru = "x" })
	change("provider.locked", func(b *InstallationBlock) { b.Providers[0].Locked = true })
	change("provider.state", func(b *InstallationBlock) { b.Providers[0].State = ProviderOff })
}

func TestProvidersOfTheInstallationValidate(t *testing.T) {
	if b := providersBlock(); b.Validate() != nil || b.Empty() {
		t.Fatalf("a good block: %v, empty %v", b.Validate(), b.Empty())
	}
	for name, spoil := range map[string]func(b *InstallationBlock){
		"an id with a slash":   func(b *InstallationBlock) { b.ProviderPresets[0].ID = "../x" },
		"a preset twice":       func(b *InstallationBlock) { b.ProviderPresets[1].ID = b.ProviderPresets[0].ID },
		"a title of two lines": func(b *InstallationBlock) { b.ProviderPresets[0].Title.En = "a\nb" },
		"a long title":         func(b *InstallationBlock) { b.ProviderPresets[0].Title.Ru = strings.Repeat("ы", MaxTitle+1) },
		"a long description": func(b *InstallationBlock) {
			b.ProviderPresets[0].Description.En = strings.Repeat("a", MaxDescription+1)
		},
		"too many models":             func(b *InstallationBlock) { b.ProviderPresets[0].Models = make([]ModelInfo, MaxDescribedModels+1) },
		"too many presets":            func(b *InstallationBlock) { b.ProviderPresets = make([]InstallationPreset, MaxInstallationPresets+1) },
		"too many providers":          func(b *InstallationBlock) { b.Providers = make([]InstallationProvider, MaxInstallationProviders+1) },
		"a provider twice":            func(b *InstallationBlock) { b.Providers = append(b.Providers, b.Providers[0]) },
		"a provider's unknown state":  func(b *InstallationBlock) { b.Providers[0].State = "maybe" },
		"a provider's escape in text": func(b *InstallationBlock) { b.Providers[0].Title.En = "a\x1b[31m" },
	} {
		b := providersBlock()
		spoil(b)
		if b.Validate() == nil {
			t.Errorf("%s was taken", name)
		}
	}
	if !(Text{Ru: strings.Repeat("ы", MaxTitle)}).Fits(MaxTitle) {
		t.Error("the limit counts bytes, not characters")
	}
}

func TestInstallationValidate(t *testing.T) {
	if err := block().Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (*InstallationBlock)(nil).Validate(); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]map[string]MachineDefault{
		"a variable":       {"RUNTIME_SECRETS_MODE": {Value: ValueHub, From: FromBuiltin, ApplyTo: ApplyNew}},
		"auto":             {DefaultSafe: {Value: "auto", From: FromBuiltin, ApplyTo: ApplyNew}},
		"another's value":  {DefaultMemory: {Value: ValueHub, From: FromBuiltin, ApplyTo: ApplyNew}},
		"no source":        {DefaultMemory: {Value: ValueOn, ApplyTo: ApplyNew}},
		"no applyTo":       {DefaultMemory: {Value: ValueOn, From: FromBuiltin}},
		"approve":          {DefaultMemory: {Value: ValueOn, From: FromBuiltin, ApplyTo: ApplyNew, Approve: ApproveNone}},
		"reason":           {DefaultMemory: {Value: ValueOn, From: FromBuiltin, ApplyTo: ApplyNew, Reason: "why"}},
		"a locked profile": {DefaultProfile: {Value: ValueOn, From: FromInstallation, ApplyTo: ApplyNew, Locked: true}},
	} {
		if (&InstallationBlock{Defaults: bad}).Validate() == nil {
			t.Errorf("%s was taken", name)
		}
	}
	if (&InstallationBlock{Source: "a\nb"}).Validate() == nil || (&InstallationBlock{DocumentHash: "../x"}).Validate() == nil {
		t.Error("a source with a line break or a hash that is none was taken")
	}
}
