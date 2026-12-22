package env

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/extproviders"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// The model providers of the installation document (docs/hub/installation.md, «providers») are on the machines of every
// space: of an organization with the environment, of one without it, and of a space that is in none. Like the platform's
// apps they are entries of the organization's layer that live in the code, not in the database. Whoever runs the
// installation changes them in the document; a person switches one off for themselves, on all their machines at once,
// unless the document locks it.

// InstallationProvider is a provider of the installation document as the environment gives it.
type InstallationProvider struct {
	// ID is the entry's in the document.
	ID     string
	Title  hubproto.Text
	Locked bool
	// Place is where it stands among the installation's providers, from 1.
	Place int
	// Source is an extproviders.ManagedSource in the canonical form.
	Source json.RawMessage
}

// itemID is the provider's item: another title or source keeps it the same item for the machines and for the people
// who switched it off.
func (v InstallationProvider) itemID() string { return hubproto.InstallationItemPrefix + v.ID }

// addProviders puts the installation's providers into a world.
func (w *world) addProviders(list []InstallationProvider) {
	w.providers = list
	for _, v := range list {
		w.items[v.itemID()] = store.CatalogItem{ID: v.itemID(), Kind: store.CatalogProvider, Name: v.Title.In("ru"), Source: string(v.Source)}
		w.entries = append(w.entries, store.EnvEntry{ID: hubproto.InstallationEntryPrefix + v.ID, OrgID: w.org.ID, Layer: store.EnvLayerOrg,
			ScopeID: w.org.ID, ItemID: v.itemID(), Enabled: true, Pinned: v.Locked, Audience: AudienceJSON(Audience{Mode: AudienceTenant}),
			Position: 3*recommendedPosition + v.Place})
	}
}

// looseWorld is a space that is in no organization: the installation's providers alone, with what the machine's owner
// switched off.
func looseWorld(ctx context.Context, st store.Store, sp store.Space, owner string, b builtIns) (*world, error) {
	w := &world{org: store.Org{ID: OrgKey(sp)}, items: map[string]store.CatalogItem{}, installationOnly: true}
	w.addProviders(b.providers)
	if owner != "" {
		off, err := st.EnvBuiltinOffs(ctx, owner)
		if err != nil {
			return nil, err
		}
		w.providerOffs = map[string]map[string]bool{owner: off}
	}
	return w, nil
}

// withProviderOffs is what a person switched off with the installation's providers they switched off everywhere.
func (w *world) withProviderOffs(off map[string]bool, userID string) map[string]bool {
	mine := w.providerOffs[userID]
	if len(mine) == 0 {
		return off
	}
	out := maps.Clone(mine)
	maps.Copy(out, off)
	return out
}

// providerStates say what became of each of the installation's providers for a machine that holds items.
func (w *world) providerStates(owner string, items []hubproto.EnvItem, ex Extra) []hubproto.InstallationProvider {
	var out []hubproto.InstallationProvider
	for _, v := range w.providers {
		s := hubproto.InstallationProvider{ID: v.ID, Title: v.Title, Locked: v.Locked, State: hubproto.ProviderNotSent}
		switch {
		case slices.ContainsFunc(items, func(it hubproto.EnvItem) bool { return it.ItemID == v.itemID() }):
			s.State = hubproto.ProviderSent
		case !v.Locked && w.providerOffs[owner][v.itemID()]:
			s.State = hubproto.ProviderOff
		case ex.Providers:
			s.State = hubproto.ProviderOff // a layer of the organization switched it off
		}
		out = append(out, s)
	}
	return out
}

// blockOf is the installation's block for one machine: inst, which is the same for all machines of the organization, with
// what became of the installation's providers for this one, and whether it needs the policy `setup` for them. w may be nil.
func blockOf(inst *hubproto.InstallationBlock, w *world, owner string, items []hubproto.EnvItem, ex Extra) *hubproto.InstallationBlock {
	if w == nil || len(w.providers) == 0 || !ex.Installation {
		return inst
	}
	states := w.providerStates(owner, items, ex)
	wanted := slices.ContainsFunc(states, func(p hubproto.InstallationProvider) bool { return p.State != hubproto.ProviderOff })
	if !wanted && !ex.InstallationPresets {
		return inst
	}
	out := hubproto.InstallationBlock{}
	if inst != nil {
		out = *inst
	}
	if wanted {
		out.NeedsSetup = append(slices.Clone(out.NeedsSetup), hubproto.NeedsProviders)
	}
	if ex.InstallationPresets {
		out.Providers = states
	}
	return &out
}

// firstSource is a provider's source as a machine without FeatureEnvProvidersV2 reads it. A source that says nothing
// such a machine does not know goes as it is, byte for byte.
func firstSource(raw json.RawMessage) json.RawMessage {
	var src extproviders.ManagedSource
	if json.Unmarshal(raw, &src) != nil {
		return raw
	}
	first := src.First()
	if len(src.ModelInfo) == 0 && src.DefaultModel == "" && src.Texts.Empty() && src.Order == 0 && src.Preset == first.Preset {
		return raw
	}
	out, err := json.Marshal(first)
	if err != nil {
		return raw
	}
	return out
}

// appliedKinds looks at what a machine said it holds: whether any of it came from the installation document, and
// whether any is an organization's. A platform's app is neither: the hub gives it without an organization's say, and one
// whose service has no address any more is withdrawn like a provider the document dropped.
func appliedKinds(applied string) (installation, other bool) {
	var items []hubproto.EnvApplied
	if applied == "" || json.Unmarshal([]byte(applied), &items) != nil {
		return false, applied != ""
	}
	for _, it := range items {
		switch {
		case hubproto.IsInstallationItem(it.ItemID):
			installation = true
		case !strings.HasPrefix(it.ItemID, BuiltInAppItemID("")):
			other = true
		}
	}
	return installation, other
}

// switchProvider switches one of the installation's providers off or back on for a person, for all their machines in
// all their spaces. It needs no organization: the choice is about the person.
func (s *Service) switchProvider(ctx context.Context, st store.Store, userID, itemID string, off bool) (item MeItem, was bool, err error) {
	i := slices.IndexFunc(s.builtIn.providers, func(v InstallationProvider) bool { return v.itemID() == itemID })
	if i < 0 {
		return MeItem{}, false, httpx.ErrNotFound
	}
	v := s.builtIn.providers[i]
	if v.Locked {
		return MeItem{}, false, httpx.Conflict("locked", "Закреплено: выключить нельзя")
	}
	mine, err := st.EnvBuiltinOffs(ctx, userID)
	if err != nil {
		return MeItem{}, false, err
	}
	if mine[itemID] != off {
		if err := st.SetEnvBuiltinOff(ctx, userID, itemID, off, s.now()); err != nil {
			return MeItem{}, false, err
		}
	}
	return MeItem{ItemID: itemID, EntryID: hubproto.InstallationEntryPrefix + v.ID, Kind: store.CatalogProvider, Name: v.Title.In("ru"),
		Layer: store.EnvLayerOrg, Off: off, CanToggle: true}, mine[itemID], nil
}
