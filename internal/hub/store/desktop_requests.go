package store

import (
	"context"
	"time"
)

type DesktopRequest struct {
	ID             string
	User           string
	Machine        string
	Conversation   string
	Kind           string
	StartedAt      time.Time
	ExpiresAt      time.Time
	Decision       string
	CallHash       string
	DispatchDevice string
}

const desktopRequestCols = `id, user_id, machine_id, conversation_id, kind, started_at, expires_at, decision, call_hash, dispatch_device`

func scanDesktopRequest(row interface{ Scan(...any) error }) (d DesktopRequest, err error) {
	var start, end int64
	err = row.Scan(&d.ID, &d.User, &d.Machine, &d.Conversation, &d.Kind, &start, &end, &d.Decision, &d.CallHash, &d.DispatchDevice)
	d.StartedAt, d.ExpiresAt = fromMs(start), fromMs(end)
	return d, err
}

// RequestDesktopAction shares one request per chat and kind until it expires, including a refusal.
func (s Store) RequestDesktopAction(ctx context.Context, d DesktopRequest) (DesktopRequest, error) {
	if _, err := s.q.Exec(ctx, `DELETE FROM desktop_requests WHERE id IN
		(SELECT id FROM desktop_requests WHERE expires_at <= ? ORDER BY expires_at LIMIT 128)`, Ms(d.StartedAt)); err != nil {
		return DesktopRequest{}, err
	}
	_, err := s.q.Exec(ctx, `INSERT INTO desktop_requests (`+desktopRequestCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, '', ?, '')
		ON CONFLICT (user_id, machine_id, conversation_id, kind) DO UPDATE
		SET id = excluded.id, started_at = excluded.started_at, expires_at = excluded.expires_at, decision = '', call_hash = excluded.call_hash, dispatch_device = ''
		WHERE desktop_requests.expires_at <= excluded.started_at`,
		d.ID, d.User, d.Machine, d.Conversation, d.Kind, Ms(d.StartedAt), Ms(d.ExpiresAt), d.CallHash)
	if err != nil {
		return DesktopRequest{}, err
	}
	return scanDesktopRequest(s.q.QueryRow(ctx, `SELECT `+desktopRequestCols+` FROM desktop_requests
		WHERE user_id = ? AND machine_id = ? AND conversation_id = ? AND kind = ?`, d.User, d.Machine, d.Conversation, d.Kind))
}

func (s Store) DesktopRequestByID(ctx context.Context, user, id string) (DesktopRequest, error) {
	return scanDesktopRequest(s.q.QueryRow(ctx, `SELECT `+desktopRequestCols+` FROM desktop_requests WHERE user_id = ? AND id = ?`, user, id))
}

func (s Store) DesktopRequestForCall(ctx context.Context, user, machine, chat, kind, hash string) (DesktopRequest, error) {
	return scanDesktopRequest(s.q.QueryRow(ctx, `SELECT `+desktopRequestCols+` FROM desktop_requests
		WHERE user_id = ? AND machine_id = ? AND conversation_id = ? AND kind = ? AND call_hash = ?`,
		user, machine, chat, kind, hash))
}

func (s Store) PendingDesktopRequests(ctx context.Context, user, machine, chat string, now time.Time) ([]DesktopRequest, error) {
	query := `SELECT ` + desktopRequestCols + ` FROM desktop_requests WHERE user_id = ? AND decision = '' AND expires_at > ?`
	args := []any{user, Ms(now)}
	if machine != "" {
		query += ` AND machine_id = ? AND conversation_id = ?`
		args = append(args, machine, chat)
	}
	rows, err := s.q.Query(ctx, query+` ORDER BY started_at DESC LIMIT 96`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []DesktopRequest
	for rows.Next() {
		d, err := scanDesktopRequest(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	return list, rows.Err()
}

func (s Store) DecideDesktopRequest(ctx context.Context, request DesktopRequest, decision string, now time.Time) (bool, error) {
	res, err := s.q.Exec(ctx, `UPDATE desktop_requests SET decision = ?
		WHERE user_id = ? AND id = ? AND decision = '' AND expires_at > ?`, decision, request.User, request.ID, Ms(now))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// PinDesktopRequestDevice keeps transport retries on the first selected Mac.
func (s Store) PinDesktopRequestDevice(ctx context.Context, d DesktopRequest, device string) (string, error) {
	var pinned string
	err := s.q.QueryRow(ctx, `UPDATE desktop_requests SET dispatch_device = CASE WHEN dispatch_device = '' THEN ? ELSE dispatch_device END
		WHERE id = ? AND user_id = ? AND decision = 'allow' RETURNING dispatch_device`, device, d.ID, d.User).Scan(&pinned)
	return pinned, err
}
