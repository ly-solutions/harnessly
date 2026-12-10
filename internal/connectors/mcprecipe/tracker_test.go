package mcprecipe

import (
	"testing"
	"time"
)

// A tracker's news says what it is about and when it came: its headline stays at the machine (the
// envelope has no text: the worker reads it by the ref), the facts of nested fields reach the journal under a key it takes, a clock without a zone does not put the news hours ahead.
func TestTrackerNewsIsReadable(t *testing.T) {
	now := time.Now().UTC()
	local := now.Add(3 * time.Hour).Format("2006-01-02 15:04:05")
	fields := map[string]any{"State": "New"}
	f := &srcMCP{jobs: []map[string]any{{"id": "OPS-0", "summary": "old", "updatedAt": local, "customFields": fields}}}
	Service = f
	defer func() { Service = nil }()
	in, _ := recipeInstance(t, Recipe{Trigger: "issue.assigned", Tool: "list_jobs", Items: "jobs", ID: "id", At: "updatedAt", Title: "summary",
		Watch: []string{"customFields.State"}, Facts: []string{"customFields.State"}})
	poll(t, in)
	f.jobs = append(f.jobs, map[string]any{"id": "OPS-1", "summary": "Бэкап стоит", "updatedAt": local, "customFields": map[string]any{"State": "New"}})
	evs := poll(t, in)
	if len(evs) != 1 || evs[0].Text != "" || evs[0].Facts["customFields_State"] != "New" {
		t.Fatalf("new: %+v", evs)
	}
	if d := time.Since(evs[0].At); d < -time.Minute || d > time.Hour {
		t.Fatalf("the news is %s old", d)
	}
	f.jobs[1]["customFields"] = map[string]any{"State": "Done"}
	evs = poll(t, in)
	if len(evs) != 1 || evs[0].Facts["customFields_State"] != "New → Done" || evs[0].Text != "" {
		t.Fatalf("changed: %+v", evs)
	}
}

func TestSeenTimeLeavesTheFutureOfAMeeting(t *testing.T) {
	now := time.Now().UTC()
	soon := now.Add(3 * time.Hour)
	if got := seenTime(Recipe{Trigger: "meeting.new", Tool: "list_events"}, soon, now); !got.Equal(soon) {
		t.Fatalf("a meeting moved to %s", got)
	}
	if got := seenTime(Recipe{Trigger: "issue.assigned", Tool: "search_issues"}, soon, now); !got.Equal(now) {
		t.Fatalf("a task is still ahead: %s", got)
	}
}
