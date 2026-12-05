package agenteval

import (
	"context"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/mcpconn"
)

func TestTriggerFixturesPublishCandidates(t *testing.T) {
	for kind, want := range map[string]string{
		"builds": "list_builds", "crm": "find_many_opportunities", "snapshots": "list_usage_snapshots", "posthog": "query-error-tracking-issues-list",
	} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			closeServer, err := setupTriggerFixture(dir, kind)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(closeServer)
			s := mcpconn.New(dir, noSecrets{}, nil)
			list, err := s.List()
			if err != nil || len(list) != 1 {
				t.Fatalf("fixture account: %v, %v", list, err)
			}
			options, err := s.CandidatesExact(context.Background(), list[0].ID)
			if err != nil || len(options) == 0 || !options[0].Fits || options[0].Tool != want {
				t.Fatalf("fixture candidates: %v, %v", options, err)
			}
			for _, c := range options {
				if c.Tool == "upsert_many_opportunities" && c.Fits {
					t.Fatal("write operation classified as a trigger")
				}
			}
		})
	}
}

// the Dot worker eval gets its exchange from a local fixture; the "down" one lists its tool but refuses the call.
func TestQuotesFixtureAnswersOrRefuses(t *testing.T) {
	for kind, wantErr := range map[string]bool{"quotes": false, "quotes-down": true} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			closeServer, err := setupTriggerFixture(dir, kind)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(closeServer)
			s := mcpconn.New(dir, noSecrets{}, nil)
			list, err := s.List()
			if err != nil || len(list) != 1 {
				t.Fatalf("fixture account: %v, %v", list, err)
			}
			out, err := s.CallTool(context.Background(), list[0].ID, "get_quote", []byte(`{"secid":"SBER"}`))
			if wantErr {
				if err == nil {
					t.Fatalf("the down source answered: %s", out)
				}
				return
			}
			if err != nil || !strings.Contains(string(out), "SBER") {
				t.Fatalf("quote: %s, %v", out, err)
			}
		})
	}
}
