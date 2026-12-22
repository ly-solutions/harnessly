package history

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

var historyTables = []string{"history_conversations", "history_turns", "history_entries", "history_cursors"}

// countWrites counts every row written, changed or removed in the tables from now on. On Postgres a row that was only
// locked counts too (xmax): a lock is written to the log as a change is.
func countWrites(t *testing.T, db *store.DB, tables ...string) func() int {
	t.Helper()
	ctx := context.Background()
	if db.Driver() == store.Postgres {
		rowsOf := func() map[string]bool {
			out := map[string]bool{}
			for _, table := range tables {
				rows, err := db.Query(ctx, `SELECT ctid::text || '/' || xmin::text || '/' || xmax::text FROM `+table)
				if err != nil {
					t.Fatal(err)
				}
				for rows.Next() {
					var v string
					if err := rows.Scan(&v); err != nil {
						t.Fatal(err)
					}
					out[table+v] = true
				}
				rows.Close()
			}
			return out
		}
		before := rowsOf()
		return func() int {
			n, after := 0, rowsOf()
			for k := range after {
				if !before[k] {
					n++
				}
			}
			for k := range before {
				if !after[k] {
					n++
				}
			}
			before = after
			return n
		}
	}
	stmts := []string{`CREATE TABLE IF NOT EXISTS test_writes (what TEXT)`}
	for _, table := range tables {
		for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
			stmts = append(stmts, `CREATE TRIGGER test_`+table+`_`+op+` AFTER `+op+` ON `+table+` BEGIN INSERT INTO test_writes VALUES ('`+table+` `+op+`'); END`)
		}
	}
	for _, s := range stmts {
		if _, err := db.Exec(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	return func() int {
		var n int
		if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM test_writes`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			rows, _ := db.Query(ctx, `SELECT what, COUNT(*) FROM test_writes GROUP BY what`)
			for rows.Next() {
				var what string
				var c int
				_ = rows.Scan(&what, &c)
				t.Logf("%s: %d", what, c)
			}
			rows.Close()
		}
		if _, err := db.Exec(ctx, `DELETE FROM test_writes`); err != nil {
			t.Fatal(err)
		}
		return n
	}
}

// HRN-2077: a deploy makes every machine connect again and send what it sent before. The same history sent twice must
// not write one row the second time, whichever way it comes: pages of the walk, a new baseline, the chat list.
func TestTheSameHistorySentTwiceWritesNothing(t *testing.T) {
	ctx, db := context.Background(), openDB(t)
	long := strings.Repeat("вывод <b> ", 2000)
	tool := func(text string) map[string]any {
		return map[string]any{"id": "tool-1", "turnId": "t1", "at": 12, "rev": 3, "t": "tool", "name": "Bash",
			"output": map[string]any{"text": text, "truncated": nil}}
	}
	running := map[string]any{"startedAt": 50, "status": "running", "id": "t2", "stepCount": 0, "toolCount": 0}
	// as the wire has a turn that goes on, with a null
	open := map[string]any{"id": "t3", "startedAt": 70, "status": "running", "endedAt": nil}
	reset := j(map[string]any{"type": "feed_reset", "turns": []any{turn("t1", 10), running, open},
		"entries": []any{entry("t1", "t1", 10), entry("t2", "t2", 50), tool(long[:4096]),
			map[string]any{"id": "mark", "at": 60, "rev": 1, "t": "notice", "text": "no turn <here>"}},
		"history": map[string]any{"from": ""}, "beforeTurnId": nil})
	list := []json.RawMessage{upsert("tab-a", 4, 10), upsert("tab-b", 1, 20),
		j(map[string]any{"type": "conversation_state", "id": "tab-b", "rev": 2, "state": map[string]any{"k": "running", "a": "<x>"}}),
		j(map[string]any{"type": "conversation_seen", "id": "tab-b", "rev": 2, "seenAt": 77})}
	feed := []json.RawMessage{reset,
		j(map[string]any{"type": "step", "entry": tool(long), "counts": map[string]any{"toolCount": 1, "stepCount": 1}}),
		j(map[string]any{"type": "step", "entry": entry("t2", "t2", 50), "counts": map[string]any{"toolCount": 2, "stepCount": 5}})}
	send := func() {
		t.Helper()
		for ch, events := range map[string][]json.RawMessage{"convs": list, "conv:tab-a": feed} {
			if err := ApplyBackfill(ctx, db, mine, hubproto.HistoryBackfill{Ch: ch, Events: events}, now); err != nil {
				t.Fatal(err)
			}
			f := live(ch, 1, events...)
			f.Reset = true // a new baseline of the same epoch: applied whole, whatever the cursor says
			if _, err := ApplyFrame(ctx, db, mine, f, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	send()
	version, _ := ListVersion(ctx, db, "u-sergey")
	page := func() string {
		t.Helper()
		p, err := Read(ctx, db, "u-sergey", "tab-a", []string{"m-1"}, "", 33)
		if err != nil || len(p.Entries) != 4 {
			t.Fatalf("%d entries, %v", len(p.Entries), err)
		}
		return string(j(p))
	}
	was := page()
	writes := countWrites(t, db, historyTables...)

	// What the machine holds at rest: the chat as it is now, sent again.
	resend := func(ch string, events ...json.RawMessage) {
		t.Helper()
		if err := ApplyBackfill(ctx, db, mine, hubproto.HistoryBackfill{Ch: ch, Events: events}, now); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		current := map[string]any{"id": "tab-b", "rev": 2, "title": "chat tab-b", "lastPromptAt": 20, "seenAt": 77, "state": map[string]any{"k": "running", "a": "<x>"}}
		resend("convs", upsert("tab-a", 4, 10), j(map[string]any{"type": "conversation_upsert", "conv": current}), list[2], list[3])
		running["toolCount"], running["stepCount"] = 2, 5
		again := j(map[string]any{"type": "feed_reset", "turns": []any{turn("t1", 10), running, open},
			"entries": []any{entry("t1", "t1", 10), entry("t2", "t2", 50), tool(long[:4096]),
				map[string]any{"id": "mark", "at": 60, "rev": 1, "t": "notice", "text": "no turn <here>"}},
			"history": map[string]any{"from": ""}, "beforeTurnId": nil})
		resend("conv:tab-a", again, feed[1], feed[2])
		f := live("conv:tab-a", 1, again, feed[1], feed[2])
		f.Reset = true
		if _, err := ApplyFrame(ctx, db, mine, f, now); err != nil {
			t.Fatal(err)
		}
	}
	if n := writes(); n != 0 {
		t.Errorf("the same history sent again wrote %d rows", n)
	}
	if v, _ := ListVersion(ctx, db, "u-sergey"); v != version {
		t.Errorf("the list changed: %s, was %s", v, version)
	}
	if got := page(); got != was {
		t.Errorf("the page changed:\n%s\n%s", got, was)
	}

	// An earlier revision and an earlier state of an ended turn are not written either; a new one is, once.
	older := entry("t1", "t1", 10)
	older["rev"], older["text"] = 0, "old"
	resend("conv:tab-a", j(map[string]any{"type": "entry_update", "entry": older}),
		j(map[string]any{"type": "turn_started", "turn": map[string]any{"id": "t1", "startedAt": 10, "status": "running"}}))
	if n := writes(); n != 0 {
		t.Errorf("an earlier state wrote %d rows", n)
	}
	fixed := entry("t1", "t1", 10)
	fixed["text"] = "edited in place" // the same revision with another body still wins, as before
	resend("conv:tab-a", j(map[string]any{"type": "entry_update", "entry": fixed}))
	if n := writes(); n == 0 || !strings.Contains(page(), "edited in place") {
		t.Errorf("a change was not stored (%d writes)", n)
	}
}
