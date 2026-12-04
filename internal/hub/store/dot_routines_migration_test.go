package store

import (
	"context"
	"testing"
)

func TestDotRoutineBackfillPostgres(t *testing.T) {
	dsn := envURL(t, "HUB_TEST_POSTGRES_URL")
	_, schema := freshSchema(t, dsn)
	ctx := context.Background()
	db, err := OpenWith(ctx, dsn, Options{Schema: schema, Check: CheckStrict})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Recreate the previous shape in this test's throwaway schema, leaving the other migrations applied.
	for _, sql := range []string{
		"DROP TABLE dot_routines",
		"ALTER TABLE dot_watch_items DROP COLUMN routine_state",
		"ALTER TABLE automation_runs DROP COLUMN dot_worker_id",
		"DELETE FROM schema_migrations WHERE version = 117",
		`INSERT INTO users (id, email, name, created_at) VALUES
			('p1', 'pilot@example.com', 'Pilot', 0), ('p2', 'legacy@example.com', 'Legacy', 0)`,
		`INSERT INTO rollout_switches (feature, person_email, enabled, updated_at) VALUES ('hub-dot', 'pilot@example.com', 1, 0)`,
		`INSERT INTO automation_rules (id, owner_id, name, trigger, prompt_template, routine, state, enabled, created_at, updated_at) VALUES
			('digest', 'p1', 'Digest', '{"schedule":{"cron":"0 9 * * 1","tz":"Europe/Moscow"}}', 'Write a digest', '{"autonomy":"draft","budgetUsd":15}', 'cursor', 1, 7, 9),
			('scout', 'p1', 'Scout', '{}', 'Scout connections', '{}', 'seen', 0, 7, 9),
			('legacy', 'p2', 'Legacy', '{}', 'Keep checking', '{}', '', 1, 7, 9)`,
	} {
		if _, err := db.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var source, instruction, settings, state, status string
	if err := db.QueryRow(ctx, `SELECT r.source, r.instruction, r.settings, i.routine_state, i.status FROM dot_routines r
		JOIN dot_watch_items i ON i.id = r.item_id WHERE r.rule_id = 'digest'`).Scan(&source, &instruction, &settings, &state, &status); err != nil {
		t.Fatal(err)
	}
	if source != `{"schedule":{"cron":"0 9 * * 1","tz":"Europe/Moscow"}}` || instruction != "Write a digest" ||
		settings != `{"autonomy":"draft","budgetUsd":15}` || state != "cursor" || status != "active" {
		t.Fatalf("digest was altered by migration: %q %q %q %q %q", source, instruction, settings, state, status)
	}
	if err := db.QueryRow(ctx, "SELECT status FROM dot_watch_items WHERE id = 'dw_routine_scout'").Scan(&status); err != nil || status != "done" {
		t.Fatalf("disabled task became active: status=%q err=%v", status, err)
	}
	var n int
	if err := db.QueryRow(ctx, "SELECT COUNT(*) FROM dot_routines WHERE rule_id = 'legacy'").Scan(&n); err != nil || n != 0 {
		t.Fatalf("legacy account was migrated: count=%d err=%v", n, err)
	}
}
