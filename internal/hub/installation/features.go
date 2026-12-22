package installation

import (
	"maps"
	"slices"

	"github.com/ly-solutions/harnessly/internal/hub/features/names"
)

const featureVault = "secrets.vault"

// Flag is an organizations' flag: on or off, for one that has not chosen, or (Locked) whatever it chose.
type Flag struct {
	On     bool `json:"value"`
	Locked bool `json:"locked,omitempty"`
}

var flagNames = slices.Concat(names.Features, names.EnvApps)

var featuresSection = section{
	name: "features",
	field: &field{kind: kindMap, doc: "Flags of the organizations (docs/hub/api.md, «Feature flags»).", known: flagNames,
		key: func(name string) string {
			if names.KnownFeature(name) {
				return ""
			}
			return "the hub has no such flag"
		},
		item: &field{kind: kindObject, short: "value", required: []string{"value"}, props: map[string]*field{
			"value": {kind: kindOnOff, doc: "What an organization that has not chosen gets."},
			"mode": {kind: kindEnum, values: []string{ModeDefault, ModeLocked}, def: ModeDefault,
				doc: "locked: an organization cannot change the flag."},
		}}},
	load: func(_ *parser, value any, d *Document) {
		var raw map[string]struct {
			Value bool   `json:"value"`
			Mode  string `json:"mode"`
		}
		decode(value, &raw)
		d.Features = map[string]Flag{}
		for name, f := range raw {
			d.Features[name] = Flag{On: f.Value, Locked: f.Mode == ModeLocked}
		}
	},
	warn: func(d *Document, h Hub) []Problem {
		var out []Problem
		for _, name := range slices.Sorted(maps.Keys(d.Features)) {
			f := d.Features[name]
			by := ""
			if v, ok := h.FeaturesForce[name]; ok {
				by = "HUB_FEATURES_FORCE says " + word(v)
			} else if v := h.FeaturesFixed[name]; v != "" {
				by = v + " puts it on for every organization"
			} else if v, ok := h.FeaturesDefault[name]; ok && !f.Locked {
				by = "HUB_FEATURES_DEFAULT says " + word(v)
			}
			if by != "" {
				out = append(out, d.warning("features."+name, "not used: "+by, "keep the flag in one place"))
			}
		}
		return out
	},
	explain: func(d *Document, h Hub) []Entry {
		out := make([]Entry, 0, len(flagNames))
		for _, name := range flagNames {
			out = append(out, explainFeature(d, h, name))
		}
		return out
	},
}

// explainFeature is what an organization has: h.Org's when there is one, else one that has not chosen.
func explainFeature(d *Document, h Hub, name string) Entry {
	e := Entry{Key: "features." + name}
	add := func(from string, on, there bool) {
		if there {
			e.Layers = append(e.Layers, Layer{From: from, Value: word(on)})
		}
	}
	add(h.FeaturesFixed[name], true, h.FeaturesFixed[name] != "")
	v, ok := h.FeaturesForce[name]
	add("HUB_FEATURES_FORCE", v, ok)
	e.Locked = len(e.Layers) > 0
	var f Flag
	var named bool
	if d != nil {
		f, named = d.Features[name]
	}
	if named && f.Locked {
		add(d.where("features."+name), f.On, true)
		e.Locked = true
	}
	v, ok = h.OrgFeatures[name]
	add("organization "+h.Org, v, ok)
	v, ok = h.FeaturesDefault[name]
	add("HUB_FEATURES_DEFAULT", v, ok)
	if named && !f.Locked {
		add(d.where("features."+name), f.On, true)
	}
	app := slices.Contains(names.EnvApps, name)
	add("built-in", app || h.FeaturesBuiltin[name], true)
	e.Value = e.Layers[0].Value
	if app {
		e.Notes = append(e.Notes, "an app of the platform: it needs the address of its service in the hub, and HUB_ENV_APPS=off keeps it off the machines")
	}
	if h.Org == "" && !e.Locked {
		e.Notes = append(e.Notes, "for an organization that has not chosen; --org <slug> reads one's own choice")
	}
	return e
}

func word(on bool) string {
	if on {
		return "on"
	}
	return "off"
}
