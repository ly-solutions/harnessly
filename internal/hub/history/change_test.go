package history

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// Put a write from a second link exactly between the read and update, on
// either database, without having to depend on a particular scheduling order.
type interleavedUpdate struct {
	store.Q
	write func()
}

func (q interleavedUpdate) Exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if strings.HasPrefix(query, "UPDATE history_conversations SET record") {
		q.write()
	}
	return q.Q.Exec(ctx, query, args...)
}

func TestFullRecordRechecksConcurrentReadMark(t *testing.T) {
	// Force both the revision-changing race and an update to only the
	// document: matching rev alone misses the second one.
	for _, initial := range []int64{1, 2} {
		t.Run(map[int64]string{1: "new-revision", 2: "same-revision"}[initial], func(t *testing.T) {
			ctx, db := t.Context(), openDB(t)
			const id = "tab-full"
			before := conv(id, initial, 10)
			before["seenAt"] = 10
			if err := upsertConversation(ctx, db, mine, j(before), 1, now); err != nil {
				t.Fatal(err)
			}
			next := conv(id, 2, 20)
			next["seenAt"], next["title"] = 10, "new title"
			next["state"] = map[string]any{"k": "working"}
			seen := obj{"id": j(id), "rev": j(2), "seenAt": j(77)}
			race := interleavedUpdate{Q: db, write: func() {
				if err := changeConversation(ctx, db, mine, "conversation_seen", seen, 2, now); err != nil {
					t.Fatal(err)
				}
			}}
			if err := upsertConversation(ctx, race, mine, j(next), 0, now); !errors.Is(err, store.ErrConflict) {
				t.Fatalf("missed conflict: %v", err)
			}
			save := func() {
				t.Helper()
				if err := upsertConversation(ctx, db, mine, j(next), 0, now); err != nil {
					t.Fatal(err)
				}
			}
			check := func(rev, mark int) {
				t.Helper()
				_, raw, _, err := head(ctx, db, mine.UserID, id, []string{mine.MachineID})
				var got struct {
					Rev    int
					SeenAt *int
					Title  string
					State  struct{ K string }
				}
				if err != nil || json.Unmarshal(raw, &got) != nil || got.Rev != rev || got.SeenAt == nil ||
					*got.SeenAt != mark || got.Title != "new title" || got.State.K != "working" {
					t.Fatalf("record %s, error %v", raw, err)
				}
			}
			save()
			check(2, 77)
			writes := countWrites(t, db, "history_conversations")
			save()
			delete(next, "seenAt")
			save()
			seen["seenAt"] = j(1)
			if err := changeConversation(ctx, db, mine, "conversation_seen", seen, 0, now); err != nil {
				t.Fatal(err)
			}
			check(2, 77)
			if n := writes(); n != 0 {
				t.Fatalf("stale repeats wrote %d rows", n)
			}
			// A later explicit record can mark the chat unread. Never take
			// the maximum across different revisions.
			next["rev"], next["seenAt"] = 3, 0
			save()
			check(3, 0)
			seen["rev"], seen["seenAt"] = j(4), j(50)
			if err := changeConversation(ctx, db, mine, "conversation_seen", seen, 4, now); err != nil {
				t.Fatal(err)
			}
			seen["rev"], seen["seenAt"] = j(5), j(2)
			if err := changeConversation(ctx, db, mine, "conversation_seen", seen, 5, now); err != nil {
				t.Fatal(err)
			}
			check(5, 2)
		})
	}
}

func TestChatStateMergesWithConcurrentReadMark(t *testing.T) {
	ctx, db := t.Context(), openDB(t)
	for _, newer := range []bool{false, true} {
		id := "tab-same"
		seenRev := 2
		if newer {
			id, seenRev = "tab-new", 3
		}
		if err := upsertConversation(ctx, db, mine, j(conv(id, 1, 10)), 1, now); err != nil {
			t.Fatal(err)
		}
		state := obj{"id": j(id), "rev": j(2), "state": j(map[string]string{"k": "working"})}
		seen := obj{"id": j(id), "rev": j(seenRev), "seenAt": j(11)}
		race := interleavedUpdate{Q: db, write: func() {
			if err := changeConversation(ctx, db, mine, "conversation_seen", seen, 2, now); err != nil {
				t.Fatal(err)
			}
		}}
		if err := changeConversation(ctx, race, mine, "conversation_state", state, 3, now); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("concurrent read mark was not detected: %v", err)
		}
		if err := changeConversation(ctx, db, mine, "conversation_state", state, 3, now); err != nil {
			t.Fatal(err)
		}
		_, record, _, err := head(ctx, db, mine.UserID, id, []string{mine.MachineID})
		var got struct {
			Rev, SeenAt int
			State       struct{ K string }
		}
		if err != nil || json.Unmarshal(record, &got) != nil || got.SeenAt != 11 || got.Rev != seenRev ||
			(newer && got.State.K != "idle") || (!newer && got.State.K != "working") {
			t.Fatalf("lost an update: %s, %v", record, err)
		}
	}
}

func TestChatStateReadFailureIsNotAcknowledged(t *testing.T) {
	db := openDB(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	seen := obj{"id": j("tab-a"), "rev": j(2), "seenAt": j(11)}
	if err := changeConversation(ctx, db, mine, "conversation_seen", seen, 2, now); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled read: %v", err)
	}
}
