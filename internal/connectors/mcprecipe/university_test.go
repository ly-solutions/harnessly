package mcprecipe

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
)

// The university connectors of HRN-1846 on fixtures: hse-mcp's hse_changes (an ack source) and the Mattermost API of
// Time (posts by since). The answers are shaped as the services answer (hse-mcp 0.1.2 dist/services/changes/client.js,
// Mattermost API v4 GET /channels/{id}/posts).

// hseFake keeps hse_changes' journal: events get a growing seq, a call returns the ones after the acknowledged seq and
// its ackSeq, and ack=<seq> moves the acknowledged seq only when that seq was issued (client.js:159-176).
type hseFake struct {
	journal []map[string]any
	seen    float64
	issued  map[float64]bool
	acks    []any
}

func (f *hseFake) add(scope, kind, title string) {
	f.journal = append(f.journal, map[string]any{"seq": float64(len(f.journal) + 1), "at": "2026-11-28T09:00:00Z",
		"scope": scope, "type": "added", "kind": kind, "title": title})
}

func (f *hseFake) List() ([]mcpconn.Server, error) {
	return []mcpconn.Server{{ID: "h1", Slug: "hse", Name: "ВШЭ", Transport: mcpconn.Stdio}}, nil
}

func (f *hseFake) ToolSpecs(context.Context, string) ([]mcpconn.ToolSpec, error) {
	return []mcpconn.ToolSpec{{Name: "hse_changes", Annotations: &mcpconn.ToolAnnotations{ReadOnlyHint: yes()}}}, nil
}

func (f *hseFake) CallTool(_ context.Context, _, tool string, args json.RawMessage) (json.RawMessage, error) {
	var a map[string]any
	_ = json.Unmarshal(args, &a)
	f.acks = append(f.acks, a["ack"])
	if n, ok := a["ack"].(float64); ok && f.issued[n] {
		f.seen = n
	}
	var out []map[string]any
	for _, e := range f.journal {
		if e["seq"].(float64) > f.seen {
			out = append(out, e)
		}
	}
	var ackSeq any
	if len(out) > 0 {
		s := out[len(out)-1]["seq"].(float64)
		f.issued[s], ackSeq = true, s
	}
	body, _ := json.Marshal(map[string]any{"changes": out, "ackSeq": ackSeq, "persisted": len(out) > 0})
	return json.Marshal(map[string]any{"structuredContent": json.RawMessage(body)})
}

var hseRecipe = Recipe{Trigger: "hse.change", Tool: "hse_changes", Args: map[string]any{"ack": "{{cursor:number}}"},
	Items: "changes", ID: "seq", At: "at", Title: "title", Cursor: "seq", Ack: true, Facts: []string{"scope", "type", "kind"}}

func TestHSEChangesAcksOnlyTheBatchBefore(t *testing.T) {
	f := &hseFake{issued: map[float64]bool{}}
	Service = f
	defer func() { Service = nil }()
	in, _ := recipeInstance(t, hseRecipe)
	in.Config["server"] = "hse"
	if !(conn{}).Acks(in) {
		t.Fatal("a recipe with ack is an ack source")
	}
	ctx := context.Background()
	// The first poll learns what is there.
	f.add("deadlines", "assign", "ДЗ 1")
	evs, cur, err := (conn{}).Poll(ctx, in, "")
	if err != nil || len(evs) != 0 || cur != "1" {
		t.Fatalf("first: %v %+v %q", err, evs, cur)
	}
	f.add("grades", "grade", "Оценка за КР")
	f.add("schedule", "lesson", "Пара перенесена")
	evs, next, err := (conn{}).Poll(ctx, in, cur)
	if err != nil || len(evs) != 2 || next != "3" || evs[0].Facts["scope"] != "grades" {
		t.Fatalf("second: %v %+v %q", err, evs, next)
	}
	// The poll acknowledged only what the poll before returned (seq 1), not the batch it just got.
	if f.seen != 1 || f.acks[1] != float64(1) {
		t.Fatalf("acknowledged %v, acks %v", f.seen, f.acks)
	}
	// The batch was not taken (the runtime stopped before the commit): the cursor it kept is still 1, the service
	// gives the same things again, and they are the same events — their fingerprints drop them at the runner.
	again, _, err := (conn{}).Poll(ctx, in, cur)
	if err != nil || len(again) != 2 || again[0].ID != evs[0].ID {
		t.Fatalf("repeat: %v %+v", err, again)
	}
	// Taken: the next poll acknowledges seq 3 and nothing comes back.
	evs, _, err = (conn{}).Poll(ctx, in, next)
	if err != nil || len(evs) != 0 || f.seen != 3 {
		t.Fatalf("after ack: %v %+v seen %v", err, evs, f.seen)
	}
	if err := (Recipe{Trigger: "a.b", Tool: "t", ID: "id", Ack: true}).check(); err == nil {
		t.Fatal("an ack recipe without a cursor passed")
	}
}

// mmFake is Time's Mattermost API: GET /channels/{id}/posts?since=<ms> answers {order, posts: {id: post}}.
type mmFake struct {
	posts  []map[string]any
	status int
	gets   []mcpconn.APIRequest
}

func (f *mmFake) List() ([]mcpconn.Server, error) {
	return []mcpconn.Server{{ID: "m1", Slug: "time", Name: "Time ЦУ", Transport: mcpconn.API}}, nil
}
func (f *mmFake) ToolSpecs(context.Context, string) ([]mcpconn.ToolSpec, error) { return nil, nil }
func (f *mmFake) CallTool(context.Context, string, string, json.RawMessage) (json.RawMessage, error) {
	return nil, nil
}

func (f *mmFake) CallAPI(_ context.Context, _ string, in mcpconn.APIRequest) (mcpconn.APIAnswer, error) {
	f.gets = append(f.gets, in)
	if f.status != 0 {
		return mcpconn.APIAnswer{Status: f.status, Body: []byte(`{"id":"api.context.session_expired.app_error","status_code":401}`)}, nil
	}
	since := in.Query["since"]
	order, posts := []string{}, map[string]any{}
	for _, p := range f.posts {
		if since == "" || p["create_at"].(float64) > mustFloat(since) {
			order = append(order, p["id"].(string))
			posts[p["id"].(string)] = p
		}
	}
	body, _ := json.Marshal(map[string]any{"order": order, "posts": posts})
	return mcpconn.APIAnswer{Status: 200, ContentType: "application/json", Body: body}, nil
}

func mustFloat(s string) float64 {
	var f float64
	_ = json.Unmarshal([]byte(s), &f)
	return f
}

func TestTimeDirectChatBySince(t *testing.T) {
	f := &mmFake{posts: []map[string]any{{"id": "p1", "create_at": float64(1764300000000), "user_id": "u-volch", "message": "Привет", "channel_id": "dm1"}}}
	Service = f
	defer func() { Service = nil }()
	in, _ := recipeInstance(t, Recipe{Trigger: "message.new", Path: "/channels/dm1/posts", Query: map[string]string{"since": "{{cursor}}"},
		Items: "posts", ID: "id", At: "create_at", Actor: "user_id", Title: "message", Thread: "channel_id", Cursor: "create_at", Every: "1m"})
	in.Config["server"] = "time"
	ctx := context.Background()
	evs, cur, err := (conn{}).Poll(ctx, in, "")
	if err != nil || len(evs) != 0 {
		t.Fatalf("first: %v %+v", err, evs)
	}
	f.posts = append(f.posts, map[string]any{"id": "p2", "create_at": float64(1764300060000), "user_id": "u-volch", "message": "Ты тут?", "channel_id": "dm1"})
	evs, cur2, err := (conn{}).Poll(ctx, in, cur)
	if err != nil || len(evs) != 1 || evs[0].Facts["trigger"] != "message.new" || !strings.Contains(evs[0].Title, "Ты тут?") {
		t.Fatalf("second: %v %+v", err, evs)
	}
	if got := f.gets[len(f.gets)-1].Query["since"]; got != "1764300000000" {
		t.Fatalf("since %q", got)
	}
	// Again from the same cursor (a restart before the batch was kept): the same post is the same event id.
	again, _, _ := (conn{}).Poll(ctx, in, cur)
	if len(again) == 1 && again[0].ID != evs[0].ID {
		t.Fatalf("repeat changed the id: %+v vs %+v", again, evs)
	}
	// The session cookie ran out: the poll says to sign in again, not «did not answer».
	f.status = 401
	if _, _, err := (conn{}).Poll(ctx, in, cur2); err == nil || !strings.Contains(connectors.Say(err), "sign in again") {
		t.Fatalf("401: %v", err)
	}
	for _, g := range f.gets {
		if g.Method != "GET" {
			t.Fatalf("a recipe wrote: %+v", g)
		}
	}
}
