package installation

import (
	"fmt"
	"slices"
	"strings"
)

// Hub is what the rest of the hub's configuration says about the same things, for Check and Explain. The maps hold
// only what was said.
type Hub struct {
	// SafeServer: HUB_SECRETS_VAULT_ADDR; Peers: HUB_PEERS; Memory: HUB_MEMORY_SYNC.
	SafeServer, Peers, Memory bool
	// FeaturesForce and FeaturesDefault are HUB_FEATURES_FORCE and HUB_FEATURES_DEFAULT; FeaturesFixed names the
	// variable that puts a flag on for every organization (HUB_ENV_FEATURES); FeaturesBuiltin is the hub's own list.
	FeaturesForce, FeaturesDefault, FeaturesBuiltin map[string]bool
	FeaturesFixed                                   map[string]string
	// SwitchSeeds are the rows for everyone of HUB_SWITCHES, SwitchesBuiltin the hub's own defaults.
	SwitchSeeds, SwitchesBuiltin map[string]bool
	// Org is the slug of the organization asked about, OrgFeatures its choices; "" for none.
	Org         string
	OrgFeatures map[string]bool
	// SwitchRows are the hub's rows for everyone, SwitchPersonal how many others a switch has; nil: not read.
	SwitchRows     map[string]bool
	SwitchPersonal map[string]int
}

// Layer is one place that says something about a value.
type Layer struct {
	From  string `json:"from"`
	Value string `json:"value"`
}

// Entry is a value and where it comes from: Layers are the places that speak, the winning one first.
type Entry struct {
	Key    string   `json:"key"`
	Value  string   `json:"value"`
	Locked bool     `json:"locked,omitempty"`
	Layers []Layer  `json:"layers"`
	Notes  []string `json:"notes,omitempty"`
}

func (e Entry) on() bool { return e.Value == "on" }

// Text is the entry as `hub config explain` prints it.
func (e Entry) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s = %s", e.Key, e.Value)
	if e.Locked {
		b.WriteString(", locked")
	}
	b.WriteByte('\n')
	fmt.Fprintf(&b, "  from:      %s\n", e.Layers[0].From)
	for _, l := range e.Layers[1:] {
		fmt.Fprintf(&b, "  beneath:   %s: %s\n", l.From, l.Value)
	}
	for _, n := range e.Notes {
		fmt.Fprintf(&b, "  note:      %s\n", strings.ReplaceAll(n, "\n", "\n             "))
	}
	return b.String()
}

// Explain answers for a key («machines.memory»), for everything under one («machines»), or for all of it (""). The
// error names the key that is nearest to an unknown one.
func (d *Document) Explain(h Hub, key string) ([]Entry, error) {
	var out []Entry
	var known []string
	for _, s := range sections {
		if s.explain == nil {
			continue
		}
		known = append(known, s.name)
		for _, e := range s.explain(d, h) {
			known = append(known, e.Key)
			if key == "" || e.Key == key || strings.HasPrefix(e.Key, key+".") {
				out = append(out, e)
			}
		}
	}
	// "features.env" is a flag and not the head of "features.env.own".
	if i := slices.IndexFunc(out, func(e Entry) bool { return e.Key == key }); i >= 0 {
		out = out[i : i+1]
	}
	if len(out) == 0 && slices.ContainsFunc(sections, func(s section) bool { return s.name == key }) {
		return nil, fmt.Errorf("the installation document says nothing under %s", key)
	}
	if len(out) == 0 {
		if near := closest(key, known); near != "" {
			return nil, fmt.Errorf("no value is called %s, did you mean %s?", show(key), near)
		}
		return nil, fmt.Errorf("no value is called %s; `hub config explain` without a name shows them all", show(key))
	}
	return out, nil
}

// Check says what of a valid document will not work with this hub. All of it is warnings.
func (d *Document) Check(h Hub) []Problem {
	if d == nil {
		return nil
	}
	var out []Problem
	for _, s := range sections {
		if s.warn != nil {
			out = append(out, s.warn(d, h)...)
		}
	}
	return out
}

func (d *Document) warning(path, message, hint string) Problem {
	return Problem{Code: CodeWarning, Source: d.Source, Line: d.Line(path), Path: path, Message: message, Hint: hint, Warning: true}
}

// where names a path of the document as a source: "installation.yaml:12".
func (d *Document) where(path string) string {
	if l := d.Line(path); l > 0 {
		return fmt.Sprintf("installation document (%s:%d)", d.Source, l)
	}
	return "installation document (" + d.Source + ")"
}
