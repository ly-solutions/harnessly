package proxy

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hub/store/storetest"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

type desktopReads struct {
	store.Q
	count        int
	beforeSecond func()
}

func (q *desktopReads) Query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	q.count++
	if q.count == 2 && q.beforeSecond != nil {
		q.beforeSecond()
	}
	return q.Q.Query(ctx, query, args...)
}

func TestDesktopResultsIgnoreReplacedAnswersAndRewoundArtifacts(t *testing.T) {
	ctx, db := t.Context(), storetest.Open(t)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	var chats []hubproto.DesktopChat
	var completed []desktopTurn
	for i, id := range []string{"removed", "rewound", "replaced", "artifact"} {
		chats = append(chats, hubproto.DesktopChat{MachineID: "m", ConversationID: id})
		completed = append(completed, desktopTurn{index: i, turn: "t"})
		exec(`INSERT INTO history_conversations (machine_id, conv_id, owner_id, updated_at) VALUES ('m', ?, 'u', 1)`, id)
		exec(`INSERT INTO history_turns (machine_id, conv_id, turn_id, started_ms, ended_ms, status, body)
			VALUES ('m', ?, 't', 1, 2, 'done', '{"answerEntryId":"a","outputs":[{"kind":"doc","title":"Report"}]}')`, id)
		if id != "artifact" {
			exec(`INSERT INTO history_entries (machine_id, conv_id, turn_id, entry_id, at_ms, kind, ord, body)
				VALUES ('m', ?, 't', 'a', 2, 'say', 1, '{"md":"old"}')`, id)
		}
	}
	q := &desktopReads{Q: db, beforeSecond: func() {
		exec(`UPDATE history_conversations SET deleted_at = 3 WHERE conv_id = 'removed'`)
		exec(`UPDATE history_turns SET left_after = 'earlier' WHERE conv_id = 'rewound'`)
		exec(`UPDATE history_turns SET body = '{"answerEntryId":"b"}' WHERE conv_id = 'replaced'`)
	}}
	if err := fillDesktopResults(ctx, q, "u", chats, completed); err != nil {
		t.Fatal(err)
	}
	for _, c := range chats[:3] {
		if c.Result != nil {
			t.Fatalf("stale result for %q: %+v", c.ConversationID, c.Result)
		}
	}
	if got := chats[3].Result; got == nil || got.Answer != "" || len(got.Artifacts) != 1 || got.Artifacts[0].Title != "Report" {
		t.Fatalf("artifact-only turn: %+v", got)
	}
}

func (q *desktopReads) QueryRow(ctx context.Context, query string, args ...any) *sql.Row {
	q.count++
	return q.Q.QueryRow(ctx, query, args...)
}

func TestDesktopResultsBatchAndIsolateCompletedAnswers(t *testing.T) {
	db := storetest.Open(t)
	ctx := t.Context()
	chats := make([]hubproto.DesktopChat, 64)
	var completed []desktopTurn
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	for i := range chats {
		// Adjacent machines share all three IDs. Keep the feed in reverse order.
		pos := len(chats) - i - 1
		m, c := fmt.Sprintf("m%d", i%2), fmt.Sprintf("tab-%d", i/2)
		chats[pos] = hubproto.DesktopChat{MachineID: m, ConversationID: c}
		completed = append(completed, desktopTurn{index: pos, turn: "t"})
		owner, turn, kind := "owner", "t", "say"
		var deleted, left any
		var end any = 2
		switch i {
		case 0:
			owner = "other"
		case 1:
			deleted = 3
		case 2:
			left = "previous"
		case 3:
			end = nil
		case 4:
			turn = "another"
		case 5:
			kind = "think"
		}
		exec(`INSERT INTO history_conversations (machine_id, conv_id, owner_id, deleted_at, updated_at)
			VALUES (?, ?, ?, ?, 1)`, m, c, owner, deleted)
		exec(`INSERT INTO history_turns (machine_id, conv_id, turn_id, started_ms, ended_ms, status, body, left_after)
			VALUES (?, ?, 't', 1, ?, 'done', '{"answerEntryId":"a"}', ?)`, m, c, end, left)
		body := fmt.Sprintf(`{"md":"  %02d%s  "}`, i, strings.Repeat("я", 610))
		exec(`INSERT INTO history_entries (machine_id, conv_id, turn_id, entry_id, at_ms, kind, ord, body)
			VALUES (?, ?, ?, 'a', 2, ?, 1, ?)`, m, c, turn, kind, body)
	}
	reads := &desktopReads{Q: db}
	if err := fillDesktopResults(ctx, reads, "owner", chats, nil); err != nil || reads.count != 0 {
		t.Fatalf("no completed turns: %d reads, %v", reads.count, err)
	}
	if err := fillDesktopResults(ctx, reads, "owner", chats, completed); err != nil || reads.count != 2 {
		t.Fatalf("64 completed turns: %d reads, %v", reads.count, err)
	}
	for i, k := range completed {
		got := chats[k.index].Result
		if i < 6 {
			if got != nil {
				t.Fatalf("unexpected result for %d", i)
			}
		} else if got == nil || got.Answer != fmt.Sprintf("%02d%s", i, strings.Repeat("я", 598)) {
			t.Fatalf("wrong result for %d", i)
		}
	}
}
