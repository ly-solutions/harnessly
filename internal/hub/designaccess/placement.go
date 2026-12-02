package designaccess

import (
	"context"
	"errors"
	"net/http"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// HRN-1775 (docs/hub/design-access.md, «Где лежит проект»). Two things the one switch HUB_STORE used to decide are now
// apart:
//
//   - where a project lives: on its owner's machines only (store.DesignOnMachine: the hub keeps its row, no file of it,
//     and nobody but the owner opens it) or in the hub (store.DesignInHub: the people it is shared with read it from
//     the hub, whatever machine of the owner is on);
//   - which machines hold a copy: with copies on demand a machine gets the projects its person owns and those taken to
//     work on («Взять в работу»), with copies auto every project its person has a role in, as before.
//
// The organization's rule (orgs.design_policy) says what a new project gets and which copies; an organization that
// says nothing takes the installation's default (store.DesignPolicyDefault).

// Purger removes a project's files from the hub's store (storehub.Store.PurgeProject): what a project put back on its
// owner's machine leaves.
type Purger interface {
	PurgeProject(ctx context.Context, spaceID, project string) error
}

// Policy is the design rule of the machine's space: its organization's, filled from the installation's default.
func (s *Service) Policy(ctx context.Context, spaceID string) store.DesignPolicy {
	def := s.policyDefault.Or(store.DesignPolicy{Placement: store.DesignInHub, Copies: store.DesignCopiesAuto})
	if spaceID == "" {
		return def
	}
	st := s.db.S()
	sp, err := st.SpaceByID(ctx, spaceID)
	if err != nil || sp.OrgID == "" {
		return def
	}
	o, err := st.OrgByID(ctx, sp.OrgID)
	if err != nil {
		return def
	}
	return o.DesignPolicy.Or(def)
}

// placementFor is what a project the hub records now gets: the space's rule, and the hub's old way (NULL, the hub) when
// the store does not keep the space's library (nothing would hold its files).
func (s *Service) placementFor(ctx context.Context, m store.Machine) any {
	if !s.storeServes(m) {
		return nil
	}
	if s.Policy(ctx, m.SpaceID).Placement == store.DesignOnMachine {
		return store.DesignOnMachine
	}
	return store.DesignInHub
}

// copiesOf are the projects a person took to work on the machine.
func (t *txn) copiesOf(machineID string) (map[string]bool, error) {
	rows, err := t.q.Query(t.ctx, `SELECT project_id FROM design_copies WHERE machine_id = ?`, machineID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// Placement is where a project lives and whether the machine holds a copy of it, as the page shows it.
type Placement struct {
	Placement string `json:"placement"` // machine or hub
	Copies    string `json:"copies"`    // the space's rule: demand or auto
	// Copy: the project's files come to this machine (its person owns it, took it to work, or copies are automatic).
	Copy bool `json:"copy"`
	// Taken: the person took it to work on this machine («Убрать с машины» undoes it).
	Taken bool `json:"taken"`
	// CanMove: the person may change where it lives (its owner, when the rule lets the project into the hub).
	CanMove bool   `json:"canMove"`
	Role    string `json:"role"`
}

// PlacementOf answers where a project lives for the person on the machine.
func (s *Service) PlacementOf(ctx context.Context, u store.User, m store.Machine, project string) (Placement, error) {
	if !projectIDRe.MatchString(project) {
		return Placement{}, fail("bad_project", "Неверный проект")
	}
	t, err := s.read(ctx, m)
	if err != nil {
		return Placement{}, err
	}
	p, err := t.getProject(project, false)
	if err != nil {
		return Placement{}, err
	}
	if p == nil {
		return Placement{}, fail("not_found", "Проекта нет")
	}
	f, err := t.fold(*p, u.Email)
	if err != nil {
		return Placement{}, err
	}
	if f.Role == "" {
		return Placement{}, fail("not_found", "Проекта нет")
	}
	pol := s.Policy(ctx, m.SpaceID)
	taken, err := t.copiesOf(m.ID)
	if err != nil {
		return Placement{}, err
	}
	out := Placement{Placement: store.DesignInHub, Copies: pol.Copies, Taken: taken[project], Role: f.Role, CanMove: f.Role == roleOwner}
	if p.local() {
		out.Placement = store.DesignOnMachine
	}
	out.Copy = f.Role == roleOwner || out.Taken || pol.Copies != store.DesignCopiesDemand
	return out, nil
}

// TakeCopy brings a project the person may edit to the machine the request came through («Взять в работу»): with
// copies on demand its files come to that machine from the hub's store by the library's folder sync.
func (s *Service) TakeCopy(ctx context.Context, u store.User, m store.Machine, project string) error {
	if !s.OwnerOn(ctx, m) {
		return fail("no_space", "Машина не в пространстве: её проекты не хранятся на хабе")
	}
	if !projectIDRe.MatchString(project) {
		return fail("bad_project", "Неверный проект")
	}
	return s.write(ctx, m, func(t *txn) error {
		p, err := t.getProject(project, false)
		if err != nil {
			return err
		}
		if p == nil {
			return fail("not_found", "Проекта нет")
		}
		f, err := t.fold(*p, u.Email)
		if err != nil {
			return err
		}
		if f.Role == "" {
			return fail("not_found", "Проекта нет")
		}
		if rank(f.Role) < rank(roleEdit) {
			return fail("forbidden", "Взять в работу может тот, кто правит проект")
		}
		if _, err := t.q.Exec(t.ctx, `DELETE FROM design_copies WHERE machine_id = ? AND project_id = ?`, m.ID, project); err != nil {
			return err
		}
		if _, err := t.q.Exec(t.ctx, `INSERT INTO design_copies (machine_id, project_id, space_id, taken_by, taken_at) VALUES (?, ?, ?, ?, ?)`,
			m.ID, project, m.SpaceID, normEmail(u.Email), ms(t.now)); err != nil {
			return err
		}
		return t.writeLog(project, normEmail(u.Email), "copy_take", m.ID, nil)
	})
}

// DropCopy undoes TakeCopy («Убрать с машины»): the folder sync removes the machine's copy when nothing in it waits to
// be sent, as it does when a role is taken away. The page asks only when the copy has no unsent edit.
func (s *Service) DropCopy(ctx context.Context, u store.User, m store.Machine, project string) error {
	if !projectIDRe.MatchString(project) {
		return fail("bad_project", "Неверный проект")
	}
	return s.write(ctx, m, func(t *txn) error {
		res, err := t.q.Exec(t.ctx, `DELETE FROM design_copies WHERE machine_id = ? AND project_id = ?`, m.ID, project)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		return t.writeLog(project, normEmail(u.Email), "copy_drop", m.ID, nil)
	})
}

// SetPlacement moves a project between its owner's machines and the hub; only its owner does. Into the hub, the owner's
// machine sends its files as soon as the store lists the project as one to send. Back to the machine, the hub removes
// its files from the store and the copies other machines took; what people saw or copied meanwhile is not recalled.
func (s *Service) SetPlacement(ctx context.Context, u store.User, m store.Machine, project, placement string) error {
	if !s.OwnerOn(ctx, m) {
		return fail("no_space", "Машина не в пространстве: её проекты не хранятся на хабе")
	}
	if !projectIDRe.MatchString(project) {
		return fail("bad_project", "Неверный проект")
	}
	if placement != store.DesignOnMachine && placement != store.DesignInHub {
		return fail("bad_request", "Неизвестное место проекта")
	}
	moved := false
	err := s.write(ctx, m, func(t *txn) error {
		p, err := t.getProject(project, true)
		if err != nil {
			return err
		}
		if p == nil {
			return fail("not_found", "Проекта нет")
		}
		f, err := t.fold(*p, u.Email)
		if err != nil {
			return err
		}
		if f.Role != roleOwner {
			return fail("forbidden", "Где лежит проект, решает его владелец")
		}
		was := store.DesignInHub
		if p.local() {
			was = store.DesignOnMachine
		}
		if was == placement {
			return nil
		}
		if _, err := t.q.Exec(t.ctx, `UPDATE design_projects SET placement = ? WHERE machine_id = ? AND project_id = ?`, placement, t.key(project), project); err != nil {
			return err
		}
		if placement == store.DesignOnMachine {
			if _, err := t.q.Exec(t.ctx, `DELETE FROM design_copies WHERE space_id = ? AND project_id = ?`, m.SpaceID, project); err != nil {
				return err
			}
		}
		moved = true
		return t.writeLog(project, normEmail(u.Email), "placement", placement, map[string]any{"from": was})
	})
	if err != nil || !moved || placement != store.DesignOnMachine {
		return err
	}
	if s.purger == nil {
		return nil
	}
	if err := s.purger.PurgeProject(ctx, m.SpaceID, project); err != nil {
		s.log.Warn("design: the files of a project put back on its machine are not all removed from the store", "space", m.SpaceID, "project", project, "error", err)
		return fail("unavailable", "Проект оставлен на машине, но не все его файлы удалены из хаба: повторите позже")
	}
	return nil
}

const (
	placementPath = "/design/store-placement"
	copyPath      = "/design/store-copy"
)

// placementRoute answers the page's routes of HRN-1775 under the platform prefix: GET/POST store-placement (where the
// project lives; the owner moves it), POST/DELETE store-copy (take it to work on this machine, or drop the copy).
func (s *Service) placementRoute(w http.ResponseWriter, r *http.Request, u store.User, m store.Machine, rest string) bool {
	ctx := r.Context()
	project := r.URL.Query().Get("project")
	var body map[string]any
	if r.Method == http.MethodPost {
		b, err := readBody(r)
		if err != nil {
			s.writeError(w, err)
			return true
		}
		body = b
		if v, _ := body["project"].(string); v != "" {
			project = v
		}
	}
	var err error
	switch {
	case rest == placementPath && r.Method == http.MethodGet:
	case rest == placementPath && r.Method == http.MethodPost:
		where, _ := body["placement"].(string)
		err = s.SetPlacement(ctx, u, m, project, where)
	case rest == copyPath && r.Method == http.MethodPost:
		err = s.TakeCopy(ctx, u, m, project)
	case rest == copyPath && r.Method == http.MethodDelete:
		err = s.DropCopy(ctx, u, m, project)
	default:
		return false
	}
	if err != nil {
		s.writeError(w, err)
		return true
	}
	out, err := s.PlacementOf(ctx, u, m, project)
	var e *Error
	if errors.As(err, &e) && e.Code == "not_found" && rest == copyPath && r.Method == http.MethodDelete {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return true
	}
	if err != nil {
		s.writeError(w, err)
		return true
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
	return true
}
