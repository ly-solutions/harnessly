package dot

import (
	"context"
	"testing"
)

func TestDotWorkerDropsProposalWithoutAction(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	const token = "test-report-token"
	run, err := s.QueueRun(ctx, "u1", TriggerUserReply, SourceOwn, "reply:fixture", "", "Check sources")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.d.DB.Exec(ctx, "UPDATE dot_worker_runs SET status=?, result_token_hash=? WHERE id=?", RunRunning, hashToken(token), run.ID); err != nil {
		t.Fatal(err)
	}
	msg, err := s.HandleReport(ctx, WorkerReport{RunID: run.ID, ResultToken: token, Body: "Я предлагаю включить опрос."})
	if msg != nil || err != nil {
		t.Fatalf("saved an actionless proposal: %v, %v", msg, err)
	}
	items, err := s.ListMessages(ctx, "u1", 10)
	if err != nil || len(items) != 0 {
		t.Fatalf("feed contains proposal: %v, %v", items, err)
	}
	if invalidReportProposal(WorkerReport{Body: "Предложение: проверить очередь.", Result: &Result{Kind: "choice", Choices: []string{"Проверить очередь"}}}) {
		t.Fatal("proposal with an explicit choice was rejected")
	}
}
