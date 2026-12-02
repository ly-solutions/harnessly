package designaccess

import (
	"context"
	"encoding/json"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// StoreGrant is what a machine's copy of its space's design library may do with one recorded project: see it
// (its files come to the machine) and edit it (the machine's writes to it are taken).
type StoreGrant struct {
	See, Edit bool
	// Own: the machine's person owns the project; only then may the machine change its owner file.
	Own bool
	// Away: the project's files do not come to the machine: copies are on demand and its person neither owns
	// it nor took it to work here, so they read it from the hub.
	Away bool
	// Local: the project is kept on its owner's machine, so none of its files go to the hub.
	Local bool
}

// StoreView is the store's filter for a machine: per recorded project of its space, what the machine's person — the
// one its runtime runs for — may do. A project nobody recorded is not listed: it is open, as the access rule has it,
// unless the hub keeps such projects closed (ClosedUnrecorded).
func (s *Service) StoreView(ctx context.Context, m store.Machine) (map[string]StoreGrant, error) {
	t, err := s.read(ctx, m)
	if err != nil {
		return nil, err
	}
	person := ""
	if u, err := t.st.UserByID(ctx, m.CreatedBy); err == nil {
		person = normEmail(u.Email)
	}
	projects, err := t.projects()
	if err != nil {
		return nil, err
	}
	auto := s.Policy(ctx, m.SpaceID).Copies != store.DesignCopiesDemand
	taken, err := t.copiesOf(m.ID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]StoreGrant, len(projects))
	for _, p := range projects {
		g := StoreGrant{Local: p.local()}
		if person != "" {
			f, err := t.fold(p, person)
			if err != nil {
				return nil, err
			}
			g.See = f.Role != ""
			g.Edit = rank(f.Role) >= rank(roleEdit)
			g.Own = f.Role == roleOwner
			g.Away = !(auto || g.Own || taken[p.ID])
		}
		out[p.ID] = g
	}
	return out, nil
}

// StoreHolds says whether the machines of the space send only what the store lists: its rule keeps new
// projects on their owners' machines, or a project of it lives there. Then a project the hub has not recorded yet sends
// nothing but its owner file, and a runtime that cannot keep to the list does not sync the library.
func (s *Service) StoreHolds(ctx context.Context, m store.Machine) (bool, error) {
	if s.Policy(ctx, m.SpaceID).Placement == store.DesignOnMachine {
		return true, nil
	}
	t, err := s.read(ctx, m)
	if err != nil {
		return false, err
	}
	projects, err := t.projects()
	if err != nil {
		return false, err
	}
	for _, p := range projects {
		if p.local() {
			return true, nil
		}
	}
	return false, nil
}

// RecordFromStore records a project whose owner file reached the store before the hub had a row for it: the
// person the file names when they may open the machine that sent it, otherwise the machine's person, owns it; a
// personal file (v2, private) makes a personal project, an older or claimed one an open one, as the design events do.
// True when a row was made.
func (s *Service) RecordFromStore(ctx context.Context, m store.Machine, project string, ownerFile []byte) (bool, error) {
	if !projectIDRe.MatchString(project) {
		return false, nil
	}
	var f struct {
		V       float64 `json:"v"`
		Person  string  `json:"person"`
		Private bool    `json:"private"`
		Claimed bool    `json:"claimed"`
	}
	if err := json.Unmarshal(ownerFile, &f); err != nil {
		return false, nil
	}
	t, err := s.read(ctx, m)
	if err != nil {
		return false, err
	}
	if p, err := t.getProject(project, false); err != nil || p != nil {
		return false, err
	}
	who, err := s.eventPerson(ctx, m, f.Person)
	if err != nil || who == "" {
		return false, err
	}
	var done bool
	if f.V >= 2 && f.Private && !f.Claimed {
		done, err = s.registerCreated(ctx, m, project, who)
	} else {
		done, err = s.registerClaim(ctx, m, project, who)
	}
	if done {
		s.kickSpace(ctx, m)
	}
	return done, err
}
