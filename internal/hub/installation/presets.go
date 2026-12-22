package installation

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/extproviders"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Preset is what the document says of a template of the «add a provider» form: a new template, or a built-in one
// renamed, moved or hidden.
type Preset struct {
	ID           string  `json:"id"`
	Hidden       bool    `json:"hidden,omitempty"`
	Title        Text    `json:"title,omitzero"`
	Description  Text    `json:"description,omitzero"`
	Order        *int    `json:"order,omitempty"`
	API          string  `json:"api,omitempty"`
	BaseURL      string  `json:"baseUrl,omitempty"`
	KeyURL       string  `json:"keyUrl,omitempty"`
	DefaultModel string  `json:"defaultModel,omitempty"`
	Models       []Model `json:"models,omitempty"`
}

var presetsSection = section{
	name: "providerPresets",
	field: &field{kind: kindList, max: hubproto.MaxInstallationPresets, unique: "id",
		doc: "Templates of the «add a provider» form. With the id of a built-in template: only title, description, order and hidden.",
		item: &field{kind: kindObject, required: []string{"id"}, after: checkPreset, props: map[string]*field{
			"id": idField, "title": titleField, "description": descriptionField, "order": orderField, "hidden": hiddenField,
			"api": {kind: kindEnum, values: []string{string(extproviders.APIOpenAI), string(extproviders.APIAnthropic), string(extproviders.APIHiggsfield)},
				doc: "The kind of API the address speaks."},
			"baseUrl":      addressField,
			"keyUrl":       {kind: kindString, doc: "The page where a person makes a key.", check: checkPage},
			"defaultModel": defaultModel, "models": modelsField,
		}}},
	load: func(p *parser, value any, d *Document) {
		decode(value, &d.ProviderPresets)
		for i, v := range d.ProviderPresets {
			if _, err := extproviders.CleanPreset(v.wire()); err != nil {
				path := fmt.Sprintf("providerPresets[%d]", i)
				p.bad(p.line(path), path, "cannot be used: "+extproviders.ReasonOf(err), "")
			}
		}
	},
	explain: func(d *Document, _ Hub) []Entry {
		if d == nil {
			return nil
		}
		var out []Entry
		for i, v := range d.ProviderPresets {
			e := Entry{Key: "providerPresets." + v.ID, Value: "shown"}
			if v.Hidden {
				e.Value = "hidden"
			}
			e.Layers = []Layer{{From: d.where(fmt.Sprintf("providerPresets[%d]", i)), Value: e.Value}}
			if extproviders.BuiltinPreset(v.ID) {
				e.Layers = append(e.Layers, Layer{From: "built-in", Value: "shown"})
			} else {
				e.Notes = append(e.Notes, "address: "+v.BaseURL+" ("+v.API+")")
			}
			if !v.Title.Empty() {
				e.Notes = append(e.Notes, "title: "+bothTexts(v.Title))
			}
			if v.Hidden {
				e.Notes = append(e.Notes, "accounts made from it go on working")
			}
			out = append(out, e)
		}
		return out
	},
}

func checkPreset(p *parser, path string, v map[string]any) {
	id, _ := v["id"].(string)
	if id == "" {
		return
	}
	p.presets = append(p.presets, id)
	if !extproviders.BuiltinPreset(id) {
		checkOffer(p, path, v)
		for _, name := range []string{"title", "api", "baseUrl"} {
			if _, ok := v[name]; !ok {
				p.bad(p.line(path), join(path, name), "is required", "a new template says its title, api and baseUrl; the built-in ones are "+strings.Join(builtinPresets(), ", "))
			}
		}
		return
	}
	for _, name := range []string{"api", "baseUrl", "keyUrl", "defaultModel", "models"} {
		if _, ok := v[name]; ok {
			p.bad(p.line(join(path, name)), join(path, name), fmt.Sprintf("%q is a built-in template: only its title, description, order and hidden can be written", id),
				"remove the line, or give your template an id of its own")
		}
	}
	if hidden, _ := v["hidden"].(bool); hidden && (id == extproviders.PresetCustom || id == extproviders.PresetLocal) {
		p.bad(p.line(path+".hidden"), path+".hidden", fmt.Sprintf("%q cannot be hidden: it is how a person adds an address of their own", id), "remove the line")
	}
}

func builtinPresets() []string {
	var out []string
	for _, b := range extproviders.BuiltinPresets() {
		out = append(out, b.ID)
	}
	return out
}

// presetNames compares the templates the providers name with the ones there are.
func (p *parser) presetNames() {
	known := append(builtinPresets(), p.presets...)
	for _, u := range p.uses {
		if slices.Contains(known, u.name) {
			continue
		}
		hint := "write the id of an entry of providerPresets, or a built-in one: " + strings.Join(builtinPresets(), ", ")
		if near := closest(u.name, known); near != "" {
			hint = fmt.Sprintf("did you mean %q?", near)
		}
		p.bad(p.line(u.path), u.path, show(u.name)+" is not a template", hint)
	}
}

func (v Preset) wire() hubproto.InstallationPreset {
	return hubproto.InstallationPreset{ID: v.ID, Hidden: v.Hidden, Title: v.Title, Description: v.Description, Order: v.Order, API: v.API,
		BaseURL: v.BaseURL, KeyURL: v.KeyURL, DefaultModel: v.DefaultModel, Models: infos(v.Models)}
}

// Presets are the document's templates, hidden ones too: the hub knows them all (extproviders.SetConfigured).
func (d *Document) Presets() []hubproto.InstallationPreset {
	if d == nil {
		return nil
	}
	var out []hubproto.InstallationPreset
	for _, v := range d.ProviderPresets {
		out = append(out, v.wire())
	}
	return out
}

// MachinePresets are what a machine is told of the templates: a new one that is hidden is nothing to a machine.
func (d *Document) MachinePresets() []hubproto.InstallationPreset {
	return slices.DeleteFunc(d.Presets(), func(v hubproto.InstallationPreset) bool { return v.Hidden && !extproviders.BuiltinPreset(v.ID) })
}
