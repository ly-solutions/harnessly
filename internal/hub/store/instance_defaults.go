package store

import (
	"context"
	"strings"
)

const designUnrecorded = "design_unrecorded"

// DesignUnrecordedClosed tells whether this installation keeps projects without a row closed when HUB_DESIGN_UNRECORDED
// says nothing. The first call decides for good: closed when nobody has an account yet, open for an installation that
// had people before the choice (its projects without a row are in use).
func (s Store) DesignUnrecordedClosed(ctx context.Context) (bool, error) {
	users, err := s.CountUsers(ctx)
	if err != nil {
		return false, err
	}
	value := "closed"
	if users > 0 {
		value = "open"
	}
	if _, err := s.q.Exec(ctx, `INSERT INTO instance_defaults (name, value) VALUES (?, ?) ON CONFLICT (name) DO NOTHING`, designUnrecorded, value); err != nil {
		return false, err
	}
	err = s.q.QueryRow(ctx, `SELECT value FROM instance_defaults WHERE name = ?`, designUnrecorded).Scan(&value)
	return value == "closed", err
}

const designPolicy = "design_policy"

// DesignPolicyDefault is the rule for design projects of an organization that names none. The first call
// decides for good: a new installation keeps a new project on its owner's machine and gives copies on demand; one that
// had people before the choice keeps every project in the hub and on every machine of the people who may open it, as
// it did.
func (s Store) DesignPolicyDefault(ctx context.Context) (DesignPolicy, error) {
	users, err := s.CountUsers(ctx)
	if err != nil {
		return DesignPolicy{}, err
	}
	value := DesignOnMachine + "/" + DesignCopiesDemand
	if users > 0 {
		value = DesignInHub + "/" + DesignCopiesAuto
	}
	if _, err := s.q.Exec(ctx, `INSERT INTO instance_defaults (name, value) VALUES (?, ?) ON CONFLICT (name) DO NOTHING`, designPolicy, value); err != nil {
		return DesignPolicy{}, err
	}
	if err := s.q.QueryRow(ctx, `SELECT value FROM instance_defaults WHERE name = ?`, designPolicy).Scan(&value); err != nil {
		return DesignPolicy{}, err
	}
	placement, copies, _ := strings.Cut(value, "/")
	return DesignPolicy{Placement: placement, Copies: copies}.Or(DesignPolicy{Placement: DesignInHub, Copies: DesignCopiesAuto}), nil
}
