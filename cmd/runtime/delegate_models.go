package main

import (
	"context"
	"net/http"
	"slices"

	"github.com/ly-solutions/harnessly/internal/delegation"
	"github.com/ly-solutions/harnessly/internal/extproviders"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/providers"
	"github.com/ly-solutions/harnessly/internal/sameorigin"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// What the delegation asks of the machine's models and accounts (internal/delegation/models.go).

// delegationProfiles are the backend profiles of an agent CLI as a delegated chat may name them, those not set up
// included: an agent that asks for one hears what is missing, not that there is no such profile.
func delegationProfiles(store *providers.Store) func(wire.Provider) []delegation.Profile {
	return func(p wire.Provider) []delegation.Profile {
		if store == nil {
			return nil
		}
		var out []delegation.Profile
		for _, pr := range providers.Presets() {
			if pr.Via != p {
				continue
			}
			d := delegation.Profile{ID: pr.ID, Label: pr.Label, Note: pr.Hint, Models: store.AgentModels(pr), Unlisted: pr.Unlisted,
				Custom: pr.Custom, Blocked: profileBlocked(store, pr)}
			if d.Note == "" {
				d.Note = pr.Host
			}
			if pr.Proxied != "" {
				d.Prefix = extAlias(pr.Proxied, "")
			}
			out = append(out, d)
		}
		return out
	}
}

// profileBlocked is why no chat can start on the profile now, in words; "" when one can.
func profileBlocked(store *providers.Store, p providers.Preset) string {
	if store.Ready(p.ID) {
		return ""
	}
	switch {
	case p.Proxied != "":
		return "the runtime's proxy does not relay this provider (Settings → Providers shows its state)"
	case p.Switched:
		if sw := store.SwitchOf(p.ID); sw == nil || !sw.On() {
			return "it is switched off in Settings → Providers"
		}
		return "it is switched on, but its account is signed out"
	case p.Home != "":
		return "this account of Codex is signed out"
	}
	return "no key is saved for it (Settings → Providers)"
}

// accountBlocked is why no chat can start on an agent CLI's own account, or with profile on one of its profiles: those
// need the CLI, not its sign-in. "" when one can, and while the first look at the machine is still running.
func (m *liveMachine) accountBlocked(p wire.Provider, profile bool) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.machine.Agents) == 0 {
		return ""
	}
	for _, a := range m.machine.Agents {
		if a.Provider != p {
			continue
		}
		switch {
		case a.Status == wire.InstallMissing:
			return "its CLI is not installed on this machine"
		case a.Status == wire.InstallLoginRequired && !profile:
			return "its CLI is signed out on this machine"
		}
		return ""
	}
	return "this machine does not offer it"
}

// profileReach asks the provider the person added whether it answers, by its list of models: free, and nothing is kept.
// A vendor's own profile and a sign-in are not asked, nor a provider whose address or credential is in its launch
// variables: the check would ask another address, or without the key. A 403 is no verdict, a key may be good for messages
// and not for the list.
func profileReach(svc *extproviders.Service) func(context.Context, string) string {
	return func(ctx context.Context, profile string) string {
		list, err := svc.Store.List()
		if err != nil {
			return ""
		}
		for _, p := range list {
			if extProfileID(p.ID) != profile && localCodexProfileID(p.ID) != profile {
				continue
			}
			if routedByEnv(p) {
				return ""
			}
			c, err := svc.Reach(ctx, p.ID)
			if err != nil || c.OK {
				return ""
			}
			switch c.Reason {
			case extproviders.CheckUnreachable:
				return p.Host() + " does not answer"
			case extproviders.CheckUnauthorized:
				if c.Status == http.StatusUnauthorized {
					return p.Host() + " refuses its key"
				}
			case extproviders.CheckRejected:
				return p.Host() + " answers with an error"
			}
			return ""
		}
		return ""
	}
}

// routedByEnv says whether a chat on the provider reaches it by its launch variables and not by the saved address and
// key. One that goes through the runtime's proxy does not take such variables.
func routedByEnv(p extproviders.Provider) bool {
	return !p.Proxied() && slices.ContainsFunc(p.Env, func(v extproviders.EnvVar) bool {
		return v.Secret || slices.Contains([]string{"ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_CUSTOM_HEADERS"}, v.Name)
	})
}

// subagentModelRoutes is the standing mix of a chat's subagents for the person's page: GET shows it, DELETE resets it. from
// says whose it is: the chat's own, of the chat above that delegated it, or the person's default for new chats.
func subagentModelRoutes(d deps, service func() *delegation.Service) []gate.Route {
	serve := func(w http.ResponseWriter, r *http.Request) {
		if sameorigin.Refuse(w, r) {
			return
		}
		if !d.SessionOK(r) {
			secretJSON(w, http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodDelete {
			secretJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
			return
		}
		s, chat := service(), r.URL.Query().Get("chat")
		if s == nil || !wire.ValidConvID(chat) {
			secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request"})
			return
		}
		if r.Method == http.MethodDelete {
			s.ResetStanding(chat)
		}
		mix, at, ok := s.Standing(chat)
		from := "above"
		switch {
		case !ok:
			secretJSON(w, http.StatusOK, map[string]any{"mix": nil})
			return
		case at == chat:
			from = "chat"
		case at == "":
			from = "default"
		}
		secretJSON(w, http.StatusOK, map[string]any{"mix": mix, "from": from})
	}
	return []gate.Route{{Match: func(r *http.Request) bool { return pathIs(r, platformAPI+"/chat/subagent-model") }, Handler: http.HandlerFunc(serve)}}
}
