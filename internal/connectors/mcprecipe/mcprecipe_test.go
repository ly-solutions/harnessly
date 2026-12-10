package mcprecipe

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
)

type fakeMCP struct {
	jobs  []map[string]any
	specs []mcpconn.ToolSpec
	args  []string
}

func (f *fakeMCP) List() ([]mcpconn.Server, error) {
	return []mcpconn.Server{{ID: "s1", Slug: "gen", Name: "Gen"}}, nil
}
func (f *fakeMCP) ToolSpecs(context.Context, string) ([]mcpconn.ToolSpec, error) { return f.specs, nil }
func (f *fakeMCP) CallTool(_ context.Context, _, _ string, args json.RawMessage) (json.RawMessage, error) {
	f.args = append(f.args, string(args))
	body, _ := json.Marshal(map[string]any{"data": map[string]any{"jobs": f.jobs}})
	return json.Marshal(map[string]any{"content": []map[string]any{{"type": "text", "text": string(body)}}})
}

func yes() *bool { b := true; return &b }

func instance() (connectors.Instance, map[string]json.RawMessage) {
	memo := map[string]json.RawMessage{}
	return connectors.Instance{ID: "c1", Connector: ID,
		Config: map[string]string{"server": "gen", "recipe": `{"trigger":"generation.done","tool":"list_jobs","args":{"since":"{{cursor}}","limit":20},
			"items":"data.jobs","id":"id","at":"done_at","title":"prompt","url":"link","cursor":"done_at"}`},
		Load: func(v any) error {
			b, ok := memo["m"]
			if !ok {
				return nil
			}
			return json.Unmarshal(b, v)
		},
		Store: func(v any) error { b, err := json.Marshal(v); memo["m"] = b; return err },
	}, memo
}

func TestRecipePollsNewThingsOnly(t *testing.T) {
	f := &fakeMCP{specs: []mcpconn.ToolSpec{{Name: "list_jobs", Annotations: &mcpconn.ToolAnnotations{ReadOnlyHint: yes()}}},
		jobs: []map[string]any{{"id": 1, "done_at": "2026-11-21T09:00:00Z", "prompt": "a cat", "link": "https://gen.example.com/1"}}}
	Service = f
	defer func() { Service = nil }()
	in, _ := instance()
	ctx := context.Background()
	c := conn{}
	acc, err := c.Check(ctx, in)
	if err != nil || !strings.Contains(acc.Label, "1 now") || !strings.Contains(acc.Label, "a cat") {
		t.Fatalf("dry run: %+v %v", acc, err)
	}
	// The first poll learns what is there: no events.
	evs, cur, err := c.Poll(ctx, in, "")
	if err != nil || len(evs) != 0 {
		t.Fatalf("first poll: %v %v", evs, err)
	}
	f.jobs = append(f.jobs, map[string]any{"id": 2, "done_at": "2026-11-21T10:00:00Z", "prompt": "a dog", "link": "https://gen.example.com/2"})
	evs, cur, err = c.Poll(ctx, in, cur)
	if err != nil || len(evs) != 1 || evs[0].ID != "generation.done:2" || evs[0].Title != "a dog" || evs[0].Facts["trigger"] != "generation.done" || evs[0].At.Hour() != 10 {
		t.Fatalf("second poll: %+v %v", evs, err)
	}
	if !strings.Contains(f.args[len(f.args)-1], `"since":"2026-11-21T09:00:00Z"`) {
		t.Fatalf("the cursor was not passed: %s", f.args[len(f.args)-1])
	}
	// Nothing new: nothing.
	if evs, _, _ := c.Poll(ctx, in, cur); len(evs) != 0 {
		t.Fatalf("again: %v", evs)
	}
}

func TestRecipeRefusesToolsThatMayWrite(t *testing.T) {
	f := &fakeMCP{specs: []mcpconn.ToolSpec{{Name: "list_jobs"}}}
	Service = f
	defer func() { Service = nil }()
	in, _ := instance()
	ctx := context.Background()
	if _, err := (conn{}).Check(ctx, in); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("unmarked: %v", err)
	}
	in.Config["unmarked"] = "yes"
	if _, err := (conn{}).Check(ctx, in); err != nil {
		t.Fatalf("allowed unmarked: %v", err)
	}
	f.specs[0].Annotations = &mcpconn.ToolAnnotations{DestructiveHint: yes()}
	if _, err := (conn{}).Check(ctx, in); err == nil || !strings.Contains(err.Error(), "destructive") {
		t.Fatalf("destructive: %v", err)
	}
	if len(f.args) != 1 {
		t.Fatalf("the tool was called %d times", len(f.args))
	}
}

func TestPickAndWhen(t *testing.T) {
	v := map[string]any{"a": map[string]any{"b": []any{map[string]any{"c": "x"}}}}
	if pick(v, "a.b.0.c") != "x" || pick(v, "a.z") != nil || pick(v, "") == nil {
		t.Fatal("pick")
	}
	if when(1795249200.0).IsZero() || when(1795249200000.0).Year() != 2026 || when("2026-11-21T09:00:00Z").Hour() != 9 {
		t.Fatal("when")
	}
	if !later("10", "9") || later("2026-11-20", "2026-11-21") {
		t.Fatal("later")
	}
}

func TestRecipeWritesTheTrace(t *testing.T) {
	old := connectors.Trace
	connectors.Trace = connectors.NewTracer(50)
	defer func() { connectors.Trace = old }()
	f := &fakeMCP{specs: []mcpconn.ToolSpec{{Name: "list_jobs", Annotations: &mcpconn.ToolAnnotations{ReadOnlyHint: yes()}}},
		jobs: []map[string]any{{"id": 1, "done_at": "2026-11-21T09:00:00Z", "prompt": "a cat"}}}
	Service = f
	defer func() { Service = nil }()
	in, _ := instance()
	ctx := context.Background()
	c := conn{}
	// Off: nothing is kept.
	if _, _, err := c.Poll(ctx, in, ""); err != nil {
		t.Fatal(err)
	}
	if got := connectors.Trace.Recent("c1", 0); len(got) != 0 {
		t.Fatalf("written while off: %+v", got)
	}
	connectors.Trace.SetEnabled(func() bool { return true })
	f.jobs = append(f.jobs, map[string]any{"id": 2, "done_at": "2026-11-21T10:00:00Z", "prompt": "a dog"})
	if _, _, err := c.Poll(ctx, in, ""); err != nil {
		t.Fatal(err)
	}
	got := connectors.Trace.Recent("c1", 0)
	if len(got) != 2 {
		t.Fatalf("entries: %+v", got)
	}
	call, poll := string(got[0].Data), string(got[1].Data)
	if !strings.Contains(got[0].Message, "2 items") || !strings.Contains(call, `"since":"2026-11-21T09:00:00Z"`) ||
		!strings.Contains(call, `"answer"`) || !strings.Contains(call, `"ms"`) {
		t.Fatalf("call: %s %s", got[0].Message, call)
	}
	if !strings.Contains(poll, `"new":["generation.done:2"]`) || !strings.Contains(poll, `"cursorBefore":"2026-11-21T09:00:00Z"`) ||
		!strings.Contains(poll, `"cursorAfter":"2026-11-21T10:00:00Z"`) {
		t.Fatalf("poll: %s", poll)
	}
	// A refusal of the guard is written with its reason.
	f.specs[0].Annotations = &mcpconn.ToolAnnotations{DestructiveHint: yes()}
	if _, _, err := c.Poll(ctx, in, ""); err == nil {
		t.Fatal("destructive tool polled")
	}
	last := connectors.Trace.Recent("c1", 1)[0]
	if last.Level != connectors.TraceWarn || !strings.Contains(last.Message, "guard refused") || !strings.Contains(string(last.Data), "destructive") {
		t.Fatalf("guard: %+v %s", last, last.Data)
	}
}

type mentionMCP struct {
	fakeMCP
	reply string
}

func (f *mentionMCP) CallTool(_ context.Context, _, _ string, args json.RawMessage) (json.RawMessage, error) {
	f.args = append(f.args, string(args))
	return json.RawMessage(f.reply), nil
}

func TestMentionCheckpointSurvivesEmptyPageAndFailedPoll(t *testing.T) {
	f := &mentionMCP{fakeMCP: fakeMCP{specs: []mcpconn.ToolSpec{
		{Name: "list_events", Annotations: &mcpconn.ToolAnnotations{ReadOnlyHint: yes()}},
	}}}
	Service = f
	t.Cleanup(func() { Service = nil })
	in, _ := instance()
	in.Config["recipe"] = `{"trigger":"sample.event","tool":"list_events","args":{"cursor":"{{cursor}}"},"items":"items","id":"id","thread":"thread_id","pageCursor":"cursor"}`
	var cursor connectors.Cursor
	poll := func(reply string) ([]connectors.Event, error) {
		f.reply = reply
		events, next, err := (conn{}).Poll(context.Background(), in, cursor)
		if err == nil {
			cursor = next
		}
		return events, err
	}
	if ev, err := poll(`{"structuredContent":{"items":[],"cursor":"opaque/previous"}}`); err != nil || len(ev) != 0 {
		t.Fatalf("initial checkpoint: %v, %v", ev, err)
	}
	for _, invalid := range []string{`{"structuredContent":{"cursor":"80"}}`, `{"structuredContent":{"items":[]}}`} {
		if _, err := poll(invalid); err == nil {
			t.Fatalf("accepted malformed page %s", invalid)
		}
	}
	ev, err := poll(`{"structuredContent":{"items":[{"id":"77","thread_id":"thread"}],"cursor":"opaque/next"}}`)
	if err != nil || len(ev) != 1 || ev[0].Thread != "thread" || f.args[len(f.args)-1] != `{"cursor":"opaque/previous"}` {
		t.Fatalf("delivery: events=%v args=%v err=%v", ev, f.args, err)
	}
	if ev, err := poll(`{"structuredContent":{"items":[],"cursor":"opaque/next"}}`); err != nil || len(ev) != 0 || f.args[len(f.args)-1] != `{"cursor":"opaque/next"}` {
		t.Fatalf("continuation: events=%v args=%v err=%v", ev, f.args, err)
	}
}

func TestFirstPollEmitsUpcomingCalendarEventsAndSkipsPast(t *testing.T) {
	now := time.Now().UTC()
	upcoming1 := now.Add(48 * time.Hour).Format(time.RFC3339)
	upcoming2 := now.Add(96 * time.Hour).Format(time.RFC3339)
	past := now.Add(-48 * time.Hour).Format(time.RFC3339)

	f := &fakeMCP{
		specs: []mcpconn.ToolSpec{{Name: "calendar.list_events", Annotations: &mcpconn.ToolAnnotations{ReadOnlyHint: yes()}}},
		jobs: []map[string]any{
			{"id": "ev-past", "prompt": "Old lecture", "done_at": past},
			{"id": "ev-1", "prompt": "Data Engineering Lecture", "done_at": upcoming1},
			{"id": "ev-2", "prompt": "Algorithms Seminar", "done_at": upcoming2},
		},
	}
	in, _ := instance()
	in.Config["recipe"] = `{"trigger":"meeting.changed","tool":"calendar.list_events","items":"data.jobs","id":"id","at":"done_at","title":"prompt","strategy":"unique-ids","mode":"digest"}`
	ctx := WithMCP(context.Background(), f)
	evs, next, err := (conn{}).Poll(ctx, in, "")
	if err != nil {
		t.Fatalf("first poll err: %v", err)
	}
	if len(evs) != 2 {
		t.Fatalf("expected 2 upcoming events on first poll (past skipped), got %d: %+v", len(evs), evs)
	}
	if evs[0].Title != "Data Engineering Lecture" || evs[0].Facts["initial"] != "true" {
		t.Fatalf("unexpected first upcoming event: %+v", evs[0])
	}
	// Second poll with same snapshot must emit 0 duplicates.
	evs2, _, err := (conn{}).Poll(ctx, in, next)
	if err != nil || len(evs2) != 0 {
		t.Fatalf("second poll should emit 0 duplicates, got %d err=%v", len(evs2), err)
	}
}
