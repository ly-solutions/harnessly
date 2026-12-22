package installation

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/extproviders"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/keyshape"
)

// Provider is a model provider every machine of the installation has. What its fields may hold is the registry's to
// say (internal/extproviders): the document adds the place of each problem and the words.
type Provider struct {
	ID          string `json:"id"`
	Hidden      bool   `json:"hidden,omitempty"`
	Title       Text   `json:"title"`
	Description Text   `json:"description,omitzero"`
	// Mode: default, and a person may switch the provider off for their machines; locked, and nobody may.
	Mode    string `json:"mode"`
	Order   *int   `json:"order,omitempty"`
	Preset  string `json:"preset,omitempty"`
	API     string `json:"api"`
	BaseURL string `json:"baseUrl"`
	// Key and the values of SecretEnv name secrets, never hold them.
	Key          string            `json:"key,omitempty"`
	DefaultModel string            `json:"defaultModel,omitempty"`
	Models       []Model           `json:"models,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
	SecretEnv    map[string]string `json:"secretEnv,omitempty"`
}

// Model is a model of a provider or a template. The document's short form is the id alone.
type Model struct {
	ID     string `json:"id"`
	Label  string `json:"label,omitempty"`
	Window int    `json:"window,omitempty"`
	// Efforts: nil is «not said», an empty list «the model has none».
	Efforts       *[]string `json:"efforts,omitempty"`
	DefaultEffort string    `json:"defaultEffort,omitempty"`
	Price         *Price    `json:"price,omitempty"`
}

// Price is in US dollars per million tokens.
type Price struct {
	Input  float64 `json:"input"`
	Output float64 `json:"output"`
}

func (m Model) info() hubproto.ModelInfo {
	out := hubproto.ModelInfo{ID: m.ID, Label: m.Label, Window: m.Window, DefaultEffort: m.DefaultEffort}
	if m.Efforts != nil {
		out.Efforts, out.EffortKnown = *m.Efforts, true
	}
	if m.Price != nil {
		out.InPrice, out.OutPrice = m.Price.Input, m.Price.Output
	}
	return out
}

func infos(models []Model) []hubproto.ModelInfo {
	var out []hubproto.ModelInfo
	for _, m := range models {
		out = append(out, m.info())
	}
	return out
}

const maxOrder = 100_000

// The fields a provider and a template share.
var (
	idField = &field{kind: kindString, pattern: hubproto.InstallationID.String(), doc: "What the entry is known by. Another title keeps it the same entry, another id makes it a new one.",
		check: func(s string) (string, string) {
			if hubproto.InstallationID.MatchString(s) {
				return "", ""
			}
			return show(s) + " is not an id", "write small latin letters, digits and hyphens, 32 at most, for example company-gateway"
		}}
	titleField       = &field{kind: kindText, max: hubproto.MaxTitle, doc: "The name a person sees: one string, or {en, ru}."}
	descriptionField = &field{kind: kindText, max: hubproto.MaxDescription, doc: "What it is for, in one line: one string, or {en, ru}."}
	orderField       = &field{kind: kindInt, max: maxOrder, doc: "A lower one comes first; entries without it follow in the order of the document."}
	hiddenField      = &field{kind: kindOnOff, doc: "true: the entry stays in the document and is not shown."}
	addressField     = &field{kind: kindString, doc: "The address of the API, http(s)://host[:port][/path].", check: checkAddress}
	defaultModel     = &field{kind: kindString, doc: "The model that comes first. One of models, when there are any.", check: checkModel}
	modelsField      = &field{kind: kindList, max: extproviders.MaxManagedModels, unique: "id", doc: "The models offered. None: the machine asks the provider.",
		item: &field{kind: kindObject, short: "id", required: []string{"id"}, after: checkEfforts, props: map[string]*field{
			"id":            {kind: kindString, doc: "The model's id at the provider.", check: checkModel},
			"label":         {kind: kindString, doc: "The name a person sees instead of the id.", check: checkLabel},
			"window":        {kind: kindInt, min: 1, max: extproviders.MaxWindow, doc: "The context window in tokens."},
			"efforts":       {kind: kindList, max: len(extproviders.ModelEfforts), item: &field{kind: kindEnum, values: extproviders.ModelEfforts}, doc: "The reasoning efforts the model takes; an empty list: it has none."},
			"defaultEffort": {kind: kindEnum, values: extproviders.ModelEfforts, doc: "The effort a chat starts on. One of efforts."},
			"price": {kind: kindObject, required: []string{"input", "output"}, doc: "US dollars per million tokens.", props: map[string]*field{
				"input": {kind: kindNumber, max: 999_999}, "output": {kind: kindNumber, max: 999_999}}},
		}}}
)

var providersSection = section{
	name: "providers",
	field: &field{kind: kindList, max: hubproto.MaxInstallationProviders, unique: "id",
		doc: "Model providers every machine has, beside the accounts a person adds.",
		item: &field{kind: kindObject, required: []string{"id", "title", "api", "baseUrl"}, after: checkProvider, props: map[string]*field{
			"id": idField, "title": titleField, "description": descriptionField, "order": orderField, "hidden": hiddenField,
			"mode": {kind: kindEnum, values: []string{ModeDefault, ModeLocked}, def: ModeDefault,
				doc: "default: a person may switch the provider off for their machines. locked: nobody may."},
			"preset":  {kind: kindString, doc: "The template the provider belongs to: a built-in id or one of providerPresets."},
			"api":     {kind: kindEnum, values: []string{string(extproviders.APIOpenAI), string(extproviders.APIAnthropic)}, doc: "The kind of API the address speaks."},
			"baseUrl": addressField,
			"key": {kind: kindString, doc: "The NAME of the secret with the key: a name in the person's safe, or vault:<path>#<key>. None: the provider takes no key.",
				check: checkSecretName},
			"defaultModel": defaultModel, "models": modelsField,
			"env":       {kind: kindMap, item: &field{kind: kindString}, doc: "Plain variables of a launch on the provider."},
			"secretEnv": {kind: kindMap, item: &field{kind: kindString, check: checkSecretName}, doc: "Secret variables of a launch: the NAMES of the secrets, as in key."},
		}}},
	load: func(p *parser, value any, d *Document) {
		decode(value, &d.Providers)
		for i, v := range d.Providers {
			path := fmt.Sprintf("providers[%d]", i)
			if strings.HasPrefix(strings.ToLower(v.BaseURL), "http://") && (v.Key != "" || len(v.SecretEnv) > 0) {
				p.problems = append(p.problems, d.warning(path+".baseUrl", "the key goes to this address over plain http and can be read on the way", "write an https:// address"))
			}
			if _, err := v.source().Clean(); err != nil {
				// Every rule of the registry has its own check above; this one keeps the two from drifting apart.
				p.bad(p.line(path), path, "cannot be used: "+extproviders.ReasonOf(err), "")
			}
		}
	},
	warn: func(d *Document, h Hub) []Problem {
		var out []Problem
		for i, v := range d.Providers {
			shared := slices.ContainsFunc(v.source().SecretRefs(), extproviders.SharedRef)
			if why := missing(hubproto.DefaultSafe, d, h); shared && !v.Hidden && why != "" {
				out = append(out, d.warning(fmt.Sprintf("providers[%d]", i), "its secret on the safe's server cannot be read: "+why, ""))
			}
		}
		return out
	},
	explain: func(d *Document, _ Hub) []Entry {
		if d == nil {
			return nil
		}
		var out []Entry
		for i, v := range d.Providers {
			from := d.where(fmt.Sprintf("providers[%d]", i))
			e := Entry{Key: "providers." + v.ID, Value: v.BaseURL + " (" + v.API + ")", Locked: v.Mode == ModeLocked}
			if v.Hidden {
				e.Value = "hidden"
			}
			e.Layers = []Layer{{From: from, Value: e.Value}}
			e.Notes = append(e.Notes, "title: "+bothTexts(v.Title))
			if len(v.Models) > 0 {
				ids := make([]string, 0, len(v.Models))
				for _, m := range v.Models {
					ids = append(ids, m.ID)
				}
				e.Notes = append(e.Notes, "models: "+strings.Join(ids, ", "))
			} else {
				e.Notes = append(e.Notes, "models: the machine asks the provider")
			}
			if v.DefaultModel != "" {
				e.Notes = append(e.Notes, "default model: "+v.DefaultModel)
			}
			if refs := v.source().SecretRefs(); len(refs) > 0 {
				e.Notes = append(e.Notes, "secrets by name: "+strings.Join(refs, ", "))
			}
			switch {
			case v.Hidden:
				e.Notes = append(e.Notes, "sent to no machine")
			case v.Mode == ModeLocked:
				e.Notes = append(e.Notes, "sent to every machine whose policy.toml allows setup; nobody can switch it off")
			default:
				e.Notes = append(e.Notes, "sent to every machine whose policy.toml allows setup, except those of a person who switched it off")
			}
			out = append(out, e)
		}
		return out
	},
}

func bothTexts(t Text) string {
	if t.En == "" || t.Ru == "" || t.En == t.Ru {
		return t.In("en")
	}
	return t.En + " / " + t.Ru
}

func checkAddress(s string) (string, string) {
	if _, err := extproviders.CleanURL(s); err == nil {
		return "", ""
	}
	const hint = "write http(s)://host[:port][/path], for example https://llm.example.com/v1"
	if strings.ContainsAny(s, "@?#") {
		return "an address holds no user, query or fragment (value not shown)", hint
	}
	return show(s) + " is not an address", hint
}

func checkModel(s string) (string, string) {
	if s != "" && len(s) <= extproviders.MaxModelID && !strings.ContainsAny(s, " \t\r\n") && (Text{En: s}).Fits(len(s)) {
		return "", ""
	}
	return show(s) + " is not a model's id", "write the id as the provider lists it: one word without spaces"
}

func checkLabel(s string) (string, string) {
	if s != "" && len(s) <= extproviders.MaxModelID && (Text{En: s}).Fits(len(s)) {
		return "", ""
	}
	return "is empty, too long or not one line", "write a short name, for example Code Large"
}

// checkSecretName never repeats the value: a key that does not look like one is written here by mistake.
func checkSecretName(s string) (string, string) {
	if extproviders.ValidSecretRef(s) {
		return "", ""
	}
	return "this is not the name of a secret (value not shown)", "write the name of a secret in the person's safe, or vault:<path>#<key>"
}

func checkEfforts(p *parser, path string, v map[string]any) {
	first, _ := v["defaultEffort"].(string)
	efforts, _ := v["efforts"].([]any)
	if first == "" || slices.Contains(efforts, any(first)) {
		return
	}
	hint := "write efforts, and this one among them"
	if names := words(efforts); len(names) > 0 {
		hint = "write " + oneOf(names) + ", or add it to efforts"
	}
	p.bad(p.line(path+".defaultEffort"), path+".defaultEffort", show(first)+" is not among efforts", hint)
}

func words(list []any) []string {
	var out []string
	for _, v := range list {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// checkOffer compares the default model with the models.
func checkOffer(p *parser, path string, v map[string]any) {
	first, _ := v["defaultModel"].(string)
	models, _ := v["models"].([]any)
	if first == "" || len(models) == 0 {
		return
	}
	var ids []string
	for _, m := range models {
		entry, _ := m.(map[string]any)
		id, _ := entry["id"].(string)
		if id == "" {
			return // a model with a problem of its own may be the one
		}
		ids = append(ids, id)
	}
	if slices.Contains(ids, first) {
		return
	}
	hint := "add it to models, or name one of them"
	if near := closest(first, ids); near != "" {
		hint = fmt.Sprintf("did you mean %q?", near)
	}
	p.bad(p.line(path+".defaultModel"), path+".defaultModel", show(first)+" is not among models", hint)
}

func checkProvider(p *parser, path string, v map[string]any) {
	checkOffer(p, path, v)
	if preset, _ := v["preset"].(string); preset != "" {
		p.uses = append(p.uses, use{path + ".preset", preset})
	}
	// The registry's rules for variables, asked of one variable at a time so that each problem has its place.
	bare := extproviders.ManagedSource{API: extproviders.APIOpenAI, BaseURL: "https://unknown.invalid"}
	if base, _ := v["baseUrl"].(string); base != "" {
		bare.BaseURL = base
	}
	env, _ := v["env"].(map[string]any)
	secret, _ := v["secretEnv"].(map[string]any)
	if n := len(env) + len(secret); n > extproviders.MaxEnv {
		p.bad(p.line(path), path, fmt.Sprintf("has %d variables in env and secretEnv, %d at most", n, extproviders.MaxEnv), "")
	}
	for _, name := range slices.Sorted(maps.Keys(env)) {
		value, ok := env[name].(string)
		if !ok {
			continue
		}
		src := bare
		src.Env = []string{name + "=" + value}
		p.variable(path+".env."+name, src)
	}
	for _, name := range slices.Sorted(maps.Keys(secret)) {
		ref, ok := secret[name].(string)
		if !ok {
			continue
		}
		at := path + ".secretEnv." + name
		if _, twice := env[name]; twice {
			p.bad(p.line(at), at, "is in env too", "keep it in one of them")
			continue
		}
		src := bare
		src.SecretEnv = []string{name + "=" + ref}
		p.variable(at, src)
	}
}

func (p *parser) variable(at string, src extproviders.ManagedSource) {
	_, err := src.Clean()
	if err == nil {
		return
	}
	why, hint := "cannot be used", ""
	switch extproviders.ReasonOf(err) {
	case extproviders.ReasonBadEnv:
		why, hint = "is not a variable: a name of letters, digits and _, and a value of one line", "check the name, and write a value"
	case extproviders.ReasonEnvReserved:
		why, hint = "this variable is set by the launch itself or sends its requests to another server", "remove it; the address is baseUrl"
	case extproviders.ReasonSecretInSource:
		why, hint = "a token or a key is not written here (value not shown)", "move it to secretEnv and write the name of the secret that holds it"
	}
	p.bad(p.line(at), at, why, hint)
}

// source is the provider as the machines read it.
func (v Provider) source() extproviders.ManagedSource {
	out := extproviders.ManagedSource{API: extproviders.API(v.API), BaseURL: v.BaseURL, Preset: v.Preset, Key: v.Key, DefaultModel: v.DefaultModel,
		ModelInfo: infos(v.Models), Texts: extproviders.Texts{Title: v.Title, Description: v.Description}}
	for _, m := range v.Models {
		out.Models = append(out.Models, m.ID)
	}
	for _, name := range slices.Sorted(maps.Keys(v.Env)) {
		out.Env = append(out.Env, name+"="+v.Env[name])
	}
	for _, name := range slices.Sorted(maps.Keys(v.SecretEnv)) {
		out.SecretEnv = append(out.SecretEnv, name+"="+v.SecretEnv[name])
	}
	return out
}

// MachineProvider is a provider of the document as an item of the machines' environment.
type MachineProvider struct {
	ID     string
	Title  Text
	Locked bool
	// Place is where it stands among the document's providers, from 1.
	Place int
	// Source is an extproviders.ManagedSource in the canonical form: secrets by name only.
	Source json.RawMessage
}

// MachineProviders are the providers machines get: those that are not hidden, in the order of the document's `order`.
func (d *Document) MachineProviders() []MachineProvider {
	if d == nil {
		return nil
	}
	shown := slices.DeleteFunc(slices.Clone(d.Providers), func(v Provider) bool { return v.Hidden })
	slices.SortStableFunc(shown, func(a, b Provider) int { return byOrder(a.Order, b.Order) })
	var out []MachineProvider
	for i, v := range shown {
		src, err := v.source().Clean()
		if err != nil {
			continue // Parse refused such a document
		}
		src.Order = i + 1
		raw, _ := json.Marshal(src)
		out = append(out, MachineProvider{ID: v.ID, Title: v.Title, Locked: v.Mode == ModeLocked, Place: i + 1, Source: raw})
	}
	return out
}

// byOrder puts the entries with an order first.
func byOrder(a, b *int) int {
	if a == nil || b == nil {
		return cmp.Compare(b2i(a == nil), b2i(b == nil))
	}
	return cmp.Compare(*a, *b)
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// checkPage is for the page where a key is made: an address a person opens.
func checkPage(s string) (string, string) {
	u, err := url.Parse(s)
	if err == nil && len(s) <= extproviders.MaxURL && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil {
		return "", ""
	}
	if strings.ContainsAny(s, "@?#") || keyshape.InText(s) {
		s = "the address"
	} else {
		s = show(s)
	}
	return s + " is not a page to open", "write the address of the page where a person makes a key, for example https://llm.example.com/keys"
}
