package extproviders

import (
	"cmp"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/locale"
)

// The templates of the form are the built-in ones (extproviders.go) with what the installation document says about them
// (docs/hub/installation.md, «providerPresets»): new templates, and built-in ones renamed, moved or hidden. The runtime
// takes the installation's part from the hub's list, the hub from its own document; both use these functions.

// SourceInstallation is Preset.Source of a template the installation added or renamed.
const SourceInstallation = "installation"

// Texts are a provider's or a template's title and description in both languages.
type Texts struct {
	Title       hubproto.Text `json:"title,omitzero"`
	Description hubproto.Text `json:"description,omitzero"`
}

// Empty says there is no text at all.
func (t Texts) Empty() bool { return t.Title.Empty() && t.Description.Empty() }

// Localized is a text in the runtime's language, or in the other one when it has only that.
func Localized(t hubproto.Text) string { return t.In(locale.Pick("en", "ru")) }

// configured holds the installation's templates, checked. It is replaced whole and never changed, so that a request
// that lists the templates while the hub sends other ones sees the one list or the other.
var configured atomic.Pointer[[]hubproto.InstallationPreset]

// ReasonBadPreset: a template of the installation cannot be used, or a source names one there is not.
const ReasonBadPreset = "bad-preset"

// SetConfigured replaces the installation's templates; nil takes them away. When one of them cannot be used nothing
// changes and the answer says which. Accounts made from a template that is gone stay as they are.
func SetConfigured(list []hubproto.InstallationPreset) error {
	if len(list) > hubproto.MaxInstallationPresets {
		return refuse(ReasonTooMany)
	}
	clean := make([]hubproto.InstallationPreset, 0, len(list))
	for _, p := range list {
		if slices.ContainsFunc(clean, func(x hubproto.InstallationPreset) bool { return x.ID == p.ID }) {
			return refuse(ReasonBadPreset)
		}
		c, err := CleanPreset(p)
		if err != nil {
			return err
		}
		clean = append(clean, c)
	}
	configured.Store(&clean)
	return nil
}

func configuredPresets() []hubproto.InstallationPreset {
	if list := configured.Load(); list != nil {
		return *list
	}
	return nil
}

// BuiltinPresets are the templates harnessly comes with, whatever the installation says.
func BuiltinPresets() []Preset { return slices.Clone(presets) }

// BuiltinPreset says whether id is a template harnessly comes with.
func BuiltinPreset(id string) bool {
	return slices.ContainsFunc(presets, func(p Preset) bool { return p.ID == id })
}

// CleanPreset checks a template of the installation and returns it in the canonical form: the default model first.
func CleanPreset(p hubproto.InstallationPreset) (hubproto.InstallationPreset, error) {
	if !hubproto.InstallationID.MatchString(p.ID) || !p.Title.Fits(hubproto.MaxTitle) || !p.Description.Fits(hubproto.MaxDescription) {
		return p, refuse(ReasonBadPreset)
	}
	if BuiltinPreset(p.ID) {
		bare := p.API == "" && p.BaseURL == "" && p.KeyURL == "" && p.DefaultModel == "" && len(p.Models) == 0
		if !bare || p.Hidden && (p.ID == PresetCustom || p.ID == PresetLocal) {
			return p, refuse(ReasonBadPreset)
		}
		return p, nil
	}
	if p.Title.Empty() {
		return p, refuse(ReasonBadName)
	}
	if !API(p.API).Valid() {
		return p, refuse(ReasonBadAPI)
	}
	var err error
	if p.BaseURL, err = CleanURL(p.BaseURL); err != nil {
		return p, err
	}
	if p.KeyURL != "" && !webPage(p.KeyURL) {
		return p, refuse(ReasonBadURL)
	}
	ids := make([]string, 0, len(p.Models))
	for _, m := range p.Models {
		ids = append(ids, m.ID)
	}
	offer, err := cleanOffer(ids, p.Models, p.DefaultModel)
	if err != nil {
		return p, err
	}
	p.DefaultModel, p.Models = offer.first, nil
	for _, id := range offer.ids {
		info := hubproto.ModelInfo{ID: id}
		if i := slices.IndexFunc(offer.info, func(m hubproto.ModelInfo) bool { return m.ID == id }); i >= 0 {
			info = offer.info[i]
		}
		p.Models = append(p.Models, info)
	}
	return p, nil
}

// webPage says whether s is a page a person may be sent to.
func webPage(s string) bool {
	u, err := url.Parse(s)
	return err == nil && len(s) <= MaxURL && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil
}

// Presets are the templates of the form, in the order it lists them: those with an order first, then the installation's
// without one as the document lists them, then the built-in ones. Hidden ones are left out.
func Presets() []Preset {
	list := configuredPresets()
	if len(list) == 0 {
		return BuiltinPresets()
	}
	type placed struct {
		Preset
		group, order int
	}
	const ordered, added, builtin = 0, 1, 2
	place := func(p hubproto.InstallationPreset, out Preset, group int) placed {
		if !p.Title.Empty() {
			out.Name = Localized(p.Title)
		}
		if texts := (Texts{Title: p.Title, Description: p.Description}); !texts.Empty() {
			out.Texts, out.Description, out.Source = &texts, Localized(p.Description), SourceInstallation
		}
		if p.Order != nil {
			return placed{out, ordered, *p.Order}
		}
		return placed{out, group, 0}
	}
	all := make([]placed, 0, len(list)+len(presets))
	said := map[string]hubproto.InstallationPreset{}
	for _, p := range list {
		if BuiltinPreset(p.ID) {
			said[p.ID] = p
		}
		// Built-in ones with an order are put here too, so that equal orders follow the document.
		if p.Hidden || BuiltinPreset(p.ID) && p.Order == nil {
			continue
		}
		base := Preset{ID: p.ID, BaseURL: p.BaseURL, API: API(p.API), KeyURL: p.KeyURL, Models: modelsOf(p.Models)}
		if i := slices.IndexFunc(presets, func(b Preset) bool { return b.ID == p.ID }); i >= 0 {
			base = presets[i]
		}
		all = append(all, place(p, base, added))
	}
	for _, b := range presets {
		if p, ok := said[b.ID]; !ok {
			all = append(all, placed{b, builtin, 0})
		} else if !p.Hidden && p.Order == nil {
			all = append(all, place(p, b, builtin))
		}
	}
	slices.SortStableFunc(all, func(a, b placed) int { return cmp.Or(cmp.Compare(a.group, b.group), cmp.Compare(a.order, b.order)) })
	out := make([]Preset, 0, len(all))
	for _, p := range all {
		out = append(out, p.Preset)
	}
	return out
}

// KnownPreset says whether id is a template there is now, hidden or not; "" is no template.
func KnownPreset(id string) bool {
	return id == "" || BuiltinPreset(id) || slices.ContainsFunc(configuredPresets(), func(p hubproto.InstallationPreset) bool { return p.ID == id })
}

// wellFormedPreset says whether id could be a template's: the installation may have taken away the one an account was
// made from, and the account stays valid.
func wellFormedPreset(id string) bool { return id == "" || hubproto.InstallationID.MatchString(id) }

// presetModels are the models an account of the template starts with.
func presetModels(id string) []Model {
	if i := slices.IndexFunc(presets, func(p Preset) bool { return p.ID == id }); i >= 0 {
		return slices.Clone(presets[i].Models)
	}
	for _, p := range configuredPresets() {
		if p.ID == id {
			return modelsOf(p.Models)
		}
	}
	return nil
}

func modelsOf(list []hubproto.ModelInfo) []Model {
	out := make([]Model, 0, len(list))
	for _, m := range list {
		out = append(out, modelOf(m))
	}
	return out
}

func modelOf(m hubproto.ModelInfo) Model {
	return Model{ID: m.ID, Label: m.Label, Window: m.Window, Efforts: slices.Clone(m.Efforts), EffortKnown: m.EffortKnown,
		DefaultEffort: m.DefaultEffort, InPrice: m.InPrice, OutPrice: m.OutPrice}
}

// offer is the models a source or a template offers: their ids with the default one first, what is said of them in the
// same order, and the default one.
type offer struct {
	ids   []string
	info  []hubproto.ModelInfo
	first string
}

// cleanOffer checks the models a source or a template offers. A model that is only named needs no description; one
// that is described has to be offered; the default one is among them when any are.
func cleanOffer(ids []string, info []hubproto.ModelInfo, first string) (offer, error) {
	first = strings.TrimSpace(first)
	list := make([]Model, 0, len(ids))
	for _, id := range ids {
		list = append(list, Model{ID: id})
	}
	models, err := cleanModels(list)
	if err != nil {
		return offer{}, err
	}
	if len(ids) > MaxManagedModels || len(info) > MaxManagedModels {
		return offer{}, refuse(ReasonBadModel)
	}
	if first != "" {
		i := slices.IndexFunc(models, func(m Model) bool { return m.ID == first })
		if _, err := cleanModels([]Model{{ID: first}}); err != nil || i < 0 && len(models) > 0 {
			return offer{}, refuse(ReasonBadModel)
		}
		if i > 0 {
			models = slices.Insert(slices.Delete(models, i, i+1), 0, Model{ID: first})
		}
	}
	out := offer{first: first}
	said := map[string]hubproto.ModelInfo{}
	for _, m := range info {
		clean, err := cleanModels([]Model{modelOf(m)})
		if err != nil {
			return offer{}, err
		}
		c := clean[0]
		if _, twice := said[c.ID]; twice || !validPrice(m.InPrice) || !validPrice(m.OutPrice) || !(hubproto.Text{En: c.Label}).Fits(MaxModelID) {
			return offer{}, refuse(ReasonBadModel)
		}
		said[c.ID] = hubproto.ModelInfo{ID: c.ID, Label: c.Label, Window: c.Window, Efforts: c.Efforts, EffortKnown: m.EffortKnown || len(c.Efforts) > 0,
			DefaultEffort: c.DefaultEffort, InPrice: c.InPrice, OutPrice: c.OutPrice}
	}
	for _, m := range models {
		out.ids = append(out.ids, m.ID)
		if d, ok := said[m.ID]; ok {
			delete(said, m.ID)
			if !d.Equal(hubproto.ModelInfo{ID: m.ID}) {
				out.info = append(out.info, d)
			}
		}
	}
	if len(said) > 0 {
		return offer{}, refuse(ReasonBadModel)
	}
	return out, nil
}
