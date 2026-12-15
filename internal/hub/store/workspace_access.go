package store

import (
	"context"
	"time"
)

// OwnWorkspaceMachines selects only an owner's active machines. The caller
// still checks space access and the fleet switch before returning anything.
func (s Store) OwnWorkspaceMachines(ctx context.Context, userID string) ([]Machine, error) {
	rows, err := s.q.Query(ctx, `SELECT `+machineCols+` FROM machines
		WHERE created_by = ? AND space_id IS NOT NULL AND revoked_at IS NULL AND disabled_at IS NULL
		ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Machine
	for rows.Next() {
		m, err := scanMachine(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// WorkspaceRequest is a request to review a machine, never a trust grant.
type WorkspaceRequest struct {
	MachineID, SpaceID, UserID, State string
	FirstAt, RequestedAt              time.Time
}

// RequestWorkspaceAccess replaces a pending request only after the cooldown,
// including when two replicas handle concurrent clicks. The machine and the
// owner must still match the request. Call in the journal transaction.
func (s Store) RequestWorkspaceAccess(ctx context.Context, m Machine, state string, now time.Time, cooldown time.Duration) (bool, error) {
	res, err := s.q.Exec(ctx, `INSERT INTO machine_workspace_requests (machine_id, space_id, user_id, state, first_at, requested_at)
		SELECT id, space_id, created_by, ?, ?, ? FROM machines
		WHERE id = ? AND space_id = ? AND created_by = ? AND key_pub = ? AND revoked_at IS NULL AND disabled_at IS NULL
		AND (? <> 'needs_trust' OR NOT EXISTS (SELECT 1 FROM machine_trust WHERE machine_id = machines.id))
		ON CONFLICT (machine_id) DO UPDATE SET
			space_id = excluded.space_id, user_id = excluded.user_id, state = excluded.state,
			first_at = CASE WHEN machine_workspace_requests.space_id = excluded.space_id
				AND machine_workspace_requests.user_id = excluded.user_id AND machine_workspace_requests.state = excluded.state
				THEN machine_workspace_requests.first_at ELSE excluded.first_at END,
			requested_at = excluded.requested_at
		WHERE machine_workspace_requests.requested_at <= ? OR machine_workspace_requests.user_id <> excluded.user_id
			OR machine_workspace_requests.space_id <> excluded.space_id OR machine_workspace_requests.state <> excluded.state`,
		state, Ms(now), Ms(now), m.ID, m.SpaceID, m.CreatedBy, m.KeyPub, state, Ms(now.Add(-cooldown)))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s Store) clearWorkspaceRequest(ctx context.Context, id string) error {
	_, err := s.q.Exec(ctx, `DELETE FROM machine_workspace_requests WHERE machine_id = ?`, id)
	return err
}

func (s Store) WorkspaceRequest(ctx context.Context, machineID string) (WorkspaceRequest, error) {
	var req WorkspaceRequest
	var first, last int64
	err := s.q.QueryRow(ctx, `SELECT machine_id, space_id, user_id, state, first_at, requested_at
		FROM machine_workspace_requests WHERE machine_id = ?`, machineID).
		Scan(&req.MachineID, &req.SpaceID, &req.UserID, &req.State, &first, &last)
	req.FirstAt, req.RequestedAt = fromMs(first), fromMs(last)
	return req, err
}

// WorkspaceRequests reads one tenant's requests, or the requests for the
// installation administrator when spaceID is empty. A handoff or a move
// invalidates the old request even during a rolling upgrade.
func (s Store) WorkspaceRequests(ctx context.Context, spaceID, state string) (map[string]WorkspaceRequest, error) {
	q, args := `SELECT r.machine_id, r.space_id, r.user_id, r.state, r.first_at, r.requested_at
		FROM machine_workspace_requests r JOIN machines m ON m.id = r.machine_id
		JOIN users u ON u.id = r.user_id
		WHERE r.state = ? AND r.space_id = m.space_id AND r.user_id = m.created_by
		AND u.disabled_at IS NULL AND m.revoked_at IS NULL AND m.disabled_at IS NULL`, []any{state}
	if spaceID != "" {
		q += " AND r.space_id = ?"
		args = append(args, spaceID)
	}
	rows, err := s.q.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]WorkspaceRequest)
	for rows.Next() {
		var req WorkspaceRequest
		var first, last int64
		if err := rows.Scan(&req.MachineID, &req.SpaceID, &req.UserID, &req.State, &first, &last); err != nil {
			return nil, err
		}
		req.FirstAt, req.RequestedAt = fromMs(first), fromMs(last)
		out[req.MachineID] = req
	}
	return out, rows.Err()
}

// AdminReadMarkers contains only opaque event keys and the revision a
// person read. Nothing about the event itself survives in this table.
func (s Store) AdminReadMarkers(ctx context.Context, userID string) (map[string]string, error) {
	rows, err := s.q.Query(ctx, "SELECT event_key, notice_id FROM admin_notification_reads WHERE user_id = ?", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	markers := make(map[string]string)
	for rows.Next() {
		var key, revision string
		if err := rows.Scan(&key, &revision); err != nil {
			return nil, err
		}
		markers[key] = revision
	}
	return markers, rows.Err()
}

func (s Store) SetAdminRead(ctx context.Context, userID, key, revision string, read bool) error {
	if !read {
		_, err := s.q.Exec(ctx, "DELETE FROM admin_notification_reads WHERE user_id = ? AND event_key = ? AND notice_id = ?", userID, key, revision)
		return err
	}
	_, err := s.q.Exec(ctx, `INSERT INTO admin_notification_reads (user_id, event_key, notice_id) VALUES (?, ?, ?)
		ON CONFLICT (user_id, event_key) DO UPDATE SET notice_id = excluded.notice_id`, userID, key, revision)
	return err
}
