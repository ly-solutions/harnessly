package hubproto

import (
	"encoding/json"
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
