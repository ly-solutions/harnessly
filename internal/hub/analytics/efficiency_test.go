package analytics

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/efficiency"
	"github.com/ly-solutions/harnessly/internal/hub/features"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hub/store/storetest"
	"github.com/ly-solutions/harnessly/internal/hub/switches"
)

func TestEfficiencyChannelBreakdown(t *testing.T) {
	db := storetest.Open(t)
	st := db.S()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	owner := store.User{Email: "owner@example.com"}
	member := store.User{Email: "member@example.com"}
	must(st.CreateUser(ctx, &owner))
	must(st.CreateUser(ctx, &member))
	org := store.Org{Slug: "example", Name: "Example", Timezone: "UTC"}
	must(st.CreateOrg(ctx, &org))
	alpha := store.Space{Slug: "alpha", Name: "Alpha", OrgID: org.ID, CreatedBy: owner.ID}
	beta := store.Space{Slug: "beta", Name: "Beta", OrgID: org.ID, CreatedBy: owner.ID}
	must(st.CreateSpace(ctx, &alpha))
	must(st.CreateSpace(ctx, &beta))
	must(st.AddMember(ctx, alpha.ID, member.ID, store.RoleMember))
	must(st.AddMember(ctx, beta.ID, member.ID, store.RoleMember))
	team := store.Team{SpaceID: alpha.ID, Slug: "first", Name: "First"}
	must(st.CreateTeam(ctx, &team))
	march := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	put := func(key, parent, tenant, teamID, user, funding, origin string, day time.Time, dollars int64) {
		t.Helper()
		stamp := day.UnixMilli()
		_, err := st.PutSession(ctx, store.AgentSession{OrgKey: org.ID, Provider: "test", SessionKey: key, ParentKey: parent, SpaceID: tenant, TeamID: teamID, UserID: user, Funding: funding, Origin: origin, Metrics: `{"mrs":1}`, StartedAt: stamp, UpdatedAt: stamp, Seq: 1})
		must(err)
		price := dollars * 1e6
		_, err = st.AddCall(ctx, store.UsageCall{OrgKey: org.ID, Provider: "test", SessionKey: key, MsgKey: key, Ts: stamp, Model: "example", ListCostMicros: &price, ReceivedAt: stamp})
		must(err)
	}
	put("active", "", alpha.ID, team.ID, member.ID, store.FundingOrg, "live", march, 1)
	put("child", "active", alpha.ID, team.ID, member.ID, store.FundingOrg, "live", march, 2)
	put("private", "", alpha.ID, team.ID, member.ID, store.FundingPersonal, "automation", march, 4)
	put("other-team", "", alpha.ID, "", owner.ID, store.FundingOrg, "eval", march, 8)
	put("other-tenant", "", beta.ID, "", member.ID, store.FundingOrg, "eval", march, 16)
	put("next-day", "", alpha.ID, team.ID, member.ID, store.FundingOrg, "live", march.AddDate(0, 0, 1), 32)
	s := New(Deps{DB: db})
	s.UseFeatures(features.AllOn{})
	s.UseSwitches(switches.Static{efficiency.SwitchOverview: true})
	tab := efficiency.OverviewChannel{Channel: "tab", Sessions: 1, CostUSD: 3, MRs: 1}
	for _, tc := range []struct {
		name, scope string
		personal    bool
		user        store.User
		want        []efficiency.OverviewChannel
	}{
		{"tenant", "tenant:" + alpha.ID, false, owner, []efficiency.OverviewChannel{tab, {Channel: "eval", Sessions: 1, CostUSD: 8, MRs: 1}}},
		{"team", "team:" + team.ID, false, owner, []efficiency.OverviewChannel{tab}},
		{"personal", "tenant:" + alpha.ID, true, member, []efficiency.OverviewChannel{tab, {Channel: "automation", Sessions: 1, CostUSD: 4, MRs: 1}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/?from=2026-03-01&to=2026-03-02&scope="+tc.scope, nil)
			r.SetPathValue("org", org.Slug)
			if tc.personal {
				q := r.URL.Query()
				q.Set("personal", "1")
				r.URL.RawQuery = q.Encode()
			}
			w := httptest.NewRecorder()
			if err := s.efficiencyChannels(w, r, &auth.Principal{User: tc.user}); err != nil {
				t.Fatal(err)
			}
			var got struct{ Channels []efficiency.OverviewChannel }
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got.Channels, tc.want) {
				t.Fatalf("channels = %+v, want %+v", got.Channels, tc.want)
			}
		})
	}
	r := httptest.NewRequest("GET", "/?scope=tenant:"+alpha.ID, nil)
	r.SetPathValue("org", org.Slug)
	var refusal *httpx.Error
	if err := s.efficiencyChannels(httptest.NewRecorder(), r, &auth.Principal{User: member}); !errors.As(err, &refusal) || refusal.Status != 403 {
		t.Fatalf("shared scope requires money: %v", err)
	}
	s.UseSwitches(switches.Static{})
	if err := s.efficiencyChannels(httptest.NewRecorder(), r, &auth.Principal{User: owner}); err != httpx.ErrNotFound {
		t.Fatalf("disabled rollout: %v", err)
	}
}
