package dot

import (
	"context"
	"strings"
	"testing"
)

func TestOriginLineNamesTheSourceWithMoscowTime(t *testing.T) {
	names := map[string]string{"conn_r": "radar-msk"}
	cases := map[string]string{
		`{"type":"chat.message","source":"telegram-account","actor":"Алекс (@example_writer)","at":"2026-12-04T08:55:00Z","facts":{"chat":"private"}}`: "_Откуда: Telegram, Алекс (@example_writer) · 4 дек, 11:55_",
		`{"type":"chat.message","source":"telegram-account","actor":"me","mine":true,"at":"2026-12-04T10:34:00Z"}`:                                     "_Откуда: твоё сообщение в Telegram · 4 дек, 13:34_",
		`{"type":"issue.updated","ext":"issue.updated:HRN-545:18fd","url":"https://tracker.example.com/issue/HRN-545","at":"2026-12-04T16:09:00Z"}`:    "_Откуда: [задача HRN-545](https://tracker.example.com/issue/HRN-545) · 4 дек, 19:09_",
		`{"type":"event.new","connection":"conn_r","facts":{"trigger":"event.new"},"batch":[{},{},{}],"at":"2026-12-04T18:45:00Z"}`:                    "_Откуда: события кластера (Radar, Москва), 4 шт. · 4 дек, 21:45_",
	}
	for raw, want := range cases {
		if got := originLineWith(raw, func(id string) string { return names[id] }); got != want {
			t.Errorf("originLine(%s) = %q, want %q", raw, got, want)
		}
	}
}

func TestMskTimesRewritesUTC(t *testing.T) {
	got := mskTimes("Ты писал в 06:36 UTC, он ответил 2026-12-04T08:55:00Z, а сбой в 22:10 (UTC).")
	want := "Ты писал в 09:36, он ответил 4 дек, 11:55, а сбой в 01:10."
	if got != want {
		t.Fatalf("mskTimes = %q, want %q", got, want)
	}
}

func TestImportanceFloorKeepsAWaitingPersonUp(t *testing.T) {
	run := WorkerRun{TriggerKind: TriggerDelta, PromptContext: `{"type":"chat.message","facts":{"chat":"private"}}`}
	if n, why := importanceFloor(run, 2, ""); n != 4 || why == "" {
		t.Fatalf("private message of a person = %d %q, want 4 with a reason", n, why)
	}
	own := WorkerRun{TriggerKind: TriggerDelta, PromptContext: `{"type":"chat.message","mine":true,"facts":{"chat":"private"}}`}
	if n, _ := importanceFloor(own, 2, ""); n != 2 {
		t.Fatalf("own message = %d, want 2", n)
	}
	if n, _ := importanceFloor(WorkerRun{TriggerKind: TriggerDelta, PromptContext: `{"type":"issue.updated"}`}, 0, ""); n != 3 {
		t.Fatalf("not judged = %d, want 3", n)
	}
}

func TestAlertReportPublishesSourceCardAndMoscowTime(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	const source = "https://monitor.example.com/identity/disk"
	run, err := s.QueueRun(ctx, "u1", TriggerDelta, SourceExternal, "disk-alert", "",
		`{"type":"feed.item","ext":"metric.threshold:disk","at":"2026-12-04T21:07:00Z","url":"`+source+`","facts":{"trigger":"metric.threshold"}}`)
	if err != nil {
		t.Fatal(err)
	}
	token, hash := newToken()
	if _, err := s.d.DB.Exec(ctx, "UPDATE dot_worker_runs SET status = ?, result_token_hash = ? WHERE id = ?", RunRunning, hash, run.ID); err != nil {
		t.Fatal(err)
	}
	msg, err := s.HandleReport(ctx, WorkerReport{
		RunID: run.ID, ResultToken: token, Importance: 3, Area: AreaWork,
		Body:     "Диск базы входа почти полон. Проверь свободное место.",
		StepNote: "Сбой отмечен в 21:07 UTC и подтверждён в 21:35 UTC.",
		Result:   &Result{Kind: "alert", Title: "Диск базы входа", URL: source},
	})
	if err != nil || msg == nil {
		t.Fatalf("alert report: %+v, %v", msg, err)
	}
	if msg.Area != AreaWork || msg.Result == nil || msg.Result.Kind != "alert" || msg.Result.URL != source {
		t.Fatalf("alert lost its work label or source card: %+v", msg)
	}
	if !strings.Contains(msg.Body, "[порог метрики]("+source+") · 5 дек, 00:07") ||
		msg.StepNote != "Сбой отмечен в 00:07 и подтверждён в 00:35." {
		t.Fatalf("source or time missing: %q, %q", msg.Body, msg.StepNote)
	}
}
