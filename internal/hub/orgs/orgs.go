// Package orgs is the hub's organizations: making one from one's spaces, moving tenants between them, and the view of an
// organization a person gets (docs/hub/orgs.md). The endpoints follow HUB_ORGS: absent while it is off, for instance
// administrators only in shadow, for everyone when on.
package orgs

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/authz"
	"github.com/ly-solutions/harnessly/internal/hub/config"
	"github.com/ly-solutions/harnessly/internal/hub/events"
	"github.com/ly-solutions/harnessly/internal/hub/features"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/ratelimit"
	"github.com/ly-solutions/harnessly/internal/hub/rates"
	"github.com/ly-solutions/harnessly/internal/hub/spaces"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hub/switches"
	"github.com/ly-solutions/harnessly/internal/hub/tenant"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

const (
	maxNameRunes = 60
	// maxSpacesPerCreate bounds one request's list of spaces to move.
	maxSpacesPerCreate = 50
)

// Deps are what the service is built from.
type Deps struct {
	Config  *config.Config
	DB      *store.DB
	Auth    *auth.Service
	Limiter *ratelimit.Limiter
	Log     *slog.Logger
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// LimitsChanged runs after a limit rule was set or removed (the machines' lists are recomputed); nil: nothing.
	LimitsChanged func()
	// Rates is the exchange rate money is shown in; nil shows dollars.
	Rates *rates.Book
	// Features are the organizations' flags; nil: every flag is off.
	Features *features.Store
	// Rollout answers the rollout switches the list of capabilities shows (internal/hub/switches); nil: all off.
	Rollout switches.Gate
	// Events is the bus of the organizations' live stream; nil: there is none.
	Events events.OrgBus
	// EnvChanged runs after a setting the machines' environment lists carry changed (the rule for apps); nil: nothing.
	EnvChanged func()
	// PeopleChanged runs after a person's team or role changed: what they may see is different; nil: nothing.
	PeopleChanged func(userID string)
	// AccessChanged runs after the teams or roles of a tenant changed: what its people may see of its designs is
	// different (the bus's access.changed).
	AccessChanged func(spaceID, userID string)
	// MemberGone runs after a person left a tenant (their live connections to it are ended); nil: nothing.
	MemberGone func(spaceID, userID string)
	// MachineGone runs for each machine revoked because its owner left; nil: nothing.
	MachineGone func(m store.Machine)
}

// Service is the organizations side of the hub.
type Service struct {
	cfg  *config.Config
	db   *store.DB
	auth *auth.Service
	lim  *ratelimit.Limiter
	log  *slog.Logger
	now  func() time.Time

	onLimits func()
	onEnv    func()
	onPeople func(userID string)
	onAccess func(spaceID, userID string)
	gone     func(spaceID, userID string)
	mGone    func(m store.Machine)
	rates    *rates.Book
	features *features.Store
	rollout  switches.Gate
	bus      events.OrgBus
}

// New makes the service.
func New(d Deps) *Service {
	s := &Service{cfg: d.Config, db: d.DB, auth: d.Auth, lim: d.Limiter, log: d.Log, now: d.Now, onLimits: d.LimitsChanged, onEnv: d.EnvChanged, onPeople: d.PeopleChanged, onAccess: d.AccessChanged, rates: d.Rates, features: d.Features, rollout: d.Rollout, bus: d.Events, gone: d.MemberGone, mGone: d.MachineGone}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.lim == nil {
		s.lim = ratelimit.New()
	}
	return s
}

// Handler is an endpoint of the organizations: it runs for a signed-in person the flag lets in.
type Handler func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error

// Gate wraps an endpoint in the session check and HUB_ORGS: off is 404.
func (s *Service) Gate(h Handler) httpx.Handler {
	return s.auth.Require(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		if s.cfg.Orgs != config.OrgsOn {
			return httpx.ErrNotFound
		}
		return h(w, r, p)
	})
}

// OrgGate wraps an endpoint of one organization: the session, HUB_ORGS (off is 404) and the organization of the path,
// which the handler gets in the tenant context. What the person may do in it the handler decides with the rights module.
func (s *Service) OrgGate(h tenant.Handler) httpx.Handler {
	return tenant.Guard{Auth: s.auth, Orgs: Resolver{DB: s.db}, Ready: s.ready}.Org(h)
}

func (s *Service) ready() error {
	if s.cfg.Orgs != config.OrgsOn {
		return httpx.ErrNotFound
	}
	return nil
}

// Resolver is Resolve over the database, for tenant.Guard.
type Resolver struct{ DB *store.DB }

// Resolve is the organization of ref for the person (see the function Resolve).
func (r Resolver) Resolve(ctx context.Context, p *auth.Principal, ref string) (store.Org, error) {
	return Resolve(ctx, r.DB.S(), p, ref)
}

// Mount registers the endpoints.
func (s *Service) Mount(mux *http.ServeMux) {
	mux.Handle("GET /api/orgs", s.Gate(s.list))
	mux.Handle("POST /api/orgs", s.Gate(s.create))
	mux.Handle("GET /api/orgs/{org}", s.OrgGate(s.get))
	mux.Handle("POST /api/orgs/{org}/leave", s.OrgGate(s.leave))
	mux.Handle("PATCH /api/orgs/{org}", s.OrgGate(s.patch))
	mux.Handle("POST /api/orgs/{org}/tenants", s.OrgGate(s.createTenant))
	mux.Handle("POST /api/orgs/{org}/tenants/move", s.OrgGate(s.move))
	mux.Handle("DELETE /api/orgs/{org}/tenants/{spaceId}", s.OrgGate(s.deleteTenant))
	s.mountTeams(mux)
	s.mountLimits(mux)
	s.mountFeatures(mux)
	s.mountEvents(mux)
}

// Principal is the person as the rights module sees them.
func Principal(p *auth.Principal) authz.Principal {
	return authz.Principal{UserID: p.User.ID, InstanceAdmin: p.Admin}
}

// Resolve finds the organization of the path by id or slug, and checks the person has something in it (an instance
// administrator has everything): otherwise it does not exist for them.
func Resolve(ctx context.Context, st store.Store, p *auth.Principal, ref string) (store.Org, error) {
	o, err := st.OrgByID(ctx, ref)
	if store.IsNotFound(err) {
		o, err = st.OrgBySlug(ctx, ref)
	}
	if store.IsNotFound(err) {
		return store.Org{}, httpx.ErrNotFound
	}
	if err != nil {
		return store.Org{}, err
	}
	mine, err := st.OrgsForUser(ctx, p.User.ID)
	if err != nil {
		return store.Org{}, err
	}
	for _, m := range mine {
		if m.ID == o.ID {
			return o, nil
		}
	}
	if p.Admin {
		// An administrator of the installation with nothing in the organization: the entry is written into its journal.
		if err := authz.New(st).NoteOperator(ctx, p.User.ID, authz.Scope{Kind: store.ScopeOrg, ID: o.ID}, "operator.open", store.ScopeOrg, o.ID); err != nil {
			return store.Org{}, err
		}
		return o, nil
	}
	return store.Org{}, httpx.ErrNotFound
}

// CleanName trims a name of an organization or a team and checks it is 1–60 characters without control characters.
func CleanName(raw, empty string) (string, error) {
	name := strings.Join(strings.Fields(raw), " ")
	n := len([]rune(name))
	if n == 0 {
		return "", httpx.Invalid("name", empty)
	}
	if n > maxNameRunes {
		return "", httpx.Invalid("name", "Название длиннее 60 символов")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", httpx.Invalid("name", "В названии есть недопустимые символы")
		}
	}
	return name, nil
}

type orgListItem struct {
	OrgView
	Role string `json:"role"`
}

type spaceRef struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
	Role string `json:"role"`
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	ctx := r.Context()
	st := s.db.S()
	all, err := st.OrgsForUser(ctx, p.User.ID)
	if err != nil {
		return err
	}
	grants, err := st.GrantsOfUser(ctx, p.User.ID)
	if err != nil {
		return err
	}
	out := struct {
		Orgs        []orgListItem `json:"orgs"`
		LooseSpaces []spaceRef    `json:"looseSpaces"`
	}{Orgs: []orgListItem{}, LooseSpaces: []spaceRef{}}
	for _, o := range all {
		role, err := roleIn(ctx, st, p.User.ID, o, grants)
		if err != nil {
			return err
		}
		out.Orgs = append(out.Orgs, orgListItem{OrgView: orgView(o), Role: role})
	}
	mine, err := st.SpacesByUser(ctx, p.User.ID)
	if err != nil {
		return err
	}
	for _, sp := range mine {
		if sp.OrgID == "" {
			out.LooseSpaces = append(out.LooseSpaces, spaceRef{ID: sp.ID, Slug: sp.Slug, Name: sp.Name, Role: sp.Role})
		}
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

// defaultTenantName is the first tenant of an organization that was not asked to name it.
const defaultTenantName = "Основное"

func (s *Service) create(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var req struct {
		Name     string
		SpaceIDs []string
		// TenantName asks for a first tenant made together with the organization: an organization without one
		// is a dead end for a person who has no tenant to move in. A blank name means "Основное". Absent: the
		// organization is made as it always was.
		TenantName *string
	}
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	name, err := CleanName(req.Name, "Назовите организацию")
	if err != nil {
		return err
	}
	tenant := ""
	if req.TenantName != nil {
		tenant = strings.TrimSpace(*req.TenantName)
		if tenant == "" {
			tenant = defaultTenantName
		}
		if tenant, err = CleanName(tenant, "Назовите тенант"); err != nil {
			return err
		}
	}
	if len(req.SpaceIDs) > maxSpacesPerCreate {
		return httpx.Invalid("spaceIds", "Слишком много пространств за раз")
	}
	ctx := r.Context()
	if ok, retry := s.lim.Allow("org:"+p.User.ID, 10, time.Hour); !ok {
		return httpx.RateLimited(ratelimit.RetrySeconds(retry))
	}
	if n, err := s.db.S().CountOrgsBy(ctx, p.User.ID); err != nil {
		return err
	} else if n >= s.cfg.MaxOrgs() {
		return httpx.Conflict("org_limit", "У вас уже много организаций")
	}
	now := s.now().UTC()
	var o store.Org
	// A taken slug is a unique violation that spoils the transaction; the whole of it is tried again with the next one.
	for n := 1; ; n++ {
		o = store.Org{Slug: spaces.Slug(name, n), Name: name, CreatedBy: p.User.ID, CreatedAt: now}
		err = s.db.Tx(ctx, func(st store.Store) error { return s.createIn(ctx, st, p, &o, req.SpaceIDs, tenant, n, now) })
		if err == nil {
			break
		}
		if !store.IsUnique(err) || n > 24 {
			return err
		}
	}
	v, err := s.view(ctx, s.db.S(), p, o)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, v)
	return nil
}

func (s *Service) createIn(ctx context.Context, st store.Store, p *auth.Principal, o *store.Org, spaceIDs []string, tenant string, attempt int, now time.Time) error {
	seen := map[string]bool{}
	var moved []store.Space
	for _, id := range spaceIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		sp, err := st.SpaceByID(ctx, id)
		if err != nil && !store.IsNotFound(err) {
			return err
		}
		role := ""
		if err == nil {
			if role, err = st.Role(ctx, id, p.User.ID); err != nil {
				return err
			}
		}
		if role != store.RoleOwner || sp.OrgID != "" {
			return authz.ErrForbiddenScope.With("scope", store.ScopeTenant+":"+id).With("needs", authz.NeedsTenantAdmin).With("spaceId", id)
		}
		moved = append(moved, sp)
	}
	if err := st.CreateOrg(ctx, o); err != nil {
		return err
	}
	if _, err := st.Grant(ctx, store.RoleGrant{UserID: p.User.ID, ScopeKind: store.ScopeOrg, ScopeID: o.ID, Role: store.RoleAdmin, GrantedBy: p.User.ID, GrantedAt: now}); err != nil {
		return err
	}
	if err := st.AddAudit(ctx, &store.AuditEvent{OrgID: o.ID, ActorID: p.User.ID, ScopeKind: store.ScopeOrg, ScopeID: o.ID, Action: "org.create",
		TargetKind: "org", TargetID: o.ID, After: jsonOf(map[string]any{"name": o.Name, "slug": o.Slug}), At: now}); err != nil {
		return err
	}
	if tenant != "" {
		sp := store.Space{Slug: spaces.Slug(tenant, attempt), Name: tenant, CreatedBy: p.User.ID, CreatedAt: now}
		if err := st.CreateSpace(ctx, &sp); err != nil {
			return err
		}
		if err := st.SetSpaceOrg(ctx, sp.ID, o.ID); err != nil {
			return err
		}
		if err := st.AddAudit(ctx, &store.AuditEvent{OrgID: o.ID, SpaceID: sp.ID, ActorID: p.User.ID, ScopeKind: store.ScopeOrg, ScopeID: o.ID,
			Action: "tenant.create", TargetKind: "tenant", TargetID: sp.ID, After: jsonOf(map[string]any{"name": sp.Name, "slug": sp.Slug}), At: now}); err != nil {
			return err
		}
	}
	for _, sp := range moved {
		if err := st.SetSpaceOrg(ctx, sp.ID, o.ID); err != nil {
			return err
		}
		if err := st.AddAudit(ctx, &store.AuditEvent{OrgID: o.ID, SpaceID: sp.ID, ActorID: p.User.ID, ScopeKind: store.ScopeOrg, ScopeID: o.ID,
			Action: "tenant.move", TargetKind: "tenant", TargetID: sp.ID, Before: jsonOf(map[string]any{"orgId": nil}),
			After: jsonOf(map[string]any{"orgId": o.ID}), At: now}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) get(w http.ResponseWriter, r *http.Request, tc *tenant.Ctx) error {
	p := tc.Person
	ctx := r.Context()
	st := s.db.S()
	o := *tc.Org
	v, err := s.view(ctx, st, p, o)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, v)
	return nil
}

func (s *Service) patch(w http.ResponseWriter, r *http.Request, tc *tenant.Ctx) error {
	p := tc.Person
	var req struct {
		Name     *string
		Timezone *string
		Currency *string
		// AppsConsent is the rule for apps: "ask" or "auto" («Не спрашивать разрешений»). It is the
		// organization's admin's, by a person's session: Gate lets no machine's or agent's token in.
		AppsConsent *string
		// Links are the integrations for the chat's links: the whole object replaces the held one, an empty
		// one clears it.
		Links *hubproto.LinkSettings
		// Mark is the organization's logo, a PNG as a data: address (cleanMark); "" takes it off.
		Mark *string
		// MemberMachines: may a member connect a machine of their own; on by default.
		MemberMachines *bool
		// DesignPolicy: where a new design project lives and which machines get copies; an empty field
		// takes the installation's default.
		DesignPolicy *store.DesignPolicy
	}
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	ctx := r.Context()
	o := *tc.Org
	var err error
	if _, err := authz.New(s.db.S()).Can(ctx, Principal(p), authz.Check{Action: authz.Manage, Scope: authz.Scope{Kind: store.ScopeOrg, ID: o.ID}}); err != nil {
		return err
	}
	before := map[string]any{}
	after := map[string]any{}
	next := o
	if req.Name != nil {
		name, err := CleanName(*req.Name, "Назовите организацию")
		if err != nil {
			return err
		}
		next.Name = name
	}
	if req.Timezone != nil {
		if _, err := time.LoadLocation(*req.Timezone); err != nil || *req.Timezone == "" || *req.Timezone == "Local" {
			return httpx.Invalid("timezone", "Неизвестный часовой пояс")
		}
		next.Timezone = *req.Timezone
	}
	if req.Currency != nil {
		if *req.Currency != "RUB" && *req.Currency != "USD" {
			return httpx.Invalid("currency", "Валюта — RUB или USD")
		}
		next.Currency = *req.Currency
	}
	if req.AppsConsent != nil {
		if *req.AppsConsent != store.AppsConsentAsk && *req.AppsConsent != store.AppsConsentAuto {
			return httpx.Invalid("appsConsent", "Правило — ask или auto")
		}
		next.AppsConsent = *req.AppsConsent
	}
	if req.MemberMachines != nil {
		next.NoMemberMachines = !*req.MemberMachines
	}
	if req.DesignPolicy != nil {
		p := *req.DesignPolicy
		if p.Clean() != p {
			return httpx.Invalid("designPolicy", "Место проекта — machine или hub, копии — demand или auto")
		}
		next.DesignPolicy = p
	}
	if req.Links != nil {
		links, err := cleanLinks(*req.Links)
		if err != nil {
			return err
		}
		links.MarkURL = o.Links.MarkURL // the logo is its own field: a page that saves the links does not touch it
		next.Links = links
	}
	if req.Mark != nil {
		mark, err := cleanMark(*req.Mark)
		if err != nil {
			return err
		}
		next.Links.MarkURL = mark
	}
	for _, f := range []struct {
		key      string
		was, now string
	}{{"name", o.Name, next.Name}, {"timezone", o.Timezone, next.Timezone}, {"currency", o.Currency, next.Currency}, {"appsConsent", o.AppsConsent, next.AppsConsent}} {
		if f.was != f.now {
			before[f.key], after[f.key] = f.was, f.now
		}
	}
	if o.DesignPolicy != next.DesignPolicy {
		before["designPolicy"], after["designPolicy"] = o.DesignPolicy, next.DesignPolicy
	}
	if o.NoMemberMachines != next.NoMemberMachines {
		before["memberMachines"], after["memberMachines"] = !o.NoMemberMachines, !next.NoMemberMachines
	}
	linksChanged := !sameLinks(o.Links, next.Links)
	if linksChanged {
		before["links"], after["links"] = orgView(o).Links, orgView(next).Links // without the logo's bytes
	}
	markChanged := o.Links.MarkURL != next.Links.MarkURL
	if markChanged {
		before["mark"], after["mark"] = o.Links.MarkURL != "", next.Links.MarkURL != ""
	}
	if len(after) > 0 {
		err = s.db.Tx(ctx, func(st store.Store) error {
			if err := st.UpdateOrg(ctx, next); err != nil {
				return err
			}
			return st.AddAudit(ctx, &store.AuditEvent{OrgID: o.ID, ActorID: p.User.ID, ScopeKind: store.ScopeOrg, ScopeID: o.ID, Action: "org.update",
				TargetKind: "org", TargetID: o.ID, Before: jsonOf(before), After: jsonOf(after), At: s.now().UTC()})
		})
		if err != nil {
			return err
		}
		if (next.AppsConsent != o.AppsConsent || linksChanged || markChanged) && s.onEnv != nil {
			s.onEnv() // the machines' lists carry the rule and the links: they get them now
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"org": orgView(next)})
	return nil
}

// move brings a space into the organization: the mover manages the organization, and owns the space when it has none,
// or is an admin of the organization it is in (a tenant moves only between organizations one administers both of).
func (s *Service) move(w http.ResponseWriter, r *http.Request, tc *tenant.Ctx) error {
	p := tc.Person
	var req struct{ SpaceID string }
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	if req.SpaceID == "" {
		return httpx.Invalid("spaceId", "Выберите пространство")
	}
	ctx := r.Context()
	st := s.db.S()
	o := *tc.Org
	az := authz.New(st)
	pr := Principal(p)
	if _, err := az.Can(ctx, pr, authz.Check{Action: authz.Manage, Scope: authz.Scope{Kind: store.ScopeOrg, ID: o.ID}}); err != nil {
		return err
	}
	sp, err := st.SpaceByID(ctx, req.SpaceID)
	if store.IsNotFound(err) {
		return httpx.ErrNotFound
	}
	if err != nil {
		return err
	}
	forbidden := authz.ErrForbiddenScope.With("scope", store.ScopeTenant+":"+sp.ID).With("spaceId", sp.ID)
	switch sp.OrgID {
	case o.ID:
		tv, err := tenantView(ctx, st, sp)
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"tenant": tv})
		return nil
	case "":
		role, err := st.Role(ctx, sp.ID, p.User.ID)
		if err != nil {
			return err
		}
		if role != store.RoleOwner && !p.Admin {
			return forbidden.With("needs", authz.NeedsTenantAdmin)
		}
	default:
		if _, err := az.Can(ctx, pr, authz.Check{Action: authz.Manage, Scope: authz.Scope{Kind: store.ScopeOrg, ID: sp.OrgID}}); err != nil {
			var he *httpx.Error
			if errors.As(err, &he) && he.Code == authz.ErrForbiddenScope.Code {
				return forbidden.With("needs", authz.NeedsOrgAdmin)
			}
			return err
		}
	}
	from := sp.OrgID
	now := s.now().UTC()
	err = s.db.Tx(ctx, func(st store.Store) error {
		if err := st.SetSpaceOrg(ctx, sp.ID, o.ID); err != nil {
			return err
		}
		if err := st.DeleteLimitRulesOfTenant(ctx, sp.ID); err != nil {
			return err
		}
		var was any
		if from != "" {
			was = from
		}
		for _, in := range []string{o.ID, from} {
			if in == "" {
				continue
			}
			if err := st.AddAudit(ctx, &store.AuditEvent{OrgID: in, SpaceID: sp.ID, ActorID: p.User.ID, ScopeKind: store.ScopeOrg, ScopeID: in,
				Action: "tenant.move", TargetKind: "tenant", TargetID: sp.ID, Before: jsonOf(map[string]any{"orgId": was}),
				After: jsonOf(map[string]any{"orgId": o.ID}), At: now}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	sp.OrgID = o.ID
	tv, err := tenantView(ctx, st, sp)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"tenant": tv})
	return nil
}
