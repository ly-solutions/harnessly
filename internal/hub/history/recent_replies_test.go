package history

import (
	"fmt"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store/storetest"
)

func TestRecentOwnerRepliesSelectsBeforeRanking(t *testing.T) {
	ctx, db := t.Context(), storetest.Open(t)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	chat := func(machine, id, owner string) {
		t.Helper()
		exec(`INSERT INTO history_conversations(machine_id,conv_id,owner_id,record,last_activity_ms,updated_at)
			VALUES (?,?,?,'{"title":"render$"}',2000,2000)`, machine, id, owner)
	}
	entry := func(machine, chat, role, id string, ms int) {
		t.Helper()
		exec(`INSERT INTO history_entries(machine_id,conv_id,entry_id,turn_id,kind,at_ms,ord,body)
			VALUES (?,?,?,?,?,?,?,'{"text":"render$ in a browser"}')`, machine, chat, id, id, role, ms, ms)
	}
	chat("mine", "diagnosis", "owner")
	entry("mine", "diagnosis", "say", "verified", 1000)
	entry("mine", "diagnosis", "user", "newer-question", 1999)
	chat("mine", "status", "owner")
	entry("mine", "status", "assistant", "progress", 2000)
	entry("mine", "status", "assistant", "future", 2001)
	chat("mine", "old", "owner")
	entry("mine", "old", "say", "stale", 999)
	chat("mine", "title", "owner")
	chat("mine", "hidden", "owner")
	entry("mine", "hidden", "say", "retired", 1500)
	exec(`INSERT INTO history_turns(machine_id,conv_id,turn_id,started_ms,status,body,left_after)
		VALUES ('mine','hidden','retired',1500,'done','{}',1600)`)
	chat("mine", "deleted", "owner")
	entry("mine", "deleted", "say", "gone", 1800)
	exec(`UPDATE history_conversations SET deleted_at=1900 WHERE conv_id='deleted'`)
	chat("mine", "other-owner", "other")
	entry("mine", "other-owner", "assistant", "other", 1650)
	chat("other", "other-machine", "owner")
	entry("other", "other-machine", "say", "remote", 1700)
	chat("mine", "tool", "owner")
	entry("mine", "tool", "tool", "metadata", 1650)
	// Five newer questions and title matches occupy the old top five.
	for i := range 6 {
		id := fmt.Sprintf("question-%d", i)
		chat("mine", id, "owner")
		entry("mine", id, "user", "unsolved", 2000)
	}
	ordinary, err := SearchScoped(ctx, db, "owner", []string{"mine"}, nil, "render$", "mine", 5)
	if err != nil || len(ordinary.Hits) != 5 {
		t.Fatal(ordinary, err)
	}
	for _, h := range ordinary.Hits {
		if h.EntryID == "verified" || h.EntryID == "progress" {
			t.Fatal("unexpected ordinary search fixture", h)
		}
	}
	from, end := time.UnixMilli(1000), time.UnixMilli(2000)
	hits, err := RecentOwnerReplies(ctx, db, "owner", []string{"mine"}, "render$", from, end)
	if err != nil || len(hits) != 2 || hits[0].EntryID != "progress" || hits[1].EntryID != "verified" {
		t.Fatal(hits, err)
	}
	for _, h := range hits {
		if h.OwnerID != "owner" || h.MachineID != "mine" || h.Title != "" || h.Shared {
			t.Fatal("wrong visibility", h)
		}
	}
	empty, err := RecentOwnerReplies(ctx, db, "owner", nil, "render$", from, end)
	if err != nil || len(empty) != 0 {
		t.Fatal("no machines must mean no results", empty, err)
	}
}
