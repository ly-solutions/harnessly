package installation

import (
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// ValueAuto is the document's «when the hub can serve it»; the hub resolves it for each machine (Block).
const ValueAuto = "auto"

// Machines are the defaults a machine takes from the hub. A key the document does not name is nil: the built-in value.
type Machines struct {
	Safe     *Setting `json:"safe,omitempty"`
	Memory   *Setting `json:"memory,omitempty"`
	Messages *Setting `json:"messages,omitempty"`
	Profile  *Setting `json:"profile,omitempty"`
}

// builtinMachines are the values without a document. Only a machine registered by a version that knows them takes them.
var builtinMachines = map[string]Setting{
	hubproto.DefaultSafe:     {Value: ValueAuto, Mode: ModeDefault, ApplyTo: hubproto.ApplyNew},
	hubproto.DefaultMemory:   {Value: ValueAuto, Mode: ModeDefault, ApplyTo: hubproto.ApplyNew},
	hubproto.DefaultMessages: {Value: ValueAuto, Mode: ModeDefault, ApplyTo: hubproto.ApplyNew, Approve: hubproto.ApproveOthers},
	hubproto.DefaultProfile:  {Value: hubproto.ValueOff, Mode: ModeDefault, ApplyTo: hubproto.ApplyNew},
}

func settingField(doc string, values []string, more map[string]*field) *field {
	f := &field{kind: kindObject, short: "value", doc: doc, required: []string{"value"}, props: map[string]*field{
		"value": {kind: kindEnum, values: values, doc: "The value itself; the short form of the whole setting."},
		"mode": {kind: kindEnum, values: []string{ModeDefault, ModeLocked}, def: ModeDefault,
			doc: "locked: a machine whose own setting differs shows a failing check that names it."},
		"applyTo": {kind: kindEnum, values: []string{hubproto.ApplyNew, hubproto.ApplyAll}, def: hubproto.ApplyNew,
			doc: "new: machines registered from now on. all: the ones that exist already as well."},
	}}
	for name, m := range more {
		f.props[name] = m
	}
	return f
}

var machinesSection = section{
	name: "machines",
	field: &field{kind: kindObject, doc: "What a machine does unless its own environment says otherwise.", props: map[string]*field{
		hubproto.DefaultSafe: settingField("Where a machine keeps the person's secrets: the hub's safe or its own file.",
			[]string{ValueAuto, hubproto.ValueHub, hubproto.ValueLocal}, nil),
		hubproto.DefaultMemory: settingField("The agents' memory on all of the person's machines.",
			[]string{ValueAuto, hubproto.ValueOn, hubproto.ValueOff}, nil),
		hubproto.DefaultMessages: settingField("Messages between the agents of different machines.",
			[]string{ValueAuto, hubproto.ValueOn, hubproto.ValueOff}, map[string]*field{
				"approve": {kind: kindEnum, values: []string{hubproto.ApproveOthers, hubproto.ApproveNone}, def: hubproto.ApproveOthers,
					doc: "others: a message of another person's agent waits for the machine's owner. none: nothing waits."},
			}),
		hubproto.DefaultProfile: settingField("The agents' profile (settings, skills, hooks, rules) on all of the person's machines.",
			[]string{hubproto.ValueOn, hubproto.ValueOff}, nil),
	}},
	load: func(p *parser, value any, d *Document) {
		decode(value, &d.Machines)
		if s := d.Machines.Profile; s != nil && s.Value == hubproto.ValueOn && s.Locked() {
			p.bad(max(d.Line("machines.profile.mode"), d.Line("machines.profile")), "machines.profile.mode",
				"on cannot be locked: the profile carries hooks that run code, so a person can always turn it off", "remove mode: locked, or write value: off")
		}
	},
	warn:    warnMachines,
	explain: explainMachines,
}

// Machine is the setting of a key of hubproto.MachineDefaultKeys, and whether the document names it.
func (d *Document) Machine(key string) (Setting, bool) {
	if d != nil {
		named := map[string]*Setting{hubproto.DefaultSafe: d.Machines.Safe, hubproto.DefaultMemory: d.Machines.Memory,
			hubproto.DefaultMessages: d.Machines.Messages, hubproto.DefaultProfile: d.Machines.Profile}[key]
		if named != nil {
			return *named, true
		}
	}
	return builtinMachines[key], false
}

// Served is what the hub can do for the machines of one organization (or of a space outside any).
type Served struct {
	// Safe: a safe server is configured and the organization's flag secrets.vault is on.
	Safe bool
	// Memory is HUB_MEMORY_SYNC, Messages HUB_PEERS.
	Memory, Messages bool
}

// resolve makes what travels of a setting: `auto` becomes what the hub serves, and a value the hub cannot serve keeps
// the operator's word and says so.
func resolve(key string, s Setting, served Served) hubproto.MachineDefault {
	can := map[string]bool{hubproto.DefaultSafe: served.Safe, hubproto.DefaultMemory: served.Memory,
		hubproto.DefaultMessages: served.Messages, hubproto.DefaultProfile: served.Safe}[key]
	on, off := hubproto.ValueOn, hubproto.ValueOff
	if key == hubproto.DefaultSafe {
		on, off = hubproto.ValueHub, hubproto.ValueLocal
	}
	out := hubproto.MachineDefault{Value: s.Value, Locked: s.Locked(), ApplyTo: s.ApplyTo, Approve: s.Approve}
	if s.Value == ValueAuto {
		out.Value = off
		if can {
			out.Value = on
		}
	}
	if !can && (s.Value == ValueAuto || s.Value == on) {
		out.Reason = hubproto.ReasonNotServed
	}
	return out
}

// Block is what a machine is sent of the document, for an organization the hub serves this way. Without a document it
// holds the built-in values, which existing machines leave alone. What became of the providers, and which checks are for
// the machine, is each machine's own and is settled where its list is made (internal/hub/env).
func (d *Document) Block(served Served) *hubproto.InstallationBlock {
	b := &hubproto.InstallationBlock{Defaults: map[string]hubproto.MachineDefault{}}
	if d != nil {
		b.Source, b.DocumentHash = d.Source, d.ShortHash()
		b.ProviderPresets = d.MachinePresets()
		b.Checks = d.MachineChecks()
	}
	for _, key := range hubproto.MachineDefaultKeys {
		s, named := d.Machine(key)
		v := resolve(key, s, served)
		v.From = hubproto.FromBuiltin
		if named {
			v.From = hubproto.FromInstallation
		}
		b.Defaults[key] = v
	}
	return b
}

// missing says what the hub lacks to serve a key, "" for nothing.
func missing(key string, d *Document, h Hub) string {
	switch key {
	case hubproto.DefaultSafe, hubproto.DefaultProfile:
		if !h.SafeServer {
			return "the hub has no safe: set HUB_SECRETS_VAULT_ADDR (docs/safe.md)"
		}
		if !explainFeature(d, h, featureVault).on() {
			return "the flag secrets.vault is off: add secrets.vault: on under features"
		}
	case hubproto.DefaultMemory:
		if !h.Memory {
			return "the hub keeps no memory: set HUB_MEMORY_SYNC=on"
		}
	case hubproto.DefaultMessages:
		if !h.Peers {
			return "the hub carries no messages: set HUB_PEERS=on"
		}
	}
	return ""
}

func warnMachines(d *Document, h Hub) []Problem {
	var out []Problem
	for _, key := range hubproto.MachineDefaultKeys {
		s, named := d.Machine(key)
		if !named || s.Value != hubproto.ValueOn && s.Value != hubproto.ValueHub {
			continue
		}
		if why := missing(key, d, h); why != "" {
			out = append(out, d.warning("machines."+key, s.Value+" cannot be served: "+why, ""))
		}
	}
	return out
}

func explainMachines(d *Document, h Hub) []Entry {
	served := Served{Safe: missing(hubproto.DefaultSafe, d, h) == "", Memory: h.Memory, Messages: h.Peers}
	var out []Entry
	for _, key := range hubproto.MachineDefaultKeys {
		s, named := d.Machine(key)
		v := resolve(key, s, served)
		e := Entry{Key: "machines." + key, Value: v.Value, Locked: v.Locked}
		if named {
			e.Layers = append(e.Layers, Layer{From: d.where("machines." + key), Value: s.Value})
		}
		e.Layers = append(e.Layers, Layer{From: "built-in", Value: builtinMachines[key].Value})
		if v.Reason != "" {
			e.Notes = append(e.Notes, missing(key, d, h))
		}
		if v.Approve != "" && v.Value == hubproto.ValueOn {
			e.Notes = append(e.Notes, "messages that wait for the machine's owner: "+map[string]string{
				hubproto.ApproveOthers: "those of other people", hubproto.ApproveNone: "none"}[v.Approve])
		}
		if v.ApplyTo == hubproto.ApplyAll {
			e.Notes = append(e.Notes, "taken by every machine without a line of its own")
		} else {
			e.Notes = append(e.Notes, "taken by machines registered from now on; the ones that exist already stay as they are")
		}
		out = append(out, e)
	}
	return out
}
