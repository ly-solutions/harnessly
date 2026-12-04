package dot

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

type caseReader struct {
	t      *testing.T
	closed bool
	calls  []hubproto.ConnCall
}

func (r *caseReader) Online(string) bool { return true }
func (r *caseReader) Do(_ context.Context, _, op string, params any, _ time.Duration) (json.RawMessage, error) {
	r.t.Helper()
	if op != hubproto.OpConnCallPinned {
		r.t.Fatalf("unexpected operation %s", op)
	}
	call := params.(hubproto.ConnCall)
	r.calls = append(r.calls, call)
	var body any
	switch call.Tool {
	case "search_issues":
		var rows []map[string]any
		for _, key := range []string{"HRN-1", "HRN-2"} {
			if !strings.Contains(string(call.Args), key) {
				continue
			}
			state := "Open"
			if key == "HRN-1" && r.closed {
				state = "Rejected"
			}
			rows = append(rows, map[string]any{"id": key, "customFields": map[string]string{"State": state, "Assignee": "owner"}})
		}
		body = map[string]any{"issuesPage": rows}
	case "list_merge_requests":
		body = map[string]any{"merge_requests": []map[string]any{{"iid": 6, "state": "opened"}, {"iid": 7, "state": "opened"}}}
	default:
		r.t.Fatalf("unexpected tool %q", call.Tool)
	}
	out, err := json.Marshal(map[string]any{"structuredContent": body})
	if err != nil {
		return nil, err
	}
	return json.Marshal(hubproto.ConnCallResult{Outcome: hubproto.CallOK, Result: out})
}

func TestDotCaseEntitiesBatchByAccountAndStopClosedIssue(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	reader := &caseReader{t: t}
	s.d.Bus = eventbus.New(s.d.DB, nil, s.d.Now)
	s.d.Sources = sources.New(sources.Deps{DB: s.d.DB, Link: reader})
	for _, provider := range []struct{ name, tool, schema string }{
		{"YouTrack", "search_issues", `{"properties":{"query":{}}}`},
		{"GitLab", "list_merge_requests", `{"properties":{"project_id":{},"iids":{}}}`},
	} {
		c, err := s.d.Sources.CreateConnection(ctx, sources.Connection{Owner: "u1", Name: provider.name, Kind: "mcp", Managed: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.d.DB.Exec(ctx, "INSERT INTO connection_bindings(connection_id,machine_id,epoch) VALUES (?, 'm1', 1)", c.ID); err != nil {
			t.Fatal(err)
		}
		catalog, err := json.Marshal([]hubproto.ConnTool{{Name: provider.tool, InputSchema: json.RawMessage(provider.schema),
			Annotations: json.RawMessage(`{"readOnlyHint":true}`)}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.d.DB.Exec(ctx, "INSERT INTO connection_tools(connection_id,epoch,hash,tools,updated_at) VALUES (?,1,'catalog',?,0)", c.ID, string(catalog)); err != nil {
			t.Fatal(err)
		}
	}
	for _, ref := range []string{"HRN-1", "HRN-2", "https://gitlab.example.com/team/project/-/merge_requests/6", "https://gitlab.example.com/team/project/-/merge_requests/7"} {
		if _, err := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: KindCase, Title: ref, ExternalRef: ref}); err != nil {
			t.Fatal(err)
		}
	}
	poll := func() {
		t.Helper()
		if err := s.pollCaseEntities(ctx); err != nil {
			t.Fatal(err)
		}
	}
	poll()
	if len(reader.calls) != 2 {
		t.Fatalf("first batch: %d calls", len(reader.calls))
	}
	reader.closed = true
	*now = now.Add(3 * time.Minute)
	poll()
	var events int
	if err := s.d.DB.QueryRow(ctx, "SELECT COUNT(*) FROM bus_events WHERE owner_id='u1' AND type=? AND ext='HRN-1'", CaseEntityEvent).Scan(&events); err != nil || events != 1 {
		t.Fatalf("changed events: %d, %v", events, err)
	}
	*now = now.Add(3 * time.Minute)
	poll()
	if len(reader.calls) != 6 {
		t.Fatalf("expected two calls per pass, got %d", len(reader.calls))
	}
	for _, call := range reader.calls[4:] {
		if call.Tool == "search_issues" && (!strings.Contains(string(call.Args), "HRN-2") || strings.Contains(string(call.Args), "HRN-1")) {
			t.Fatalf("closed issue was queried again: %s", call.Args)
		}
	}
}
