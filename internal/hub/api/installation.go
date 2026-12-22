package api

import (
	"context"
	"errors"

	"github.com/ly-solutions/harnessly/internal/hub/env"
	"github.com/ly-solutions/harnessly/internal/hub/features"
	"github.com/ly-solutions/harnessly/internal/hub/installation"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

var errFlagsUnread = errors.New("the organization's flags could not be read")

// installationBlock is what the machines of an organization (or of a space in none, "space:<id>") get of the
// installation document, `auto` resolved to what this hub serves them. While the organization's choice of the safe cannot
// be read there is no answer: a guess would move the machines' secrets.
func (h *Hub) installationBlock(ctx context.Context, orgKey string) (*hubproto.InstallationBlock, error) {
	served := installation.Served{Memory: h.cfg.Memory, Messages: h.cfg.Peers}
	if h.Safe != nil {
		on, sure := h.Features.Answer(ctx, orgKey, features.SecretsVault)
		if !sure {
			return nil, errFlagsUnread
		}
		served.Safe = on
	}
	return h.cfg.Installation.Block(served), nil
}

// installationProviders are the model providers of the installation document as the environment gives them.
func installationProviders(doc *installation.Document) []env.InstallationProvider {
	var out []env.InstallationProvider
	for _, v := range doc.MachineProviders() {
		out = append(out, env.InstallationProvider{ID: v.ID, Title: v.Title, Locked: v.Locked, Place: v.Place, Source: v.Source})
	}
	return out
}
