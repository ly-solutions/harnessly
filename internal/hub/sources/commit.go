package sources

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Commit applies one frame of a source sent by machine, in one transaction (docs/hub/sources.md, «Коммит»):
//
//  1. the binding, locked: another machine or another epoch is not_holder;
//  2. the source's state, locked: seq = base applies it, seq = base+1 with the same commit id is a duplicate, anything
//     else a conflict with the hub's seq and state;
//  3. the events, last, through AppendTx: the owner, the organization, the space, the connection, the source and the
//     machine come from the binding, never from the frame; each event has an outcome of its own.
//
// An error is the database's: the machine sends the same frame again.
func (s *Service) Commit(ctx context.Context, machine string, c hubproto.Commit) (hubproto.CommitResult, error) {
	res := hubproto.CommitResult{Source: c.Source, CommitID: c.CommitID}
	if len(c.Events) > hubproto.CommitEventsMax || len(c.State.Memo) > hubproto.MemoMax || c.CommitID == "" ||
		len(c.SpoolIDs) > hubproto.SpoolListMax || !subset(c.Unparsed, c.SpoolIDs) ||
		c.CommitID != hubproto.CommitIDSpool(c.BaseSeq, c.Events, c.State, c.SpoolIDs, c.Unparsed) {
		res.Result, res.Error = hubproto.CommitInvalid, "a frame of at most 50 events and 200 webhook bodies, a memo of at most 64 KiB and its own commit id"
		s.stats.count(&s.stats.commits, res.Result, 1)
		return res, nil
	}
	// The events of an organization's connection go to the members its template routes them to; the
	// recipients are read before the transaction, from the facts of each event.
	var recipients [][]string
	if r := s.router(); r != nil {
		if conn, err := s.Connection(ctx, c.Connection); err == nil && conn.Scope == ScopeOrg {
			recipients = make([][]string, len(c.Events))
			for i, e := range c.Events {
				to, err := r.Recipients(ctx, c.Source, e.Facts)
				if err != nil {
					return hubproto.CommitResult{}, fmt.Errorf("recipients of %s: %w", c.Source, err)
				}
				recipients[i] = to
			}
		}
	}
	var journaled bool
	err := s.db.TxRetry(ctx, func(st store.Store) error {
		q := st.Q()
		res = hubproto.CommitResult{Source: c.Source, CommitID: c.CommitID}
		journaled = false
		b, err := readBinding(ctx, q, c.Connection, forUpdate(s.db))
		if err != nil {
			return err
		}
		if b.Machine == "" || b.Machine != machine || b.Epoch != c.Epoch {
			res.Result = hubproto.CommitNotHolder
			return nil
		}
		// Serialize a stamped read with sign-in changes, not just moves of the holder. A read of the
		// revision alone would allow an update between this check and the event/cursor writes below.
		lock := ""
		if c.ConnectionVersion != 0 {
			lock = forUpdate(s.db)
		}
		conn, err := scanConnection(q.QueryRow(ctx, `SELECT `+connCols+` FROM connections WHERE id = ?`+lock, c.Connection))
		if err != nil {
			return err
		}
		if !conn.Managed {
			res.Result = hubproto.CommitNotHolder
			return nil
		}
		var startMode string
		switch err := q.QueryRow(ctx, `SELECT start_mode FROM sources WHERE id = ? AND connection_id = ?`, c.Source, c.Connection).Scan(&startMode); {
		case errors.Is(err, sql.ErrNoRows):
			res.Result, res.Error = hubproto.CommitInvalid, "the source is not the connection's"
			return nil
		case err != nil:
			return err
		}
		cur, err := s.readState(ctx, q, c.Source, true)
		if err != nil {
			return err
		}
		switch {
		case cur.Seq == c.BaseSeq+1 && cur.LastCommitID == c.CommitID:
			// An already-applied frame is acknowledged even if the sign-in changed in the meantime.
			res.Result, res.Seq = hubproto.CommitDuplicate, cur.Seq
			return nil
		case c.ConnectionVersion != 0 && c.ConnectionVersion != conn.Version:
			res.Result, res.Seq, res.State = hubproto.CommitChanged, cur.Seq, &cur
			return nil
		case cur.Seq != c.BaseSeq:
			res.Result, res.Seq, res.State = hubproto.CommitConflict, cur.Seq, &cur
			return nil
		}
		// The webhook bodies the frame consumes go in this transaction, after the state and before the journal (the
		// lock order), whether they made events or not.
		spoolSkips, bad, err := consumeSpool(ctx, q, c.Source, c.SpoolIDs, c.Unparsed)
		if err != nil {
			return err
		}
		if bad != "" {
			res.Result, res.Error = hubproto.CommitInvalid, bad
			return nil
		}
		// evs holds the journal's events; of[j] is the event of the frame evs[j] came from. A person's connection makes
		// one event of each; an organization's makes one per recipient (none when nobody is routed).
		var evs []eventbus.Event
		var of []int
		for i, e := range c.Events {
			ev := eventbus.Event{
				Owner: conn.Owner, Org: conn.Org, Space: conn.Space, Connection: conn.ID, Source: busSource(conn), Machine: b.Machine,
				StartMode: startMode, Type: e.Type, Ext: e.Ext, At: e.At, Actor: e.Actor, URL: e.URL, Thread: e.Thread, Ref: e.Ref,
				Mine: e.Mine, Facts: e.Facts, Via: []string{eventbus.ViaConnector}, Fingerprint: originFingerprint(conn, e.Ext),
			}
			if conn.Scope != ScopeOrg {
				evs, of = append(evs, ev), append(of, i)
				continue
			}
			if recipients == nil {
				continue
			}
			for _, to := range recipients[i] {
				x := ev
				x.Owner = to
				evs, of = append(evs, x), append(of, i)
			}
		}
		skips := spoolSkips
		res.Outcomes = make([]string, len(c.Events))
		for i := range res.Outcomes {
			// An event of an organization's connection that nobody is routed to is not journaled.
			res.Outcomes[i] = eventbus.StateOff
		}
		if len(evs) > 0 {
			if s.bus == nil {
				return errors.New("sources: the hub has no event bus")
			}
			got, err := s.bus.AppendTx(ctx, q, evs)
			if err != nil {
				return err
			}
			set := make([]bool, len(c.Events))
			for j, a := range got {
				i := of[j]
				// An event fanned out to several members has the best of its outcomes: ok over dup over off over invalid.
				if !set[i] || rank(a.State) > rank(res.Outcomes[i]) {
					res.Outcomes[i], set[i] = a.State, true
				}
				switch a.State {
				case eventbus.StateInvalid:
					skips++
					s.log.Info("an event of a commit skipped", "source", c.Source, "type", evs[j].Type, "error", a.Err)
				case eventbus.StateOK:
					journaled = true
				}
			}
		}
		now := store.Ms(s.now())
		if _, err := q.Exec(ctx, `UPDATE source_state SET seq = ?, last_commit_id = ?, cursor = ?, memo = ?, skips = skips + ?, last_ok = ?, last_error = '', updated_at = ? WHERE source_id = ?`,
			c.BaseSeq+1, c.CommitID, c.State.Cursor, s.memo.seal(conn.Owner, c.Source, c.State.Memo), skips, now, now, c.Source); err != nil {
			return err
		}
		res.Result, res.Seq = hubproto.CommitOK, c.BaseSeq+1
		return nil
	})
	if err != nil {
		return hubproto.CommitResult{}, fmt.Errorf("commit of %s: %w", c.Source, err)
	}
	s.stats.count(&s.stats.commits, res.Result, 1)
	for _, o := range res.Outcomes {
		s.stats.count(&s.stats.events, o, 1)
	}
	if journaled {
		s.bus.Committed()
	}
	return res, nil
}

// subset says every one of a is in b.
func subset(a, b []string) bool {
	for _, x := range a {
		if !slices.Contains(b, x) {
			return false
		}
	}
	return true
}

// rank orders the outcomes of an event for one fanned out to several members.
func rank(state string) int {
	switch state {
	case eventbus.StateOK:
		return 3
	case eventbus.StateDup:
		return 2
	case eventbus.StateOff:
		return 1
	}
	return 0
}
