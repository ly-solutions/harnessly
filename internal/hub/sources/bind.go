package sources

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/safego"
)

// BindingRow is a connection's binding as the hub keeps it.
type BindingRow struct {
	Connection string
	Machine    string
	Epoch      int64
	BoundAt    int64
	AckedAt    int64
	Prev       string
	ReboundAt  int64
	Reason     string
	Waiting    string
}

// Binding reads a connection's binding; a connection bound nowhere has the zero row.
func (s *Service) Binding(ctx context.Context, connection string) (BindingRow, error) {
	return readBinding(ctx, s.db.S().Q(), connection, "")
}

func readBinding(ctx context.Context, q store.Q, connection, lock string) (BindingRow, error) {
	b := BindingRow{Connection: connection}
	err := q.QueryRow(ctx, `SELECT machine_id, epoch, bound_at, acked_at, prev_machine, rebound_at, reason, waiting FROM connection_bindings WHERE connection_id = ?`+lock, connection).
		Scan(&b.Machine, &b.Epoch, &b.BoundAt, &b.AckedAt, &b.Prev, &b.ReboundAt, &b.Reason, &b.Waiting)
	if errors.Is(err, sql.ErrNoRows) {
		return b, nil
	}
	return b, err
}

// Bind binds a connection to a machine with the next epoch, in one transaction with the read of its sources' states,
// and hands the machine the binding over its link. It takes effect when the machine acknowledges it; without that the
// rebinder chooses again after AckGrace.
func (s *Service) Bind(ctx context.Context, connection, machine, reason string) (hubproto.Binding, error) {
	var out hubproto.Binding
	now := store.Ms(s.now())
	err := s.db.TxRetry(ctx, func(st store.Store) error {
		q := st.Q()
		if _, err := q.Exec(ctx, `INSERT INTO connection_bindings (connection_id) VALUES (?) ON CONFLICT (connection_id) DO NOTHING`, connection); err != nil {
			return err
		}
		cur, err := readBinding(ctx, q, connection, forUpdate(s.db))
		if err != nil {
			return err
		}
		prev, rebound := cur.Prev, cur.ReboundAt
		if cur.Machine != "" && cur.Machine != machine {
			prev, rebound = cur.Machine, now
		}
		if _, err := q.Exec(ctx, `UPDATE connection_bindings SET machine_id = ?, epoch = epoch + 1, bound_at = ?, acked_at = 0, prev_machine = ?, rebound_at = ?, reason = ?, waiting = '' WHERE connection_id = ?`,
			machine, now, prev, rebound, reason, connection); err != nil {
			return err
		}
		out, err = s.bindingOf(ctx, q, connection, cur.Epoch+1)
		return err
	})
	if err != nil {
		return out, err
	}
	s.stats.count(&s.stats.rebinds, reason, 1)
	s.log.Info("connection bound", "connection", connection, "machine", machine, "epoch", out.Epoch, "reason", reason)
	if s.link != nil && s.link.Online(machine) {
		cctx, cancel := context.WithTimeout(ctx, callTimeout)
		if _, err := s.link.Do(cctx, machine, hubproto.OpConnBind, out, callTimeout); err != nil {
			s.log.Info("conn.bind not delivered, the machine takes it from its list", "connection", connection, "machine", machine, "error", err)
		}
		cancel()
	}
	return out, nil
}

// bindingOf is the binding of a connection at an epoch: its approved sources with their states, read in q.
func (s *Service) bindingOf(ctx context.Context, q store.Q, connection string, epoch int64) (hubproto.Binding, error) {
	c, err := scanConnection(q.QueryRow(ctx, `SELECT `+connCols+` FROM connections WHERE id = ?`, connection))
	if err != nil {
		return hubproto.Binding{}, err
	}
	cfg := map[string]string{}
	var fields []string
	for k, v := range c.Config {
		if f, ok := strings.CutPrefix(k, SafePrefix); ok {
			fields = append(fields, f)
			continue
		}
		cfg[k] = v
	}
	slices.Sort(fields)
	b := hubproto.Binding{Connection: c.ID, Epoch: epoch, Version: c.Version, Kind: c.Kind, Name: c.Name, Config: cfg, SourceClass: c.SourceClass, Secrets: fields, Sources: []hubproto.BoundSource{}}
	if c.SourceClass != hubproto.ClassCursor {
		at, err := s.startAfter(ctx, q, connection)
		if err != nil {
			return b, err
		}
		b.StartAfter = at
	}
	if c.Auth.Kind != hubproto.AuthNone {
		b.Auth = &hubproto.ConnAuth{Kind: c.Auth.Kind, Header: c.Auth.Header}
	}
	rows, err := q.Query(ctx, `SELECT src.id, src.approved_version, src.start_mode, v.spec, v.read_tools, ss.seq, ss.last_commit_id, ss.cursor, ss.memo
		FROM sources src JOIN source_versions v ON v.source_id = src.id AND v.hash = src.approved_version
		JOIN source_state ss ON ss.source_id = src.id
		WHERE src.connection_id = ? AND src.enabled = 1 AND src.approved_version <> '' ORDER BY src.id`, connection)
	if err != nil {
		return b, err
	}
	defer rows.Close()
	for rows.Next() {
		var bs hubproto.BoundSource
		var spec, tools, memo string
		if err := rows.Scan(&bs.ID, &bs.Version, &bs.StartMode, &spec, &tools, &bs.State.Seq, &bs.State.LastCommitID, &bs.State.Cursor, &memo); err != nil {
			return b, err
		}
		bs.Spec = json.RawMessage(spec)
		_ = json.Unmarshal([]byte(tools), &bs.ReadTools)
		if memo != "" {
			bs.State.Memo = s.memo.open(c.Owner, bs.ID, memo)
		}
		b.Sources = append(b.Sources, bs)
	}
	return b, rows.Err()
}

// startAfter is when the holder of an ack or exclusive connection may start (stage 5): the holder before it stops by
// itself AckSelfStop after the hub's last word to it, so the new one waits that long from the old one's last contact
// (its last beat or link, never later than the move), with a minute's margin. 0 when nothing is to wait for.
func (s *Service) startAfter(ctx context.Context, q store.Q, connection string) (int64, error) {
	var machine, prev string
	var rebound int64
	err := q.QueryRow(ctx, `SELECT machine_id, prev_machine, rebound_at FROM connection_bindings WHERE connection_id = ?`, connection).Scan(&machine, &prev, &rebound)
	if errors.Is(err, sql.ErrNoRows) || prev == "" || prev == machine {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var beat, seen sql.NullInt64
	if err := q.QueryRow(ctx, `SELECT COALESCE((SELECT at FROM executor_beats WHERE machine_id = ?), 0), COALESCE((SELECT last_seen_at FROM machines WHERE id = ?), 0)`, prev, prev).Scan(&beat, &seen); err != nil {
		return 0, err
	}
	contact := min(max(beat.Int64, seen.Int64), rebound)
	at := contact + (hubproto.AckSelfStop + time.Minute).Milliseconds()
	if at <= rebound {
		return 0, nil
	}
	return at, nil
}

// ListFor is a machine's whole versioned list of bindings among managed connections.
func (s *Service) ListFor(ctx context.Context, machine string) (hubproto.BindingList, error) {
	list := hubproto.BindingList{Bindings: []hubproto.Binding{}}
	rows, err := s.db.Query(ctx, `SELECT b.connection_id, b.epoch FROM connection_bindings b JOIN connections c ON c.id = b.connection_id
		WHERE b.machine_id = ? AND c.managed = 1 ORDER BY b.connection_id`, machine)
	if err != nil {
		return list, err
	}
	type ce struct {
		id    string
		epoch int64
	}
	var all []ce
	for rows.Next() {
		var x ce
		if err := rows.Scan(&x.id, &x.epoch); err != nil {
			rows.Close()
			return list, err
		}
		all = append(all, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return list, err
	}
	h := sha256.New()
	for _, x := range all {
		b, err := s.bindingOf(ctx, s.db.S().Q(), x.id, x.epoch)
		if err != nil {
			return list, err
		}
		list.Bindings = append(list.Bindings, b)
		fmt.Fprintf(h, "%s\x00%d\x00%d", x.id, x.epoch, b.Version)
		if b.Auth != nil {
			fmt.Fprintf(h, "\x00auth:%s:%s", b.Auth.Kind, b.Auth.Header)
		}
		for _, src := range b.Sources {
			fmt.Fprintf(h, "\x00%s:%s", src.ID, src.Version)
		}
		h.Write([]byte{'\n'})
	}
	list.Version = "v1:" + strconv.Itoa(len(all)) + ":" + hex.EncodeToString(h.Sum(nil)[:12])
	return list, nil
}

// ack marks the bindings a machine acknowledged; an ack of another machine or an older epoch does nothing.
func (s *Service) ack(ctx context.Context, machine string, acks []hubproto.BindAck) error {
	now := store.Ms(s.now())
	for _, a := range acks {
		if _, err := s.db.Exec(ctx, `UPDATE connection_bindings SET acked_at = ? WHERE connection_id = ? AND machine_id = ? AND epoch = ? AND acked_at = 0`,
			now, a.Connection, machine, a.Epoch); err != nil {
			return err
		}
	}
	return nil
}

// beat keeps a machine's pulse; a source it runs at the binding's epoch acknowledges that binding too.
func (s *Service) beat(ctx context.Context, machine string, b hubproto.Beat) error {
	if len(b.Sources) > 5000 {
		b.Sources = b.Sources[:5000]
	}
	raw, _ := json.Marshal(b)
	now := store.Ms(s.now())
	if _, err := s.db.Exec(ctx, `INSERT INTO executor_beats (machine_id, beat, at) VALUES (?, ?, ?)
		ON CONFLICT (machine_id) DO UPDATE SET beat = excluded.beat, at = excluded.at`, machine, string(raw), now); err != nil {
		return err
	}
	var acks []hubproto.BindAck
	seen := map[string]bool{}
	for _, src := range b.Sources {
		if !seen[src.Connection] {
			seen[src.Connection] = true
			acks = append(acks, hubproto.BindAck{Connection: src.Connection, Epoch: src.Epoch})
		}
	}
	if err := s.ack(ctx, machine, acks); err != nil {
		return err
	}
	return s.takeClasses(ctx, machine, b.Sources, now)
}

// takeClasses keeps the class of a connection as its holder's connector says: a poll that acknowledges is
// ack, so its connection moves by the ack rule (AckClassGrace). Only from the holder of the current epoch, only between
// cursor and ack: an exclusive connection is set by hand. A connection with an ack source is ack.
func (s *Service) takeClasses(ctx context.Context, machine string, srcs []hubproto.BeatSource, now int64) error {
	type ce struct {
		conn  string
		epoch int64
	}
	class := map[ce]string{}
	for _, src := range srcs {
		k := ce{src.Connection, src.Epoch}
		switch src.Class {
		case hubproto.ClassAck:
			class[k] = hubproto.ClassAck
		case hubproto.ClassCursor:
			if class[k] == "" {
				class[k] = hubproto.ClassCursor
			}
		}
	}
	for k, c := range class {
		res, err := s.db.Exec(ctx, `UPDATE connections SET source_class = ?, updated_at = ? WHERE id = ? AND source_class IN (?, ?) AND source_class <> ?
			AND id IN (SELECT connection_id FROM connection_bindings WHERE machine_id = ? AND epoch = ?)`,
			c, now, k.conn, hubproto.ClassCursor, hubproto.ClassAck, c, machine, k.epoch)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			s.log.Info("connection class taken from its holder", "connection", k.conn, "class", c, "machine", machine)
		}
	}
	return nil
}

// Connected is told of a fresh link after hello: a machine that speaks sources.v1 is an executor from now on, and gets
// its list of bindings at once.
func (s *Service) Connected(m store.Machine, features []string) {
	if !slices.Contains(features, hubproto.FeatureSources) {
		return
	}
	safego.Go("sources connected", func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := s.db.Exec(ctx, `INSERT INTO executor_beats (machine_id, beat, at) VALUES (?, '{}', ?) ON CONFLICT (machine_id) DO UPDATE SET at = excluded.at`,
			m.ID, store.Ms(s.now())); err != nil {
			s.log.Warn("executor not recorded", "machine", m.ID, "error", err)
			return
		}
		list, err := s.ListFor(ctx, m.ID)
		if err != nil {
			s.log.Warn("bindings not read for hello", "machine", m.ID, "error", err)
			return
		}
		// A machine whose owner has no managed connection is told nothing: its runtime stays as quiet as before the
		// protocol. Otherwise it gets its list, empty or not, and beats from then on: its capabilities are what the
		// placement reads.
		var managed int
		if err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM connections WHERE owner_id = ? AND managed = 1`, m.CreatedBy).Scan(&managed); err != nil {
			s.log.Warn("connections not counted for hello", "machine", m.ID, "error", err)
			return
		}
		if managed == 0 && m.SpaceID != "" {
			// A builder of an organization that keeps a managed connection of its own (a service account) is
			// an executor of it too.
			if err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM connections c JOIN spaces sp ON sp.org_id = c.org_id
				JOIN machine_builders b ON b.machine_id = ? AND b.role = 'builder'
				WHERE sp.id = ? AND c.scope = 'org' AND c.managed = 1 AND c.org_id <> ''`, m.ID, m.SpaceID).Scan(&managed); err != nil {
				s.log.Warn("connections of the organization not counted for hello", "machine", m.ID, "error", err)
				return
			}
		}
		if s.link != nil && (len(list.Bindings) > 0 || managed > 0) {
			if _, err := s.link.Do(ctx, m.ID, hubproto.OpConnSync, list, callTimeout); err != nil {
				s.log.Info("conn.sync not delivered, the machine takes the list with its next beat", "machine", m.ID, "error", err)
			}
		}
	})
}
