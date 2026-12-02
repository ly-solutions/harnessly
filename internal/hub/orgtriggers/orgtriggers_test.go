package orgtriggers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/api"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hub/orgtriggers"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

type world struct {
	t                 *testing.T
	s                 *hubtest.Stack
	admin, alice, bob *hubtest.Person
	space, org        string
	src               *sources.Service
	ot                *orgtriggers.Service
}

func newWorld(t *testing.T) *world {
	t.Helper()
	s := hubtest.New(t, hubtest.Env("HUB_EVENT_BUS", "on"), hubtest.Env("HUB_ORGS", "on"), hubtest.WithOptions(func(o *api.Options) { o.SourcesManual = true }))
	w := &world{t: t, s: s, admin: s.SignIn("admin@example.com"), alice: s.SignIn("alice@example.com"), bob: s.SignIn("bob@example.com")}
	w.space, _ = w.admin.NewSpace("Acme")
	w.admin.Join(w.space, w.alice)
	w.admin.Join(w.space, w.bob)
	var org struct{ Org struct{ ID string } }
	r := w.admin.Do("POST", "/api/orgs", map[string]any{"name": "Acme", "spaceIds": []string{w.space}})
	if r.Code != http.StatusCreated {
		t.Fatalf("org: %s", r)
	}
	r.JSON(&org)
	w.org = org.Org.ID
	w.src, w.ot = s.Hub.Sources, s.Hub.OrgTriggers
	if w.src == nil || w.ot == nil {
		t.Fatal("the hub has no sources or no org triggers")
	}
	return w
}

// connection makes a person's own connection of a service in the hub.
func (w *world) connection(p *hubtest.Person, service string, managed bool) sources.Connection {
	w.t.Helper()
	c, err := w.src.CreateConnection(context.Background(), sources.Connection{Owner: p.ID, Kind: "mcp", Name: service, Config: map[string]string{"catalogId": service}, Managed: managed})
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}

type detail struct {
	Template orgtriggers.Template      `json:"template"`
	Rollout  []orgtriggers.RolloutView `json:"rollout"`
	Versions []orgtriggers.VersionView `json:"versions"`
}

func (w *world) detail(id string) (detail, map[string]orgtriggers.RolloutView) {
	w.t.Helper()
	r := w.admin.Do("GET", "/api/orgs/"+w.org+"/trigger-templates/"+id, nil)
	if r.Code != http.StatusOK {
		w.t.Fatalf("detail: %s", r)
	}
	var d detail
	r.JSON(&d)
	by := map[string]orgtriggers.RolloutView{}
	for _, x := range d.Rollout {
		by[x.User] = x
	}
	return d, by
}

func (w *world) source(id string) (enabled bool, version, startMode string) {
	w.t.Helper()
	var en int
	if err := w.s.DB.QueryRow(context.Background(), `SELECT enabled, approved_version, start_mode FROM sources WHERE id = ?`, id).Scan(&en, &version, &startMode); err != nil {
		w.t.Fatal(err)
	}
	return en == 1, version, startMode
}

// The «Готово» of HRN-1819, member mode: a template of the organization reaches every member on their own connection;
// a member without one is asked to connect; a member switches it off and the administrator sees it; a new version
// moves the sources; everything is in the journal; removing the template stops the sources.
func TestTemplateRollsOutToMembersWithTheirOwnKeys(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	aliceConn := w.connection(w.alice, "gitlab", true)
	w.connection(w.alice, "jira", true) // another service: not taken

	spec := json.RawMessage(`{"tool":"list_merge_requests","args":{"state":"opened"}}`)
	body := map[string]any{"name": "Ревью MR", "service": "gitlab", "spec": spec, "rule": map[string]string{"mode": "notify"}}
	if r := w.bob.Do("POST", "/api/orgs/"+w.org+"/trigger-templates", body); r.Code != http.StatusForbidden {
		t.Fatalf("a member made a template of the organization: %s", r)
	}
	r := w.admin.Do("POST", "/api/orgs/"+w.org+"/trigger-templates", body)
	if r.Code != http.StatusCreated {
		t.Fatalf("create: %s", r)
	}
	var tpl orgtriggers.Template
	r.JSON(&tpl)
	if tpl.Scope.Kind != store.ScopeOrg || tpl.Executor != orgtriggers.ExecMember || tpl.Version != 1 {
		t.Fatalf("template: %+v", tpl)
	}

	_, by := w.detail(tpl.ID)
	a := by[w.alice.ID]
	if a.State != orgtriggers.StateActive || a.Connection != aliceConn.ID || a.Source == "" {
		t.Fatalf("alice: %+v", a)
	}
	if en, v, mode := w.source(a.Source); !en || v != sources.SpecHash(spec) || mode != "notify" {
		t.Errorf("alice's source: enabled %v, version %s, mode %s", en, v, mode)
	}
	var approvedBy string
	if err := w.s.DB.QueryRow(ctx, `SELECT approved_by FROM source_versions WHERE source_id = ? AND hash = ?`, a.Source, sources.SpecHash(spec)).Scan(&approvedBy); err != nil || approvedBy != w.admin.ID {
		t.Errorf("approved by %q (%v), want the administrator", approvedBy, err)
	}
	if b := by[w.bob.ID]; b.State != orgtriggers.StateNeedsConnection || b.Source != "" {
		t.Errorf("bob: %+v", b)
	}

	// Bob sees the request to connect the service.
	var mine struct{ Triggers []orgtriggers.MineView }
	w.bob.Do("GET", "/api/me/org-triggers", nil).JSON(&mine)
	if len(mine.Triggers) != 1 || mine.Triggers[0].Connect != "gitlab" || mine.Triggers[0].Template.Name != "Ревью MR" {
		t.Fatalf("bob's triggers: %+v", mine.Triggers)
	}

	// Bob connects it on a machine (not in the hub yet): the next pass makes his source, waiting for the move.
	bobConn := w.connection(w.bob, "gitlab", false)
	if err := w.ot.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	_, by = w.detail(tpl.ID)
	if b := by[w.bob.ID]; b.State != orgtriggers.StateMoving || b.Connection != bobConn.ID {
		t.Errorf("bob after connecting: %+v", b)
	}

	// Alice switches it off for herself: her source stops, the administrator sees who.
	if r := w.alice.Do("PUT", "/api/me/org-triggers/"+tpl.ID, map[string]bool{"on": false}); r.Code != http.StatusOK {
		t.Fatalf("switch off: %s", r)
	}
	_, by = w.detail(tpl.ID)
	if a := by[w.alice.ID]; a.State != orgtriggers.StateOff || !a.OptedOut {
		t.Errorf("alice switched off: %+v", a)
	}
	if en, _, _ := w.source(a.Source); en {
		t.Error("alice's source runs after she switched the template off")
	}
	if err := w.ot.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if en, _, _ := w.source(a.Source); en {
		t.Error("the next pass switched alice's source back on")
	}
	if r := w.alice.Do("PUT", "/api/me/org-triggers/"+tpl.ID, map[string]bool{"on": true}); r.Code != http.StatusOK {
		t.Fatalf("switch on: %s", r)
	}
	if en, _, _ := w.source(a.Source); !en {
		t.Error("alice's source does not run after she switched it back on")
	}

	// A new version: the members' sources run it, approved by its author; both versions are kept.
	spec2 := json.RawMessage(`{"tool":"list_merge_requests","args":{"state":"opened","reviewer":"me"}}`)
	if r := w.admin.Do("PUT", "/api/orgs/"+w.org+"/trigger-templates/"+tpl.ID, map[string]any{"spec": spec2}); r.Code != http.StatusOK {
		t.Fatalf("update: %s", r)
	}
	d, by := w.detail(tpl.ID)
	if d.Template.Version != 2 || len(d.Versions) != 2 || d.Template.Rule.Mode != "notify" {
		t.Errorf("after update: version %d, %d versions, rule %+v", d.Template.Version, len(d.Versions), d.Template.Rule)
	}
	if _, v, _ := w.source(by[w.alice.ID].Source); v != sources.SpecHash(spec2) || by[w.alice.ID].Version != 2 {
		t.Errorf("alice's source runs %s at template version %d", v, by[w.alice.ID].Version)
	}

	// Who made it, each version, the members' switches: all in the journal.
	var n int
	if err := w.s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM audit_events WHERE target_kind = 'trigger_template' AND target_id = ?`, tpl.ID).Scan(&n); err != nil || n != 4 {
		t.Errorf("journal: %d entries (%v), want create, member_off, member_on, update", n, err)
	}

	// The list shows the counts by state.
	var list struct{ Templates []orgtriggers.TemplateView }
	w.admin.Do("GET", "/api/orgs/"+w.org+"/trigger-templates", nil).JSON(&list)
	if len(list.Templates) != 1 || list.Templates[0].Counts[orgtriggers.StateActive] != 1 {
		t.Errorf("list: %+v", list.Templates)
	}

	// Removed: every source stops, the rollout goes, the member's list is empty.
	if r := w.admin.Do("DELETE", "/api/orgs/"+w.org+"/trigger-templates/"+tpl.ID, nil); r.Code != http.StatusNoContent {
		t.Fatalf("delete: %s", r)
	}
	if en, _, _ := w.source(by[w.alice.ID].Source); en {
		t.Error("alice's source runs after the template was removed")
	}
	w.alice.Do("GET", "/api/me/org-triggers", nil).JSON(&mine)
	if len(mine.Triggers) != 0 {
		t.Errorf("alice still has %d triggers", len(mine.Triggers))
	}
}

// A team's template reaches only the team; a lead of another team cannot make one for it; a member who leaves the team
// loses it.
func TestTeamTemplateStaysInTheTeam(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	st := w.s.DB.S()
	team := &store.Team{SpaceID: w.space, Slug: "dev", Name: "Dev", CreatedBy: w.admin.ID}
	if err := st.CreateTeam(ctx, team); err != nil {
		t.Fatal(err)
	}
	if err := st.AddTeamMember(ctx, team.ID, w.alice.ID, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	w.connection(w.alice, "gitlab", true)
	w.connection(w.bob, "gitlab", true)
	r := w.admin.Do("POST", "/api/orgs/"+w.org+"/trigger-templates", map[string]any{
		"scope": map[string]string{"kind": "team", "id": team.ID}, "name": "MR команды", "service": "gitlab", "spec": map[string]any{}})
	if r.Code != http.StatusCreated {
		t.Fatalf("create: %s", r)
	}
	var tpl orgtriggers.Template
	r.JSON(&tpl)
	_, by := w.detail(tpl.ID)
	if len(by) != 1 || by[w.alice.ID].State != orgtriggers.StateActive {
		t.Fatalf("team rollout: %+v", by)
	}
	if r := w.bob.Do("PUT", "/api/me/org-triggers/"+tpl.ID, map[string]bool{"on": false}); r.Code != http.StatusNotFound {
		t.Errorf("bob switched a template he does not have: %s", r)
	}
	if _, err := w.s.DB.Exec(ctx, `DELETE FROM team_members WHERE team_id = ? AND user_id = ?`, team.ID, w.alice.ID); err != nil {
		t.Fatal(err)
	}
	src := by[w.alice.ID].Source
	if err := w.ot.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, by = w.detail(tpl.ID); len(by) != 0 {
		t.Errorf("rollout after alice left: %+v", by)
	}
	if en, _, _ := w.source(src); en {
		t.Error("alice's source runs after she left the team")
	}
}

// Service account: one run on the organization's connection, placed on its builders; each event goes to the members,
// routed by a fact to a team, without those who switched it off.
func TestServiceTemplateFansOutByRoute(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	st := w.s.DB.S()
	team := &store.Team{SpaceID: w.space, Slug: "sup", Name: "Support", CreatedBy: w.admin.ID}
	if err := st.CreateTeam(ctx, team); err != nil {
		t.Fatal(err)
	}
	if err := st.AddTeamMember(ctx, team.ID, w.bob.ID, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	r := w.admin.Do("POST", "/api/orgs/"+w.org+"/trigger-templates", map[string]any{
		"name": "Тикеты", "service": "custom-desk", "executor": "service", "spec": map[string]any{"tool": "tickets"},
		"route": map[string]any{"fact": "queue", "teams": map[string]string{"support": team.ID}}})
	if r.Code != http.StatusCreated {
		t.Fatalf("create: %s", r)
	}
	var tpl orgtriggers.Template
	r.JSON(&tpl)
	conn, err := w.src.Connection(ctx, tpl.ServiceConnection)
	if err != nil || conn.Scope != sources.ScopeOrg || conn.Org != w.org || !conn.Managed {
		t.Fatalf("service connection: %+v (%v)", conn, err)
	}
	_, by := w.detail(tpl.ID)
	run := by[""]
	if run.State != orgtriggers.StateActive || run.Source == "" {
		t.Fatalf("the organization's run: %+v", run)
	}
	if by[w.alice.ID].State != orgtriggers.StateActive || by[w.alice.ID].Source != "" {
		t.Errorf("a member of a service template: %+v", by[w.alice.ID])
	}
	if r := w.alice.Do("PUT", "/api/me/org-triggers/"+tpl.ID, map[string]bool{"on": false}); r.Code != http.StatusOK {
		t.Fatalf("switch off: %s", r)
	}

	// A builder of the organization holds it.
	m := w.admin.Machine(w.space, nil)
	if err := st.SetMachineBuilder(ctx, store.MachineBuilder{MachineID: m.MachineID, Role: store.RoleBuilder, UpdatedBy: w.admin.ID, UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	b, err := w.src.Bind(ctx, conn.ID, m.MachineID, "test")
	if err != nil {
		t.Fatal(err)
	}
	evs := []hubproto.SourceEvent{
		{Type: "ticket.created", Ext: "t-1", At: w.s.Clock.Now(), Facts: map[string]string{"queue": "support"}},
		{Type: "ticket.created", Ext: "t-2", At: w.s.Clock.Now(), Facts: map[string]string{"queue": "sales"}},
	}
	state := hubproto.FrameState{Cursor: "2"}
	res, err := w.src.Commit(ctx, m.MachineID, hubproto.Commit{Connection: conn.ID, Epoch: b.Epoch, Source: run.Source, BaseSeq: 0,
		CommitID: hubproto.CommitID(0, evs, state), Events: evs, State: state})
	if err != nil || res.Result != hubproto.CommitOK {
		t.Fatalf("commit: %+v (%v)", res, err)
	}
	got := func(p *hubtest.Person) []string {
		list, err := w.s.Hub.Bus.List(ctx, eventbus.Query{Owner: p.ID, Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		var exts []string
		for _, e := range list {
			if e.Connection == conn.ID {
				exts = append(exts, e.Ext)
			}
		}
		return exts
	}
	if g := got(w.bob); len(g) != 2 {
		t.Errorf("bob (support, routed and in the scope) got %v, want both", g)
	}
	if g := got(w.admin); len(g) != 1 || g[0] != "t-2" {
		t.Errorf("admin got %v, want only the unrouted t-2", g)
	}
	if g := got(w.alice); len(g) != 0 {
		t.Errorf("alice switched it off and got %v", g)
	}
}

// A template refuses what makes no sense: a scope of another organization, an unknown mode, a spec that is not an
// object.
func TestTemplateRefusals(t *testing.T) {
	w := newWorld(t)
	other, _ := w.admin.NewSpace("Elsewhere")
	for name, body := range map[string]map[string]any{
		"foreign tenant": {"scope": map[string]string{"kind": "tenant", "id": other}, "name": "x", "service": "gitlab"},
		"mode":           {"name": "x", "service": "gitlab", "rule": map[string]string{"mode": "loud"}},
		"spec":           {"name": "x", "service": "gitlab", "spec": []int{1}},
		"service":        {"name": "x", "service": "Git Lab"},
		"executor":       {"name": "x", "service": "gitlab", "executor": "robot"},
	} {
		if r := w.admin.Do("POST", "/api/orgs/"+w.org+"/trigger-templates", body); r.Code != http.StatusBadRequest {
			t.Errorf("%s: %s", name, r)
		}
	}
}
