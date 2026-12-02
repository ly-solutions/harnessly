package api

import (
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
)

// A recipe's notice is named by its trigger; any other event keeps «type · source».
func TestNoticeTitle(t *testing.T) {
	recipe := eventbus.Event{Type: "feed.item", Source: "mcp-recipe", Facts: map[string]string{"trigger": "generation.done"}}
	if got := noticeTitle(recipe); got != "generation.done" {
		t.Fatalf("recipe: %q", got)
	}
	other := eventbus.Event{Type: "issue.assigned", Source: "youtrack", Facts: map[string]string{"trigger": "x"}}
	if got := noticeTitle(other); got != "issue.assigned · youtrack" {
		t.Fatalf("other: %q", got)
	}
}
