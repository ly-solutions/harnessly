package dot

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func deltaRun(t *testing.T, summary string) WorkerRun {
	t.Helper()
	b, _ := json.Marshal(BusDeltaContext{Source: "mcp:radar-msk", Summary: summary, Facts: map[string]string{"trigger": "event.new"}})
	return WorkerRun{UserID: "u1", TriggerKind: TriggerDelta, PromptContext: string(b)}
}

// twelve posts on the same failing backup in two hours become one message that counts the repeats.
func TestProblemFoldsRepeatsIntoOneMessage(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	a := problemKey(deltaRun(t, "event.new · Job organizer-backup-29412345 has reached the specified backoff limit"))
	b := problemKey(deltaRun(t, "event.new · Job organizer-backup-29412375 has reached the specified backoff limit"))
	if a == "" || a != b {
		t.Fatalf("keys %q and %q, want one", a, b)
	}
	if problemKey(deltaRun(t, "event.new")) != "" {
		t.Fatal("an event with nothing but its trigger is no problem to fold")
	}
	folded, id, err := s.foldProblem(ctx, "u1", a)
	if err != nil || folded != nil || id == "" {
		t.Fatalf("first: folded=%v id=%q err=%v", folded, id, err)
	}
	if _, err := s.AppendMessage(ctx, Message{ID: id, UserID: "u1", Role: RoleDot, Body: "Падают бэкапы organizer.", SourceKind: SourceExternal}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		*now = now.Add(10 * time.Minute)
		folded, _, err = s.foldProblem(ctx, "u1", b)
		if err != nil || folded == nil || folded.ID != id {
			t.Fatalf("repeat %d: folded=%+v err=%v", i, folded, err)
		}
	}
	want := "Падают бэкапы organizer.\n\nЕщё 3 раза, последний в 21:20 МСК."
	if folded.Body != want {
		t.Fatalf("body %q, want %q", folded.Body, want)
	}
	msgs, _ := s.ListMessages(ctx, "u1", 50)
	if len(msgs) != 1 || msgs[0].Body != want {
		t.Fatalf("messages %+v", msgs)
	}
	// A day later the same trouble is told anew.
	*now = now.Add(25 * time.Hour)
	folded, id2, err := s.foldProblem(ctx, "u1", a)
	if err != nil || folded != nil || id2 == "" || id2 == id || !strings.HasPrefix(id2, problemPrefix) {
		t.Fatalf("next day: folded=%v id=%q err=%v", folded, id2, err)
	}
}
