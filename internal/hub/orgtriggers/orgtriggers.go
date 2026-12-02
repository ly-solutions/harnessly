// Package orgtriggers keeps the triggers of an organization, a tenant or a team (docs/hub/org-triggers.md).
//
// An administrator of the scope keeps a template: a recipe or a webhook of a service and the rule of its trigger. The
// hub rolls it out to every member of the scope. By default each member runs it with their own keys: the hub makes a
// source of the template on the member's own connection of the same service (by catalog id or custom-<slug>); a
// member with no such connection gets a request to connect one; a member may switch the template off for themselves,
// and the administrator sees who did. A template may instead run once, on a connection of the organization (a service
// account) placed on the organization's builders; its events go to the members of the scope, routed by a fact of the
// event to a team.
//
// Every change of a template and every member's switch is written to the organization's journal.
package orgtriggers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/authz"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// Kinds of a template.
const (
	KindRecipe  = "recipe"
	KindWebhook = "webhook"
)

// Executors of a template.
const (
	ExecMember  = "member"  // each member, with their own connection and keys (the default)
	ExecService = "service" // once, on the organization's connection (a service account)
)

// States of a rollout.
const (
	StateActive          = "active"           // the source runs on the member's connection
	StateMoving          = "moving"           // the member's connection still lives on a machine: it runs once it is in the hub
	StateNeedsConnection = "needs_connection" // the member has no connection of the service: asked to connect one
	StateOff             = "off"              // the member switched the template off
	StateError           = "error"            // the hub could not roll it out: Error says why
)

// Modes a template's rule may give its trigger (eventbus modes; off is a member's word, not a template's).
var ruleModes = []string{"digest", "notify", "agent"}

// SpecMax bounds a template's spec.
const SpecMax = 64 << 10

var serviceRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._:-]{0,79}$`)

// Rule is what the template's trigger does with an event: its mode (digest, notify, agent).
type Rule struct {
	Mode string `json:"mode"`
}

// Route sends the events of a service template to a team by a fact of the event: Teams maps the fact's value to a team
// id. An event whose value is not mapped goes to the whole scope.
type Route struct {
	Fact  string            `json:"fact,omitempty"`
	Teams map[string]string `json:"teams,omitempty"`
}

// Scope is the organization, tenant or team a template is for.
type Scope struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// Template is one template.
type Template struct {
	ID                string          `json:"id"`
	Org               string          `json:"orgId"`
	Scope             Scope           `json:"scope"`
	Name              string          `json:"name"`
	Service           string          `json:"service"`
	Kind              string          `json:"kind"`
	Spec              json.RawMessage `json:"spec"`
	Rule              Rule            `json:"rule"`
	Executor          string          `json:"executor"`
	ServiceConnection string          `json:"serviceConnection,omitempty"`
	Route             Route           `json:"route"`
	Version           int64           `json:"version"`
	CreatedBy         string          `json:"createdBy"`
	CreatedAt         time.Time       `json:"createdAt"`
	UpdatedBy         string          `json:"updatedBy,omitempty"`
	UpdatedAt         time.Time       `json:"updatedAt"`
	space             string
	deleted           bool
}

// Rollout is a template at one member (User "" is the organization's own run of a service template).
type Rollout struct {
	Template   string    `json:"templateId"`
	User       string    `json:"userId"`
	State      string    `json:"state"`
	Connection string    `json:"connection,omitempty"`
	Source     string    `json:"source,omitempty"`
	Version    int64     `json:"version"`
	OptedOut   bool      `json:"optedOut"`
	Error      string    `json:"error,omitempty"`
	AskedAt    int64     `json:"-"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

// Bell rings a person once: the request to connect a service.
type Bell func(ctx context.Context, userID, key, title, text, link string) bool

// Deps are what the service is made of.
type Deps struct {
	DB      *store.DB
	Sources *sources.Service
	Bell    Bell
	Log     *slog.Logger
	Now     func() time.Time
}

// Service is the templates of one hub.
type Service struct {
	db   *store.DB
	src  *sources.Service
	bell Bell
	log  *slog.Logger
	now  func() time.Time
	mu   sync.Mutex // one reconcile at a time on this replica
}

// New makes the service.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Service{db: d.DB, src: d.Sources, bell: d.Bell, log: d.Log.With("part", "orgtriggers"), now: d.Now}
}

// ErrInvalid wraps a refusal of what a caller asked.
var ErrInvalid = errors.New("orgtriggers: invalid")

// ErrNotFound is a template that is not there (or is removed).
var ErrNotFound = errors.New("orgtriggers: not found")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

const tplCols = `id, org_id, space_id, scope_kind, scope_id, name, service, kind, spec, rule, executor, service_connection, route, version,
	created_by, created_at, updated_by, updated_at, deleted_at`

type scanner interface{ Scan(...any) error }

func scanTemplate(r scanner) (Template, error) {
	var t Template
	var spec, rule, route string
	var created, updated, deleted int64
	err := r.Scan(&t.ID, &t.Org, &t.space, &t.Scope.Kind, &t.Scope.ID, &t.Name, &t.Service, &t.Kind, &spec, &rule, &t.Executor, &t.ServiceConnection, &route, &t.Version,
		&t.CreatedBy, &created, &t.UpdatedBy, &updated, &deleted)
	if err != nil {
		if store.IsNotFound(err) || errors.Is(err, sql.ErrNoRows) {
			return t, ErrNotFound
		}
		return t, err
	}
	t.Spec = json.RawMessage(spec)
	_ = json.Unmarshal([]byte(rule), &t.Rule)
	_ = json.Unmarshal([]byte(route), &t.Route)
	t.CreatedAt, t.UpdatedAt, t.deleted = time.UnixMilli(created).UTC(), time.UnixMilli(updated).UTC(), deleted != 0
	return t, nil
}

// Template reads one live template.
func (s *Service) Template(ctx context.Context, id string) (Template, error) {
	t, err := scanTemplate(s.db.QueryRow(ctx, `SELECT `+tplCols+` FROM trigger_templates WHERE id = ?`, id))
	if err == nil && t.deleted {
		return t, ErrNotFound
	}
	return t, err
}

// Templates lists an organization's live templates, the oldest first.
func (s *Service) Templates(ctx context.Context, org string) ([]Template, error) {
	return s.templates(ctx, `SELECT `+tplCols+` FROM trigger_templates WHERE org_id = ? AND deleted_at = 0 ORDER BY created_at, id`, org)
}

func (s *Service) templates(ctx context.Context, q string, args ...any) ([]Template, error) {
	rows, err := s.db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Template{}
	for rows.Next() {
		t, err := scanTemplate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// normalize checks a template's fields and fills the defaults; the scope is checked by the caller.
func (t *Template) normalize() error {
	if t.Name == "" || len([]rune(t.Name)) > 120 {
		return invalid("a name of 1 to 120 characters")
	}
	if !serviceRe.MatchString(t.Service) {
		return invalid("service %q: the catalog id of the service or custom-<slug>", t.Service)
	}
	if t.Kind == "" {
		t.Kind = KindRecipe
	}
	if t.Kind != KindRecipe && t.Kind != KindWebhook {
		return invalid("kind %q: recipe or webhook", t.Kind)
	}
	if len(t.Spec) == 0 {
		t.Spec = json.RawMessage(`{}`)
	}
	var obj map[string]json.RawMessage
	if len(t.Spec) > SpecMax || json.Unmarshal(t.Spec, &obj) != nil {
		return invalid("the spec is a JSON object of at most 64 KiB")
	}
	if t.Rule.Mode == "" {
		t.Rule.Mode = "digest"
	}
	if !slices.Contains(ruleModes, t.Rule.Mode) {
		return invalid("rule.mode %q: digest, notify or agent", t.Rule.Mode)
	}
	if t.Executor == "" {
		t.Executor = ExecMember
	}
	if t.Executor != ExecMember && t.Executor != ExecService {
		return invalid("executor %q: member or service", t.Executor)
	}
	if t.Executor == ExecMember {
		t.ServiceConnection, t.Route = "", Route{}
	}
	if t.Route.Fact == "" {
		t.Route.Teams = nil
	}
	return nil
}

// scopeOf checks a template's scope is in the organization and gives the tenant it lies in ("" for the organization).
func scopeOf(ctx context.Context, st store.Store, org string, sc Scope) (string, error) {
	switch sc.Kind {
	case store.ScopeOrg:
		if sc.ID != org {
			return "", invalid("the scope is another organization")
		}
		return "", nil
	case store.ScopeTenant:
		sp, err := st.SpaceByID(ctx, sc.ID)
		if store.IsNotFound(err) || err == nil && sp.OrgID != org {
			return "", invalid("the tenant is not of the organization")
		}
		return sp.ID, err
	case store.ScopeTeam:
		tm, err := st.TeamByID(ctx, sc.ID)
		if store.IsNotFound(err) {
			return "", invalid("the team is not of the organization")
		}
		if err != nil {
			return "", err
		}
		sp, err := st.SpaceByID(ctx, tm.SpaceID)
		if store.IsNotFound(err) || err == nil && sp.OrgID != org {
			return "", invalid("the team is not of the organization")
		}
		return sp.ID, err
	}
	return "", invalid("scope.kind %q: org, tenant or team", sc.Kind)
}

func authzScope(sc Scope) authz.Scope { return authz.Scope{Kind: sc.Kind, ID: sc.ID} }

// members are the people of a scope: the members of its tenants, or of the team.
func members(ctx context.Context, st store.Store, org string, sc Scope) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	switch sc.Kind {
	case store.ScopeTeam:
		ms, err := st.TeamMembers(ctx, sc.ID)
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			add(m.UserID)
		}
	case store.ScopeTenant:
		ms, err := st.Members(ctx, sc.ID)
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			add(m.UserID)
		}
	case store.ScopeOrg:
		sps, err := st.SpacesByOrg(ctx, org)
		if err != nil {
			return nil, err
		}
		for _, sp := range sps {
			ms, err := st.Members(ctx, sp.ID)
			if err != nil {
				return nil, err
			}
			for _, m := range ms {
				add(m.UserID)
			}
		}
	}
	return out, nil
}
