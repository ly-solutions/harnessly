package mcprecipe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// a recipe never loses things in silence.

func TestNewestFirstPagesBeyondTheCeilingAreNotSkipped(t *testing.T) {
	f := &srcMCP{paged: true}
	at := func(i int) string { return fmt.Sprintf("2026-11-28T%02d:%02d:00Z", i/60, i%60) }
	add := func(from, to int) { // newest first
		var fresh []map[string]any
		for i := to - 1; i >= from; i-- {
			fresh = append(fresh, map[string]any{"id": fmt.Sprint("j", i), "at": at(i)})
		}
		f.jobs = append(fresh, f.jobs...)
	}
	add(0, 4)
	Service = f
	defer func() { Service = nil }()
	in, _ := recipeInstance(t, Recipe{Trigger: "job.new", Tool: "list_jobs", Items: "jobs", ID: "id", Cursor: "at",
		Next: &Next{Path: "next", Arg: "page"}})
	poll(t, in) // learns
	add(4, 17)  // 13 new jobs: 7 pages with the old ones, more than one poll reads
	got := map[string]bool{}
	for range 3 {
		for _, ev := range poll(t, in) {
			got[ev.ID] = true
		}
	}
	if len(got) != 13 {
		t.Fatalf("told %d of 13 new jobs: %v", len(got), got)
	}
	poll(t, in) // the last batch was kept: what it learned counts
	var m memo
	_ = in.Load(&m)
	if m.Cursor != at(16) || m.Resume != "" {
		t.Fatalf("cursor %q resume %q after the walk", m.Cursor, m.Resume)
	}
}

func TestEventsNotKeptAreToldAgainKeptOnesNot(t *testing.T) {
	f := &srcMCP{jobs: []map[string]any{{"id": "j1"}}}
	Service = f
	defer func() { Service = nil }()
	in, _ := recipeInstance(t, Recipe{Trigger: "job.new", Tool: "list_jobs", Items: "jobs", ID: "id"})
	poll(t, in)
	kept := testCursor
	f.jobs = append(f.jobs, map[string]any{"id": "j2"})
	evs := poll(t, in)
	if len(evs) != 1 {
		t.Fatalf("new: %+v", evs)
	}
	// The runner did not keep that batch (a failed write, a hub that did not commit the frame): it starts from the
	// cursor it kept before, and the job is told again.
	testCursor = kept
	if evs := poll(t, in); len(evs) != 1 || evs[0].ID != "job.new:j2" {
		t.Fatalf("not kept, not told again: %+v", evs)
	}
	// Kept this time: the next poll starts from its cursor and tells nothing.
	if evs := poll(t, in); len(evs) != 0 {
		t.Fatalf("kept, told again: %+v", evs)
	}
	// A restart whose memo and cursor came from the same commit (the managed path's frame) tells nothing either.
	var m memo
	_ = in.Load(&m)
	raw, _ := json.Marshal(m)
	in2, _ := recipeInstance(t, Recipe{Trigger: "job.new", Tool: "list_jobs", Items: "jobs", ID: "id"})
	in2.Load = func(v any) error { return json.Unmarshal(raw, v) }
	if evs, _, err := (conn{}).Poll(context.Background(), in2, kept); err != nil || len(evs) != 0 {
		t.Fatalf("restart: %v %+v", err, evs)
	}
}

func TestDamagedRecordIsAnErrorNotARelearn(t *testing.T) {
	f := &srcMCP{jobs: []map[string]any{{"id": "j1"}}}
	Service = f
	defer func() { Service = nil }()
	in, _ := recipeInstance(t, Recipe{Trigger: "job.new", Tool: "list_jobs", Items: "jobs", ID: "id"})
	in.Load = func(any) error { return errors.New("unexpected end of JSON input") }
	stored := false
	in.Store = func(any) error { stored = true; return nil }
	_, _, err := (conn{}).Poll(context.Background(), in, "")
	if err == nil || !strings.Contains(err.Error(), "damaged") || stored {
		t.Fatalf("err %v, stored %v", err, stored)
	}
}

func TestSeenKeepsTheNewest(t *testing.T) {
	f := &srcMCP{}
	for i := range seenMax {
		f.jobs = append(f.jobs, map[string]any{"id": fmt.Sprint("old", i)})
	}
	Service = f
	defer func() { Service = nil }()
	in, _ := recipeInstance(t, Recipe{Trigger: "job.new", Tool: "list_jobs", Items: "jobs", ID: "id"})
	poll(t, in)
	// The service now answers the newest 10 first and only 500 old: the old ones it no longer names go first.
	var now []map[string]any
	for i := range 10 {
		now = append(now, map[string]any{"id": fmt.Sprint("new", i)})
	}
	f.jobs = append(now, f.jobs[:500]...)
	if evs := poll(t, in); len(evs) != 10 {
		t.Fatalf("new: %d", len(evs))
	}
	poll(t, in)
	if evs := poll(t, in); len(evs) != 0 {
		t.Fatalf("the newest were forgotten and told again: %d", len(evs))
	}
	var m memo
	_ = in.Load(&m)
	for _, id := range m.Seen[:len(m.Seen)-510] {
		if strings.HasPrefix(id, "new") {
			t.Fatalf("a new id among the dropped first: %v", id)
		}
	}
}

func mcpText(blocks ...string) json.RawMessage {
	var content []map[string]any
	for _, b := range blocks {
		content = append(content, map[string]any{"type": "text", "text": b})
	}
	raw, _ := json.Marshal(map[string]any{"content": content})
	return raw
}

func TestEveryTextBlockOfTheAnswerIsRead(t *testing.T) {
	ids := func(body any) string {
		list, _ := listOf(pick(body, "jobs"))
		var out []string
		for _, v := range list {
			out = append(out, str(pick(v, "id")))
		}
		return strings.Join(out, ",")
	}
	// A sentence before the JSON.
	if b, err := answer(mcpText("Found 2 jobs:", `{"jobs":[{"id":"a"},{"id":"b"}]}`)); err != nil || ids(b) != "a,b" {
		t.Fatalf("prose first: %v %v", b, err)
	}
	// The list in two blocks; the last block's next page wins.
	b, err := answer(mcpText(`{"jobs":[{"id":"a"}],"next":"1"}`, `{"jobs":[{"id":"b"},{"id":"c"}],"next":"2"}`))
	if err != nil || ids(b) != "a,b,c" || str(pick(b, "next")) != "2" {
		t.Fatalf("two blocks: %v %v", b, err)
	}
	// Plain lists in blocks.
	if b, err := answer(mcpText(`[{"id":"a"}]`, `[{"id":"b"}]`)); err != nil || len(b.([]any)) != 2 {
		t.Fatalf("lists: %v %v", b, err)
	}
	// One JSON split across blocks.
	if b, err := answer(mcpText(`{"jobs":[{"id":"a"},`, `{"id":"b"}]}`)); err != nil || ids(b) != "a,b" {
		t.Fatalf("split: %v %v", b, err)
	}
	// No JSON: an error for a recipe, the whole text for a script.
	if _, err := answer(mcpText("just", "words")); err == nil {
		t.Fatal("prose taken as data")
	}
	if b, err := answerOf(mcpText("a,b", "c,d"), true); err != nil || b != "a,b\nc,d" {
		t.Fatalf("text for a script: %q %v", b, err)
	}
}
