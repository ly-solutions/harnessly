package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestAuditRepeatsAndTermSQLite(t *testing.T)   { exerciseAudit(t, openTest(t)) }
func TestAuditRepeatsAndTermPostgres(t *testing.T) { exerciseAudit(t, openPostgres(t)) }

// exerciseAudit (HRN-2077): a machine's background reads of one secret are one line an hour, anything that differs is
// a line of its own, and the sweep takes only what is past the term.
func exerciseAudit(t *testing.T, db *DB) {
	ctx, s := context.Background(), db.S()
	at := time.UnixMilli(1_800_000_000_000)
	read := func(target, after string, at time.Time) bool {
		t.Helper()
		ok, err := s.AddRepeatedRead(ctx, &AuditEvent{SpaceID: "sp", ActorID: "u", ScopeKind: ScopeTenant, ScopeID: "sp", Action: "secret.read",
			TargetKind: "secret", TargetID: target, After: after, At: at}, at.Add(-time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	got := fmt.Sprint(read("token", `{"machine":"m1"}`, at), read("token", `{"machine":"m1"}`, at.Add(time.Minute)), read("token", `{"machine":"m2"}`, at.Add(time.Minute)),
		read("other", `{"machine":"m1"}`, at.Add(time.Minute)), read("token", `{"machine":"m1"}`, at.Add(2*time.Hour)))
	if got != "true false true true true" {
		t.Errorf("written: %v", got)
	}
	left := func() int {
		t.Helper()
		events, err := s.Audit(ctx, AuditFilter{SpaceID: "sp", Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		return len(events)
	}
	if n, err := s.DeleteAuditBefore(ctx, at.Add(time.Hour), 1); err != nil || n != 1 || left() != 3 {
		t.Errorf("a pass of one line removed %d (%v), %d left", n, err, left())
	}
	if n, err := s.DeleteAuditBefore(ctx, at.Add(time.Hour), 100); err != nil || n != 2 || left() != 1 {
		t.Errorf("removed %d (%v), %d left", n, err, left())
	}
}
