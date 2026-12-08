package dot

import (
	"context"
	"fmt"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func TestReadCursorBelongsToPersonAndOnlyMovesForward(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	if err := s.d.DB.S().CreateUser(ctx, &store.User{ID: "u2", Email: "bob@example.com"}); err != nil {
		t.Fatal(err)
	}
	for _, message := range []Message{
		{ID: "a", UserID: "u1", CreatedAt: 100},
		{ID: "b", UserID: "u1", CreatedAt: 100},
		{ID: "c", UserID: "u1", CreatedAt: 200, ThreadID: "b"},
		{ID: "d", UserID: "u2", CreatedAt: 300},
	} {
		message.Role = RoleDot
		message.Body = "Message"
		if _, err := s.AppendMessage(ctx, message); err != nil {
			t.Fatal(err)
		}
	}
	if _, cursor, err := s.feedSettings(ctx, "u1"); err != nil || cursor != nil {
		t.Fatalf("opening the feed set a cursor: %v, %v", cursor, err)
	}
	if err := s.SetPaused(ctx, "u1", true); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"b", "a", "b"} {
		if err := s.markRead(ctx, "u1", id, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"c", "d", "unknown"} {
		if err := s.markRead(ctx, "u1", id, nil); err == nil {
			t.Fatalf("accepted non-feed message %q", id)
		}
	}
	paused, cursor, err := s.feedSettings(ctx, "u1")
	if err != nil || !paused || cursor == nil || *cursor != (readCursor{ID: "b", CreatedAt: 100}) {
		t.Fatalf("feed settings: %v, %v, %v", paused, cursor, err)
	}
	if _, cursor, err := s.feedSettings(ctx, "u2"); err != nil || cursor != nil {
		t.Fatalf("changed another user's cursor: %v, %v", cursor, err)
	}
}

func TestFeedOpensAtEarliestUnreadBeyondRecentWindow(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	for i := 1; i <= 105; i++ {
		msg := Message{
			ID: fmt.Sprintf("message-%03d", i), UserID: "u1", Role: RoleDot,
			Body: "Message", CreatedAt: int64(i),
		}
		if _, err := s.AppendMessage(ctx, msg); err != nil {
			t.Fatal(err)
		}
	}
	cursor := &readCursor{ID: "message-001", CreatedAt: 1}
	msgs, from, after, err := s.feedMessages(ctx, "u1", cursor, "", false)
	if err != nil || len(msgs) != maxMessagesOut || from != "message-002" || msgs[0].ID != from || after != 4 {
		t.Fatalf("opening window: len=%d from=%q unread after=%d err=%v", len(msgs), from, after, err)
	}
	last := msgs[len(msgs)-1].ID
	msgs, from, after, err = s.feedMessages(ctx, "u1", cursor, last, false)
	if err != nil || len(msgs) != 5 || from != last || after != 0 || msgs[4].ID != "message-105" {
		t.Fatalf("next window: len=%d from=%q unread after=%d err=%v", len(msgs), from, after, err)
	}
	msgs, from, after, err = s.feedMessages(ctx, "u1", cursor, "", true)
	if err != nil || len(msgs) != maxMessagesOut || from != "" || after != 0 || msgs[0].ID != "message-006" {
		t.Fatalf("tail window: len=%d from=%q unread after=%d err=%v", len(msgs), from, after, err)
	}
}
