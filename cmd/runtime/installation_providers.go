package main

import (
	"path/filepath"
	"slices"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/extproviders"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// The model providers and the templates of the installation document (docs/hub/installation.md) on this machine. The
// providers are items of the environment list and come in with the setup (env_setup.go); the templates are in the
// installation's part of the list and take effect at once. Both are gone with their entries.

// What became of a provider of the installation here: codes `harnessly doctor config providers` has words for.
const (
	providerApplied = "applied"
	providerWaiting = "waiting" // a secret it names is not in the safe or not allowed for its server
	providerPending = "pending" // the setup has not got to it yet
	providerFailed  = "failed"
	providerOff     = "off"    // the machine's owner switched it off
	providerPolicy  = "policy" // policy.toml does not allow setup
	providerOldHere = "agent"  // the agent or the runtime is too old, or the setup is off (RUNTIME_ENV_SETUP)
)

// installationProvider is one of the installation's providers as it is on this machine.
type installationProvider struct {
	ID     string        `json:"id"`
	Title  hubproto.Text `json:"title"`
	Locked bool          `json:"locked,omitempty"`
	State  string        `json:"state"`
	// Secrets are the NAMES of the secrets it waits for.
	Secrets []string `json:"secrets,omitempty"`
	Message string   `json:"message,omitempty"`
	// PolicyUnset: the policy file does not know `setup` at all.
	PolicyUnset bool `json:"policyUnset,omitempty"`
}

func templatesOf(block *hubproto.InstallationBlock) []hubproto.InstallationPreset {
	if block == nil {
		return nil
	}
	return block.ProviderPresets
}

// takeTemplates puts the installation's templates into the form. Bad ones leave the form as it was.
func takeTemplates(block *hubproto.InstallationBlock) {
	if err := extproviders.SetConfigured(templatesOf(block)); err != nil {
		agent.Log("warn", "installation: the templates of the providers were not taken, the earlier ones stay", agent.F{K: "error", V: err.Error()})
	}
}

// providersOf says what became of the installation's providers. dir is the link folder the list is in.
func providersOf(block *hubproto.InstallationBlock, allow *hubproto.EnvAllow, dir string, svc *extproviders.Service) []installationProvider {
	if block == nil || len(block.Providers) == 0 {
		return nil
	}
	var list struct {
		Items []hubproto.EnvItem `json:"items"`
	}
	_ = readJSONFile(filepath.Join(dir, "environment.json"), &list)
	var done hubproto.EnvSetupState
	_ = readJSONFile(filepath.Join(dir, hubproto.EnvSetupFile), &done)
	out := make([]installationProvider, 0, len(block.Providers))
	for _, p := range block.Providers {
		v := installationProvider{ID: p.ID, Title: p.Title, Locked: p.Locked}
		id := hubproto.InstallationItemPrefix + p.ID
		item := slices.IndexFunc(list.Items, func(it hubproto.EnvItem) bool { return it.ItemID == id })
		said := slices.IndexFunc(done.Items, func(it hubproto.EnvApplied) bool { return it.ItemID == id })
		switch {
		case p.State == hubproto.ProviderOff:
			v.State = providerOff
		case allow != nil && !allow.Setup:
			v.State, v.PolicyUnset = providerPolicy, slices.Contains(allow.Unmentioned, hubproto.PolicyKeySetup)
		case p.State == hubproto.ProviderNotSent || item < 0:
			v.State = providerOldHere
		case said >= 0 && done.Items[said].Status == hubproto.EnvError:
			v.State, v.Message = providerFailed, done.Items[said].Message
		case !svc.HasManaged(id):
			v.State = providerPending
		default:
			v.State = providerApplied
			if src, err := extproviders.ParseManagedSource(list.Items[item].Source); err == nil {
				if v.Secrets = svc.Waiting(src); len(v.Secrets) > 0 {
					v.State = providerWaiting
				}
			}
		}
		out = append(out, v)
	}
	return out
}

// machineConfig is the state of the installation's settings with what became of its providers and checks.
func machineConfig(d deps) *defaultsState {
	h := defaultsOf(d.DataDir)
	out := *h.state.Load()
	h.mu.Lock()
	block, allow, dir := h.facts.Block, h.facts.Allow, h.linkDir
	h.mu.Unlock()
	out.Providers = providersOf(block, allow, dir, extProvidersFor(d))
	out.Checks = checksHere(block, allow, customChecksFor(d))
	return &out
}
