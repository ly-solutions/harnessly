package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"time"
)

// Machine is a registered machine. SpaceID is "" for the local machine before an admin claims it.
type Machine struct {
	ID           string
	SpaceID      string
	Name         string
	Hostname     string
	OS           string
	Arch         string
	UnixUser     string
	Profile      string
	Via          string
	KeyPub       string // Ed25519, base64 std
	EncPub       string // X25519, base64 std
	AgentVersion string
	CreatedBy    string
	CreatedAt    time.Time
	LastSeenAt   *time.Time
	RevokedAt    *time.Time
	Info         string // JSON: the last preflight report, agent statuses, policy and proxy, for offline display
	// TeamID is the team the machine belongs to inside its space; "" for none.
	TeamID string
	// DisabledAt is when an admin switched the machine off (its link closed, its key kept); nil while it is on.
	DisabledAt *time.Time
	// KeysBy is who accepted the machine's current keys, when that is somebody other than Connector.
	KeysBy string
	// ConnectedBy is who connected the machine when it was handed to somebody else since; "" — CreatedBy did.
	ConnectedBy string
	// TakenFrom is who had the machine before its owner: by a transfer, or registered under another id. "" for nobody known.
	TakenFrom string
	// OwnerAt is when the machine became its owner's; nil when that is not known, or it was theirs from the start.
	OwnerAt *time.Time
}

// Before is who had the machine before its owner, "" for nobody, and since when it is the owner's; nil when that is not
// known. What lay on the machine earlier is not the owner's to give to their other machines.
func (m Machine) Before() (person string, since *time.Time) {
	switch {
	case m.CreatedBy == "":
	case m.ConnectedBy != "" && m.ConnectedBy != m.CreatedBy:
		return m.ConnectedBy, m.OwnerAt
	case m.TakenFrom != "" && m.TakenFrom != m.CreatedBy:
		if m.OwnerAt == nil {
			return m.TakenFrom, &m.CreatedAt
		}
		return m.TakenFrom, m.OwnerAt
	}
	return "", nil
}

// Connector is who connected the machine: whether it is trusted on the hub's origin is theirs to answer for.
func (m Machine) Connector() string {
	if m.ConnectedBy != "" {
		return m.ConnectedBy
	}
	return m.CreatedBy
}

// Holder is the person who accepted the keys the machine holds now: whose code registered them last, or the owner who
// accepted them in the web (AcceptMachineKeys). It differs from the owner after the machine was handed to somebody else,
// or re-registered with another person's code.
func (m Machine) Holder() string {
	if m.KeysBy != "" {
		return m.KeysBy
	}
	return m.Connector()
}

// SQLOwnKeys is Holder() == CreatedBy as a condition on a row of machines.
const SQLOwnKeys = `COALESCE(keys_by, connected_by, created_by) = created_by`

// PersonState says whether a machine's keys may reach the data of its owner.
type PersonState int

const (
	// PersonOK: the owner accepted the keys and their account works.
	PersonOK PersonState = iota
	// PersonNone: nobody owns the machine.
	PersonNone
	// PersonRelink: the owner did not accept the machine's keys; they must register it again with a code of their own.
	PersonRelink
	// PersonDisabled: the owner's account is switched off.
	PersonDisabled
)

// MachinePerson is the state of the machine's owner as far as its keys are concerned. Everything a machine does in its
// owner's name asks it.
func (s Store) MachinePerson(ctx context.Context, m Machine) (PersonState, error) {
	if m.CreatedBy == "" {
		return PersonNone, nil
	}
	if m.Holder() != m.CreatedBy {
		return PersonRelink, nil
	}
	u, err := s.UserByID(ctx, m.CreatedBy)
	if errors.Is(err, ErrNotFound) {
		return PersonNone, nil
	}
	if err != nil {
		return PersonNone, err
	}
	if u.DisabledAt != nil {
		return PersonDisabled, nil
	}
	return PersonOK, nil
}

// AsPerson is the machine as it may act for a person: m as it is, or m with no owner (CreatedBy "") when its keys may
// not reach the owner's data, when the owner or the keys changed since m was read, or when that cannot be told.
func (s Store) AsPerson(ctx context.Context, m Machine) Machine {
	cur, err := s.MachineByID(ctx, m.ID)
	if err == nil && cur.CreatedBy == m.CreatedBy && cur.KeyPub == m.KeyPub {
		if st, err := s.MachinePerson(ctx, cur); err == nil && st == PersonOK {
			return m
		}
	}
	m.CreatedBy = ""
	return m
}

// machineNewCols are what a new machine is written with; keys_by, taken_from and owner_at are only ever set later
// (RekeyMachine, SetMachineOwner, SetMachineBefore).
const machineNewCols = `id, space_id, name, hostname, os, arch, unix_user, profile, via, key_pub, enc_pub, agent_version, created_by, created_at, last_seen_at, revoked_at, info, team_id, disabled_at, connected_by`

const machineCols = machineNewCols + `, keys_by, taken_from, owner_at`

func scanMachine(row interface{ Scan(...any) error }) (Machine, error) {
	var m Machine
	var space, createdBy, team, connectedBy, keysBy, takenFrom sql.NullString
	var created int64
	var seen, revoked, disabled, ownerAt sql.NullInt64
	if err := row.Scan(&m.ID, &space, &m.Name, &m.Hostname, &m.OS, &m.Arch, &m.UnixUser, &m.Profile, &m.Via, &m.KeyPub, &m.EncPub,
		&m.AgentVersion, &createdBy, &created, &seen, &revoked, &m.Info, &team, &disabled, &connectedBy, &keysBy, &takenFrom, &ownerAt); err != nil {
		return Machine{}, err
	}
	m.SpaceID, m.CreatedBy, m.TeamID, m.ConnectedBy = space.String, createdBy.String, team.String, connectedBy.String
	m.KeysBy, m.TakenFrom, m.OwnerAt = keysBy.String, takenFrom.String, fromNullMs(ownerAt)
	m.CreatedAt, m.LastSeenAt, m.RevokedAt, m.DisabledAt = fromMs(created), fromNullMs(seen), fromNullMs(revoked), fromNullMs(disabled)
	return m, nil
}

func (s Store) CreateMachine(ctx context.Context, m *Machine) error {
	if m.ID == "" {
		m.ID = NewID()
	}
	if m.CreatedAt.IsZero() {
		m.CreatedAt = time.Now().UTC()
	}
	if m.Info == "" {
		m.Info = "{}"
	}
	_, err := s.q.Exec(ctx, `INSERT INTO machines (`+machineNewCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, nullStr(m.SpaceID), m.Name, m.Hostname, m.OS, m.Arch, m.UnixUser, m.Profile, m.Via, m.KeyPub, m.EncPub,
		m.AgentVersion, nullStr(m.CreatedBy), Ms(m.CreatedAt), nullMs(m.LastSeenAt), nullMs(m.RevokedAt), m.Info, nullStr(m.TeamID), nullMs(m.DisabledAt), nullStr(m.ConnectedBy))
	return err
}

func (s Store) MachineByID(ctx context.Context, id string) (Machine, error) {
	return scanMachine(s.q.QueryRow(ctx, `SELECT `+machineCols+` FROM machines WHERE id = ?`, id))
}

// MachinesBySpace lists the space's machines that are not revoked, oldest first.
func (s Store) MachinesBySpace(ctx context.Context, spaceID string) ([]Machine, error) {
	rows, err := s.q.Query(ctx, `SELECT `+machineCols+` FROM machines WHERE space_id = ? AND revoked_at IS NULL ORDER BY created_at, id`, spaceID)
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

// AllMachinesBySpace lists every machine whose row is in the space, the revoked ones too.
func (s Store) AllMachinesBySpace(ctx context.Context, spaceID string) ([]Machine, error) {
	rows, err := s.q.Query(ctx, `SELECT `+machineCols+` FROM machines WHERE space_id = ? ORDER BY created_at, id`, spaceID)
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

// MachinesByUser lists the machines of a space that a person made (registered with their code) and that are not revoked.
func (s Store) MachinesByUser(ctx context.Context, spaceID, userID string) ([]Machine, error) {
	rows, err := s.q.Query(ctx, `SELECT `+machineCols+` FROM machines WHERE space_id = ? AND created_by = ? AND revoked_at IS NULL ORDER BY created_at, id`, spaceID, userID)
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

// CountWorkingMachines is how many machines of a space are neither revoked nor switched off.
func (s Store) CountWorkingMachines(ctx context.Context, spaceID string) (int, error) {
	var n int
	err := s.q.QueryRow(ctx, `SELECT COUNT(*) FROM machines WHERE space_id = ? AND revoked_at IS NULL AND disabled_at IS NULL`, spaceID).Scan(&n)
	return n, err
}

// UnclaimedLocalMachine is the local machine that registered into no space yet, if any.
func (s Store) UnclaimedLocalMachine(ctx context.Context) (Machine, error) {
	return scanMachine(s.q.QueryRow(ctx, `SELECT `+machineCols+` FROM machines WHERE space_id IS NULL AND via = 'local' AND revoked_at IS NULL ORDER BY created_at DESC, id LIMIT 1`))
}

// RevokeUnclaimedLocal revokes the local machines nobody claimed and returns their ids: a local machine that registers
// again (its volume was wiped) replaces the one that was waiting.
func (s Store) RevokeUnclaimedLocal(ctx context.Context, at time.Time) ([]string, error) {
	rows, err := s.q.Query(ctx, `SELECT id FROM machines WHERE space_id IS NULL AND via = 'local' AND revoked_at IS NULL`)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		if _, err := s.RevokeMachine(ctx, id, at); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

// ClaimMachine puts an unclaimed machine into a space; false when it was claimed already.
func (s Store) ClaimMachine(ctx context.Context, id, spaceID, userID string) (bool, error) {
	res, err := s.q.Exec(ctx, `UPDATE machines SET space_id = ?, created_by = ? WHERE id = ? AND space_id IS NULL AND revoked_at IS NULL`, spaceID, userID, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// SetMachineOwner makes a person the machine's own one: its chats are theirs from now on, its id and key stay (#57).
// Who connected it is kept: the machine stays as trusted as it was. Who holds its keys is kept too: the new owner's own
// data stays out of their reach until they accept the machine or register it again (MachinePerson).
func (s Store) SetMachineOwner(ctx context.Context, id, userID string) error {
	_, err := s.q.Exec(ctx, `UPDATE machines SET keys_by = COALESCE(keys_by, connected_by, created_by, '-'), connected_by = COALESCE(connected_by, created_by),
		taken_from = COALESCE(created_by, taken_from), owner_at = ?, created_by = ?
		WHERE id = ? AND revoked_at IS NULL`, Ms(time.Now()), userID, id)
	if err != nil {
		return err
	}
	return s.clearWorkspaceRequest(ctx, id)
}

func (s Store) RenameMachine(ctx context.Context, id, name string) error {
	_, err := s.q.Exec(ctx, `UPDATE machines SET name = ? WHERE id = ?`, name, id)
	return err
}

// SetMachineVia records how a machine was connected, for the ways that learn it after the machine registered.
func (s Store) SetMachineVia(ctx context.Context, id, via string) error {
	_, err := s.q.Exec(ctx, `UPDATE machines SET via = ? WHERE id = ?`, via, id)
	return err
}

// AcceptMachineKeys records that the machine's owner accepts the keys it holds now, whoever registered them; false when
// userID is not its owner (any more) or the machine is removed.
func (s Store) AcceptMachineKeys(ctx context.Context, id, userID string) (bool, error) {
	res, err := s.q.Exec(ctx, `UPDATE machines SET owner_at = CASE WHEN `+SQLOwnKeys+` THEN owner_at ELSE ? END, keys_by = ?
		WHERE id = ? AND created_by = ? AND revoked_at IS NULL`, Ms(time.Now()), userID, id, userID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// SetMachineBefore keeps who had a machine that registered anew before the one it registered for, and, when it is known,
// since when it was theirs.
func (s Store) SetMachineBefore(ctx context.Context, id, person string, since *time.Time) error {
	_, err := s.q.Exec(ctx, `UPDATE machines SET taken_from = ?, owner_at = ? WHERE id = ?`, nullStr(person), nullMs(since), id)
	return err
}

// RemovedBefore is the other person of the space whose machine of the same name, account and platform was removed before
// m came, "" for nobody. A machine that comes without the keys of its last registration is known by no more than that.
func (s Store) RemovedBefore(ctx context.Context, m Machine) (string, error) {
	var person string
	err := s.q.QueryRow(ctx, `SELECT created_by FROM machines WHERE id <> ? AND created_by <> ? AND hostname = ? AND unix_user = ? AND os = ? AND arch = ?
		AND revoked_at IS NOT NULL AND (space_id = ? OR space_id IN (SELECT space_id FROM memberships WHERE user_id = ?))
		ORDER BY created_at DESC, id LIMIT 1`, m.ID, m.CreatedBy, m.Hostname, m.UnixUser, m.OS, m.Arch, m.SpaceID, m.CreatedBy).Scan(&person)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return person, err
}

// UpdateMachineHello records what the agent said about itself when it connected.
func (s Store) UpdateMachineHello(ctx context.Context, m Machine) error {
	_, err := s.q.Exec(ctx, `UPDATE machines SET hostname = ?, os = ?, arch = ?, unix_user = ?, agent_version = ? WHERE id = ?`,
		m.Hostname, m.OS, m.Arch, m.UnixUser, m.AgentVersion, m.ID)
	return err
}

// RekeyMachine gives a machine that registered again its new keys and what it said of itself, under the id it had;
// false when the machine is removed or switched off.
func (s Store) RekeyMachine(ctx context.Context, m Machine) (bool, error) {
	res, err := s.q.Exec(ctx, `UPDATE machines SET hostname = ?, os = ?, arch = ?, unix_user = ?, profile = ?, via = ?, key_pub = ?, enc_pub = ?, agent_version = ?,
		owner_at = CASE WHEN created_by = ? AND NOT (`+SQLOwnKeys+`) THEN ? ELSE owner_at END, keys_by = ?
		WHERE id = ? AND revoked_at IS NULL AND disabled_at IS NULL`,
		m.Hostname, m.OS, m.Arch, m.UnixUser, m.Profile, m.Via, m.KeyPub, m.EncPub, m.AgentVersion, m.KeysBy, Ms(time.Now()), nullStr(m.KeysBy), m.ID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, nil
	}
	return true, s.clearWorkspaceRequest(ctx, m.ID)
}

func (s Store) UpdateMachineInfo(ctx context.Context, id, info string) error {
	_, err := s.q.Exec(ctx, `UPDATE machines SET info = ? WHERE id = ?`, info, id)
	return err
}

func (s Store) TouchMachine(ctx context.Context, id string, at time.Time) error {
	_, err := s.q.Exec(ctx, `UPDATE machines SET last_seen_at = ? WHERE id = ?`, Ms(at), id)
	return err
}

// RevokeMachine marks a machine revoked and ends its runtime-origin sessions; false when it already was.
func (s Store) RevokeMachine(ctx context.Context, id string, at time.Time) (bool, error) {
	res, err := s.q.Exec(ctx, `UPDATE machines SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, Ms(at), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, nil
	}
	if err := s.clearWorkspaceRequest(ctx, id); err != nil {
		return false, err
	}
	return true, s.DeleteMachineSessions(ctx, id)
}

// RevokeMachinesOf revokes the machines of a space that are the person's: the ones they own, and the ones whose keys
// they hold (given to somebody who has not registered them again): a space they leave keeps no key of theirs. It returns
// them. Call it in a transaction.
func (s Store) RevokeMachinesOf(ctx context.Context, spaceID, userID string, at time.Time) ([]Machine, error) {
	all, err := s.AllMachinesBySpace(ctx, spaceID)
	if err != nil {
		return nil, err
	}
	var ms []Machine
	for _, m := range all {
		if m.RevokedAt == nil && (m.CreatedBy == userID || m.Holder() == userID) {
			ms = append(ms, m)
		}
	}
	out := ms[:0]
	for _, m := range ms {
		ok, err := s.RevokeMachine(ctx, m.ID, at)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, m)
		}
	}
	return out, nil
}

// RegCode is a one-time machine registration code (only its hash is kept).
type RegCode struct {
	CodeHash  string
	SpaceID   string
	CreatedBy string
	Profile   string
	Local     bool
	ExpiresAt time.Time
	UsedAt    *time.Time
	MachineID string
}

const regCodeCols = `code_hash, space_id, created_by, profile, local, expires_at, used_at, machine_id`

func scanRegCode(row interface{ Scan(...any) error }) (RegCode, error) {
	var c RegCode
	var space, by, machine sql.NullString
	var local int
	var expires int64
	var used sql.NullInt64
	if err := row.Scan(&c.CodeHash, &space, &by, &c.Profile, &local, &expires, &used, &machine); err != nil {
		return RegCode{}, err
	}
	c.SpaceID, c.CreatedBy, c.MachineID = space.String, by.String, machine.String
	c.Local, c.ExpiresAt, c.UsedAt = local != 0, fromMs(expires), fromNullMs(used)
	return c, nil
}

func (s Store) CreateRegCode(ctx context.Context, c RegCode) error {
	_, err := s.q.Exec(ctx, `INSERT INTO registration_codes (`+regCodeCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		c.CodeHash, nullStr(c.SpaceID), nullStr(c.CreatedBy), c.Profile, boolInt(c.Local), Ms(c.ExpiresAt), nullMs(c.UsedAt), nullStr(c.MachineID))
	return err
}

func (s Store) RegCodeByHash(ctx context.Context, hash string) (RegCode, error) {
	return scanRegCode(s.q.QueryRow(ctx, `SELECT `+regCodeCols+` FROM registration_codes WHERE code_hash = ?`, hash))
}

// ConsumeRegCode marks the code used by a machine, only while it is unused and unexpired; false otherwise.
func (s Store) ConsumeRegCode(ctx context.Context, hash, machineID string, now time.Time) (bool, error) {
	res, err := s.q.Exec(ctx, `UPDATE registration_codes SET used_at = ?, machine_id = ? WHERE code_hash = ? AND used_at IS NULL AND expires_at > ?`,
		Ms(now), machineID, hash, Ms(now))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// CountActiveRegCodes counts the unused, unexpired codes of a space.
func (s Store) CountActiveRegCodes(ctx context.Context, spaceID string, now time.Time) (int, error) {
	var n int
	err := s.q.QueryRow(ctx, `SELECT COUNT(*) FROM registration_codes WHERE space_id = ? AND used_at IS NULL AND expires_at > ?`, spaceID, Ms(now)).Scan(&n)
	return n, err
}

// DeleteLocalRegCodes drops the local codes: the hub is about to make a fresh one.
func (s Store) DeleteLocalRegCodes(ctx context.Context) error {
	_, err := s.q.Exec(ctx, `DELETE FROM registration_codes WHERE local = 1`)
	return err
}

// ActiveLocalRegCode is the local code that can still be used, if any.
func (s Store) ActiveLocalRegCode(ctx context.Context, now time.Time) (RegCode, error) {
	return scanRegCode(s.q.QueryRow(ctx, `SELECT `+regCodeCols+` FROM registration_codes WHERE local = 1 AND used_at IS NULL AND expires_at > ? ORDER BY expires_at DESC LIMIT 1`, Ms(now)))
}

// AgentConnection is the queryable summary of an agent on a machine. Never a secret.
type AgentConnection struct {
	MachineID       string
	Provider        string
	Installed       bool
	Version         string
	LoginState      string
	AuthMode        string
	ProviderVerdict string
	CheckedAt       *time.Time
}

func (s Store) UpsertAgentConnection(ctx context.Context, c AgentConnection) error {
	_, err := s.q.Exec(ctx, `INSERT INTO agent_connections (machine_id, provider, installed, version, login_state, auth_mode, provider_verdict, checked_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (machine_id, provider) DO UPDATE SET installed = excluded.installed, version = excluded.version,
		login_state = excluded.login_state, auth_mode = excluded.auth_mode, provider_verdict = excluded.provider_verdict, checked_at = excluded.checked_at`,
		c.MachineID, c.Provider, boolInt(c.Installed), c.Version, c.LoginState, c.AuthMode, c.ProviderVerdict, nullMs(c.CheckedAt))
	return err
}

func (s Store) AgentConnections(ctx context.Context, machineID string) ([]AgentConnection, error) {
	rows, err := s.q.Query(ctx, `SELECT machine_id, provider, installed, version, login_state, auth_mode, provider_verdict, checked_at FROM agent_connections WHERE machine_id = ? ORDER BY provider`, machineID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgentConnection
	for rows.Next() {
		var c AgentConnection
		var installed int
		var checked sql.NullInt64
		if err := rows.Scan(&c.MachineID, &c.Provider, &installed, &c.Version, &c.LoginState, &c.AuthMode, &c.ProviderVerdict, &checked); err != nil {
			return nil, err
		}
		c.Installed, c.CheckedAt = installed != 0, fromNullMs(checked)
		out = append(out, c)
	}
	return out, rows.Err()
}

// EnvNames lists the names of the secrets delivered to a machine, sorted. Never the values.
func (s Store) EnvNames(ctx context.Context, machineID string) ([]string, error) {
	rows, err := s.q.Query(ctx, `SELECT name FROM machine_env WHERE machine_id = ?`, machineID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	sort.Strings(out)
	return out, rows.Err()
}

func (s Store) RecordEnv(ctx context.Context, machineID, name, userID string, at time.Time) error {
	_, err := s.q.Exec(ctx, `INSERT INTO machine_env (machine_id, name, delivered_at, delivered_by) VALUES (?, ?, ?, ?)
		ON CONFLICT (machine_id, name) DO UPDATE SET delivered_at = excluded.delivered_at, delivered_by = excluded.delivered_by`,
		machineID, name, Ms(at), nullStr(userID))
	return err
}

func (s Store) ForgetEnv(ctx context.Context, machineID, name string) error {
	_, err := s.q.Exec(ctx, `DELETE FROM machine_env WHERE machine_id = ? AND name = ?`, machineID, name)
	return err
}

// SetEnvNames makes the recorded names of a machine exactly names (what the agent says it has).
func (s Store) SetEnvNames(ctx context.Context, machineID string, names []string, userID string, at time.Time) error {
	if _, err := s.q.Exec(ctx, `DELETE FROM machine_env WHERE machine_id = ?`, machineID); err != nil {
		return err
	}
	for _, n := range names {
		if err := s.RecordEnv(ctx, machineID, n, userID, at); err != nil {
			return err
		}
	}
	return nil
}

// IsNotFound says whether err is the "no such row" error.
func IsNotFound(err error) bool { return errors.Is(err, sql.ErrNoRows) }

// TrustMachine records that by accepted the machine's page running on the hub's own origin.
func (s Store) TrustMachine(ctx context.Context, machineID, by string, at time.Time) error {
	_, err := s.q.Exec(ctx, `INSERT INTO machine_trust (machine_id, trusted_by, trusted_at) VALUES (?, ?, ?)
		ON CONFLICT (machine_id) DO UPDATE SET trusted_by = excluded.trusted_by, trusted_at = excluded.trusted_at`, machineID, by, Ms(at))
	if err != nil {
		return err
	}
	return s.clearWorkspaceRequest(ctx, machineID)
}

// UntrustMachine takes the trust back; a machine that had none is not an error.
func (s Store) UntrustMachine(ctx context.Context, machineID string) error {
	_, err := s.q.Exec(ctx, `DELETE FROM machine_trust WHERE machine_id = ?`, machineID)
	return err
}

// MachineTrust is who trusted the machine and when; ok is false for a machine nobody trusted.
func (s Store) MachineTrust(ctx context.Context, machineID string) (by string, at time.Time, ok bool, err error) {
	var ms int64
	err = s.q.QueryRow(ctx, `SELECT trusted_by, trusted_at FROM machine_trust WHERE machine_id = ?`, machineID).Scan(&by, &ms)
	if errors.Is(err, sql.ErrNoRows) {
		return "", time.Time{}, false, nil
	}
	if err != nil {
		return "", time.Time{}, false, err
	}
	return by, fromMs(ms), true, nil
}
