package docs

import (
	"net/url"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/docsreader"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// ReaderAddress is where the hub's documents are read, before the slug (https://hub.example.com/agents/docs/); "" while
// the hub keeps none.
func (s *Service) ReaderAddress() string {
	if !s.Status().Documents {
		return ""
	}
	return docsreader.Address(s.cfg.PublicURL)
}

// Told is what a machine is told of the documents when it connects: where they are read, and the hosts of their old
// address (/a/<slug>), which a machine cannot know by itself. Never nil: a hub without documents says so, or a machine
// could not tell it from an older hub.
func (s *Service) Told() *hubproto.HubDocs {
	d := &hubproto.HubDocs{Reader: s.ReaderAddress()}
	if d.Reader == "" {
		return d
	}
	d.OldHosts = slices.Clone(s.cfg.DocsLegacyHosts)
	if u, err := url.Parse(s.cfg.ArtifactsPublicURL); err == nil && u.Scheme == "https" && u.Host != "" {
		if h := strings.ToLower(u.Host); !slices.Contains(d.OldHosts, h) {
			d.OldHosts = append(d.OldHosts, h)
		}
	}
	return d
}
