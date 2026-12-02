package orgtriggers

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/authz"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/orgs"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func isNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }

// Mount registers the endpoints (docs/hub/org-triggers.md); gate is the organizations' gate (session and HUB_ORGS).
func (s *Service) Mount(mux *http.ServeMux, gate func(orgs.Handler) httpx.Handler) {
	mux.Handle("GET /api/orgs/{org}/trigger-templates", gate(s.list))
	mux.Handle("POST /api/orgs/{org}/trigger-templates", gate(s.create))
	mux.Handle("GET /api/orgs/{org}/trigger-templates/{id}", gate(s.get))
	mux.Handle("PUT /api/orgs/{org}/trigger-templates/{id}", gate(s.update))
	mux.Handle("DELETE /api/orgs/{org}/trigger-templates/{id}", gate(s.remove))
	mux.Handle("GET /api/me/org-triggers", gate(s.mine))
	mux.Handle("PUT /api/me/org-triggers/{id}", gate(s.switchMine))
}

// TemplateView is a template with the counts of its rollout by state.
type TemplateView struct {
	Template
	Counts map[string]int `json:"counts"`
}

// RolloutView is one row of a template's rollout as its administrator sees it.
type RolloutView struct {
	Rollout
	Email string                `json:"email,omitempty"`
	Name  string                `json:"name,omitempty"`
	Run   *sources.SourceHealth `json:"run,omitempty"`
}

// VersionView is one saved version of a template.
type VersionView struct {
	Version  int64           `json:"version"`
	Spec     json.RawMessage `json:"spec"`
	Rule     Rule            `json:"rule"`
	Executor string          `json:"executor"`
	SavedBy  string          `json:"savedBy"`
	SavedAt  time.Time       `json:"savedAt"`
}

// MineView is a template the person's scope gave them, with its state at the person.
type MineView struct {
	Template Template `json:"template"`
	State    string   `json:"state"`
	OptedOut bool     `json:"optedOut"`
	Error    string   `json:"error,omitempty"`
	// Connect is the service to connect when the person has no connection of it.
	Connect string `json:"connect,omitempty"`
}

type input struct {
	Scope             Scope           `json:"scope"`
	Name              string          `json:"name"`
	Service           string          `json:"service"`
	Kind              string          `json:"kind"`
	Spec              json.RawMessage `json:"spec"`
	Rule              Rule            `json:"rule"`
	Executor          string          `json:"executor"`
	ServiceConnection string          `json:"serviceConnection"`
	Route             Route           `json:"route"`
}

func (in input) template(org string) Template {
	return Template{Org: org, Scope: in.Scope, Name: in.Name, Service: in.Service, Kind: in.Kind, Spec: in.Spec, Rule: in.Rule,
		Executor: in.Executor, ServiceConnection: in.ServiceConnection, Route: in.Route}
}

func refusal(err error) error {
	switch {
	case errors.Is(err, ErrInvalid), errors.Is(err, sources.ErrInvalid):
		return httpx.New(http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, ErrNotFound):
		return httpx.ErrNotFound
	}
	return err
}

// manages checks the person manages a scope: an administrator of it or above, or the lead of the team.
func manages(ctx context.Context, st store.Store, p *auth.Principal, sc Scope) error {
	_, err := authz.New(st).Can(ctx, orgs.Principal(p), authz.Check{Action: authz.Manage, Scope: authzScope(sc)})
	return err
}

func (s *Service) journal(ctx context.Context, st store.Store, actor string, sc Scope, action, id string, before, after any) error {
	chain, err := authz.New(st).Chain(ctx, authzScope(sc))
	if err != nil {
		return err
	}
	return st.AddAudit(ctx, orgs.Journal(chain, actor, action, "trigger_template", id, before, after, s.now().UTC()))
}

// list is GET /api/orgs/{org}/trigger-templates: the templates of the scopes the person manages.
func (s *Service) list(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	ctx := r.Context()
	st := s.db.S()
	o, err := orgs.Resolve(ctx, st, p, r.PathValue("org"))
	if err != nil {
		return err
	}
	all, err := s.Templates(ctx, o.ID)
	if err != nil {
		return err
	}
	out := []TemplateView{}
	for _, t := range all {
		if manages(ctx, st, p, t.Scope) != nil {
			continue
		}
		rs, err := s.Rollouts(ctx, t.ID)
		if err != nil {
			return err
		}
		v := TemplateView{Template: t, Counts: map[string]int{}}
		for _, x := range rs {
			if x.User != "" {
				v.Counts[x.State]++
			}
		}
		out = append(out, v)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"templates": out})
	return nil
}

// open reads a template of the path for a person who manages its scope.
func (s *Service) open(r *http.Request, p *auth.Principal) (store.Org, Template, error) {
	ctx := r.Context()
	st := s.db.S()
	o, err := orgs.Resolve(ctx, st, p, r.PathValue("org"))
	if err != nil {
		return o, Template{}, err
	}
	t, err := s.Template(ctx, r.PathValue("id"))
	if err != nil || t.Org != o.ID {
		return o, t, httpx.ErrNotFound
	}
	if err := manages(ctx, st, p, t.Scope); err != nil {
		return o, t, err
	}
	return o, t, nil
}

// get is GET /api/orgs/{org}/trigger-templates/{id}: the template, its versions and where it is rolled out — who has
// it on, who switched it off, who has to connect the service, and the machine and the last error of each run.
func (s *Service) get(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	ctx := r.Context()
	_, t, err := s.open(r, p)
	if err != nil {
		return err
	}
	rs, err := s.Rollouts(ctx, t.ID)
	if err != nil {
		return err
	}
	st := s.db.S()
	views := []RolloutView{}
	for _, x := range rs {
		v := RolloutView{Rollout: x}
		if x.User != "" {
			if u, err := st.UserByID(ctx, x.User); err == nil {
				v.Email, v.Name = u.Email, u.Name
			}
		}
		if x.Source != "" && s.src != nil {
			if h, err := s.src.Health(ctx, x.Source); err == nil {
				v.Run = &h
			}
		}
		views = append(views, v)
	}
	vs, err := s.versions(ctx, t.ID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"template": t, "rollout": views, "versions": vs})
	return nil
}

func (s *Service) versions(ctx context.Context, id string) ([]VersionView, error) {
	rows, err := s.db.Query(ctx, `SELECT version, spec, rule, executor, saved_by, saved_at FROM trigger_template_versions WHERE template_id = ? ORDER BY version DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VersionView{}
	for rows.Next() {
		var v VersionView
		var spec, rule string
		var at int64
		if err := rows.Scan(&v.Version, &spec, &rule, &v.Executor, &v.SavedBy, &at); err != nil {
			return nil, err
		}
		v.Spec, v.SavedAt = json.RawMessage(spec), time.UnixMilli(at).UTC()
		_ = json.Unmarshal([]byte(rule), &v.Rule)
		out = append(out, v)
	}
	return out, rows.Err()
}

// create is POST /api/orgs/{org}/trigger-templates.
func (s *Service) create(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	ctx := r.Context()
	st := s.db.S()
	o, err := orgs.Resolve(ctx, st, p, r.PathValue("org"))
	if err != nil {
		return err
	}
	var in input
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.Scope.Kind == "" {
		in.Scope = Scope{Kind: store.ScopeOrg, ID: o.ID}
	}
	if _, err := scopeOf(ctx, st, o.ID, in.Scope); err != nil {
		return refusal(err)
	}
	if err := manages(ctx, st, p, in.Scope); err != nil {
		return err
	}
	t, err := s.Save(ctx, in.template(o.ID), p.User.ID)
	if err != nil {
		return refusal(err)
	}
	if err := s.journal(ctx, st, p.User.ID, t.Scope, "trigger_template.create", t.ID, nil, t); err != nil {
		s.log.Warn("journal not written", "template", t.ID, "error", err)
	}
	httpx.WriteJSON(w, http.StatusCreated, t)
	return nil
}

// update is PUT /api/orgs/{org}/trigger-templates/{id}: a new version; the members' sources move to it.
func (s *Service) update(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	ctx := r.Context()
	o, old, err := s.open(r, p)
	if err != nil {
		return err
	}
	var in input
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	st := s.db.S()
	if in.Scope.Kind == "" {
		in.Scope = old.Scope
	}
	if in.Scope != old.Scope {
		if _, err := scopeOf(ctx, st, o.ID, in.Scope); err != nil {
			return refusal(err)
		}
		if err := manages(ctx, st, p, in.Scope); err != nil {
			return err
		}
	}
	t := in.template(o.ID)
	t.ID = old.ID
	t.Name = cmp.Or(t.Name, old.Name)
	t.Service = cmp.Or(t.Service, old.Service)
	t.Kind = cmp.Or(t.Kind, old.Kind)
	t.Executor = cmp.Or(t.Executor, old.Executor)
	t.Rule.Mode = cmp.Or(t.Rule.Mode, old.Rule.Mode)
	if len(t.Spec) == 0 {
		t.Spec = old.Spec
	}
	if t.Executor == ExecService && t.ServiceConnection == "" && old.Executor == ExecService {
		t.ServiceConnection = old.ServiceConnection
	}
	t, err = s.Save(ctx, t, p.User.ID)
	if err != nil {
		return refusal(err)
	}
	if err := s.journal(ctx, st, p.User.ID, t.Scope, "trigger_template.update", t.ID, old, t); err != nil {
		s.log.Warn("journal not written", "template", t.ID, "error", err)
	}
	httpx.WriteJSON(w, http.StatusOK, t)
	return nil
}

// remove is DELETE /api/orgs/{org}/trigger-templates/{id}.
func (s *Service) remove(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	ctx := r.Context()
	_, t, err := s.open(r, p)
	if err != nil {
		return err
	}
	if err := s.Remove(ctx, t.ID, p.User.ID); err != nil {
		return refusal(err)
	}
	if err := s.journal(ctx, s.db.S(), p.User.ID, t.Scope, "trigger_template.delete", t.ID, t, nil); err != nil {
		s.log.Warn("journal not written", "template", t.ID, "error", err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// mine is GET /api/me/org-triggers: the templates the person's organization, tenant or teams gave them.
func (s *Service) mine(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	ctx := r.Context()
	rs, err := s.Mine(ctx, p.User.ID)
	if err != nil {
		return err
	}
	out := []MineView{}
	for _, x := range rs {
		t, err := s.Template(ctx, x.Template)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		v := MineView{Template: t, State: x.State, OptedOut: x.OptedOut, Error: x.Error}
		if x.State == StateNeedsConnection {
			v.Connect = t.Service
		}
		out = append(out, v)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"triggers": out})
	return nil
}

// switchMine is PUT /api/me/org-triggers/{id} {on}: the person switches a template off for themselves, or back on.
func (s *Service) switchMine(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	ctx := r.Context()
	var in struct {
		On *bool `json:"on"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.On == nil {
		return httpx.New(http.StatusBadRequest, "invalid_request", "on: true or false")
	}
	t, err := s.Template(ctx, r.PathValue("id"))
	if err != nil {
		return refusal(err)
	}
	x, err := s.SetOptedOut(ctx, t.ID, p.User.ID, !*in.On)
	if err != nil {
		return refusal(err)
	}
	action := "trigger_template.member_on"
	if !*in.On {
		action = "trigger_template.member_off"
	}
	if err := s.journal(ctx, s.db.S(), p.User.ID, t.Scope, action, t.ID, nil, map[string]any{"userId": p.User.ID, "on": *in.On}); err != nil {
		s.log.Warn("journal not written", "template", t.ID, "error", err)
	}
	httpx.WriteJSON(w, http.StatusOK, MineView{Template: t, State: x.State, OptedOut: x.OptedOut, Error: x.Error})
	return nil
}
