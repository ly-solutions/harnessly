package machines

import (
	"context"
	"errors"
	"net/http"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hub/tenant"
)

// Runtime says whether a machine's page may open on this hub (View.Runtime).
const (
	// RuntimeReady: the machine opens.
	RuntimeReady = "ready"
	// RuntimeNeedsTrust: a hub without HUB_RUNTIME_DOMAIN would run the page on its own origin and nobody has trusted the
	// machine yet; an owner of its space can (POST /api/machines/{id}/trust).
	RuntimeNeedsTrust = "needs_trust"
	// RuntimeBlocked: the same, and the hub does not offer to trust (HUB_MACHINE_TRUST is off): only HUB_RUNTIME_DOMAIN helps.
	RuntimeBlocked = "blocked"
)

// runtimeState is View.Runtime: what RequireTrustedMachine would answer for the machine.
func (s *Service) runtimeState(ctx context.Context, m store.Machine) (string, error) {
	err := s.auth.RequireTrustedMachine(ctx, m)
	switch {
	case err == nil:
		return RuntimeReady, nil
	case errors.Is(err, httpx.ErrMachineUntrusted):
		if s.cfg.MachineTrust {
			return RuntimeNeedsTrust, nil
		}
		return RuntimeBlocked, nil
	}
	return "", err
}

// trust is POST /api/machines/{id}/trust: an owner of the machine's space accepts that its page runs on the hub's own
// origin, where its script acts with the session of whoever opens it. DELETE takes it back. Both are the owner's alone
// (a member may open a machine, never decide that it is safe), both are audited, and both answer 409 on a hub that
// has a runtime domain or has not switched HUB_MACHINE_TRUST on, where the question does not arise.
func (s *Service) trust(w http.ResponseWriter, r *http.Request, t *tenant.Ctx) error {
	p := t.Person
	ctx := r.Context()
	m := *t.Machine
	if s.cfg.SubdomainMode() {
		return httpx.Conflict("trust_unavailable", "Доверять машине не нужно: у машин этого хаба свой адрес, и их страницы открываются отдельно от хаба")
	}
	if !s.cfg.MachineTrust {
		return httpx.Conflict("trust_unavailable", "Доверие машинам на этом хабе выключено: машины открываются, только если их подключил администратор хаба")
	}
	if r.Method == http.MethodDelete {
		if err := s.db.S().UntrustMachine(ctx, m.ID); err != nil {
			return err
		}
		s.auth.Audit(ctx, p.User.ID, "machine_untrusted", r, m.ID)
	} else {
		if err := s.db.Tx(ctx, func(st store.Store) error {
			if err := st.TrustMachine(ctx, m.ID, p.User.ID, s.now()); err != nil {
				return err
			}
			return s.journal(ctx, st, p, m, "machine.trust", nil, nil)
		}); err != nil {
			return err
		}
		s.auth.Audit(ctx, p.User.ID, "machine_trusted", r, m.ID)
	}
	v, err := s.View(ctx, m)
	if err != nil {
		return err
	}
	s.Publish(ctx, m)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"machine": v})
	return nil
}
