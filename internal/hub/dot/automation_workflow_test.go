package dot

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/ly-solutions/harnessly/internal/automationdef"
	"github.com/ly-solutions/harnessly/internal/scriptbox"
)

func TestWorkflowGrantsAreExact(t *testing.T) {
	w := &automationdef.Workflow{Grants: []automationdef.Grant{{Connection: "docs", Tools: []string{"read_doc"}, Resources: []string{"a"}}, {Connection: "git", Tools: []string{"read_file"}, Resources: []string{"project_id=42", "file_path=docs/faq.md", "ref=main"}}}}
	for _, tc := range []struct {
		conn, tool, args string
		want             bool
	}{
		{"docs", "read_doc", `{"id":"a"}`, true},
		{"docs", "read_doc", `{"project":"a"}`, false},
		{"git", "read_file", `{"project_id":"42","file_path":"docs/faq.md"}`, false},
		{"docs", "read_doc", `{"id":"b"}`, false},
		{"docs", "read_doc", `{"id":"a","include_private":true}`, false},
		{"git", "read_file", `{"project_id":"42","file_path":"docs/faq.md","ref":"main"}`, true},
		{"git", "read_file", `{"project_id":"24","file_path":"docs/faq.md","ref":"main"}`, false},
		{"git", "read_file", `{"project_id":"42","file_path":"../docs/faq.md"}`, false},
		{"git", "write_file", `{"project_id":"42","file_path":"docs/faq.md"}`, false},
		{"other", "read_doc", `{"id":"a"}`, false},
		{"docs", "read_doc", `{}`, false},
	} {
		got := grantAllows(w, scriptbox.FilterRequest{Connection: tc.conn, Target: tc.tool, Operation: "call", Args: json.RawMessage(tc.args)})
		if got != tc.want {
			t.Errorf("%+v => %v", tc, got)
		}
	}
}
func TestWorkflowPinnedModelHonorsOrganization(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	for _, q := range []string{
		"INSERT INTO orgs(id,slug,name,created_at) VALUES('org1','org1','org1',0)",
		"INSERT INTO spaces(id,slug,name,created_by,created_at,org_id) VALUES('space1','space1','space1','u1',0,'org1')",
		"INSERT INTO memberships(space_id,user_id,role,created_at) VALUES('space1','u1','owner',0)"} {
		if _, err := s.d.DB.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SaveModelChainPolicy(ctx, "org", "org1", "u1", ModelChainPolicy{DenyProviders: []string{"claude", "codex"}}); err != nil {
		t.Fatal(err)
	}
	r := WorkerRun{UserID: "u1", TriggerKind: triggerRoutine, PromptContext: `{"Model":"sonnet"}`}
	routes, _ := s.automationRoutes(ctx, r)
	if slices.Contains(routes, "claude") || slices.Contains(routes, "gpt") || slices.Contains(routes, "codex-exec") {
		t.Fatalf("denied route %v", routes)
	}
	r.PromptContext = `{"ModelChain":[{"provider":"claude","model":"sonnet"}]}`
	if routes, _ = s.automationRoutes(ctx, r); len(routes) != 0 {
		t.Fatalf("strict chain leaked %v", routes)
	}
	r.PromptContext = `{"ModelChain":[{"provider":"antigravity","model":"gemini-4-neon","effort":"high"}]}`
	if routes, _ = s.automationRoutes(ctx, r); !slices.Equal(routes, []string{"antigravity"}) {
		t.Fatalf("unexpected chain %v", routes)
	}
}
func TestWorkflowPauseMaintainsExplicitQueue(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	for _, tc := range []struct {
		id, kind, key, item string
		keep                bool
	}{
		{"r", "watch_routine", "", "dw_routine_abc", true},
		{"d", "watch_routine", "", "dw_routine_metis_brief_evening_u1", false},
		{"w", "wake", "watcher:x", "x", true},
		{"a", "wake", "alarm:y", "y", false},
	} {
		if _, err := s.d.DB.Exec(ctx, `INSERT INTO dot_worker_runs(id,user_id,trigger_kind,source_kind,safety_mode,status,dedupe_key,watch_item_id,created_at) VALUES(?,'u1',?,'own','full','queued',?,?,1)`, tc.id, tc.kind, tc.key, tc.item); err != nil {
			t.Fatal(err)
		}
		if explicitRun(WorkerRun{TriggerKind: tc.kind, DedupeKey: tc.key, WatchItemID: tc.item}) != tc.keep {
			t.Fatal(tc.id)
		}
	}
	if err := s.SetPaused(ctx, "u1", true); err != nil {
		t.Fatal(err)
	}
	rows, err := s.queuedWorkers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || !explicitRun(rows[0]) || !explicitRun(rows[1]) {
		t.Fatalf("pause left %+v", rows)
	}
}

func TestWorkflowModelsWithinProvider(t *testing.T) {
	s, _, _, _ := setupDot(t)
	input := RoutineStart{ModelChain: []automationdef.ModelChoice{{Provider: "antigravity", Model: "first"}, {Provider: "antigravity", Model: "second"}}}
	raw, _ := json.Marshal(input)
	routes, steps := s.automationRoutes(context.Background(), WorkerRun{UserID: "u1", TriggerKind: triggerRoutine, PromptContext: string(raw)})
	if len(routes) != 2 || len(steps) != 2 || steps[0].Model != "first" || steps[1].Model != "second" {
		t.Fatalf("same provider fallback lost %v %v", routes, steps)
	}
}
