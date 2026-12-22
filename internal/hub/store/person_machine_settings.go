package store

import (
	"context"
	"errors"
)

// MachineSetting is a setting a person set on one of their machines (docs/hub/settings-sync.md): SetAt in Unix
// milliseconds, MachineID the machine it was set on and Machine its name ("" when it is gone).
type MachineSetting struct {
	Name, Value        string
	SetAt              int64
	MachineID, Machine string
}

// ErrSettingsFull: the person has as many settings as the hub keeps.
var ErrSettingsFull = errors.New("too many settings")

// MachineSettings are the settings of a person, by name.
func (s Store) MachineSettings(ctx context.Context, userID string) ([]MachineSetting, error) {
	rows, err := s.q.Query(ctx, `SELECT s.name, s.value, s.set_at, COALESCE(s.machine_id, ''), COALESCE(m.name, '')
		FROM person_machine_settings s LEFT JOIN machines m ON m.id = s.machine_id WHERE s.user_id = ? ORDER BY s.name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MachineSetting{}
	for rows.Next() {
		var v MachineSetting
		if err := rows.Scan(&v.Name, &v.Value, &v.SetAt, &v.MachineID, &v.Machine); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// SetMachineSetting keeps a setting of a person when it was set later than the one kept, and says whether it did. max is
// how many settings a person may have.
func (s Store) SetMachineSetting(ctx context.Context, userID string, v MachineSetting, max int) (bool, error) {
	var others int
	if err := s.q.QueryRow(ctx, `SELECT COUNT(*) FROM person_machine_settings WHERE user_id = ? AND name <> ?`, userID, v.Name).Scan(&others); err != nil {
		return false, err
	}
	if others >= max {
		return false, ErrSettingsFull
	}
	res, err := s.q.Exec(ctx, `INSERT INTO person_machine_settings (user_id, name, value, set_at, machine_id) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (user_id, name) DO UPDATE SET value = excluded.value, set_at = excluded.set_at, machine_id = excluded.machine_id
		WHERE excluded.set_at > person_machine_settings.set_at`, userID, v.Name, v.Value, v.SetAt, nullStr(v.MachineID))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}
