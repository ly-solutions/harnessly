package dot

import (
	"context"
	"testing"
)

func TestDotTopicThreadKeepsRepliesOutOfAgendaAndPublishesConclusion(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	root, err := s.AppendMessage(ctx, Message{UserID: "u1", Role: RoleDot, Body: "Доброе утро!", Result: &Result{
		Kind: "digest", Topics: []ResultTopic{{Title: "Поездка", Lines: []string{"Билеты появились"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.openThread(ctx, "other-owner", root.ID, "0"); err == nil {
		t.Fatal("foreign owner could open thread")
	}
	topicID := root.ID + ":0"
	person, err := s.AppendMessage(ctx, Message{UserID: "u1", Role: RoleUser, ThreadID: topicID, Body: "Что с билетами?"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.QueueRun(ctx, "u1", TriggerUserReply, SourceOwn, "reply:"+person.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	report := func(runID string, summary bool, body string) *Message {
		t.Helper()
		const token = "thread-test-token"
		if _, err := s.d.DB.Exec(ctx, "UPDATE dot_worker_runs SET status=?, result_token_hash=? WHERE id=?", RunRunning, hashToken(token), runID); err != nil {
			t.Fatal(err)
		}
		reply, err := s.HandleReport(ctx, WorkerReport{RunID: runID, ResultToken: token, Body: body, ThreadSummary: summary})
		if err != nil || reply == nil || reply.ThreadID != topicID {
			t.Fatalf("worker thread reply: %+v, %v", reply, err)
		}
		return reply
	}
	report(run.ID, false, "Проверяю варианты.")
	feed, err := s.ListMessages(ctx, "u1", 10)
	if err != nil || len(feed) != 1 || feed[0].ID != root.ID {
		t.Fatalf("thread leaked into agenda: %+v, %v", feed, err)
	}
	summaries, err := s.threadSummaries(ctx, "u1", feed)
	if err != nil || len(summaries) != 1 || summaries[0].Count != 2 || !summaries[0].User || !summaries[0].Dot {
		t.Fatalf("thread summary: %+v, %v", summaries, err)
	}
	followup, err := s.AppendMessage(ctx, Message{UserID: "u1", Role: RoleUser, ThreadID: topicID, Body: "Есть итог?"})
	if err != nil {
		t.Fatal(err)
	}
	run, err = s.QueueRun(ctx, "u1", TriggerUserReply, SourceOwn, "reply:"+followup.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	report(run.ID, true, "Билеты найдены.")
	feed, err = s.ListMessages(ctx, "u1", 10)
	if err != nil || len(feed) != 2 || feed[1].Body != "Билеты найдены." || feed[1].ThreadID != "" {
		t.Fatalf("final agenda summary: %+v, %v", feed, err)
	}
	thread, err := s.openThread(ctx, "u1", root.ID, "0")
	if err != nil || len(thread.Messages) != 4 || thread.Topic == nil || thread.Topic.Title != "Поездка" {
		t.Fatalf("thread history: %+v, %v", thread, err)
	}
}
