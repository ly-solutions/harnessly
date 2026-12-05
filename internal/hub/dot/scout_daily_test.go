package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func TestDotDailyScoutQueuesOncePerOwnerAndCountsSuccessfulReads(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	s.d.Sources = sources.New(sources.Deps{DB: s.d.DB})
	c, err := s.d.Sources.CreateConnection(ctx, sources.Connection{Owner: "u1", Name: "CRM", Kind: "mcp", Managed: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.d.DB.Exec(ctx, "INSERT INTO connection_bindings(connection_id,machine_id,epoch) VALUES (?,'m1',1)", c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.d.DB.Exec(ctx, "INSERT INTO connection_tools(connection_id,epoch,hash,tools,updated_at) VALUES (?,1,'catalog','[]',0)", c.ID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("dot_read_%d", i)
		if _, err := s.d.DB.Exec(ctx, `INSERT INTO connection_calls(id,call_id,connection_id,caller_user,tool,outcome,at)
		    VALUES (?,?,?,'u1','list_records','ok',?)`, id, id, c.ID, store.Ms(*now)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		s.dailyScoutSweep.Store(0)
		if err := s.queueDailyScout(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	var raw string
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*),MAX(prompt_context) FROM dot_worker_runs WHERE user_id='u1' AND dedupe_key LIKE 'scout:daily:%'`).Scan(&count, &raw); err != nil || count != 1 {
		t.Fatalf("daily queue: %d %v", count, err)
	}
	var plan scoutTarget
	if err := json.Unmarshal([]byte(raw), &plan); err != nil || len(plan.Daily) != 1 || !strings.Contains(strings.Join(plan.Daily[0].Reasons, " "), "за неделю — 3") {
		t.Fatalf("daily plan: %+v %v", plan, err)
	}
	*now = now.Add(24 * time.Hour)
	if err := s.queueDailyScout(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_worker_runs WHERE user_id='u1' AND dedupe_key LIKE 'scout:daily:%'`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("following day: %d %v", count, err)
	}
}

// A data source such as the lakehouse holds no events: it gets no question of its own and no card of its own.
func TestDailyScoutAsksNothingAboutDataSources(t *testing.T) {
	s, _, _, _ := setupDot(t)
	s.d.Sources = sources.New(sources.Deps{DB: s.d.DB})
	body := `{"padding":"` + strings.Repeat("x", 3000) + `","choices":[]}`
	report := ReportOf("fixture", "", "Не выбрал опрос", "quiet", body, "")
	msg, err := s.finishDailyScout(context.Background(), WorkerRun{UserID: "u1"}, report, []dailyScoutAccount{
		{Connection: "test-lakehouse-1", Name: "lakehouse", Add: true},
		{Connection: "test-lakehouse-2", Name: "lakehouse", Add: true},
	})
	if err != nil || msg != nil {
		t.Fatalf("question about a data source: %+v, %v", msg, err)
	}
}

func TestServiceKeyJoinsAConnectionsTwins(t *testing.T) {
	for _, name := range []string{"PostHog", " posthog ", "PostHog · mac"} {
		if serviceKey(name) != "posthog" {
			t.Fatalf("%q is %q", name, serviceKey(name))
		}
	}
}
