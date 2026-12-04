package api_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
)

func TestSwitchesAdminOnly(t *testing.T) {
	s := hubtest.New(t)
	admin := s.SignIn("owner@example.com")
	other := s.SignIn("member@example.com")

	if r := other.Do("GET", "/api/admin/switches", nil); r.Code != 403 {
		t.Fatalf("a member must not read: %s", r)
	}
	if r := other.Do("PUT", "/api/admin/switches", map[string]any{"feature": "f", "enabled": true}); r.Code != 403 {
		t.Fatalf("a member must not set: %s", r)
	}
	if r := admin.Do("PUT", "/api/admin/switches", map[string]any{"feature": "f", "person": "A@Example.com", "enabled": true, "note": "try"}); r.Code != 204 {
		t.Fatalf("set: %s", r)
	}
	if r := admin.Do("PUT", "/api/admin/switches", map[string]any{"feature": " ", "enabled": true}); r.Code != 400 {
		t.Fatalf("a nameless switch: %s", r)
	}
	var out struct {
		Switches []struct {
			Feature, Person, Machine, Note, UpdatedBy string
			Enabled                                   bool
		}
	}
	admin.Do("GET", "/api/admin/switches?prefix=f", nil).JSON(&out)
	if len(out.Switches) != 1 || out.Switches[0].Person != "a@example.com" || out.Switches[0].Machine != "*" || !out.Switches[0].Enabled || out.Switches[0].UpdatedBy != "owner@example.com" {
		t.Fatalf("list: %+v", out)
	}
	if r := admin.Do("DELETE", "/api/admin/switches?feature=f&person=a@example.com", nil); r.Code != 204 {
		t.Fatalf("remove: %s", r)
	}
	out.Switches = nil
	admin.Do("GET", "/api/admin/switches", nil).JSON(&out)
	if len(out.Switches) != 0 {
		t.Fatalf("after remove: %+v", out)
	}
}

func TestHubDevicesSelfServeIsPersonalAndAudited(t *testing.T) {
	s := hubtest.New(t)
	owner := s.SignIn("owner@example.com")
	member := s.SignIn("member@example.com")
	const path = "/api/me/switches/hub-devices"
	enable := map[string]bool{"enabled": true}

	if r := s.Browser().Do("POST", path, enable); r.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous opt-in: %s", r)
	}
	if r := member.Do("POST", path, enable, "Origin", "https://other.example.com"); r.Code != http.StatusForbidden {
		t.Fatalf("cross-origin opt-in: %s", r)
	}
	if r := member.Do("POST", "/api/me/switches/client-api", enable); r.Code != http.StatusNotFound {
		t.Fatalf("opt-in for another switch: %s", r)
	}
	if r := member.Do("POST", path, map[string]any{"enabled": true, "person": "owner@example.com"}); r.Code != http.StatusBadRequest {
		t.Fatalf("opt-in naming another account: %s", r)
	}
	if r := member.Do("POST", path, map[string]bool{"enabled": false}); r.Code != http.StatusBadRequest {
		t.Fatalf("opt-out via the opt-in endpoint: %s", r)
	}
	if r := member.Do("GET", "/api/me/devices", nil); r.Code != http.StatusNotFound {
		t.Fatalf("devices were enabled before opt-in: %s", r)
	}
	if r := member.Do("POST", path, enable); r.Code != http.StatusNoContent {
		t.Fatalf("opt-in by a non-admin: %s", r)
	}
	if r := member.Do("GET", "/api/me/devices", nil); r.Code != http.StatusOK {
		t.Fatalf("devices were not enabled for the member: %s", r)
	}
	if r := owner.Do("GET", "/api/me/devices", nil); r.Code != http.StatusNotFound {
		t.Fatalf("opt-in affected another account: %s", r)
	}
	st := s.DB.S()
	ctx := context.Background()
	switches, err := st.ListSwitches(ctx, "hub-devices")
	if err != nil || len(switches) != 1 || switches[0].Person != "member@example.com" ||
		switches[0].Machine != "*" || switches[0].UpdatedBy != switches[0].Person || !switches[0].Enabled {
		t.Fatalf("personal switch: %+v, %v", switches, err)
	}
	events, err := st.AuthEventsByUser(ctx, member.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Kind == "switch.self_enable" && event.Detail == "hub-devices" {
			return
		}
	}
	t.Fatalf("no opt-in audit event: %+v", events)
}
