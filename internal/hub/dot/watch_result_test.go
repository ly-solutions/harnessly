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
	if invalidReportProposal(WorkerReport{Body: "Оплата лежит. Предлагаю проверить очередь.", Importance: 5}) {
		t.Fatal("important news was rejected for a missing action")
	}
}

func TestV14ProposalGuardChecksAnActualOffer(t *testing.T) {
	for _, text := range []string{"Я предлагаю включить опрос.", "Предложение: проверить очередь.", "Предложение включить наблюдение", "Срок прошёл. **Предложение:** напомнить.", "Не предлагаю отменять. Предлагаю перенести."} {
		if !invalidReportProposal(WorkerReport{Body: text}) {
			t.Error("missed offer without action", text)
		}
	}
	for _, text := range []string{"Это подтверждение без срока, ничего не предлагаю", "Согласовано 400 тысяч (просьба 450, наше предложение 380).", "Клиент принял предложение на прошлой неделе."} {
		if invalidReportProposal(WorkerReport{Body: text}) {
			t.Error("a statement was mistaken for a proposal", text)
		}
	}
	if invalidReportProposal(WorkerReport{Quiet: true, Body: "Предложение: проверить очередь."}) {
		t.Fatal("no visible card requires an acceptance button")
	}
}

func TestV14QuietReasonGetsAReceiptEvenWhenItMentionsAnOffer(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	r, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "quiet-proposal", "", `{"eventId":"msg","type":"chat.message","source":"telegram-account"}`)
	if err != nil {
		t.Fatal(err)
	}
	const token = "stand-quiet"
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status=?,accepted_as='passed',result_token_hash=? WHERE id=?`, RunRunning, hashToken(token), r.ID); err != nil {
		t.Fatal(err)
	}
	if m, err := s.HandleReport(ctx, WorkerReport{RunID: r.ID, ResultToken: token, Quiet: true, Body: "Короткое подтверждение, ничего не предлагаю"}); err != nil || m != nil {
		t.Fatal(err, m)
	}
	var status, receipt string
	if err := s.d.DB.QueryRow(ctx, `SELECT status,report_outcome FROM dot_worker_runs WHERE id=?`, r.ID).Scan(&status, &receipt); err != nil || status != RunDone || receipt != "quiet" {
		t.Fatal(err, status, receipt)
	}
}
