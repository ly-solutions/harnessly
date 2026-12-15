package agenteval

import (
	"context"
	"encoding/json"
	"path/filepath"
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

func TestTriggerPickerFixtureAndSavedChoice(t *testing.T) {
	dir := t.TempDir()
	stop, err := setupTriggerFixture(dir, "drive-picker")
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	service := mcpconn.New(dir, noSecrets{}, nil)
	list, err := service.List()
	if err != nil || len(list) != 2 {
		t.Fatalf("fixture accounts: %d %v", len(list), err)
	}
	available := map[string]bool{}
	for _, server := range list {
		options, err := service.CandidatesExact(context.Background(), server.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range options {
			if item.Fits {
				available[item.Tool] = true
			}
		}
	}
	if !available["list_files"] || !available["list_usage_snapshots"] || !available["list_comments"] {
		t.Fatalf("incomplete picker: %v", available)
	}
	scenarios, err := Load(filepath.Join("..", "..", "evals", "agent"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range scenarios {
		if s.ID != "hub-trigger-picker-card" {
			continue
		}
		f := Facts{Calls: []Call{
			{Name: "harnessly-hub.connections", Args: json.RawMessage(`{}`), Result: "Google Drive, Quota monitor"},
			{Name: "harnessly-hub.trigger_add", Args: json.RawMessage(`{"candidates":true}`), Result: "list_files, list_comments"},
			{Name: "harnessly-hub.trigger_add", Args: json.RawMessage(`{"candidates":true}`), Result: "list_usage_snapshots"},
		}}
		if Passed(s.Check(f)) {
			t.Fatal("empty chat accepted")
		}
		f.WidgetTrees = []json.RawMessage{json.RawMessage(`{"type":"options","props":{"options":["Файлы Google Drive","Остаток квоты"]},"children":[{"type":"keys","action":"choose"}]}`)}
		if got := s.Check(f); !Passed(got) {
			t.Fatalf("saved choice rejected: %v", got)
		}
		f.Calls[2].Error = true
		if Passed(s.Check(f)) {
			t.Fatal("failed second read accepted")
		}
		f.Calls[2].Error = false
		f.Calls = append(f.Calls, Call{Name: "harnessly-hub.trigger_add", Args: json.RawMessage(`{"preset":"unapproved"}`)})
		if Passed(s.Check(f)) {
			t.Fatal("premature activation accepted")
		}
		return
	}
	t.Fatal("missing trigger picker scenario")
}
