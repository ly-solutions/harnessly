package installation

import (
	"maps"
	"regexp"
	"slices"

	"github.com/ly-solutions/harnessly/internal/hub/features/names"
)

var switchName = regexp.MustCompile(`^[a-z0-9][a-z0-9._:-]{0,99}$`)

var switchesSection = section{
	name: "switches",
	field: &field{kind: kindMap, doc: "Rollout switches when no row of the hub names them (docs/hub/rollout-switches.md).", known: names.Switches,
		key: func(name string) string {
			if switchName.MatchString(name) {
				return ""
			}
			return "not a name of a switch"
		},
		item: &field{kind: kindObject, short: "value", required: []string{"value"}, props: map[string]*field{
			"value": {kind: kindOnOff, doc: "The answer when no row speaks."},
			"mode": {kind: kindEnum, values: []string{ModeDefault}, def: ModeDefault,
				refuse: map[string]string{ModeLocked: "a switch cannot be locked: no level below the hub changes it, and a row of the hub always wins"},
				doc:    "Only default: a row of the hub always wins."},
		}}},
	load: func(p *parser, value any, d *Document) {
		var raw map[string]struct {
			Value bool `json:"value"`
		}
		decode(value, &raw)
		d.Switches = map[string]bool{}
		for _, name := range slices.Sorted(maps.Keys(raw)) {
			d.Switches[name] = raw[name].Value
			if !slices.Contains(names.Switches, name) {
				hint := "the names are in docs/hub/rollout-switches.md"
				if near := closest(name, names.Switches); near != "" {
					hint = "did you mean \"" + near + "\"?"
				}
				p.problems = append(p.problems, d.warning("switches."+name, "this hub asks for no such switch", hint))
			}
		}
	},
	warn: func(d *Document, h Hub) []Problem {
		var out []Problem
		for _, name := range slices.Sorted(maps.Keys(d.Switches)) {
			if v, ok := h.SwitchSeeds[name]; ok {
				out = append(out, d.warning("switches."+name, "not used: HUB_SWITCHES has a row for everyone that says "+word(v), "keep the switch in one place"))
			}
		}
		if d.Switches["connections-shared"] {
			if why := missing("safe", d, h); why != "" {
				out = append(out, d.warning("switches.connections-shared", "on cannot be served: "+why, ""))
			}
		}
		return out
	},
	explain: func(d *Document, h Hub) []Entry {
		list := slices.Clone(names.Switches)
		for name := range h.SwitchRows {
			if !slices.Contains(list, name) {
				list = append(list, name)
			}
		}
		if d != nil {
			for name := range d.Switches {
				if !slices.Contains(list, name) {
					list = append(list, name)
				}
			}
		}
		slices.Sort(list)
		out := make([]Entry, 0, len(list))
		for _, name := range list {
			e := Entry{Key: "switches." + name}
			if v, ok := h.SwitchSeeds[name]; ok {
				e.Layers = append(e.Layers, Layer{From: "HUB_SWITCHES (a row for everyone)", Value: word(v)})
			} else if v, ok := h.SwitchRows[name]; ok {
				e.Layers = append(e.Layers, Layer{From: "a row of the hub for everyone", Value: word(v)})
			}
			if d != nil {
				if v, ok := d.Switches[name]; ok {
					e.Layers = append(e.Layers, Layer{From: d.where("switches." + name), Value: word(v)})
				}
			}
			e.Layers = append(e.Layers, Layer{From: "built-in", Value: word(h.SwitchesBuiltin[name])})
			e.Value = e.Layers[0].Value
			if h.SwitchRows == nil {
				e.Notes = append(e.Notes, "rows of the hub win over it; --org <slug> reads those for everyone")
			} else if n := h.SwitchPersonal[name]; n > 0 {
				e.Notes = append(e.Notes, "the hub also has rows for single people or machines")
			}
			out = append(out, e)
		}
		return out
	},
}
