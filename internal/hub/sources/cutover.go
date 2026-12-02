package sources

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Stage 3 (docs/hub/sources.md «Переезд»): a machine hands one of its own connections to the hub, and takes it back.
//
// Cutover keeps the connection managed with its source's spec approved by the owner (the machine is the owner's and the
// owner ran it there) and its cursor and memo as the machine had them after its last kept batch, and binds it to the
// very machine with epoch 1; the machine switches its source over when the binding comes. A second machine with the
// same account gets a proposal to merge and nothing is made: two connections of one account would read it twice. A
// repeated cutover of the same connection (an answer lost, or a way back and forth again) takes the row it made.
//
// Release is managed=false: the binding's epoch moves on with no machine, so a holder's late commit is not_holder, and
// the answer is the source's spec and state now, which the machine runs as its own again.

// CutoverReason is the reason of the binding a cutover makes.
const CutoverReason = "cutover"

// Cutover takes a machine's connection over.
func (s *Service) Cutover(ctx context.Context, by Caller, in hubproto.Cutover) (hubproto.CutoverAnswer, error) {
	var ans hubproto.CutoverAnswer
	if by.User == "" || by.Machine == "" {
		return ans, httpx.New(http.StatusForbidden, "cutover_no_owner", "У машины нет владельца, которому отдать подключение")
	}
	if in.Origin == "" || len(in.Origin) > 100 || in.Account == "" || !json.Valid(in.Spec) {
		return ans, httpx.Invalid("cutover", "Подключение без id, аккаунта или спецификации источника")
	}
	if in.Kind != "connector" && in.Kind != "mcp" {
		return ans, httpx.Invalid("kind", "Переезжают коннекторы и рецепты MCP")
	}
	if in.Class == "" {
		in.Class = hubproto.ClassCursor
	}
	if in.Class != hubproto.ClassCursor && in.Class != hubproto.ClassAck && in.Class != hubproto.ClassExclusive {
		return ans, httpx.Invalid("class", "Класс источника: cursor, ack или exclusive")
	}
	conns, err := s.OwnConnections(ctx, by.User)
	if err != nil {
		return ans, err
	}
	var mine *Connection
	for i, c := range conns {
		if c.Origin == by.Machine && c.Config[hubproto.ConfigOriginID] == in.Origin {
			mine = &conns[i]
			break
		}
	}
	if mine == nil {
		for _, c := range conns {
			if c.Managed && c.Config[hubproto.ConfigAccount] == in.Account {
				b, _ := s.Binding(ctx, c.ID)
				m := b.Machine
				if m == "" {
					m = c.Origin
				}
				p := &hubproto.MergeProposal{Connection: c.ID, Name: c.Name, Machine: m}
				if mm, err := s.db.S().MachineByID(ctx, m); err == nil {
					p.MachineName = mm.Name
				}
				ans.Merge = p
				return ans, nil
			}
		}
	}
	cfg := map[string]string{}
	for k, v := range in.Config {
		if k == hubproto.ConfigOriginID || k == hubproto.ConfigOriginFP || k == hubproto.ConfigAccount {
			continue
		}
		cfg[k] = v
	}
	cfg[hubproto.ConfigOriginID], cfg[hubproto.ConfigOriginFP], cfg[hubproto.ConfigAccount] = in.Origin, in.FP, in.Account
	auth := Auth{Kind: hubproto.AuthNone}
	if in.Auth != nil {
		auth = Auth{Kind: in.Auth.Kind, Secret: in.Auth.Secret, Header: in.Auth.Header}
		if err := auth.valid(); err != nil || auth.Kind == hubproto.AuthOAuth2Code {
			return ans, httpx.Invalid("auth", "Ключ подключения: bearer или header с именем секрета")
		}
	}
	var c Connection
	var src Source
	if mine != nil {
		c = *mine
		srcs, err := s.Sources(ctx, c.ID)
		if err != nil {
			return ans, err
		}
		if len(srcs) == 0 {
			if src, err = s.AddSource(ctx, c.ID, in.StartMode); err != nil {
				return ans, err
			}
		} else {
			src = srcs[0]
		}
		raw, _ := json.Marshal(cfg)
		araw, _ := json.Marshal(auth)
		// The class comes with the move again; an exclusive connection is pinned to the machine it comes from now.
		if _, err := s.db.Exec(ctx, `UPDATE connections SET name = ?, config = ?, auth = ?, source_class = ?, origin = ?, version = version + 1, updated_at = ? WHERE id = ?`,
			in.Name, string(raw), string(araw), in.Class, by.Machine, store.Ms(s.now()), c.ID); err != nil {
			return ans, err
		}
	} else {
		sp, _ := s.db.S().MachineByID(ctx, by.Machine)
		c, err = s.CreateConnection(ctx, Connection{Owner: by.User, Space: sp.SpaceID, Kind: in.Kind, Name: in.Name, Config: cfg,
			SourceClass: in.Class, Origin: by.Machine, Auth: auth})
		if err != nil {
			return ans, err
		}
		if src, err = s.AddSource(ctx, c.ID, in.StartMode); err != nil {
			return ans, err
		}
	}
	hash, err := s.ProposeVersion(ctx, src.ID, in.Spec, in.ReadTools)
	if err != nil {
		return ans, err
	}
	if err := s.ApproveVersion(ctx, src.ID, hash, by.User); err != nil {
		return ans, err
	}
	memo := s.memo.seal(c.Owner, src.ID, in.State.Memo)
	if _, err := s.db.Exec(ctx, `UPDATE source_state SET cursor = ?, memo = ?, last_ok = ?, last_error = '', updated_at = ? WHERE source_id = ?`,
		in.State.Cursor, memo, in.LastOK, store.Ms(s.now()), src.ID); err != nil {
		return ans, err
	}
	if _, err := s.db.Exec(ctx, `UPDATE connections SET managed = 1, updated_at = ? WHERE id = ?`, store.Ms(s.now()), c.ID); err != nil {
		return ans, err
	}
	b, err := s.Bind(ctx, c.ID, by.Machine, CutoverReason)
	if err != nil {
		return ans, err
	}
	s.log.Info("connection cut over to the hub", "connection", c.ID, "machine", by.Machine, "origin", in.Origin, "epoch", b.Epoch)
	return hubproto.CutoverAnswer{Connection: c.ID, Source: src.ID, Epoch: b.Epoch}, nil
}

// Release takes a managed connection back to the machine that asks: managed off, the epoch moved on with no machine,
// and the source's spec and state now.
func (s *Service) Release(ctx context.Context, by Caller, id string) (hubproto.Release, error) {
	var out hubproto.Release
	c, err := s.Connection(ctx, id)
	if errors.Is(err, ErrNotFound) || (err == nil && c.Owner != by.User) {
		return out, httpx.New(http.StatusNotFound, hubproto.ConnNoConnection, "Нет такого подключения")
	}
	if err != nil {
		return out, err
	}
	now := store.Ms(s.now())
	err = s.db.TxRetry(ctx, func(st store.Store) error {
		q := st.Q()
		if _, err := q.Exec(ctx, `INSERT INTO connection_bindings (connection_id) VALUES (?) ON CONFLICT (connection_id) DO NOTHING`, id); err != nil {
			return err
		}
		if _, err := readBinding(ctx, q, id, forUpdate(s.db)); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `UPDATE connection_bindings SET machine_id = '', epoch = epoch + 1, bound_at = ?, acked_at = 0, reason = 'released', waiting = '' WHERE connection_id = ?`, now, id); err != nil {
			return err
		}
		if _, err := q.Exec(ctx, `UPDATE connections SET managed = 0, version = version + 1, updated_at = ? WHERE id = ?`, now, id); err != nil {
			return err
		}
		var srcID, spec string
		err := q.QueryRow(ctx, `SELECT src.id, COALESCE(v.spec, '') FROM sources src LEFT JOIN source_versions v ON v.source_id = src.id AND v.hash = src.approved_version
			WHERE src.connection_id = ? ORDER BY src.id LIMIT 1`, id).Scan(&srcID, &spec)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if spec != "" {
			out.Spec = json.RawMessage(spec)
		}
		state, err := s.readState(ctx, q, srcID, true)
		if err != nil {
			return err
		}
		out.State = state
		return nil
	})
	if err != nil {
		return out, err
	}
	out.Origin = c.Config[hubproto.ConfigOriginID]
	s.log.Info("connection released to a machine", "connection", id, "machine", by.Machine)
	// The holder hears it at its next beat; the owner's machines are told at once.
	s.syncOwner(ctx, c.Owner)
	return out, nil
}

// OAuthFor makes an owner's managed connection sign in with OAuth (the machine that made it found the endpoints).
func (s *Service) OAuthFor(ctx context.Context, by Caller, id string, o hubproto.OAuthSettings) error {
	c, err := s.Connection(ctx, id)
	if errors.Is(err, ErrNotFound) || (err == nil && c.Owner != by.User) {
		return httpx.New(http.StatusNotFound, hubproto.ConnNoConnection, "Нет такого подключения")
	}
	if err != nil {
		return err
	}
	if c.Auth.Kind == hubproto.AuthOAuth2Code {
		if r, err := s.oauthRow(ctx, s.db.S().Q(), id, false); err == nil && r.token == o.TokenEndpoint && r.authorize == o.AuthorizeEndpoint && r.status == oauthOK {
			return nil // signed in already with these endpoints
		}
	}
	return s.SetOAuth(ctx, id, OAuthConfig{AuthorizeEndpoint: o.AuthorizeEndpoint, TokenEndpoint: o.TokenEndpoint, RegisterEndpoint: o.RegisterEndpoint,
		Scope: o.Scope, Resource: o.Resource, ClientID: o.ClientID, Route: o.Route})
}

// originFingerprint is the fingerprint of an event of a connection that came over from a machine: the one it had there.
func originFingerprint(c Connection, ext string) string {
	fp := c.Config[hubproto.ConfigOriginFP]
	if fp == "" || ext == "" || !strings.HasSuffix(fp, ":") {
		return ""
	}
	return fp + ext
}
