package machines

import (
	"net/http"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/history"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hub/tenant"
)

// ownerRequest is POST /api/machines/{machineId}/owner (docs/hub/machine.md, «Personal and administered machines»).
type ownerRequest struct {
	// UserID is the person the machine becomes the own one of: a member of its space.
	UserID string `json:"userId"`
	// History: "move" (the default) gives them the chats the machine sent for its previous owner too; "keep" leaves
	// those with the previous owner, and only what comes from now on is the new owner's.
	History string `json:"history"`
}

// assignOwner makes another person the machine's own one (#57): a machine an administrator added for an employee
// becomes the employee's, with its id, key, settings and chats kept. Only an owner of the machine's space may.
func (s *Service) assignOwner(w http.ResponseWriter, r *http.Request, t *tenant.Ctx) error {
	p := t.Person
	var req ownerRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	req.UserID = strings.TrimSpace(req.UserID)
	if req.UserID == "" {
		return httpx.Invalid("userId", "the person the machine is given to")
	}
	if req.History == "" {
		req.History = "move"
	}
	if req.History != "move" && req.History != "keep" {
		return httpx.Invalid("history", "move or keep")
	}
	ctx := r.Context()
	m := *t.Machine
	if _, err := s.spaces.Access(ctx, req.UserID, m.SpaceID); err != nil {
		return httpx.Invalid("userId", "a member of the machine's space")
	}
	prev := m.CreatedBy
	if prev != req.UserID {
		// Together or not at all: asked again with the new owner already set, the copy would never follow.
		if err := s.db.Tx(ctx, func(st store.Store) error {
			if err := st.SetMachineOwner(ctx, m.ID, req.UserID); err != nil {
				return err
			}
			if req.History != "move" || prev == "" {
				return nil
			}
			_, err := history.MoveOwner(ctx, st, m.ID, prev, req.UserID)
			return err
		}); err != nil {
			return err
		}
		// The link holds the machine as it was read when it dialed: it dials again and is read with its new owner.
		s.reg.Reconnect(m.ID)
		m.CreatedBy = req.UserID
		s.auth.Audit(ctx, p.User.ID, "machine_owner_changed", r, m.ID)
	}
	v, err := s.View(ctx, m)
	if err != nil {
		return err
	}
	s.Publish(ctx, m)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"machine": v})
	return nil
}

// accept is the owner's yes to the keys a machine holds (docs/hub/machine.md, «Whose keys»): from now on the machine gets
// their own data, whoever registered those keys. Only the machine's owner says it, signed in as a person: neither a
// personal token nor a machine's own session reaches this (tenant.Guard), and a page of another origin is refused before
// (auth.Service.CSRF).
func (s *Service) accept(w http.ResponseWriter, r *http.Request, t *tenant.Ctx) error {
	p := t.Person
	ctx := r.Context()
	m := *t.Machine
	if p.Token != nil || m.CreatedBy != p.User.ID {
		return httpx.New(http.StatusForbidden, "forbidden", "Принять машину может только её владелец")
	}
	if m.Holder() != p.User.ID {
		ok, err := s.db.S().AcceptMachineKeys(ctx, m.ID, p.User.ID)
		if err != nil {
			return err
		}
		if !ok {
			return httpx.Conflict("owner_changed", "Владелец машины сменился: обновите страницу")
		}
		m.KeysBy = p.User.ID
		// The link dials again, and the history copy and the owner's environment start.
		s.reg.Reconnect(m.ID)
		s.auth.Audit(ctx, p.User.ID, "machine_keys_accepted", r, m.ID)
	}
	v, err := s.View(ctx, m)
	if err != nil {
		return err
	}
	s.Publish(ctx, m)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"machine": v})
	return nil
}
