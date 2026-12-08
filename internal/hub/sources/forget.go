package sources

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"net/http"
	"strings"
)

// ForgetSource disconnects only the caller's cutover record. The local ID handles a
// create whose reply never arrived. No authentication data or shared account is matched by name.
func (s *Service) ForgetSource(ctx context.Context, by Caller, id, origin string) (hubproto.Release, error) {
	var snapshot hubproto.Release
	if by.Machine == "" || by.User == "" || origin == "" {
		return snapshot, httpx.Invalid("origin", "Missing source origin")
	}
	var c Connection
	if id != "" {
		var err error
		c, err = s.Connection(ctx, id)
		if errors.Is(err, ErrNotFound) {
			return snapshot, nil
		}
		if err != nil {
			return snapshot, err
		}
		if c.Owner != by.User || c.Origin != by.Machine || c.Config[hubproto.ConfigOriginID] != origin || c.Scope != ScopeUser {
			return snapshot, httpx.New(http.StatusNotFound, hubproto.ConnNoConnection, "Нет такого подключения")
		}
	} else {
		list, err := s.OwnConnections(ctx, by.User)
		if err != nil {
			return snapshot, err
		}
		for _, x := range list {
			if x.Scope == ScopeUser && x.Origin == by.Machine && x.Config[hubproto.ConfigOriginID] == origin {
				c = x
				break
			}
		}
		if c.ID == "" {
			return snapshot, nil
		}
	}
	err := s.db.TxRetry(ctx, func(st store.Store) error {
		q := st.Q()
		if _, err := readBinding(ctx, q, c.ID, forUpdate(s.db)); err != nil {
			return err
		}
		if c.Config["connector"] == ConnectorWebhook {
			var src string
			err := q.QueryRow(ctx, "SELECT id FROM sources WHERE connection_id = ? ORDER BY id LIMIT 1", c.ID).Scan(&src)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if src != "" {
				state, err := s.readState(ctx, q, src, true)
				if err != nil {
					return err
				}
				snapshot.State.Memo = state.Memo
			}
		}
		return deleteConnectionRows(ctx, q, c.ID, by.User)
	})
	if err == nil {
		s.syncOwner(ctx, by.User)
	}
	return snapshot, err
}

func (s *Service) editOrigin(ctx context.Context, by Caller, req hubproto.ConnRequest) error {
	e := req.Edit
	if e == nil || req.OriginID == "" {
		return httpx.Invalid("edit", "Missing source edit")
	}
	c, err := s.Connection(ctx, req.Connection)
	if err != nil || c.Owner != by.User || !c.Managed || c.Origin != by.Machine || c.Config[hubproto.ConfigOriginID] != req.OriginID {
		return httpx.New(http.StatusNotFound, hubproto.ConnNoConnection, "Нет такого подключения")
	}
	if e.Name != "" && len(e.Next) == 0 && len(e.Previous) == 0 {
		if strings.TrimSpace(e.Name) == "" || len(e.Name) > 4096 {
			return httpx.Invalid("name", "Invalid name")
		}
		_, err = s.db.Exec(ctx, `UPDATE connections SET name=?,version=version+1,updated_at=? WHERE id=? AND managed=1 AND name<>?`, e.Name, msNow(s), c.ID, e.Name)
	} else {
		if e.Name != "" || c.Config[hubproto.ConfigLocalAccount] == "" || c.Config["connector"] != "mcp-recipe" || !json.Valid(e.Next) || !json.Valid(e.Previous) {
			return httpx.Invalid("recipe", "Invalid recipe edit")
		}
		var next struct {
			Connector string
			Config    map[string]string
		}
		if json.Unmarshal(e.Next, &next) != nil || next.Connector != "mcp-recipe" || next.Config["server"] != "" {
			return httpx.Invalid("recipe", "Cannot change the bound account")
		}
		srcs, err := s.Sources(ctx, c.ID)
		if err != nil {
			return err
		}
		if len(srcs) != 1 {
			return httpx.Invalid("source", "Expected one source")
		}
		sid := srcs[0].ID
		old, hash := SpecHash(e.Previous), SpecHash(e.Next)
		if srcs[0].ApprovedVersion == hash {
			return nil
		}
		err = s.db.TxRetry(ctx, func(st store.Store) error {
			q := st.Q()
			if _, err := readBinding(ctx, q, c.ID, forUpdate(s.db)); err != nil {
				return err
			}
			now := msNow(s)
			res, err := q.Exec(ctx, `UPDATE sources SET approved_version=?,updated_at=? WHERE id=? AND approved_version=?`, hash, now, sid, old)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return httpx.New(http.StatusConflict, hubproto.ConnChanged, "Рецепт уже изменился")
			}
			if _, err = q.Exec(ctx, `INSERT INTO source_versions (source_id,hash,spec,read_tools,approved_by,approved_at,created_at) VALUES (?,?,?,'[]',?,?,?) ON CONFLICT (source_id,hash) DO UPDATE SET approved_by=excluded.approved_by,approved_at=excluded.approved_at`, sid, hash, string(e.Next), by.User, now, now); err != nil {
				return err
			}
			_, err = q.Exec(ctx, `UPDATE connections SET version=version+1,updated_at=? WHERE id=?`, now, c.ID)
			return err
		})
		if err != nil {
			return err
		}
	}
	if err == nil {
		s.syncOwner(ctx, by.User)
	}
	return err
}

// deleteConnectionRows removes a connection with its sources, their state and its binding, in the caller's transaction.
func deleteConnectionRows(ctx context.Context, q store.Q, id, owner string) error {
	for _, table := range []string{"source_state", "source_versions", "hook_aliases", "hook_seen", "dot_scout_sources"} {
		if _, err := q.Exec(ctx, "DELETE FROM "+table+" WHERE source_id IN (SELECT id FROM sources WHERE connection_id = ?)", id); err != nil {
			return err
		}
	}
	// The texts of its chat messages the journal kept go with it.
	if _, err := q.Exec(ctx, "DELETE FROM bus_event_content WHERE owner_id = ? AND connection = ?", owner, id); err != nil {
		return err
	}
	for _, table := range []string{"hook_spool", "connection_oauth_flows", "connection_oauth", "connection_tools", "sources", "connection_bindings"} {
		if _, err := q.Exec(ctx, "DELETE FROM "+table+" WHERE connection_id = ?", id); err != nil {
			return err
		}
	}
	_, err := q.Exec(ctx, "DELETE FROM connections WHERE id = ? AND owner_id = ?", id, owner)
	return err
}
