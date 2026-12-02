package connections

import (
	"errors"
	"fmt"
)

// ErrAccountRequired means more than one account matches and the person has not picked a default.
var ErrAccountRequired = errors.New("account-required")

// Select chooses an account for a capability without making a provider request. An exact choice is never replaced by
// another account. Otherwise an explicitly chosen default wins; if there is not exactly one, return the choices.
// A reported sign-in or route failure is not a reason to exclude an account and silently choose another.
func (s *Service) Select(cap Capability, id string) (Conn, []Conn, error) {
	switch cap {
	case Issues, Pages, Code:
	default:
		return Conn{}, nil, fmt.Errorf("%w: capability %q", ErrUnsupported, cap)
	}
	if id != "" {
		c, err := s.Get(id)
		if err != nil {
			return Conn{}, nil, err
		}
		if !c.Has(cap) {
			return Conn{}, nil, fmt.Errorf("%w: account %s has no %s capability", ErrUnsupported, id, cap)
		}
		return c, nil, nil
	}
	list, err := s.List()
	if err != nil {
		return Conn{}, nil, err
	}
	var eligible, defaults []Conn
	for _, c := range list {
		if !c.Has(cap) {
			continue
		}
		eligible = append(eligible, c)
		if c.Primary {
			defaults = append(defaults, c)
		}
	}
	switch {
	case len(eligible) == 0:
		return Conn{}, nil, ErrNotFound
	case len(eligible) == 1:
		return eligible[0], nil, nil
	case len(defaults) == 1:
		return defaults[0], nil, nil
	}
	// When only the deployment's own connections exist (e.g. env-tracker + env-gitlab) and the person has not picked
	// a primary, a dedicated issue tracker (issues without code) is the deployment's default tracker.
	if cap == Issues && allEnv(eligible) {
		var trackers []Conn
		for _, c := range eligible {
			if !c.Has(Code) {
				trackers = append(trackers, c)
			}
		}
		if len(trackers) == 1 {
			return trackers[0], nil, nil
		}
	}
	return Conn{}, eligible, ErrAccountRequired
}

func allEnv(conns []Conn) bool {
	for _, c := range conns {
		if !c.Env {
			return false
		}
	}
	return len(conns) > 0
}
