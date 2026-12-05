package sources

import (
	"context"
	"slices"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// RetireScoutTwins removes the scout-only connections that repeat one of the same person's from another machine
// (the tail of HRN-1985): of each name the first stays, and the rest go with their polls, so a server is polled
// once and the hub no longer holds «more than one account matches». It returns the ids it removed.
func (s *Service) RetireScoutTwins(ctx context.Context) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT DISTINCT owner_id FROM connections WHERE scope = ? AND owner_id <> ''`, ScopeUser)
	if err != nil {
		return nil, err
	}
	var owners []string
	for rows.Next() {
		var o string
		if err := rows.Scan(&o); err != nil {
			rows.Close()
			return nil, err
		}
		owners = append(owners, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var removed []string
	for _, owner := range owners {
		conns, err := s.OwnConnections(ctx, owner)
		if err != nil {
			return removed, err
		}
		for _, c := range scoutTwinsToRetire(conns) {
			keep := scoutTwin(conns, c.Origin, c.Name, c.ID)
			err := s.db.TxRetry(ctx, func(st store.Store) error {
				q := st.Q()
				if _, err := readBinding(ctx, q, c.ID, forUpdate(s.db)); err != nil {
					return err
				}
				if _, err := q.Exec(ctx, `UPDATE dot_case_entities SET connection_id = ? WHERE connection_id = ?`, keep.ID, c.ID); err != nil {
					return err
				}
				return deleteConnectionRows(ctx, q, c.ID, owner)
			})
			if err != nil {
				return removed, err
			}
			removed = append(removed, c.ID)
		}
		if len(removed) > 0 {
			s.syncOwner(ctx, owner)
		}
	}
	return removed, nil
}

// scoutTwinsToRetire is the scout-only connections of one person that repeat an earlier one of the same name from
// another machine, the same rule ScoutTwinOf holds Dot to.
func scoutTwinsToRetire(conns []Connection) []Connection {
	var out []Connection
	for _, c := range conns {
		if c.Config[configScoutOnly] != "yes" || c.Owner == "" {
			continue
		}
		twin := scoutTwin(conns, c.Origin, c.Name, c.ID)
		if twin == nil || !twin.CreatedAt.Before(c.CreatedAt) && !(twin.CreatedAt.Equal(c.CreatedAt) && twin.ID < c.ID) {
			continue
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b Connection) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return out
}
