package store

import (
	"context"
	"database/sql"
	"time"
)

// Device is a person's desktop shell paired with the hub (docs/hub/devices.md).
type Device struct {
	ID           string
	UserID       string
	Name         string
	OS           string
	Arch         string
	PublicKey    string
	ShellVersion string
	MCPTools     string
	// Grants is the JSON of the rights the person allowed on the device, as its shell last said.
	Grants string
	// RevokedGrants is the JSON list of the rights taken away in the hub and not yet confirmed by the shell.
	RevokedGrants string
	CreatedAt     time.Time
	LastSeenAt    time.Time
	RevokedAt     *time.Time
}

const deviceCols = `id, user_id, name, os, arch, public_key, shell_version, grants, revoked_grants, created_at, last_seen_at, revoked_at, mcp_tools`

func scanDevice(row interface{ Scan(...any) error }) (Device, error) {
	var d Device
	var created, seen int64
	var revoked sql.NullInt64
	var mcpTools sql.NullString
	if err := row.Scan(&d.ID, &d.UserID, &d.Name, &d.OS, &d.Arch, &d.PublicKey, &d.ShellVersion, &d.Grants, &d.RevokedGrants,
		&created, &seen, &revoked, &mcpTools); err != nil {
		return Device{}, err
	}
	d.MCPTools = mcpTools.String
	d.CreatedAt, d.LastSeenAt, d.RevokedAt = fromMs(created), fromMs(seen), fromNullMs(revoked)
	return d, nil
}

// CreateDevice keeps a newly paired device.
func (s Store) CreateDevice(ctx context.Context, d Device) error {
	if d.Grants == "" {
		d.Grants = "{}"
	}
	if d.RevokedGrants == "" {
		d.RevokedGrants = "[]"
	}
	_, err := s.q.Exec(ctx, `INSERT INTO devices (`+deviceCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, d.UserID, d.Name, d.OS, d.Arch, d.PublicKey, d.ShellVersion, d.Grants, d.RevokedGrants,
		Ms(d.CreatedAt), Ms(d.LastSeenAt), nullMs(d.RevokedAt), sql.NullString{String: d.MCPTools, Valid: d.MCPTools != ""})
	return err
}

// DeviceByID is one device, revoked ones too, or ErrNotFound.
func (s Store) DeviceByID(ctx context.Context, id string) (Device, error) {
	return scanDevice(s.q.QueryRow(ctx, `SELECT `+deviceCols+` FROM devices WHERE id = ?`, id))
}

// UserDevices are a person's devices that are not revoked, newest first.
func (s Store) UserDevices(ctx context.Context, userID string) ([]Device, error) {
	rows, err := s.q.Query(ctx, `SELECT `+deviceCols+` FROM devices WHERE user_id = ? AND revoked_at IS NULL ORDER BY created_at DESC, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// UpdateDeviceHello keeps what the shell reported. Pending revocations belong
// to the hub and are updated independently of reconnects and reports.
func (s Store) UpdateDeviceHello(ctx context.Context, id, shellVersion, grants string, at time.Time) error {
	_, err := s.q.Exec(ctx, `UPDATE devices SET shell_version = ?, grants = ?, last_seen_at = ? WHERE id = ? AND revoked_at IS NULL`,
		shellVersion, grants, Ms(at), id)
	return err
}

func (s Store) ReportDeviceGrants(ctx context.Context, id, grants string) error {
	_, err := s.q.Exec(ctx, `UPDATE devices SET grants = ? WHERE id = ? AND revoked_at IS NULL`, grants, id)
	return err
}

func (s Store) CompareDeviceGrantState(ctx context.Context, prev Device, grants, revokedGrants string) (bool, error) {
	result, err := s.q.Exec(ctx, `UPDATE devices SET grants = ?, revoked_grants = ?
		WHERE id = ? AND grants = ? AND revoked_grants = ? AND revoked_at IS NULL`,
		grants, revokedGrants, prev.ID, prev.Grants, prev.RevokedGrants)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// RenameDevice changes the name the person sees.
func (s Store) RenameDevice(ctx context.Context, id, name string) error {
	_, err := s.q.Exec(ctx, `UPDATE devices SET name = ? WHERE id = ?`, name, id)
	return err
}

// TouchDevice marks the device seen.
func (s Store) TouchDevice(ctx context.Context, id string, at time.Time) error {
	_, err := s.q.Exec(ctx, `UPDATE devices SET last_seen_at = ? WHERE id = ?`, Ms(at), id)
	return err
}

// RevokeDevice ends the device: its key no longer dials and its tools are gone. The row stays for the record.
func (s Store) RevokeDevice(ctx context.Context, id string, at time.Time) error {
	_, err := s.q.Exec(ctx, `UPDATE devices SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, Ms(at), id)
	return err
}

// UpdateDeviceMCPTools keeps the negotiated capabilities of the most recent link.
func (s Store) UpdateDeviceMCPTools(ctx context.Context, id, tools string) error {
	_, err := s.q.Exec(ctx, `UPDATE devices SET mcp_tools = ? WHERE id = ? AND revoked_at IS NULL`, tools, id)
	return err
}
