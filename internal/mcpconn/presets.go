package mcpconn

// Ready triggers of the catalog (docs/connectors.md «Ready triggers»): a catalog entry carries presets — a
// poll recipe v2 written and checked once, or a pointer to the incoming webhook connector where the service sends
// events itself. Once the service is connected, the person turns one on with a button and a short form (a project, a
// channel); an agent asked «tell me when…» turns it on with trigger_add preset instead of writing a recipe.
//
// A server that is not from the catalog (a plugin's, an agent's own) gets the presets of an entry whose signature
// tools it all has: the same YouTrack or Twenty behind another address.

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// PresetParam is one field of a preset's form: "{{param:NAME}}" in the recipe (or the webhook's values) is its value.
type PresetParam struct {
	Name    string `json:"name"`
	Label   string `json:"label"`
	LabelRu string `json:"labelRu"`
	Hint    string `json:"hint,omitempty"`
	HintRu  string `json:"hintRu,omitempty"`
	Default string `json:"default,omitempty"`
	// Optional: an empty value drops the recipe's argument (or query parameter) that is only this param.
	Optional bool `json:"optional,omitempty"`
	// Secret: a token typed on the page only (a webhook's registration token); an agent leaves it empty.
	Secret bool `json:"secret,omitempty"`
}

// WebhookPreset makes the trigger a connection of the incoming webhook connector (internal/connectors/webhook): the
// service posts its events, nothing is polled. Values are the connector's own fields ("{{param:NAME}}" in them).
type WebhookPreset struct {
	Preset string            `json:"preset"`
	Values map[string]string `json:"values,omitempty"`
	// Kinds are the facts «kind» its events carry, for the page and for rules.
	Kinds []string `json:"kinds,omitempty"`
}

// TriggerPreset is one ready trigger of a catalog entry.
type TriggerPreset struct {
	ID string `json:"id"`
	// Name and NameRu say what the trigger catches: «Issues assigned to me».
	Name   string `json:"name"`
	NameRu string `json:"nameRu"`
	// About and AboutRu: the events, in a sentence.
	About   string `json:"about,omitempty"`
	AboutRu string `json:"aboutRu,omitempty"`
	// Recipe is a poll recipe v2 (internal/connectors/mcprecipe) with "{{param:NAME}}" in its strings.
	Recipe  json.RawMessage `json:"recipe,omitempty"`
	Webhook *WebhookPreset  `json:"webhook,omitempty"`
	Params  []PresetParam   `json:"params,omitempty"`
	// Unmarked: the tool only reads though its server does not mark it read-only (checked by hand for this preset).
	Unmarked bool `json:"unmarked,omitempty"`
}

// presetSet is the presets of one catalog entry and the tools that tell its server behind another address.
type presetSet struct {
	Presets []TriggerPreset
	// Signature: a server not from the catalog that has all these tools gets these presets.
	Signature []string
}

// presetRefs finds "{{param:NAME}}".
var presetRefs = regexp.MustCompile(`\{\{param:([A-Za-z0-9_]+)\}\}`)

// withPresets puts the ready triggers into the entries.
func withPresets(list []CatalogEntry) []CatalogEntry {
	for i := range list {
		if s, ok := catalogPresets[list[i].ID]; ok {
			list[i].Presets = s.Presets
		}
	}
	return list
}

// PresetsFor are the ready triggers of a connection: its catalog entry's, else those of the entry whose signature
// tools it has (tools: the names its tools/list gives; nil when unknown).
func PresetsFor(srv Server, tools []string) []TriggerPreset {
	if presets := observabilityPresets(srv, tools); len(presets) > 0 {
		return presets
	}
	if s, ok := catalogPresets[srv.CatalogID]; ok && srv.CatalogID != "" {
		return s.Presets
	}
	if len(tools) == 0 {
		return nil
	}
	ids := make([]string, 0, len(catalogPresets))
	for id := range catalogPresets {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		s := catalogPresets[id]
		if len(s.Signature) == 0 {
			continue
		}
		all := true
		for _, t := range s.Signature {
			if !slices.Contains(tools, t) {
				all = false
				break
			}
		}
		if all {
			return s.Presets
		}
	}
	return nil
}

// FindPreset is the preset id among presets.
func FindPreset(presets []TriggerPreset, id string) (TriggerPreset, bool) {
	i := slices.IndexFunc(presets, func(p TriggerPreset) bool { return p.ID == id })
	if i < 0 {
		return TriggerPreset{}, false
	}
	return presets[i], true
}

// Values are the form's values with the defaults in; an error names the first required field left empty.
func (p TriggerPreset) Values(given map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for _, f := range p.Params {
		v := strings.TrimSpace(given[f.Name])
		if v == "" {
			v = f.Default
		}
		if v == "" && !f.Optional {
			return nil, fmt.Errorf("the preset %s needs %s (%s)", p.ID, f.Name, f.Label)
		}
		out[f.Name] = v
	}
	for k := range given {
		if !slices.ContainsFunc(p.Params, func(f PresetParam) bool { return f.Name == k }) {
			return nil, fmt.Errorf("the preset %s takes no %q: its fields are %s", p.ID, k, p.paramNames())
		}
	}
	return out, nil
}

func (p TriggerPreset) paramNames() string {
	if len(p.Params) == 0 {
		return "none"
	}
	names := make([]string, 0, len(p.Params))
	for _, f := range p.Params {
		names = append(names, f.Name)
	}
	return strings.Join(names, ", ")
}

// FillRecipe is the preset's recipe with the form's values in: a string that is only an empty optional param is
// dropped from its object (an argument, a query parameter, a filter).
func (p TriggerPreset) FillRecipe(given map[string]string) (json.RawMessage, error) {
	if len(p.Recipe) == 0 {
		return nil, fmt.Errorf("the preset %s is not a recipe", p.ID)
	}
	vals, err := p.Values(given)
	if err != nil {
		return nil, err
	}
	var v any
	if err := json.Unmarshal(p.Recipe, &v); err != nil {
		return nil, fmt.Errorf("the preset %s: %v", p.ID, err)
	}
	v, _ = fillParams(v, vals)
	return json.Marshal(v)
}

// FillWebhook is the webhook connector's values of the preset.
func (p TriggerPreset) FillWebhook(given map[string]string) (map[string]string, error) {
	if p.Webhook == nil {
		return nil, fmt.Errorf("the preset %s is not a webhook", p.ID)
	}
	vals, err := p.Values(given)
	if err != nil {
		return nil, err
	}
	out := map[string]string{"preset": p.Webhook.Preset}
	for k, s := range p.Webhook.Values {
		if f, keep := fillString(s, vals); keep && f != "" {
			out[k] = f
		}
	}
	return out, nil
}

// fillParams puts the values in; keep is false for a string that was only an empty param.
func fillParams(v any, vals map[string]string) (any, bool) {
	switch x := v.(type) {
	case string:
		s, keep := fillString(x, vals)
		return s, keep
	case []any:
		out := make([]any, 0, len(x))
		for _, e := range x {
			if f, keep := fillParams(e, vals); keep {
				out = append(out, f)
			}
		}
		return out, true
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			if f, keep := fillParams(e, vals); keep {
				out[k] = f
			}
		}
		return out, true
	}
	return v, true
}

func fillString(s string, vals map[string]string) (string, bool) {
	if m := presetRefs.FindStringSubmatch(s); m != nil && m[0] == s && vals[m[1]] == "" {
		return "", false
	}
	return presetRefs.ReplaceAllStringFunc(s, func(ref string) string {
		return vals[presetRefs.FindStringSubmatch(ref)[1]]
	}), true
}

// presetsText is the ready triggers for an agent: trigger_add preset <id> params {…}.
func presetsText(presets []TriggerPreset) string {
	if len(presets) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Ready triggers of this service (turn one on with trigger_add preset <id> params {…}; write a recipe only when none fits):\n")
	for _, p := range presets {
		kind := "poll"
		if p.Webhook != nil {
			kind = "webhook " + p.Webhook.Preset
		}
		fmt.Fprintf(&b, "- %s — %s (%s)", p.ID, p.Name, kind)
		if p.About != "" {
			b.WriteString(": " + p.About)
		}
		var fields []string
		for _, f := range p.Params {
			s := f.Name
			switch {
			case f.Default != "":
				s += "=" + f.Default
			case f.Optional:
				s += "?"
			}
			if f.Hint != "" {
				s += " (" + f.Hint + ")"
			}
			fields = append(fields, s)
		}
		if len(fields) > 0 {
			b.WriteString("; params " + strings.Join(fields, ", "))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// AllPresets are the ready triggers by catalog id ("<id>@mcp" for a signature's), for the checks of every recipe.
func AllPresets() map[string][]TriggerPreset {
	out := make(map[string][]TriggerPreset, len(catalogPresets))
	for id, s := range catalogPresets {
		out[id] = s.Presets
	}
	return out
}
