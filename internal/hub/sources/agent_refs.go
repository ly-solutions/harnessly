package sources

import (
	"context"
	"regexp"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

var localServerID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)

// AgentRefs gives the exact tool catalog reference for a managed account.
// The machine holding a published local server hides the remote twin. Its
// catalog uses mcp-<local id> instead. Never match names, products or URLs.
// The caller still checks permissions, schemas and arguments at use time.
func (s *Service) AgentRefs(ctx context.Context, by Caller, accounts []Connection) (map[string]string, error) {
	held := map[string]bool{}
	if by.Machine != "" {
		rows, err := s.db.Query(ctx, `SELECT b.connection_id FROM connection_bindings b
 JOIN connections c ON c.id=b.connection_id
 WHERE c.owner_id=? AND c.scope=? AND c.managed=1 AND b.machine_id=?`, by.User, ScopeUser, by.Machine)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			held[id] = true
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	refs := map[string]string{}
	count := map[string]int{}
	for _, c := range accounts {
		if by.User == "" || c.Owner != by.User || c.Scope != ScopeUser || !c.Managed || c.Version <= 0 {
			continue
		}
		ref := c.ID
		if held[c.ID] && c.Config[hubproto.ConfigLocal] != "" {
			id := c.Config[hubproto.ConfigOriginID]
			if c.Origin != by.Machine || c.Kind != "mcp" || c.Config[hubproto.ConfigLocal] != hubproto.LocalMCP || !localServerID.MatchString(id) {
				continue
			}
			ref = "mcp-" + id
		} else if c.Config[configScoutOnly] == "yes" || (c.Config[hubproto.ConfigLocal] != "" && c.Origin == by.Machine) {
			// A local-only publication is invisible outside its origin.
			// Do not suggest a stale local ID after a release or a rebind.
			continue
		}
		refs[c.ID] = ref
		count[ref]++
	}
	for id, ref := range refs {
		if count[ref] != 1 {
			delete(refs, id)
		}
	}
	return refs, nil
}

// ManagedIDs maps only advertised, exact aliases to their durable IDs.
// A watcher runs on the hub and cannot keep a machine-local alias.
func (s *Service) ManagedIDs(ctx context.Context, by Caller) (map[string]string, error) {
	accounts, err := s.OwnConnections(ctx, by.User)
	if err != nil {
		return nil, err
	}
	refs, err := s.AgentRefs(ctx, by, accounts)
	if err != nil {
		return nil, err
	}
	ids := map[string]string{}
	for id, ref := range refs {
		if strings.HasPrefix(ref, "mcp-") && by.Machine != "" && ref != id {
			ids[ref] = id
		} else if strings.HasPrefix(ref, "conn_") {
			ids["hub-"+ref] = id
		}
	}
	return ids, nil
}
