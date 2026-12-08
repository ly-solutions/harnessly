package automations

import (
	"context"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/dot"
)

func TestDailyDigestSchedule(t *testing.T) {
	s, clock, _ := routineSvc(t)
	ctx := context.Background()
	s.UseDot(dot.New(dot.Deps{DB: s.db, Now: s.now}))
	clock.at = time.Date(2026, 12, 5, 5, 59, 0, 0, time.UTC)
	s.Fire(ctx)
	morning, err := s.ruleOf(ctx, digestRules[0].id("u1"), "u1")
	if err != nil || !morning.Enabled || morning.Trigger.Schedule.Cron != "0 9 * * *" {
		t.Fatalf("morning: %+v, %v", morning, err)
	}
	evening, err := s.ruleOf(ctx, digestRules[1].id("u1"), "u1")
	if err != nil || !evening.Enabled || evening.Trigger.Schedule.Cron != "0 21 * * *" {
		t.Fatalf("evening: %+v, %v", evening, err)
	}
	count := func(rule Rule, want int) {
		t.Helper()
		var n int
		if err := s.db.QueryRow(ctx, "SELECT COUNT(*) FROM automation_runs WHERE rule_id = ?", rule.ID).Scan(&n); err != nil || n != want {
			t.Fatalf("%s runs = %d, want %d: %v", rule.Name, n, want, err)
		}
	}
	count(morning, 0)
	clock.at = clock.at.Add(time.Minute)
	s.Fire(ctx)
	s.Fire(ctx)
	count(morning, 1)
	count(evening, 0)
	morning.Trigger.Schedule.Cron = "15 9 * * *"
	if err := s.saveRule(ctx, morning); err != nil {
		t.Fatal(err)
	}
	clock.at = clock.at.Add(15 * time.Minute)
	s.Fire(ctx)
	count(morning, 1)
	clock.at = time.Date(2026, 12, 5, 18, 0, 0, 0, time.UTC)
	s.Fire(ctx)
	count(evening, 1)
}
