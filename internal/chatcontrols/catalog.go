package chatcontrols

import (
	"context"
	"errors"
	"slices"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// Machine labels can contain account addresses, endpoints and arbitrary
// provider text. The selector only needs the routing keys and capabilities.
type account struct {
	defaultMode wire.PermissionMode
	Provider    wire.Provider `json:"provider"`
	Profile     string        `json:"profile"`
	Status      string        `json:"status"`
	CanSwitch   bool          `json:"can_switch_model"`
	Source      string        `json:"catalog_source,omitempty"`
	Models      []option      `json:"models"`
}

type option struct {
	ID      string        `json:"agent_model"`
	Efforts []wire.Effort `json:"efforts"`
	Default *wire.Effort  `json:"default_effort,omitempty"`
	Unknown bool          `json:"effort_unknown,omitempty"`
	Fast    bool          `json:"fast"`
	Ultra   bool          `json:"ultracode"`
}

func knownProvider(p wire.Provider) bool { return slices.Contains(wire.Providers, p) }

func options(p wire.Provider, profile string, models []wire.AgentModel) []option {
	out := make([]option, 0, len(models))
	for _, m := range models {
		if !agents.IsLaunchModelID(profile, m.ID) {
			continue
		}
		item := option{ID: m.ID, Efforts: []wire.Effort{}, Unknown: m.EffortUnknown,
			Fast: m.Fast, Ultra: m.Ultracode && p == wire.ProviderClaude && profile == ""}
		for _, e := range m.Efforts {
			if slices.Contains(wire.Efforts, e) && !slices.Contains(item.Efforts, e) {
				item.Efforts = append(item.Efforts, e)
			}
		}
		if m.DefaultEffort != nil && slices.Contains(item.Efforts, *m.DefaultEffort) {
			item.Default = m.DefaultEffort
		}
		out = append(out, item)
	}
	return out
}

var errCatalog = errors.New("machine catalog unavailable")

func (t Tools) accounts(ctx context.Context, filter wire.Provider) ([]account, error) {
	if t.Agents == nil {
		return nil, errCatalog
	}
	list, err := t.Agents(ctx)
	if err != nil || len(list) == 0 {
		return nil, errCatalog
	}
	out := []account{}
	for _, a := range list {
		if !knownProvider(a.Provider) || filter != "" && filter != a.Provider {
			continue
		}
		status := string(a.Status)
		if !slices.Contains(wire.AgentInstallStatuses, a.Status) {
			status = "unknown"
		}
		own := account{Provider: a.Provider, defaultMode: a.DefaultPermission, Status: status, CanSwitch: a.CanSwitchModel && a.Status == wire.InstallReady,
			Models: options(a.Provider, "", a.Models)}
		if c := a.ModelCatalog; c != nil && (c.Source == "models-cache" || c.Source == "static") {
			own.Source = c.Source
		}
		out = append(out, own)
		for _, p := range a.Profiles {
			if !wire.ValidProfileID(p.ID) {
				continue
			}
			// A configured backend needs an installed CLI, not that CLI's own login.
			state := status
			if a.Status == wire.InstallReady || a.Status == wire.InstallLoginRequired {
				switch {
				case !p.Configured:
					state = "not-configured"
				case p.Vendor == wire.VendorAuto:
					state = "automatic-routing"
				default:
					state = string(wire.InstallReady)
				}
			}
			out = append(out, account{Provider: a.Provider, Profile: p.ID, Status: state, defaultMode: a.DefaultPermission,
				CanSwitch: a.CanSwitchModel && state == string(wire.InstallReady), Models: options(a.Provider, p.ID, p.Models)})
		}
	}
	return out, nil
}

// Require one unambiguous entry in the exact account on every write. In
// particular, the v2 CLI also accepts some uncatalogued IDs for legacy pages.
func resolve(list []account, provider wire.Provider, profile, id string, current wire.Conversation) (option, error) {
	var found *account
	for i := range list {
		a := &list[i]
		if a.Provider == provider && a.Profile == profile {
			if found != nil {
				return option{}, errors.New("ambiguous account")
			}
			found = a
		}
	}
	if found == nil || !found.CanSwitch {
		return option{}, errors.New("account or model switching unavailable")
	}
	// A replacement may otherwise pick up a more permissive default after
	// restart. Do not write a permission mode from an agent to compensate.
	if current.RunsIn != "" && current.RunsIn != wire.PermissionBypass {
		mode := found.defaultMode
		if current.Model != nil && current.Model.Permission != "" {
			mode = current.Model.Permission
		}
		if !current.RunsIn.Known() || !mode.Known() || mode == wire.PermissionBypass ||
			current.RunsIn == wire.PermissionPlan && mode != wire.PermissionPlan {
			return option{}, errors.New("the change cannot preserve this chat's permission mode")
		}
	}
	var target option
	for _, m := range found.Models {
		if m.ID == id {
			if target.ID != "" {
				return option{}, errors.New("ambiguous model")
			}
			target = m
		}
	}
	if target.ID == "" {
		return option{}, errors.New("model unavailable for this account, read current_chat_catalog")
	}
	return target, nil
}
