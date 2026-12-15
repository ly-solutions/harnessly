package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/clients/hubsdk"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func managementSend(t *testing.T, a *hubtest.Agent, req hubproto.ManagementRequest) hubtest.Resp {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	host, err := hubproto.DialHost(a.S.Cfg.AgentURL)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := hubproto.SignManagement(a.Priv, a.MachineID, a.S.Clock.Now(), host, raw)
	if err != nil {
		t.Fatal(err)
	}
	return a.S.Browser().Do("POST", hubproto.ManagementPath, raw, "Authorization", sig, "Content-Type", "application/json")
}

func propose(t *testing.T, a *hubtest.Agent, calls ...hubsdk.Call) string {
	t.Helper()
	raw, err := json.Marshal(calls)
	if err != nil {
		t.Fatal(err)
	}
	r := managementSend(t, a, hubproto.ManagementRequest{Calls: raw})
	var out hubproto.ManagementReply
	r.JSON(&out)
	if r.Code != 200 || out.ID == "" || !strings.HasSuffix(out.URL, "/api/management/review?id="+out.ID) {
		t.Fatal(r)
	}
	return out.ID
}

func approve(t *testing.T, p *hubtest.Person, a *hubtest.Agent, id string, want ...int) []hubsdk.Result {
	t.Helper()
	path := "/api/management/review?id=" + id
	allow := map[string]bool{"allow": true}
	if r := p.Do("POST", path, allow); r.Code != 200 {
		t.Fatal(r)
	}
	if r := p.Do("POST", path, allow); r.Code != 404 {
		t.Fatalf("reuse: %s", r)
	}
	req := hubproto.ManagementRequest{ID: id}
	r := managementSend(t, a, req)
	var reply hubproto.ManagementReply
	r.JSON(&reply)
	if r.Code != 200 || reply.State != "done" {
		t.Fatal(r)
	}
	data, err := hubproto.OpenSecret(a.Enc.Bytes(), a.MachineID, "management:"+id, reply.Sealed)
	if err != nil {
		t.Fatal(err)
	}
	var result hubsdk.Response
	if json.Unmarshal(data, &result) != nil || len(result.Results) != len(want) {
		t.Fatalf("unexpected result %s", data)
	}
	for i, item := range result.Results {
		if item.Status != want[i] {
			t.Fatalf("operation %d: want %d got %d: %s", i, want[i], item.Status, item.Body)
		}
	}
	if r := managementSend(t, a, req); r.Code != 404 {
		t.Fatal("answer was reused")
	}
	return result.Results
}

func TestManagementReview(t *testing.T) {
	s := hubtest.New(t, hubtest.Env("HUB_ORGS", "on"), hubtest.Env("HUB_ENV_FEATURES", "all"))
	root := s.SignIn("root@example.com")
	owner := s.SignIn("owner@example.com")
	space, _ := owner.NewSpace("Support")
	a := owner.Machine(space, nil)
	org := owner.Do("POST", "/api/orgs", map[string]any{"name": "Example", "spaceIds": []string{space}})
	var v struct{ Org struct{ ID string } }
	org.JSON(&v)
	if v.Org.ID == "" {
		t.Fatal(org)
	}
	base := "/api/orgs/" + v.Org.ID
	call := hubsdk.Call{Method: "POST", Path: base + "/teams", Body: json.RawMessage(`{"tenantId":"` + space + `","name":"Support"}`)}
	id := propose(t, a, call)
	path := "/api/management/review?id=" + id
	if r := s.Browser().Do("GET", path, nil); r.Code != 401 {
		t.Fatal(r)
	}
	if r := root.Do("POST", path, map[string]bool{"allow": true}); r.Code != 404 {
		t.Fatal(r)
	}
	if r := owner.Do("GET", path, nil); r.Code != 200 || !strings.Contains(string(r.Body), "Support") || strings.Contains(string(r.Body), "ZgotmplZ") {
		t.Fatal(r)
	}
	if r := owner.Do("POST", path, map[string]bool{"allow": true}, "Origin", "https://other.example.com"); r.Code != 403 {
		t.Fatal(r)
	}
	if r := managementSend(t, a, hubproto.ManagementRequest{ID: id}); !strings.Contains(string(r.Body), "pending") {
		t.Fatal(r)
	}
	results := approve(t, owner, a, id, 201)
	var created struct{ Team struct{ ID string } }
	if json.Unmarshal(results[0].Body, &created) != nil || created.Team.ID == "" {
		t.Fatal("no team")
	}
	invite := hubsdk.Call{Method: "POST", Path: "/api/spaces/" + space + "/invites/link", Body: json.RawMessage(`{"teamId":"` + created.Team.ID + `","days":2,"maxUses":1}`)}
	approve(t, owner, a, propose(t, a, invite, hubsdk.Call{Method: "GET", Path: base + "/people?scope=team:" + created.Team.ID + "&period=week"}), 201, 200)
	catalog := owner.Do("POST", base+"/catalog", map[string]any{"kind": "skill", "name": "Style", "hint": "Style guide", "source": map[string]string{"body": "Write clearly."}})
	var item struct{ Item struct{ ID string } }
	catalog.JSON(&item)
	if item.Item.ID == "" {
		t.Fatal(catalog)
	}
	entry := hubsdk.Call{Method: "POST", Path: base + "/env/entries", Body: json.RawMessage(`{"layer":"team","scopeId":"` + created.Team.ID + `","itemId":"` + item.Item.ID + `"}`)}
	approve(t, owner, a, propose(t, a, entry), 201)
	colleague := s.SignIn("colleague@example.com")
	owner.Join(space, colleague)
	private, _ := colleague.NewSpace("My space")
	other := colleague.Machine(private, nil)
	rolePath := "/api/spaces/" + space + "/members/" + colleague.ID
	if r := owner.Do("PATCH", rolePath, map[string]string{"role": "owner"}); r.Code != 200 {
		t.Fatal(r)
	}
	beforeDemotion := propose(t, other, invite)
	if r := managementSend(t, a, hubproto.ManagementRequest{ID: beforeDemotion}); r.Code != 404 {
		t.Fatal("different machine read request")
	}
	if r := owner.Do("PATCH", rolePath, map[string]string{"role": "member"}); r.Code != 200 {
		t.Fatal(r)
	}
	approve(t, colleague, other, beforeDemotion, 403)
	denied := hubsdk.Call{Method: "GET", Path: "/api/admin/switches"}
	approve(t, owner, a, propose(t, a, denied, invite), 403)
	id = propose(t, a, invite)
	if r := owner.Do("POST", "/api/management/review?id="+id, map[string]bool{"allow": false}); r.Code != 200 {
		t.Fatal(r)
	}
	if r := managementSend(t, a, hubproto.ManagementRequest{ID: id}); !strings.Contains(string(r.Body), "declined") {
		t.Fatal(r)
	}
	id = propose(t, a, invite)
	s.Clock.Advance(11 * time.Minute)
	if r := owner.Do("POST", "/api/management/review?id="+id, map[string]bool{"allow": true}); r.Code != 404 {
		t.Fatal(r)
	}
}

func TestManagementDebug(t *testing.T) {
	s := hubtest.New(t, hubtest.Env("HUB_ORGS", "on"), hubtest.Env("HUB_FEATURES_FORCE", "runtime.fleet"), hubtest.Env("HUB_ACCESS_ENFORCE", "on"), hubtest.Env("HUB_ADMIN_EMAILS", "owner@example.com, boss@example.com"))
	owner, boss := s.SignIn("owner@example.com"), s.SignIn("boss@example.com")
	space, _ := owner.NewSpace("Example")
	owner.Join(space, boss)
	personal, _ := boss.NewSpace("Personal")
	a := boss.Machine(personal, nil)
	target := owner.Machine(space, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/machines" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"snapshot":true}`))
	}))
	if r := owner.Do("PUT", "/api/admin/switches", map[string]any{"feature": "own-work", "person": "boss@example.com", "enabled": true}); r.Code != 204 {
		t.Fatal(r)
	}
	snapshot := hubsdk.Call{Method: "GET", Path: "/api/v2/machines?machine=" + target.MachineID}
	debug := hubsdk.Call{Method: "POST", Path: "/api/machines/" + target.MachineID + "/debug", Body: json.RawMessage(`{"reason":"Investigating a stalled build"}`)}
	approve(t, boss, a, propose(t, a, snapshot), 403)
	results := approve(t, boss, a, propose(t, a, debug, snapshot), 200, 200)
	if !strings.Contains(string(results[1].Body), "snapshot") {
		t.Fatal("missing snapshot")
	}
	s.Clock.Advance(31 * time.Minute)
	approve(t, boss, a, propose(t, a, snapshot), 403)
}
