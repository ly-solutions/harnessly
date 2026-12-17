package machines

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/features"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/ratelimit"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/workspaceui"
)

const workspaceReminder = 15 * time.Minute

type workspaceStatus struct {
	State              string                `json:"state"`
	Machines           []workspaceMachine    `json:"machines"`
	WorkspaceExtension *workspaceui.Manifest `json:"workspaceExtension,omitempty"`
}

type workspaceMachine struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	State       string `json:"state"`
	RequestedAt string `json:"requestedAt,omitempty"`
	RetryAt     string `json:"retryAt,omitempty"`
}

func (s *Service) fleetEnabled(ctx context.Context, sp store.Space) bool {
	return s.fleetFeatures != nil && s.fleetFeatures.On(ctx, store.OrgKey(sp), features.RuntimeFleet)
}

// workspaceState deliberately uses the stricter hub-origin rule even if
// a runtime can open at a subdomain. In that case POST /trust is disabled
// and only an installation administrator can arrange a connection.
func (s *Service) workspaceState(ctx context.Context, m store.Machine) (string, error) {
	err := s.auth.RequireTrustedOnHub(ctx, m)
	if err == nil {
		return RuntimeReady, nil
	}
	if !errors.Is(err, httpx.ErrMachineUntrusted) {
		return "", err
	}
	if s.cfg.MachineTrust && !s.cfg.SubdomainMode() {
		return RuntimeNeedsTrust, nil
	}
	return RuntimeBlocked, nil
}

func forbidden(err error) bool {
	var he *httpx.Error
	return errors.As(err, &he) && (he.Status == http.StatusNotFound || he.Status == http.StatusForbidden)
}

// A creator has LevelTasks under every machine access mode. Never expose
// other machines here, including machines a manager may administer.
func (s *Service) workspaceAccess(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	ctx := r.Context()
	if r.Method == http.MethodPost {
		var req struct {
			MachineID string `json:"machineId"`
		}
		if err := httpx.Decode(r, &req); err != nil {
			return err
		}
		if req.MachineID == "" {
			return httpx.Invalid("machineId", "Укажите машину")
		}
		if ok, retry := s.lim.Allow("workspace-request:"+p.User.ID, 30, time.Hour); !ok {
			return httpx.RateLimited(ratelimit.RetrySeconds(retry))
		}
		if err := s.requestWorkspace(r, p, req.MachineID); err != nil {
			return err
		}
	}
	st := s.db.S()
	list, err := st.OwnWorkspaceMachines(ctx, p.User.ID)
	if err != nil {
		return err
	}
	status := workspaceStatus{State: "no_machine", Machines: []workspaceMachine{}, WorkspaceExtension: s.cfg.WorkspaceExtension}
	for _, m := range list {
		state, err := s.ownerWorkspaceState(ctx, p.User.ID, m)
		if forbidden(err) {
			continue
		}
		if err != nil {
			return err
		}
		if state == RuntimeReady {
			status.State = RuntimeReady
			continue
		}
		if status.State != RuntimeReady {
			status.State = state
		}
		item := workspaceMachine{ID: m.ID, Name: m.Name, State: state}
		req, err := st.WorkspaceRequest(ctx, m.ID)
		if err != nil && !store.IsNotFound(err) {
			return err
		}
		if req.UserID == p.User.ID && req.SpaceID == m.SpaceID && req.State == state {
			item.RequestedAt = req.RequestedAt.UTC().Format(time.RFC3339Nano)
			item.RetryAt = req.RequestedAt.UTC().Add(workspaceReminder).Format(time.RFC3339Nano)
		}
		status.Machines = append(status.Machines, item)
	}
	httpx.WriteJSON(w, http.StatusOK, status)
	return nil
}

func (s *Service) ownerWorkspaceState(ctx context.Context, userID string, m store.Machine) (string, error) {
	if m.CreatedBy != userID || m.SpaceID == "" || m.RevokedAt != nil || m.DisabledAt != nil {
		return "", httpx.ErrNotFound
	}
	if _, err := s.spaces.Access(ctx, userID, m.SpaceID); err != nil {
		if forbidden(err) {
			return "", httpx.ErrNotFound
		}
		return "", err
	}
	sp, err := s.db.S().SpaceByID(ctx, m.SpaceID)
	if store.IsNotFound(err) || err == nil && !s.fleetEnabled(ctx, sp) {
		return "", httpx.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return s.workspaceState(ctx, m)
}

func (s *Service) requestWorkspace(r *http.Request, p *auth.Principal, id string) error {
	ctx := r.Context()
	m, err := s.db.S().MachineByID(ctx, id)
	if store.IsNotFound(err) {
		return httpx.ErrNotFound
	}
	if err != nil {
		return err
	}
	state, err := s.ownerWorkspaceState(ctx, p.User.ID, m)
	if err != nil {
		return err
	}
	if state == RuntimeReady {
		return httpx.Conflict("already_connected", "Подключение уже подтверждено")
	}
	now := s.now()
	action := "machine.trust_requested"
	if state == RuntimeBlocked {
		action = "machine.connection_requested"
	}
	err = s.db.Tx(ctx, func(st store.Store) error {
		ok, err := st.RequestWorkspaceAccess(ctx, m, state, now, workspaceReminder)
		if err != nil {
			return err
		}
		if !ok {
			req, err := st.WorkspaceRequest(ctx, m.ID)
			if err != nil && !store.IsNotFound(err) {
				return err
			}
			if req.UserID != p.User.ID || req.SpaceID != m.SpaceID || req.State != state {
				return httpx.ErrNotFound
			}
			return httpx.RateLimited(ratelimit.RetrySeconds(req.RequestedAt.Add(workspaceReminder).Sub(now)))
		}
		// An installation-only request must not appear in a tenant's journal.
		if state == RuntimeNeedsTrust {
			return s.journal(ctx, st, p, m, action, nil, nil)
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.auth.Audit(ctx, p.User.ID, action, r, m.ID)
	return nil
}
