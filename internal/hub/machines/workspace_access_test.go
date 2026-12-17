package machines_test

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/api"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

const workspaceAccessPath = "/api/me/workspace-access"
const adminNotificationsPath = "/api/me/admin-notifications"

type feedItem struct {
	ID, Type, Requester, Rule, MachineID, MachineName, TenantID, OrgID string
	Read, CanTrust, CanOpenMachine, Reminder                           bool
}

type feedResult struct {
	Enabled bool
	Items   []feedItem
	Unread  int
}

func readFeed(p *hubtest.Person) feedResult {
	p.S.T.Helper()
	r := p.Do("GET", adminNotificationsPath, nil)
	if r.Code != 200 || r.Header.Get("Cache-Control") != "no-store" {
		p.S.T.Fatal(r)
	}
	var f feedResult
	r.JSON(&f)
	return f
}

func markNotice(p *hubtest.Person, id string, read bool) hubtest.Resp {
	return p.Do("POST", adminNotificationsPath+"/read", map[string]any{"ids": []string{id}, "read": read})
}

func requireNotice(p *hubtest.Person, kind string) feedItem {
	p.S.T.Helper()
	f := readFeed(p)
	var items []feedItem
	for _, item := range f.Items {
		if item.Type == kind {
			items = append(items, item)
		}
	}
	if len(items) != 1 || !f.Enabled {
		p.S.T.Fatalf("%s wanted one %s in %+v", p.Email, kind, f)
	}
	return items[0]
}

func newAccessStack(t *testing.T, more ...hubtest.Option) *hubtest.Stack {
	t.Helper()
	return hubtest.New(t, append([]hubtest.Option{
		hubtest.Env("HUB_ORGS", "on"), hubtest.Env("HUB_ACCESS_ENFORCE", "on"),
		hubtest.Env("HUB_FEATURES_FORCE", "runtime.fleet,env,catalog,machine.resources"),
		hubtest.Env("HUB_UI_EXTENSIONS", `{"schemaVersion":1,"messages":{"workspace.empty":{"title":"Contact support"}}}`),
		hubtest.WithOptions(func(o *api.Options) {
			o.Workspace = fstest.MapFS{"index.html": {Data: []byte(`<meta name="hl-config" content="{}" />`)}}
		}),
	}, more...)...)
}

func TestWorkspaceAccessAndTrustRecipients(t *testing.T) {
	s := newAccessStack(t, hubtest.Env("HUB_MACHINE_TRUST", "on"))
	ctx := context.Background()
	st := s.DB.S()
	installation, owner, employee := s.SignIn("root@example.com"), s.SignIn("first@example.com"), s.SignIn("member@example.com")
	other, delegated, admin := s.SignIn("other@example.com"), s.SignIn("delegated@example.com"), s.SignIn("org@example.com")
	sp, _ := owner.NewSpace("North")
	owner.Join(sp, employee)
	owner.Join(sp, delegated)
	org := store.Org{Name: "North", Slug: "north"}
	if err := st.CreateOrg(ctx, &org); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSpaceOrg(ctx, sp, org.ID); err != nil {
		t.Fatal(err)
	}
	for _, grant := range []store.RoleGrant{
		{ScopeKind: store.ScopeTenant, ScopeID: sp, Role: store.RoleAdmin, UserID: delegated.ID},
		{ScopeKind: store.ScopeOrg, ScopeID: org.ID, Role: store.RoleAdmin, UserID: admin.ID},
	} {
		if _, err := st.Grant(ctx, grant); err != nil {
			t.Fatal(err)
		}
	}
	anonymous := s.Browser()
	for _, path := range []string{workspaceAccessPath, adminNotificationsPath} {
		if r := anonymous.Do("GET", path, nil); r.Code != 401 {
			t.Fatal(r)
		}
	}
	if r := employee.Do("GET", "/agents/", nil, "Accept", "text/html"); r.Code != 200 {
		t.Fatalf("no-machine page: %s", r)
	}
	if r := employee.Do("GET", workspaceAccessPath, nil); r.Code != 200 || !strings.Contains(string(r.Body), `"state":"no_machine"`) || !strings.Contains(string(r.Body), "Contact support") {
		t.Fatal(r)
	}
	id := employee.Machine(sp, nil).MachineID
	req := map[string]string{"machineId": id}
	path := "/api/machines/" + id
	if r := employee.Do("GET", "/agents/api/v2/machines", nil); r.Code != 200 || strings.TrimSpace(string(r.Body)) != "[]" {
		t.Fatal(r)
	}
	if r := employee.Do("GET", workspaceAccessPath, nil); r.Code != 200 || !strings.Contains(string(r.Body), `"state":"needs_trust"`) || !strings.Contains(string(r.Body), id) || strings.Contains(string(r.Body), "requestedAt") {
		t.Fatal(r)
	}
	if r := owner.Do("GET", workspaceAccessPath, nil); r.Code != 200 || strings.Contains(string(r.Body), id) {
		t.Fatal(r)
	}
	for _, p := range []*hubtest.Person{owner, other, installation} {
		if r := p.Do("POST", workspaceAccessPath, req); r.Code != 404 {
			t.Fatalf("request for someone else: %s", r)
		}
	}
	if r := employee.Do("POST", workspaceAccessPath, req, "Origin", "https://foreign.example"); r.Code != 403 {
		t.Fatal(r)
	}
	if n := requireNotice(owner, "machine_untrusted"); !n.CanTrust || n.MachineID != id {
		t.Fatal(n)
	}
	// The very first request and a simultaneous click on another device
	// compete for one row, with the cooldown enforced by the database.
	results := make(chan hubtest.Resp, 2)
	for range 2 {
		go func() { results <- employee.Do("POST", workspaceAccessPath, req, "Origin", s.URL) }()
	}
	ok, limited := <-results, <-results
	if ok.Code == 429 {
		ok, limited = limited, ok
	}
	if ok.Code != 200 || !strings.Contains(string(ok.Body), "retryAt") || !strings.Contains(string(ok.Body), "requestedAt") || !strings.Contains(string(ok.Body), "Contact support") || limited.Code != 429 || limited.Header.Get("Retry-After") != "900" {
		t.Fatalf("concurrent requests: %s / %s", ok, limited)
	}
	for _, p := range []*hubtest.Person{owner, delegated, admin} {
		n := requireNotice(p, "machine_trust")
		if !n.CanTrust || !n.CanOpenMachine || n.Read || n.Reminder || n.Requester != employee.Email || n.MachineID != id || n.OrgID != org.ID || n.TenantID != sp {
			t.Fatal(n)
		}
		if r := p.Do("GET", path, nil); r.Code != 200 || !strings.Contains(string(r.Body), `"canTrust":true`) {
			t.Fatal(r)
		}
		if r := p.Do("GET", "/api/orgs/"+org.Slug+"/machines?scope=tenant:"+sp, nil); r.Code != 200 || !strings.Contains(string(r.Body), id) {
			t.Fatalf("machine list of %s: %s", p.Email, r)
		}
	}
	item := requireNotice(owner, "machine_trust")
	for _, p := range []*hubtest.Person{employee, other, installation} {
		if r := p.Do("GET", adminNotificationsPath, nil); r.Code != 200 || strings.Contains(string(r.Body), id) || strings.Contains(string(r.Body), employee.Email) {
			t.Fatal(r)
		}
		if r := markNotice(p, item.ID, true); r.Code != 404 {
			t.Fatal(r)
		}
		if r := p.Do("POST", path+"/trust", map[string]string{}); r.Code != 403 {
			t.Fatal(r)
		}
	}
	if r := employee.Do("GET", path, nil); !strings.Contains(string(r.Body), `"canTrust":false`) {
		t.Fatal(r)
	}
	for _, read := range []bool{true, false, true} {
		if r := markNotice(owner, item.ID, read); r.Code != 200 {
			t.Fatal(r)
		}
		if n := requireNotice(owner, "machine_trust"); n.Read != read {
			t.Fatal(n)
		}
	}
	if n := requireNotice(admin, "machine_trust"); n.Read {
		t.Fatal(n)
	}
	if r := employee.Do("GET", path+"/open", nil); r.Code != 403 || r.Err() != "machine_untrusted" {
		t.Fatal(r)
	}
	if _, err := st.Revoke(ctx, delegated.ID, store.ScopeTenant, sp, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if r := markNotice(delegated, item.ID, true); r.Code != 404 {
		t.Fatal(r)
	}
	if r := delegated.Do("POST", path+"/trust", map[string]string{}); r.Code != 403 {
		t.Fatal(r)
	}
	s.Clock.Advance(15 * time.Minute)
	if r := employee.Do("POST", workspaceAccessPath, req); r.Code != 200 {
		t.Fatal(r)
	}
	if n := requireNotice(owner, "machine_trust"); !n.Reminder || n.Read || n.ID == item.ID {
		t.Fatal(n)
	}
	if r := markNotice(owner, item.ID, true); r.Code != 404 {
		t.Fatalf("stale revision: %s", r)
	}
	if r := admin.Do("POST", path+"/trust", map[string]string{}); r.Code != 200 {
		t.Fatal(r)
	}
	if r := employee.Do("GET", workspaceAccessPath, nil); r.Code != 200 || !strings.Contains(string(r.Body), `"state":"ready"`) || strings.Contains(string(r.Body), id) {
		t.Fatal(r)
	}
	if r := employee.Do("GET", "/agents/api/v2/machines", nil); r.Code != 200 || !strings.Contains(string(r.Body), id) {
		t.Fatal(r)
	}
	if r := employee.Do("POST", workspaceAccessPath, req); r.Code != 409 {
		t.Fatal(r)
	}
	for _, n := range readFeed(owner).Items {
		if n.Type == "machine_trust" {
			t.Fatal(n)
		}
	}
	if r := owner.Do("DELETE", path+"/trust", map[string]string{}); r.Code != 200 {
		t.Fatal(r)
	}
	if _, err := st.WorkspaceRequest(ctx, id); !store.IsNotFound(err) {
		t.Fatal("resolved request was retained")
	}
	requireNotice(owner, "machine_untrusted")
	if len(s.Mail.Notices()) != 0 {
		t.Fatal("administrative requests must stay in the hub")
	}
}

func TestWorkspaceAccessBlockedAndSubdomain(t *testing.T) {
	for _, domain := range []string{"", "machines.example.com"} {
		t.Run("domain="+domain, func(t *testing.T) {
			mode := "off"
			if domain != "" {
				mode = "on"
			}
			s := newAccessStack(t, hubtest.Env("HUB_MACHINE_TRUST", mode), hubtest.Env("HUB_RUNTIME_DOMAIN", domain))
			root, owner, person := s.SignIn("root@example.com"), s.SignIn("owner@example.com"), s.SignIn("employee@example.com")
			sp, _ := owner.NewSpace("North")
			owner.Join(sp, person)
			id := person.Machine(sp, nil).MachineID
			req := map[string]string{"machineId": id}
			if r := person.Do("POST", workspaceAccessPath, req); r.Code != 200 || !strings.Contains(string(r.Body), `"state":"blocked"`) {
				t.Fatal(r)
			}
			if r := person.Do("GET", "/agents/api/v2/machines", nil); r.Code != 200 || strings.Contains(string(r.Body), id) {
				t.Fatal(r)
			}
			if r := owner.Do("POST", "/api/machines/"+id+"/trust", map[string]string{}); r.Code != 409 {
				t.Fatal(r)
			}
			for _, p := range []*hubtest.Person{owner, person} {
				if r := p.Do("GET", adminNotificationsPath, nil); strings.Contains(string(r.Body), "machine_connection") {
					t.Fatal(r)
				}
			}
			n := requireNotice(root, "machine_connection")
			if n.CanTrust || n.CanOpenMachine || n.Requester != person.Email || n.MachineID != "" || n.MachineName != "" || n.TenantID != "" {
				t.Fatal(n)
			}
			if r := markNotice(owner, n.ID, true); r.Code != 404 {
				t.Fatal(r)
			}
			if r := markNotice(root, n.ID, true); r.Code != 200 {
				t.Fatal(r)
			}
			if r := person.Do("GET", workspaceAccessPath, nil); !strings.Contains(string(r.Body), `"state":"blocked"`) {
				t.Fatal(r)
			}
			if err := s.DB.S().SetMachineOwner(context.Background(), id, owner.ID); err != nil {
				t.Fatal(err)
			}
			if len(readFeed(root).Items) > 0 {
				t.Fatal("connection request survived handoff")
			}
			if r := person.Do("POST", workspaceAccessPath, req); r.Code != 404 {
				t.Fatal(r)
			}
		})
	}
}

func TestAdministrativeFeedScopesAndPrivateData(t *testing.T) {
	s := newAccessStack(t, hubtest.Env("HUB_MACHINE_TRUST", "on"))
	ctx := context.Background()
	st, now := s.DB.S(), s.Clock.Now()
	admin, owner, person, lead := s.SignIn("first@example.com"), s.SignIn("owner@example.com"), s.SignIn("member@example.com"), s.SignIn("lead@example.com")
	sp, _ := owner.NewSpace("North")
	owner.Join(sp, person)
	owner.Join(sp, lead)
	other, _ := admin.NewSpace("Other")
	org := store.Org{Name: "North", Slug: "north"}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.CreateOrg(ctx, &org))
	must(st.SetSpaceOrg(ctx, sp, org.ID))
	must(st.SetSpaceOrg(ctx, other, org.ID))
	team := store.Team{Name: "Front", Slug: "front", SpaceID: sp}
	must(st.CreateTeam(ctx, &team))
	_, err := st.Grant(ctx, store.RoleGrant{UserID: admin.ID, ScopeKind: store.ScopeOrg, ScopeID: org.ID, Role: store.RoleAdmin})
	must(err)
	_, err = st.Grant(ctx, store.RoleGrant{UserID: lead.ID, ScopeKind: store.ScopeTeam, ScopeID: team.ID, Role: store.RoleLead})
	must(err)
	seen := now.Add(-time.Hour)
	m := store.Machine{Name: "Worker", SpaceID: sp, CreatedBy: person.ID, LastSeenAt: &seen, KeyPub: "key-work", TeamID: team.ID,
		Info: `{"preflight":{"disk":{"total":1000,"free":1},"checks":[{"level":"fail","message":"private-report"}]}}`}
	must(st.CreateMachine(ctx, &m))
	otherMachine := store.Machine{Name: "other-private-machine", SpaceID: other, CreatedBy: person.ID, KeyPub: "key-other"}
	must(st.CreateMachine(ctx, &otherMachine))
	must(st.CreateOp(ctx, &store.MachineOp{MachineID: m.ID, Kind: store.OpResize, Status: store.OpFailed, Error: "private-failure", CreatedAt: now}))
	_, err = st.FileEnvProposal(ctx, store.EnvProposal{OrgID: org.ID, MachineID: m.ID, Name: "Gateway", CreatedAt: now, ExpiresAt: now.Add(time.Hour), ConvTitle: "private-thread", Source: "private-source"}, now)
	must(err)
	must(st.AddAudit(ctx, &store.AuditEvent{OrgID: org.ID, SpaceID: sp, ScopeKind: store.ScopeTenant, ScopeID: sp, Action: "machine.access", TargetKind: "machine", TargetID: m.ID, ActorID: person.ID, After: "private-access", At: now}))
	future := now.Add(time.Hour)
	for _, g := range []store.Signal{
		{Rule: "limit_request", SubjectKind: "user", SubjectID: person.ID, ScopeKind: store.ScopeTeam, ScopeID: team.ID, Title: "Please increase"},
		{Rule: "chat_waiting", SubjectKind: "chat", SubjectID: "private-chat", ScopeKind: store.ScopeTenant, ScopeID: sp, Title: "private-chat"},
		{Rule: "over_80", SubjectKind: "user", SubjectID: person.ID, ScopeKind: store.ScopeTenant, ScopeID: sp, Title: "private-limit", AddresseeID: person.ID},
		{Rule: "invite_pending", SubjectKind: "invite", SubjectID: "invite", ScopeKind: store.ScopeTenant, ScopeID: sp, Title: "private-snoozed", SnoozedUntil: &future},
		{Rule: "machine_idle", SubjectKind: "machine", SubjectID: otherMachine.ID, ScopeKind: store.ScopeTenant, ScopeID: sp, Detail: "private-moved"},
		{Rule: "machine_offline", SubjectKind: "machine", SubjectID: m.ID, ScopeKind: store.ScopeTenant, ScopeID: sp},
		{Rule: "future_private", SubjectKind: "org", SubjectID: org.ID, ScopeKind: store.ScopeOrg, ScopeID: org.ID, Title: "private-future"},
	} {
		g.OrgKey, g.DedupeKey, g.CreatedAt, g.FirstAt, g.LastAt = org.ID, g.SubjectID, now, now, now
		_, err := st.AddSignal(ctx, g)
		must(err)
	}
	for _, p := range []*hubtest.Person{admin, owner, lead, person} {
		r := p.Do("GET", adminNotificationsPath, nil)
		if r.Code != 200 || strings.Contains(string(r.Body), "private-") && p != admin || strings.Contains(string(r.Body), "private-chat") || strings.Contains(string(r.Body), "private-thread") || strings.Contains(string(r.Body), "private-source") {
			t.Fatalf("%s: %s", p.Email, r)
		}
	}
	if f := readFeed(person); f.Enabled || len(f.Items) > 0 || f.Unread != 0 {
		t.Fatal(f)
	}
	for _, kind := range []string{"machine_health", "machine_preflight", "machine_operation", "machine_offline", "access_change", "signal", "env_proposal"} {
		requireNotice(admin, kind)
	}
	for _, kind := range []string{"machine_untrusted", "machine_health", "machine_preflight", "machine_operation", "machine_offline", "access_change", "signal"} {
		requireNotice(owner, kind)
	}
	for _, n := range readFeed(lead).Items {
		if n.CanTrust || n.Type == "env_proposal" || n.Type == "access_change" || n.Type == "machine_untrusted" {
			t.Fatal(n)
		}
	}
	if n := requireNotice(lead, "signal"); n.Rule != "limit_request" {
		t.Fatal(n)
	}
	if n := requireNotice(owner, "machine_health"); n.Rule != "disk_low" {
		t.Fatal(n)
	}
	if f := readFeed(owner); f.Unread != len(f.Items) {
		t.Fatal(f)
	}
	if err := st.SetMachineDisabled(ctx, m.ID, &now); err != nil {
		t.Fatal(err)
	}
	if r := owner.Do("GET", adminNotificationsPath, nil); strings.Contains(string(r.Body), m.ID) {
		t.Fatal(r)
	}
	if r := person.Do("GET", workspaceAccessPath, nil); strings.Contains(string(r.Body), m.ID) || strings.Contains(string(r.Body), otherMachine.ID) {
		t.Fatal(r)
	}
}

func TestWorkspaceAccessFeatureOff(t *testing.T) {
	s := newAccessStack(t, hubtest.Env("HUB_FEATURES_FORCE", "-runtime.fleet"))
	s.SignIn("root@example.com")
	p := s.SignIn("owner@example.com")
	sp, _ := p.NewSpace("North")
	id := p.Machine(sp, nil).MachineID
	if r := p.Do("GET", workspaceAccessPath, nil); r.Code != 200 || strings.Contains(string(r.Body), id) || !strings.Contains(string(r.Body), `"no_machine"`) {
		t.Fatal(r)
	}
	if r := p.Do("POST", workspaceAccessPath, map[string]string{"machineId": id}); r.Code != 404 {
		t.Fatal(r)
	}
}
