package history

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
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

// a deploy makes every machine connect again and send what it sent before. The same history sent twice must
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
	version, _ := ListVersionFiltered(ctx, db, "u-sergey", true)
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
	if v, _ := ListVersionFiltered(ctx, db, "u-sergey", true); v != version {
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

// entryQueries counts SQL statements on the real transaction. countWrites counts the
// rows touched independently, so a single rewrite of a whole page cannot pass as cheap.
type entryQueries struct {
	store.Q
	reads, writes int
}

func (q *entryQueries) QueryRow(ctx context.Context, query string, args ...any) *sql.Row {
	q.reads++
	return q.Q.QueryRow(ctx, query, args...)
}

func (q *entryQueries) Query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	q.reads++
	return q.Q.Query(ctx, query, args...)
}

func (q *entryQueries) Exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	q.writes++
	return q.Q.Exec(ctx, query, args...)
}

func TestEntryPageQueriesAndOrder(t *testing.T) {
	ctx, db := context.Background(), openDB(t)
	const conv = "tab-batch"
	page := make([]json.RawMessage, 205)
	for i := range page {
		e := entry(fmt.Sprint(i), "t", 10) // equal times: ord must be the wire order
		if i%2 == 0 {
			delete(e, "turnId")
		}
		page[i] = j(e)
	}
	send := func(single bool, entries []json.RawMessage, reads, writes int) {
		t.Helper()
		var q entryQueries
		err := db.Tx(ctx, func(s store.Store) error {
			q.Q = s.Q()
			if !single {
				return storeEntries(ctx, &q, mine, conv, entries...)
			}
			for _, e := range entries {
				if err := storeEntries(ctx, &q, mine, conv, e); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%d entries, single=%v: %d reads, %d writes", len(entries), single, q.reads, q.writes)
		if q.reads != reads || q.writes != writes {
			t.Fatalf("want %d reads, %d writes", reads, writes)
		}
	}
	send(false, page, 3, 3)
	writes := countWrites(t, db, "history_entries")
	send(true, page, len(page), 0)
	send(false, page, 3, 0)
	if n := writes(); n != 0 {
		t.Fatalf("replay changed %d rows", n)
	}

	// The first two copies of 1 disagree at the same revision. The second restores
	// the original, so comparing both with a snapshot taken before the first loses it.
	edited := entry("1", "t", 10)
	edited["text"] = "temporary"
	newer := entry("3", "t", 10)
	newer["rev"], newer["text"] = 2, "newer"
	send(false, []json.RawMessage{j(edited), page[2], page[1], j(newer), page[3], nil}, 3, 2)
	page[3] = j(newer)
	send(false, page, 3, 0)

	rows, err := db.Query(ctx, `SELECT body FROM history_entries WHERE machine_id = ? AND conv_id = ? ORDER BY ord`, mine.MachineID, conv)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			t.Fatal(err)
		}
		if n >= len(page) || body != string(page[n]) {
			t.Fatalf("entry at %d: %s", n, body)
		}
		n++
	}
	if err := rows.Err(); err != nil || n != len(page) {
		t.Fatalf("%d rows: %v", n, err)
	}
}

func TestLiveNullEndFollowsCountsWithoutRevivingEndedTurns(t *testing.T) {
	ctx, db := context.Background(), openDB(t)
	const conv = "tab-live"
	open := j(map[string]any{"id": "t1", "startedAt": 10, "status": "live", "endedAt": nil})
	send := func(raw json.RawMessage, steps int64) {
		t.Helper()
		if err := db.Tx(ctx, func(s store.Store) error {
			if err := storeTurn(ctx, s.Q(), mine, conv, raw); err != nil {
				return err
			}
			return bumpCounts(ctx, s.Q(), mine, conv, "t1", 1, steps)
		}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(status string, steps int64) {
		t.Helper()
		var end sql.NullInt64
		var b string
		if err := db.QueryRow(ctx, `SELECT ended_ms, body FROM history_turns WHERE machine_id = ? AND conv_id = ? AND turn_id = 't1'`,
			mine.MachineID, conv).Scan(&end, &b); err != nil {
			t.Fatal(err)
		}
		body, _ := object(json.RawMessage(b))
		got, _ := num(body["stepCount"])
		state, _ := str(body["status"])
		if got != steps || state != status || end.Valid != (status == "done") {
			t.Fatalf("want %s with %d steps, got %s, end %+v", status, steps, b, end)
		}
	}
	send(open, 2)
	check("live", 2)
	// Replay a row written by an older hub.
	if _, err := db.Exec(ctx, `UPDATE history_turns SET ended_ms = 0 WHERE machine_id = ? AND conv_id = ?`, mine.MachineID, conv); err != nil {
		t.Fatal(err)
	}
	send(open, 3)
	check("live", 3)
	done := turn("t1", 10)
	done["stepCount"] = 4
	send(j(done), 5)
	send(open, 6)
	check("done", 4)
}
