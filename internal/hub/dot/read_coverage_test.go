package dot

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestV14ReadCoverageByOutcome(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	start := now.Add(-time.Hour)
	check := func(want ...OutcomeReadCoverage) {
		t.Helper()
		got, _, err := s.ReadCoverage(ctx, "u1", start)
		if err != nil || got == nil || !slices.Equal(got, want) {
			t.Fatalf("read coverage %+v, want %+v, err %v", got, want, err)
		}
	}
	decision := func(id, key, reason string, at int64) {
		t.Helper()
		if err := recordDecision(ctx, s.d.DB, WorkerRun{ID: id, UserID: "u1"}, "", key, reason, 0, at); err != nil {
			t.Fatal(err)
		}
	}
	read := func(id, kind, tool, location, user, status string, at int64) {
		t.Helper()
		_, err := s.RecordRunEvidence(ctx, RunEvidence{UserID: user, RunID: id, SourceKind: kind,
			SourceURL: location, ToolName: tool, Status: status, ObservedAt: at, Summary: "private"})
		if err != nil {
			t.Fatal(err)
		}
	}
	end := now.UnixMilli()
	decision("past", "outcome", "quiet", start.UnixMilli()-1)
	decision("future", "outcome", "quiet", end+1)
	decision("pending", "queued", "investigation", end)
	read("pending", "connector", "connector.list", "alpha", "u1", "ok", end)
	check()

	// No attribution from another owner, synthetic source votes or a late read.
	decision("one", "outcome", "quiet", start.UnixMilli())
	read("one", "connector", "connector.list", "alpha", "u2", "ok", start.UnixMilli())
	read("one", "outcome", "", "alpha", "u1", "ok", start.UnixMilli())
	read("one", "history", "chat_search", "thread", "u1", "ok", start.UnixMilli()+1)
	decision("two", "outcome", "quiet", end)
	read("two", "connector", "connector.list", "alpha", "u1", "error", end)
	read("two", "calendar", "search_everywhere", "events", "u1", "signin", end)
	decision("three", "outcome", "quiet", end)
	for _, hit := range []string{"entry1", "entry2", "entry3"} {
		read("three", "history", "chat_search", hit, "u1", "ok", end)
	}
	decision("four", "outcome", "quiet", end)
	read("four", "connector", "connector.list", "alpha", "u1", "ok", end)
	read("four", "connector", "connector.list", "alpha", "u1", "ok", end)
	read("four", "connector", "connector.list", "beta", "u1", "ok", end)
	decision("five", "outcome", "card", end)
	read("five", "journal", "event_search", "", "u1", "ok", end)
	read("five", "connector", "search_everywhere", "somewhere", "u1", "ok", end)
	read("five", "connector", "connector.list", "alpha", "u1", "timeout", end)
	// A repeated report with a different result must not create another run
	// or leak arbitrary reason text. Only receipts before its first result count.
	decision("six", "outcome", "quiet", end-2)
	decision("six", "outcome", "card", end)
	read("six", "journal", "event_search", "", "u1", "ok", end-1)
	decision("seven", "outcome", "private", end)
	check(
		OutcomeReadCoverage{Outcome: "card", Runs: 1, OK: 1, AnyError: 1, Journal: 1, Search: 1, MultiTool: 1},
		OutcomeReadCoverage{Outcome: "multiple", Runs: 1, NoReceipt: 1},
		OutcomeReadCoverage{Outcome: "other", Runs: 1, NoReceipt: 1},
		OutcomeReadCoverage{Outcome: "quiet", Runs: 4, NoReceipt: 1, ErrorsOnly: 1, OK: 2, AnyError: 1, Connector: 1, History: 1, MultiConnector: 1},
	)
	if other, paths, err := s.ReadCoverage(ctx, "u2", start); err != nil || len(other) != 0 || len(paths) != 0 {
		t.Fatalf("other owner %+v %v", other, err)
	}
}

func TestV14ReadPathsDoNotConfuseActivityWithEvidence(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := t.Context()
	for i, route := range []string{"antigravity", "codex", "gpt", "untrusted account label"} {
		run := routedEvent(t, s, BusDeltaContext{EventID: "coverage-" + route, Type: "chat.message", Source: "telegram-account"})
		if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET actual_provider=? WHERE id=?`, route, run.ID); err != nil {
			t.Fatal(err)
		}
		if err := recordDecision(ctx, s.d.DB, run, "", "outcome", "quiet", 0, now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		if i < 2 {
			if err := s.RecordCost(ctx, CostEntry{ID: costRunPref + run.ID, UserID: run.UserID, RunID: run.ID, Stage: StageSort, ToolCalls: 4, At: *now}); err != nil {
				t.Fatal(err)
			}
		}
		if i == 1 || i == 2 {
			status := "ok"
			if i == 2 {
				status = "error"
			}
			for _, tool := range []string{"connector.message", "connector.messages", "connector.search"} {
				if _, err := s.RecordRunEvidence(ctx, RunEvidence{RunID: run.ID, UserID: run.UserID, ToolName: tool, SourceKind: "connector", Status: status}); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	got, paths, err := s.ReadCoverage(ctx, "u1", now.Add(-time.Hour))
	want := OutcomeReadCoverage{Outcome: "quiet", Runs: 4, OK: 1, NoReceipt: 2, ErrorsOnly: 1, AnyError: 1, Connector: 1, MultiTool: 1}
	if err != nil || len(got) != 1 || got[0] != want || len(paths) != 4 {
		t.Fatalf("%+v %+v %v", got, paths, err)
	}
	if paths[0].Provider != "antigravity" || paths[0].ActivityWithoutReceipt != 1 || paths[0].OK != 0 ||
		paths[1].Provider != "codex" || paths[1].ToolActivity != 1 || paths[1].ActivityWithoutReceipt != 0 ||
		paths[2].Provider != "gpt" || paths[2].MessageErrors != 1 || paths[2].SearchErrors != 1 || paths[3].Provider != "unknown" {
		t.Fatal(paths)
	}
}
