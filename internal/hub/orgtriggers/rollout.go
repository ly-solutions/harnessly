package orgtriggers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// Save keeps a new template, or a new version of one (t.ID set), for the person by, and rolls it out. The caller has
// checked by manages the scope.
func (s *Service) Save(ctx context.Context, t Template, by string) (Template, error) {
	if err := t.normalize(); err != nil {
		return t, err
	}
	st := s.db.S()
	space, err := scopeOf(ctx, st, t.Org, t.Scope)
	if err != nil {
		return t, err
	}
	t.space = space
	for v, team := range t.Route.Teams {
		if _, err := scopeOf(ctx, st, t.Org, Scope{Kind: store.ScopeTeam, ID: team}); err != nil {
			return t, invalid("route %q: %v", v, err)
		}
	}
	if t.Executor == ExecService {
		if err := s.serviceConnection(ctx, &t); err != nil {
			return t, err
		}
	}
	now := s.now()
	ms := store.Ms(now)
	rule, _ := json.Marshal(t.Rule)
	route, _ := json.Marshal(t.Route)
	if t.ID == "" {
		t.ID = "tt_" + store.RandomBase32(12)
		t.Version, t.CreatedBy, t.CreatedAt = 1, by, now.UTC().Truncate(time.Millisecond)
		t.UpdatedBy, t.UpdatedAt = by, t.CreatedAt
		err = s.db.Tx(ctx, func(st store.Store) error {
			q := st.Q()
			if _, err := q.Exec(ctx, `INSERT INTO trigger_templates (`+tplCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, 0)`,
				t.ID, t.Org, t.space, t.Scope.Kind, t.Scope.ID, t.Name, t.Service, t.Kind, string(t.Spec), string(rule), t.Executor, t.ServiceConnection, string(route),
				by, ms, by, ms); err != nil {
				return err
			}
			return s.keepVersion(ctx, q, t, string(rule), by, ms)
		})
	} else {
		old, err := s.Template(ctx, t.ID)
		if err != nil {
			return t, err
		}
		if old.Org != t.Org {
			return t, ErrNotFound
		}
		t.Version, t.CreatedBy, t.CreatedAt = old.Version+1, old.CreatedBy, old.CreatedAt
		t.UpdatedBy, t.UpdatedAt = by, now.UTC().Truncate(time.Millisecond)
		err = s.db.Tx(ctx, func(st store.Store) error {
			q := st.Q()
			res, err := q.Exec(ctx, `UPDATE trigger_templates SET space_id = ?, scope_kind = ?, scope_id = ?, name = ?, service = ?, kind = ?, spec = ?, rule = ?,
				executor = ?, service_connection = ?, route = ?, version = ?, updated_by = ?, updated_at = ? WHERE id = ? AND version = ? AND deleted_at = 0`,
				t.space, t.Scope.Kind, t.Scope.ID, t.Name, t.Service, t.Kind, string(t.Spec), string(rule), t.Executor, t.ServiceConnection, string(route),
				t.Version, by, ms, t.ID, old.Version)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return invalid("the template was changed meanwhile: read it again")
			}
			return s.keepVersion(ctx, q, t, string(rule), by, ms)
		})
		if err == nil && old.Executor == ExecService && (t.Executor != ExecService || t.ServiceConnection != old.ServiceConnection) {
			s.stopService(ctx, old)
		}
	}
	if err != nil {
		return t, err
	}
	if err := s.Reconcile(ctx, t.ID); err != nil {
		s.log.Warn("template not rolled out at once; the next pass does it", "template", t.ID, "error", err)
	}
	return t, nil
}

func (s *Service) keepVersion(ctx context.Context, q store.Q, t Template, rule, by string, ms int64) error {
	_, err := q.Exec(ctx, `INSERT INTO trigger_template_versions (template_id, version, spec, rule, executor, saved_by, saved_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.Version, string(t.Spec), rule, t.Executor, by, ms)
	return err
}

// serviceConnection checks the organization's connection a service template names, or makes one of the service when
// it names none. The connection holds no secret: its key lies in the organization's safe.
func (s *Service) serviceConnection(ctx context.Context, t *Template) error {
	if s.src == nil {
		return invalid("this hub runs no managed connections (no event bus)")
	}
	if t.ServiceConnection != "" {
		c, err := s.src.Connection(ctx, t.ServiceConnection)
		if errors.Is(err, sources.ErrNotFound) || err == nil && (c.Scope != sources.ScopeOrg || c.Org != t.Org) {
			return invalid("serviceConnection is not a connection of the organization")
		}
		return err
	}
	kind := "mcp"
	if t.Kind == KindWebhook {
		kind = "api"
	}
	c, err := s.src.CreateConnection(ctx, sources.Connection{
		Scope: sources.ScopeOrg, Owner: "org:" + t.Org, Org: t.Org, Kind: kind, Name: t.Name,
		Config: map[string]string{"catalogId": t.Service},
	})
	if err != nil {
		return err
	}
	t.ServiceConnection = c.ID
	return nil
}

// Remove takes a template away: its sources stop at every member, the organization's run stops. The rows of the
// rollout go; the versions and the journal stay.
func (s *Service) Remove(ctx context.Context, id, by string) error {
	t, err := s.Template(ctx, id)
	if err != nil {
		return err
	}
	ms := store.Ms(s.now())
	if _, err := s.db.Exec(ctx, `UPDATE trigger_templates SET deleted_at = ?, updated_by = ?, updated_at = ? WHERE id = ? AND deleted_at = 0`, ms, by, ms, id); err != nil {
		return err
	}
	rs, err := s.Rollouts(ctx, id)
	if err != nil {
		return err
	}
	for _, r := range rs {
		s.disable(ctx, r.Source)
	}
	if t.Executor == ExecService {
		s.stopService(ctx, t)
	}
	_, err = s.db.Exec(ctx, `DELETE FROM trigger_rollouts WHERE template_id = ?`, id)
	return err
}

func (s *Service) stopService(ctx context.Context, t Template) {
	if s.src == nil || t.ServiceConnection == "" {
		return
	}
	if err := s.src.SetManaged(ctx, t.ServiceConnection, false); err != nil && !errors.Is(err, sources.ErrNotFound) {
		s.log.Warn("service connection not stopped", "template", t.ID, "error", err)
	}
}

func (s *Service) disable(ctx context.Context, source string) {
	if s.src == nil || source == "" {
		return
	}
	if err := s.src.SetSourceEnabled(ctx, source, false); err != nil && !errors.Is(err, sources.ErrNotFound) {
		s.log.Warn("source not switched off", "source", source, "error", err)
	}
}

const rollCols = `template_id, user_id, state, connection_id, source_id, version, opted_out, error, asked_at, updated_at`

func scanRollout(r scanner) (Rollout, error) {
	var x Rollout
	var opted int
	var updated int64
	err := r.Scan(&x.Template, &x.User, &x.State, &x.Connection, &x.Source, &x.Version, &opted, &x.Error, &x.AskedAt, &updated)
	x.OptedOut, x.UpdatedAt = opted == 1, time.UnixMilli(updated).UTC()
	return x, err
}

// Rollouts lists where a template is rolled out.
func (s *Service) Rollouts(ctx context.Context, template string) ([]Rollout, error) {
	return s.rollouts(ctx, `SELECT `+rollCols+` FROM trigger_rollouts WHERE template_id = ? ORDER BY user_id`, template)
}

// Mine lists the rollouts of a person: the templates the person's scopes gave them.
func (s *Service) Mine(ctx context.Context, user string) ([]Rollout, error) {
	return s.rollouts(ctx, `SELECT `+rollCols+` FROM trigger_rollouts WHERE user_id = ? ORDER BY template_id`, user)
}

func (s *Service) rollouts(ctx context.Context, q string, args ...any) ([]Rollout, error) {
	rows, err := s.db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rollout{}
	for rows.Next() {
		x, err := scanRollout(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Service) putRollout(ctx context.Context, x Rollout) error {
	_, err := s.db.Exec(ctx, `INSERT INTO trigger_rollouts (`+rollCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (template_id, user_id) DO UPDATE SET state = excluded.state, connection_id = excluded.connection_id, source_id = excluded.source_id,
		version = excluded.version, opted_out = excluded.opted_out, error = excluded.error, asked_at = excluded.asked_at, updated_at = excluded.updated_at`,
		x.Template, x.User, x.State, x.Connection, x.Source, x.Version, boolInt(x.OptedOut), x.Error, x.AskedAt, store.Ms(s.now()))
	return err
}

// SetOptedOut switches a template off (or back on) for a member: the person's own decision. The member must be one the
// template is rolled out to.
func (s *Service) SetOptedOut(ctx context.Context, template, user string, off bool) (Rollout, error) {
	x, err := scanRollout(s.db.QueryRow(ctx, `SELECT `+rollCols+` FROM trigger_rollouts WHERE template_id = ? AND user_id = ?`, template, user))
	if err != nil {
		if store.IsNotFound(err) || isNoRows(err) {
			return x, ErrNotFound
		}
		return x, err
	}
	if _, err := s.db.Exec(ctx, `UPDATE trigger_rollouts SET opted_out = ?, updated_at = ? WHERE template_id = ? AND user_id = ?`,
		boolInt(off), store.Ms(s.now()), template, user); err != nil {
		return x, err
	}
	if err := s.Reconcile(ctx, template); err != nil {
		return x, err
	}
	return scanRollout(s.db.QueryRow(ctx, `SELECT `+rollCols+` FROM trigger_rollouts WHERE template_id = ? AND user_id = ?`, template, user))
}

// Reconcile brings a template's rollout to what it should be now: a row for every member of its scope, a source on each
// member's connection of the service (or the organization's one), off where the member switched it off.
func (s *Service) Reconcile(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.Template(ctx, id)
	if err != nil {
		return err
	}
	people, err := members(ctx, s.db.S(), t.Org, t.Scope)
	if err != nil {
		return err
	}
	have, err := s.Rollouts(ctx, id)
	if err != nil {
		return err
	}
	byUser := map[string]Rollout{}
	for _, r := range have {
		byUser[r.User] = r
	}
	in := map[string]bool{}
	for _, u := range people {
		in[u] = true
		r, ok := byUser[u]
		if !ok {
			r = Rollout{Template: id, User: u}
		}
		next := r
		if t.Executor == ExecService {
			// The organization's run serves the member; the member's row keeps only their switch.
			s.disable(ctx, r.Source)
			next.Connection, next.Source, next.Version, next.Error = "", "", t.Version, ""
			next.State = StateActive
			if r.OptedOut {
				next.State = StateOff
			}
		} else {
			next = s.member(ctx, t, r)
		}
		if ok && next == r {
			continue
		}
		if err := s.putRollout(ctx, next); err != nil {
			return err
		}
	}
	for _, r := range have {
		if r.User == "" {
			continue
		}
		if !in[r.User] {
			// Left the scope: the source stops and the row goes.
			s.disable(ctx, r.Source)
			if _, err := s.db.Exec(ctx, `DELETE FROM trigger_rollouts WHERE template_id = ? AND user_id = ?`, id, r.User); err != nil {
				return err
			}
		}
	}
	org, hadOrg := byUser[""]
	if t.Executor == ExecService {
		next := s.service(ctx, t, org)
		if !hadOrg || next != org {
			return s.putRollout(ctx, next)
		}
	} else if hadOrg {
		s.disable(ctx, org.Source)
		_, err := s.db.Exec(ctx, `DELETE FROM trigger_rollouts WHERE template_id = ? AND user_id = ''`, id)
		return err
	}
	return nil
}

// member is a member's rollout of a template run with the member's own keys.
func (s *Service) member(ctx context.Context, t Template, r Rollout) Rollout {
	next := r
	next.Error = ""
	if r.OptedOut {
		s.disable(ctx, r.Source)
		next.State = StateOff
		return next
	}
	if s.src == nil {
		next.State, next.Error = StateError, "this hub runs no managed connections (no event bus)"
		return next
	}
	conns, err := s.src.OwnConnections(ctx, r.User)
	if err != nil {
		next.State, next.Error = StateError, "connections not read: "+err.Error()
		return next
	}
	var conn *sources.Connection
	for i := range conns {
		if sources.ServiceOf(conns[i]) == t.Service {
			conn = &conns[i]
			break
		}
	}
	if conn == nil {
		s.disable(ctx, r.Source)
		next.State, next.Connection, next.Source, next.Version = StateNeedsConnection, "", "", 0
		if r.AskedAt == 0 {
			next.AskedAt = store.Ms(s.now())
			s.ask(ctx, t, r.User)
		}
		return next
	}
	if r.Source == "" || r.Connection != conn.ID {
		s.disable(ctx, r.Source)
		src, err := s.src.AddSource(ctx, conn.ID, t.Rule.Mode)
		if err != nil {
			next.State, next.Error = StateError, "source not made: "+err.Error()
			return next
		}
		next.Source, next.Connection, next.Version = src.ID, conn.ID, 0
	}
	if next.Version != t.Version {
		if err := s.approve(ctx, t, next.Source); err != nil {
			next.State, next.Error = StateError, err.Error()
			return next
		}
		next.Version = t.Version
	}
	if err := s.src.SetSourceEnabled(ctx, next.Source, true); err != nil {
		next.State, next.Error = StateError, "source not switched on: "+err.Error()
		return next
	}
	next.State, next.AskedAt = StateActive, 0
	if !conn.Managed {
		next.State = StateMoving
	}
	return next
}

// service is the organization's own run of a service template.
func (s *Service) service(ctx context.Context, t Template, r Rollout) Rollout {
	next := r
	next.Template, next.User, next.Error, next.OptedOut = t.ID, "", "", false
	if s.src == nil {
		next.State, next.Error = StateError, "this hub runs no managed connections (no event bus)"
		return next
	}
	if r.Source == "" || r.Connection != t.ServiceConnection {
		s.disable(ctx, r.Source)
		src, err := s.src.AddSource(ctx, t.ServiceConnection, t.Rule.Mode)
		if err != nil {
			next.State, next.Error = StateError, "source not made: "+err.Error()
			return next
		}
		next.Source, next.Connection, next.Version = src.ID, t.ServiceConnection, 0
	}
	if next.Version != t.Version {
		if err := s.approve(ctx, t, next.Source); err != nil {
			next.State, next.Error = StateError, err.Error()
			return next
		}
		next.Version = t.Version
	}
	if err := s.src.SetSourceEnabled(ctx, next.Source, true); err != nil {
		next.State, next.Error = StateError, "source not switched on: "+err.Error()
		return next
	}
	if c, err := s.src.Connection(ctx, t.ServiceConnection); err == nil && !c.Managed {
		if err := s.src.SetManaged(ctx, t.ServiceConnection, true); err != nil {
			next.State, next.Error = StateError, "service connection not started: "+err.Error()
			return next
		}
	}
	next.State = StateActive
	return next
}

// approve proposes the template's spec as a version of the source and approves it: the administrator who saved the
// version is who confirmed it.
func (s *Service) approve(ctx context.Context, t Template, source string) error {
	hash, err := s.src.ProposeVersion(ctx, source, t.Spec, nil)
	if err != nil {
		return fmt.Errorf("version not kept: %w", err)
	}
	by := t.UpdatedBy
	if by == "" {
		by = t.CreatedBy
	}
	if err := s.src.ApproveVersion(ctx, source, hash, by); err != nil {
		return fmt.Errorf("version not approved: %w", err)
	}
	return nil
}

// ask rings a member once: the organization gave them a trigger of a service they have not connected.
func (s *Service) ask(ctx context.Context, t Template, user string) {
	if s.bell == nil {
		return
	}
	s.bell(ctx, user, "org-trigger:"+t.ID, "Подключите "+t.Service,
		fmt.Sprintf("Организация включила вам триггер «%s». Он работает с вашим доступом: подключите %s в «Подключениях».", t.Name, t.Service),
		"/settings/connections")
}

// Recipients is the router of the organizations' connections (sources.Router): the members of the template's scope, or
// of the team its route names for the event's fact, without those who switched it off.
func (s *Service) Recipients(ctx context.Context, source string, facts map[string]string) ([]string, error) {
	var id string
	err := s.db.QueryRow(ctx, `SELECT template_id FROM trigger_rollouts WHERE source_id = ? AND user_id = ''`, source).Scan(&id)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t, err := s.Template(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sc := t.Scope
	if t.Route.Fact != "" {
		if team, ok := t.Route.Teams[facts[t.Route.Fact]]; ok {
			sc = Scope{Kind: store.ScopeTeam, ID: team}
		}
	}
	people, err := members(ctx, s.db.S(), t.Org, sc)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `SELECT user_id FROM trigger_rollouts WHERE template_id = ? AND opted_out = 1`, id)
	if err != nil {
		return nil, err
	}
	off := map[string]bool{}
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			rows.Close()
			return nil, err
		}
		off[u] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err // part of the list would bring the template back to a person who left it
	}
	out := make([]string, 0, len(people))
	for _, u := range people {
		if !off[u] {
			out = append(out, u)
		}
	}
	return out, nil
}

// Tick reconciles every live template once: it catches new members, new connections and members who left.
func (s *Service) Tick(ctx context.Context) error {
	ids, err := s.liveIDs(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.Reconcile(ctx, id); err != nil && !errors.Is(err, ErrNotFound) {
			s.log.Warn("template not reconciled", "template", id, "error", err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return nil
}

func (s *Service) liveIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT id FROM trigger_templates WHERE deleted_at = 0 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// tickEvery is how often the leader reconciles the templates.
const tickEvery = time.Minute

// Run reconciles the templates until ctx ends; run by the leader of the replicas (leader.Lead).
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for {
		if err := s.Tick(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("templates not reconciled", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
