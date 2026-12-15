package machines

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/authz"
	"github.com/ly-solutions/harnessly/internal/hub/config"
	"github.com/ly-solutions/harnessly/internal/hub/features"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/orgs"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hub/tenant"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// An admin notification is a live projection of an administrative fact.
// Nothing is copied into a person's inbox. Each GET and each read mutation
// computes the eligible set anew, including the machine and scope checks.
type adminNotice struct {
	ID             string    `json:"id"`
	Type           string    `json:"type"`
	At             time.Time `json:"at"`
	Read           bool      `json:"read"`
	OrgID          string    `json:"orgId,omitempty"`
	TenantID       string    `json:"tenantId,omitempty"`
	SpaceName      string    `json:"spaceName,omitempty"`
	TeamID         string    `json:"teamId,omitempty"`
	MachineID      string    `json:"machineId,omitempty"`
	MachineName    string    `json:"machineName,omitempty"`
	Requester      string    `json:"requester,omitempty"`
	Reminder       bool      `json:"reminder,omitempty"`
	CanTrust       bool      `json:"canTrust,omitempty"`
	CanOpenMachine bool      `json:"canOpenMachine,omitempty"`
	Rule           string    `json:"rule,omitempty"`
	Title          string    `json:"title,omitempty"`
	Detail         string    `json:"detail,omitempty"`
	Severity       string    `json:"severity,omitempty"`
	UserID         string    `json:"userId,omitempty"`
	key            string
}

type adminFeed struct {
	Enabled bool          `json:"enabled"`
	Items   []adminNotice `json:"items"`
	Unread  int           `json:"unread"`
}

func (f *adminFeed) add(n adminNotice, kind, subject string, at time.Time) {
	n.Type, n.At = kind, at.UTC()
	n.key = store.HashToken(kind + "|" + subject)
	// New reminders and escalations become unread. An in-flight read of an
	// older revision cannot mark a new one, including on another replica.
	n.ID = store.HashToken(n.key + "|" + n.At.Format(time.RFC3339Nano) + "|" + n.Severity)
	f.Items = append(f.Items, n)
}

func (s *Service) adminNotifications(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	ctx, uid := r.Context(), p.User.ID
	var req struct {
		IDs  []string `json:"ids"`
		Read bool     `json:"read"`
	}
	if r.Method == http.MethodPost {
		req.Read = true
		if err := httpx.Decode(r, &req); err != nil {
			return err
		}
		if len(req.IDs) == 0 || len(req.IDs) > 500 {
			return httpx.Invalid("ids", "Выберите от 1 до 500 уведомлений")
		}
	}
	f := &adminFeed{Enabled: p.Admin, Items: []adminNotice{}}
	if err := s.collectAdmin(ctx, p, f); err != nil {
		return err
	}
	markers, err := s.db.S().AdminReadMarkers(ctx, uid)
	if err != nil {
		return err
	}
	if len(req.IDs) > 0 {
		keys := make(map[string]string, len(f.Items))
		for _, n := range f.Items {
			keys[n.ID] = n.key
		}
		for _, id := range req.IDs {
			if keys[id] == "" {
				return httpx.ErrNotFound
			}
		}
		if err := s.db.Tx(ctx, func(st store.Store) error {
			for _, id := range req.IDs {
				key := keys[id]
				if err := st.SetAdminRead(ctx, uid, key, id, req.Read); err != nil {
					return err
				}
				if req.Read {
					markers[key] = id
				} else {
					delete(markers, key)
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	for i, n := range f.Items {
		f.Items[i].Read = markers[n.key] == n.ID
		if !f.Items[i].Read {
			f.Unread++
		}
	}
	sort.Slice(f.Items, func(i, j int) bool {
		a, b := f.Items[i], f.Items[j]
		if !a.At.Equal(b.At) {
			return a.At.After(b.At)
		}
		return a.ID < b.ID
	})
	httpx.WriteJSON(w, http.StatusOK, f)
	return nil
}

// No installation-admin override for tenant data. The trust route itself
// checks spaces.Owner, which also admits an org admin without a membership.
func (s *Service) collectAdmin(ctx context.Context, p *auth.Principal, f *adminFeed) error {
	st, uid := s.db.S(), p.User.ID
	now := s.now()
	if p.Admin && (!s.cfg.MachineTrust || s.cfg.SubdomainMode()) {
		if err := s.connectionNotices(ctx, p, f); err != nil {
			return err
		}
	}
	mine, err := st.SpacesByUser(ctx, uid)
	if err != nil {
		return err
	}
	spaces := make(map[string]store.Space)
	for _, sp := range mine {
		spaces[sp.ID] = sp.Space
	}
	managedOrgs := map[string]bool{}
	activeOrgs := map[string]store.Org{}
	leadIn := map[string]bool{}
	if s.cfg.Orgs == config.OrgsOn {
		organizations, err := st.OrgsForUser(ctx, uid)
		if err != nil {
			return err
		}
		for _, org := range organizations {
			allowed, err := s.spaces.Authz().Allowed(ctx, authz.Principal{UserID: uid}, authz.Check{
				Action: authz.Manage, Scope: authz.Scope{Kind: store.ScopeOrg, ID: org.ID},
			})
			if err != nil {
				return err
			}
			if !allowed {
				continue
			}
			f.Enabled, managedOrgs[org.ID], activeOrgs[org.ID] = true, true, org
			list, err := st.SpacesByOrg(ctx, org.ID)
			if err != nil {
				return err
			}
			for _, sp := range list {
				spaces[sp.ID] = sp
			}
		}
		grants, err := st.GrantsOfUser(ctx, uid)
		if err != nil {
			return err
		}
		for _, g := range grants {
			if g.Role != store.RoleLead || g.ScopeKind != store.ScopeTeam {
				continue
			}
			t, err := st.TeamByID(ctx, g.ScopeID)
			if store.IsNotFound(err) {
				continue
			}
			if err != nil {
				return err
			}
			// A stale grant cannot bring back a tenant after leaving it.
			if _, member := spaces[t.SpaceID]; member {
				leadIn[t.SpaceID] = true
			}
		}
	}
	visible := make(map[string]adminNotice)
	for _, sp := range spaces {
		err := s.spaces.Owner(ctx, uid, sp.ID)
		if err != nil && !forbidden(err) {
			return err
		}
		owner := err == nil
		if !owner && !leadIn[sp.ID] {
			continue
		}
		f.Enabled = true
		if sp.OrgID != "" && s.cfg.Orgs == config.OrgsOn {
			activeOrgs[sp.OrgID] = store.Org{ID: sp.OrgID}
		}
		if err := s.tenantNotices(ctx, f, uid, sp, owner, visible, now); err != nil {
			return err
		}
	}
	for id, org := range activeOrgs {
		if err := s.orgNotices(ctx, f, uid, org, managedOrgs[id], visible, now); err != nil {
			return err
		}
	}
	return nil
}

func machineNotice(sp store.Space, m store.Machine) adminNotice {
	return adminNotice{OrgID: sp.OrgID, TenantID: sp.ID, SpaceName: sp.Name, TeamID: m.TeamID,
		MachineID: m.ID, MachineName: m.Name, CanOpenMachine: true}
}

// Connection requests go solely to administrators of the installation.
// A recipient outside the tenant sees the requesting person's contact,
// never an inventory, machine name, identifier or link to a private space.
func (s *Service) connectionNotices(ctx context.Context, p *auth.Principal, f *adminFeed) error {
	st := s.db.S()
	requests, err := st.WorkspaceRequests(ctx, "", RuntimeBlocked)
	if err != nil {
		return err
	}
	for _, req := range requests {
		m, err := st.MachineByID(ctx, req.MachineID)
		if store.IsNotFound(err) || err == nil && m.SpaceID != req.SpaceID {
			continue
		}
		if err != nil {
			return err
		}
		state, err := s.ownerWorkspaceState(ctx, req.UserID, m)
		if forbidden(err) {
			continue
		}
		if err != nil {
			return err
		}
		if state != RuntimeBlocked {
			continue
		}
		u, err := st.UserByID(ctx, req.UserID)
		if err != nil {
			return err
		}
		n := adminNotice{}
		// The connection flow needs both a machine card and the right to
		// issue a registration code, which the space owner always has.
		if _, _, err := s.MachineFor(ctx, p.User.ID, m.ID, tenant.Owner); err == nil && s.Visible(ctx, p.User.ID, m) {
			sp, err := st.SpaceByID(ctx, m.SpaceID)
			if err != nil {
				return err
			}
			n = machineNotice(sp, m)
		} else if err != nil && !forbidden(err) {
			return err
		}
		n.Requester, n.Reminder = u.Email, req.RequestedAt.After(req.FirstAt)
		n.Detail = "Подтверждение на этом хабе недоступно. Согласуйте с сотрудником подключение машины администратором."
		f.add(n, "machine_connection", m.ID, req.RequestedAt)
	}
	return nil
}

func (s *Service) tenantNotices(ctx context.Context, f *adminFeed, uid string, sp store.Space, owner bool, visible map[string]adminNotice, now time.Time) error {
	st := s.db.S()
	list, err := st.MachinesBySpace(ctx, sp.ID)
	if err != nil {
		return err
	}
	trust := owner && s.cfg.MachineTrust && !s.cfg.SubdomainMode()
	var requests map[string]store.WorkspaceRequest
	if trust && s.fleetEnabled(ctx, sp) {
		requests, err = st.WorkspaceRequests(ctx, sp.ID, RuntimeNeedsTrust)
		if err != nil {
			return err
		}
	}
	ops := s.cfg.Orgs == config.OrgsOn && sp.OrgID != "" && s.gate != nil && s.gate.On(ctx, store.OrgKey(sp), FeatureResources)
	for _, m := range list {
		if m.DisabledAt != nil {
			continue
		}
		if !owner {
			if m.TeamID == "" {
				continue
			}
			ok, err := s.spaces.Authz().Allowed(ctx, authz.Principal{UserID: uid}, authz.Check{Action: authz.Manage, Scope: authz.Scope{Kind: store.ScopeTeam, ID: m.TeamID}})
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
		}
		if !s.Visible(ctx, uid, m) {
			continue
		}
		n := machineNotice(sp, m)
		visible[m.ID] = n
		if trust {
			state, err := s.workspaceState(ctx, m)
			if err != nil {
				return err
			}
			if state == RuntimeNeedsTrust {
				a := n
				a.CanTrust = true
				req, requested := requests[m.ID]
				if requested {
					_, err := s.spaces.Access(ctx, req.UserID, sp.ID)
					if err != nil && !forbidden(err) {
						return err
					}
					requested = err == nil && req.UserID == m.CreatedBy
				}
				if requested {
					u, err := st.UserByID(ctx, req.UserID)
					if err != nil {
						return err
					}
					a.Requester, a.Reminder = u.Email, req.RequestedAt.After(req.FirstAt)
					f.add(a, "machine_trust", m.ID, req.RequestedAt)
				} else {
					f.add(a, "machine_untrusted", m.ID, m.CreatedAt)
				}
			}
		}
		s.healthNotices(f, n, m, now)
		if ops {
			last, err := st.OpsByMachine(ctx, m.ID, false, 1)
			if err != nil {
				return err
			}
			if len(last) > 0 && last[0].Status == store.OpFailed && now.Sub(last[0].UpdatedAt) < 7*24*time.Hour {
				n.Title = "Не удалось выполнить операцию на машине"
				n.Rule = last[0].Kind
				f.add(n, "machine_operation", m.ID, last[0].UpdatedAt)
			}
		}
	}
	return nil
}

// Do not copy raw diagnostic messages, shell output or agent account
// details into notifications. A machine may supply all of them.
func (s *Service) healthNotices(f *adminFeed, n adminNotice, m store.Machine, now time.Time) {
	var report struct {
		Preflight hubproto.PreflightReport `json:"preflight"`
	}
	_ = json.Unmarshal([]byte(m.Info), &report)
	at := m.CreatedAt
	if report.Preflight.At > 0 && report.Preflight.At <= now.UnixMilli() {
		at = time.UnixMilli(report.Preflight.At)
	}
	for _, c := range report.Preflight.Checks {
		if c.Level == hubproto.LevelFail {
			f.add(n, "machine_preflight", m.ID, at)
			break
		}
	}
	for _, problem := range s.problems(m, s.status(m), 0, now) {
		switch problem {
		case ProblemDiskLow, ProblemLoginExpired, ProblemAgentOld:
			switch problem {
			case ProblemDiskLow:
				n.Title = "Заканчивается место на диске"
			case ProblemLoginExpired:
				n.Title = "Агенту нужно войти заново"
			case ProblemAgentOld:
				n.Title = "Требуется обновить агент"
			}
			n.Rule = problem
			f.add(n, "machine_health", m.ID+"|"+problem, at)
		}
	}
}

// An allowlist keeps personal alerts (including chat_waiting) and any new
// rules out by default. An explicit addressee is a personal alert too.
func adminSignal(g store.Signal) bool {
	if g.AddresseeID != "" {
		return false
	}
	switch g.Rule {
	case "machine_offline", "machine_idle":
		return g.SubjectKind == "machine"
	case "invite_pending":
		return g.SubjectKind == "invite"
	case "limit_request":
		return g.SubjectKind == "user"
	case "over_80", "budget_runs_out":
		return g.SubjectKind == g.ScopeKind
	case "window_90", "unknown_account":
		return g.SubjectKind == "account"
	case "tool_errors_up", "model_no_price", "invoice_mismatch":
		return g.SubjectKind == "org" || g.SubjectKind == "model" || g.SubjectKind == "invoice"
	}
	return false
}

// Only the kind and subject of an access change are projected. Never
// forward the raw journal, grant lists, scripts or any private fields.
var adminAccessTitles = map[string]string{
	"machine.access": "Изменился доступ к машине",
	"machine.team":   "Машина сменила команду",
	"member.add":     "Добавлен участник",
	"member.remove":  "Удалён участник",
	"member.leave":   "Участник вышел из организации",
	"grant.add":      "Назначена роль",
	"grant.remove":   "Отозвана роль",
}

func (s *Service) orgNotices(ctx context.Context, f *adminFeed, uid string, org store.Org, admin bool, visible map[string]adminNotice, now time.Time) error {
	st := s.db.S()
	// Journal rows and signals may refer to a team that has since moved
	// or disappeared. Validate its current ancestry and rights together.
	type permission struct {
		notice  adminNotice
		allowed bool
	}
	memo := make(map[authz.Scope]permission)
	check := func(kind, id string) (adminNotice, bool, error) {
		scope := authz.Scope{Kind: kind, ID: id}
		if result, ok := memo[scope]; ok {
			return result.notice, result.allowed, nil
		}
		n := adminNotice{OrgID: org.ID}
		chain, err := orgs.Chain(ctx, st, org, scope)
		if forbidden(err) {
			return n, false, nil
		}
		if err != nil {
			return n, false, err
		}
		for _, x := range chain {
			switch x.Kind {
			case store.ScopeTenant:
				n.TenantID = x.ID
			case store.ScopeTeam:
				n.TeamID = x.ID
			}
		}
		ok, err := s.spaces.Authz().Allowed(ctx, authz.Principal{UserID: uid}, authz.Check{Action: authz.Manage, Scope: scope})
		memo[scope] = permission{n, ok}
		return n, ok, err
	}
	signals, err := st.OpenSignals(ctx, org.ID)
	if err != nil {
		return err
	}
	for _, g := range signals {
		if !adminSignal(g) || (g.SnoozedUntil != nil && g.SnoozedUntil.After(now)) {
			continue
		}
		n, ok, err := check(g.ScopeKind, g.ScopeID)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		at, kind := g.FirstAt, "signal"
		if g.SubjectKind == "machine" {
			m, ok := visible[g.SubjectID]
			if !ok || m.TenantID != n.TenantID || m.OrgID != org.ID {
				continue
			}
			n = m
			if g.Rule == "machine_offline" {
				if s.reg.Get(n.MachineID) != nil {
					continue
				}
				kind = "machine_offline"
			}
		}
		if g.Rule == "limit_request" {
			ok, err := s.spaces.Authz().Allowed(ctx, authz.Principal{UserID: uid}, authz.Check{
				Action: authz.SetPersonalLimit, Scope: authz.Scope{Kind: g.ScopeKind, ID: g.ScopeID}, Target: g.SubjectID,
			})
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			n.UserID, at = g.SubjectID, g.LastAt
		}
		n.Rule, n.Title, n.Detail, n.Severity = g.Rule, g.Title, g.Detail, g.Severity
		if g.SubjectKind == "machine" {
			n.Title = ""
		}
		if g.Rule == "machine_idle" {
			n.Title = "Машина не используется неделю"
		}
		f.add(n, kind, org.ID+"|"+g.ID, at)
	}
	changes, err := st.Audit(ctx, store.AuditFilter{OrgID: org.ID, Limit: 100})
	if err != nil {
		return err
	}
	labels := newLabels(ctx, st)
	for _, e := range changes {
		if e.ActorID == uid || adminAccessTitles[e.Action] == "" || now.Sub(e.At) > 7*24*time.Hour {
			continue
		}
		n, ok, err := check(e.ScopeKind, e.ScopeID)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		switch e.TargetKind {
		case "machine":
			m, ok := visible[e.TargetID]
			if !ok || m.TenantID != n.TenantID || m.OrgID != org.ID || n.TeamID != "" && n.TeamID != m.TeamID {
				continue
			}
			n = m
		case "user":
			n.Detail, _ = labels.user(e.TargetID)
		default:
			continue
		}
		n.Rule, n.Title = e.Action, adminAccessTitles[e.Action]
		f.add(n, "access_change", e.ID, e.At)
	}
	if admin && s.envFeatures != nil && s.envFeatures.On(ctx, org.ID, features.Env) && s.envFeatures.On(ctx, org.ID, features.Catalog) {
		proposals, err := st.WaitingEnvProposals(ctx, org.ID, now)
		if err != nil {
			return err
		}
		for _, proposal := range proposals {
			n, ok := visible[proposal.MachineID]
			if !ok || n.OrgID != org.ID {
				continue
			}
			n.Detail = proposal.Name
			f.add(n, "env_proposal", proposal.ID, proposal.CreatedAt)
		}
	}
	return nil
}
