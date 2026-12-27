package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
)

func TestLiveCaseWorkVersions(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	c := newCase(t, s, "Release")
	if _, err := s.SetWorkStepFloor(ctx, "u1", 3); err != nil {
		t.Fatal(err)
	}
	report := func(id string, rep WorkerReport) *Message {
		t.Helper()
		raw := "test-token"
		if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status='running',result_token_hash=? WHERE id=? AND status='queued'`, hashToken(raw), id); err != nil {
			t.Fatal(err)
		}
		rep.RunID = id
		rep.ResultToken = raw
		m, err := s.HandleReport(ctx, rep)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	sortEvent := func(id string, body string) (*Message, string) {
		t.Helper()
		pc, _ := json.Marshal(BusDeltaContext{EventID: id})
		r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, id, c.ID, string(pc))
		if err != nil {
			t.Fatal(err)
		}
		m := report(r.ID, WorkerReport{Body: body, Importance: 3})
		if m == nil {
			t.Fatal("no sorting card")
		}
		var child, pcWork string
		if err = s.d.DB.QueryRow(ctx, `SELECT id,prompt_context FROM dot_worker_runs WHERE user_id=? AND dedupe_key=? AND safety_mode=?`, r.UserID, id+":work", SafetyReadOnlyDraft).Scan(&child, &pcWork); err != nil {
			t.Fatal(err)
		}
		var work BusDeltaContext
		if json.Unmarshal([]byte(pcWork), &work) != nil || work.Sorted != m.ID || work.SortedVersion != m.CaseVersion {
			t.Fatalf("work not bound to revision: %+v", work)
		}
		return m, child
	}
	first, late := sortEvent("e1", "First")
	if err := s.markRead(ctx, "u1", first.ID, &first.CreatedAt); err != nil {
		t.Fatal(err)
	}
	second, current := sortEvent("e2", "Changed")
	if first.CaseVersion != 1 || second.CaseVersion != 2 || second.ID != first.ID || second.CreatedAt <= first.CreatedAt {
		t.Fatalf("sorts: %+v -> %+v", first, second)
	}
	if err := s.markRead(ctx, "u1", first.ID, &first.CreatedAt); err != nil {
		t.Fatal(err)
	}
	_, cursor, err := s.feedSettings(ctx, "u1")
	if err != nil || cursor == nil || cursor.CreatedAt != first.CreatedAt {
		t.Fatalf("delayed read swallowed update: %+v %v", cursor, err)
	}
	if stale := report(late, WorkerReport{Body: "Obsolete", Importance: 4}); stale != nil {
		t.Fatalf("late work published: %+v", stale)
	}
	final := report(current, WorkerReport{Body: "Verified", Importance: 4})
	if final == nil || final.ID != first.ID || final.CaseVersion != 3 {
		t.Fatalf("work: %+v", final)
	}
	for id, want := range map[string]string{late: "quiet", current: "card:" + first.ID} {
		var got string
		if err := s.d.DB.QueryRow(ctx, `SELECT report_outcome FROM dot_worker_runs WHERE id=? AND status='done'`, id).Scan(&got); err != nil || got != want {
			t.Fatalf("receipt: %q, %v", got, err)
		}
	}
	var unread int
	if err = s.d.DB.QueryRow(ctx, "SELECT COUNT(*)"+feedAfter, "u1", cursor.CreatedAt, cursor.CreatedAt, cursor.ID).Scan(&unread); err != nil || unread != 1 {
		t.Fatalf("unread=%d, %v", unread, err)
	}
}

func TestLiveCaseConcurrentPublishAndSpentButton(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	c := newCase(t, s, "Case")
	base := WorkerRun{UserID: "u1", WatchItemID: c.ID, TriggerKind: TriggerWake}
	in := Message{Body: "Initial", Actions: []ActionButton{{ID: "ack", Kind: "ack", Label: "OK"}}}
	start := make(chan struct{})
	results := make(chan error, 2)
	for i := range 2 {
		go func() {
			<-start
			r := base
			r.ID = fmt.Sprintf("r%d", i)
			r.PromptContext = `{"eventId":"repeat"}`
			_, err := s.publishCaseCard(ctx, r, c, in, "", true, false)
			results <- err
		}()
	}
	close(start)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	msgs, err := s.ListMessages(ctx, "u1", 10)
	if err != nil || len(msgs) != 1 || msgs[0].CaseVersion != 1 {
		t.Fatalf("concurrent first publications: %+v %v", msgs, err)
	}
	old := msgs[0]
	base.PromptContext = `{"eventId":"repeat"}`
	in.Body = "Same delivery, reworded"
	if m, err := s.publishCaseCard(ctx, base, c, in, "", true, false); err != nil || m != nil {
		t.Fatalf("duplicate produced result %+v %v", m, err)
	}
	if _, err = s.completeMessageAction(ctx, "u1", old.ID, "ack", "Done", nil); err != nil {
		t.Fatal(err)
	}
	base.PromptContext = `{"eventId":"new"}`
	in.Body = "Changed"
	next, err := s.publishCaseCard(ctx, base, c, in, "", true, false)
	if err != nil || next == nil || next.ID == old.ID || next.CaseVersion != 2 || !next.Actions[0].Done {
		t.Fatalf("republished spent button: %+v %v", next, err)
	}
	msgs, err = s.ListMessages(ctx, "u1", 10)
	if err != nil || len(msgs) != 1 || msgs[0].ID != next.ID {
		t.Fatalf("retired row in feed: %+v %v", msgs, err)
	}
	if prev, err := s.getMessage(ctx, "u1", old.ID); err != nil || !prev.Actions[0].Done || prev.Body != old.Body {
		t.Fatalf("old action receipt changed: %+v %v", prev, err)
	}
	if _, err := s.completeMessageAction(ctx, "u1", old.ID, "ack", "stale", nil); err == nil {
		t.Fatal("retired action accepted")
	}
	// A failed acceptance receipt rolls back both the content and the case pointer.
	base.PromptContext = ""
	in.Body = "Lost lease"
	if _, err = s.publishCaseCard(ctx, base, c, in, "", true, true); err == nil {
		t.Fatal("published without lease")
	}
	msgs, err = s.ListMessages(ctx, "u1", 10)
	if err != nil || len(msgs) != 1 || msgs[0].CaseVersion != 2 {
		t.Fatalf("failed lease mutated feed %+v %v", msgs, err)
	}
}

func TestQuietResolutionRemovesWaitingCard(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	c := newCase(t, s, "Meeting room")
	r := WorkerRun{UserID: "u1", WatchItemID: c.ID, TriggerKind: TriggerDelta}
	if _, err := s.publishCaseCard(ctx, r, c, Message{Body: "Waiting for room number"}, "", true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.settleCaseCards(ctx, r, []reportCase{{caseID: c.ID, outcome: "resolved"}}, &WorkerReport{Quiet: true}); err != nil {
		t.Fatal(err)
	}
	msgs, err := s.ListMessages(ctx, "u1", 10)
	if err != nil || len(msgs) != 0 {
		t.Fatalf("waiting card still visible: %+v %v", msgs, err)
	}
}

func TestLiveCasePreservesVerifiedWatcherEvidence(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	c := newCase(t, s, "Case")
	r := WorkerRun{ID: "wake", DedupeKey: "watcher:w:event", UserID: "u1", WatchItemID: c.ID, TriggerKind: TriggerWake, SafetyMode: SafetyReadOnlyDraft, RecoverAt: 1, MachineID: "m1", ConversationID: "verified"}
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO dot_worker_runs(id,user_id,trigger_kind,safety_mode,status,dedupe_key,watch_item_id,recover_at,recovery_checkpoint,created_at,machine_id,conversation_id) VALUES (?,?,?,?, 'done',?,?,1,'read_interrupted',0,?,?)`, r.ID, r.UserID, r.TriggerKind, r.SafetyMode, r.DedupeKey, c.ID, r.MachineID, r.ConversationID); err != nil {
		t.Fatal(err)
	}
	m, err := s.publishCaseCard(ctx, r, c, Message{Body: "First", WorkerChatID: r.ConversationID, WorkerMachineID: r.MachineID}, "", true, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.recordScopedEvidence(ctx, r, m); err != nil {
		t.Fatal(err)
	}
	next := r
	next.ID = "next"
	newer, err := s.publishCaseCard(ctx, next, c, Message{Body: "Next", WorkerChatID: "different", WorkerMachineID: "m1"}, "", true, false)
	if err != nil || newer == nil || newer.ID == m.ID {
		t.Fatalf("receipt row overwritten: %+v %v", newer, err)
	}
	candidate, err := s.ScopedRecoveryCandidate(ctx, r.UserID, r.ID)
	if err != nil || candidate == nil || candidate.Evidence != "card:"+m.ID {
		t.Fatalf("original proof lost: %+v %v", candidate, err)
	}
}
