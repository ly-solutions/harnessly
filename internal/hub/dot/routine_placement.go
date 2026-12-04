package dot

import (
	"context"

	"github.com/ly-solutions/harnessly/internal/hub/jobs"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// Dot chats use the person's own connection access. Only builders registered to the same person are eligible.
func (s *Service) placeLongRoutine(ctx context.Context, owner string) jobs.Placement {
	if s.d.Jobs == nil {
		return jobs.Placement{Local: true}
	}
	rows, err := s.d.DB.Query(ctx, `SELECT m.id, COALESCE(m.space_id, ''), (
		SELECT COUNT(*) FROM dot_worker_runs WHERE machine_id = m.id AND trigger_kind = ? AND status = ?
		) FROM machines m JOIN users u ON u.id = m.created_by AND u.disabled_at IS NULL
		WHERE m.created_by = ? AND `+store.SQLOwnKeys+` AND m.revoked_at IS NULL AND m.disabled_at IS NULL`,
		triggerRoutine, RunRunning, owner)
	if err != nil {
		return jobs.Placement{Local: true}
	}
	owned := map[string]int{}
	spaces := map[string]bool{}
	for rows.Next() {
		var machine, space string
		var active int
		if err := rows.Scan(&machine, &space, &active); err != nil {
			rows.Close()
			return jobs.Placement{Local: true}
		}
		owned[machine] = active
		if space != "" {
			spaces[space] = true
		}
	}
	rows.Close()
	if rows.Err() != nil {
		return jobs.Placement{Local: true}
	}
	var candidates []jobs.Candidate
	for space := range spaces {
		pool, _, err := s.d.Jobs.Pool(ctx, space)
		if err != nil {
			continue
		}
		for _, candidate := range pool {
			if active, ok := owned[candidate.ID]; ok {
				candidate.Running += active
				candidates = append(candidates, candidate)
			}
		}
	}
	return jobs.Place(jobs.Need{Kind: "heavy"}, candidates)
}
