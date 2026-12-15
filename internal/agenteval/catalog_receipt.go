package agenteval

import (
	"encoding/json"
	"strings"
)

// Snapshot the identities handed out by setup.connections before the agent
// starts. Account IDs are opaque and change with every stand.
type fixtureAccount struct {
	id, slug, name, catalog string
}

func (s *Stand) catalogOf(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "hub-") || strings.HasPrefix(ref, "conn_") {
		return ""
	}
	id, qualified := strings.CutPrefix(ref, "mcp-")
	for _, a := range s.catalog {
		if a.id == id {
			return a.catalog
		}
	}
	if qualified {
		return ""
	}
	// An unqualified alias must resolve to one account in the stand.
	var found string
	for _, a := range s.catalog {
		if ref == a.slug || ref == a.catalog || strings.EqualFold(ref, a.name) {
			if found != "" {
				return ""
			}
			found = a.catalog
		}
	}
	return found
}

func (s *Stand) bindCatalog(calls []Call) {
	for i := range calls {
		c := &calls[i]
		c.CatalogID = ""
		switch c.Name {
		case "harnessly-hub.api_request", "harnessly-hub.call", "harnessly-hub.tool_schema":
			var q struct{ Connection string }
			if json.Unmarshal(c.Args, &q) == nil {
				c.CatalogID = s.catalogOf(q.Connection)
			}
		}
	}
}
