package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
)

const feedReportInstructions = `
Для этого запуска действие передаётся только в --action. В --summary напиши, что случилось и почему это важно. Одно действие обращённое к человеку передай отдельным --action, например --action "Проверь диск базы входа". Не повторяй призыв в --summary. Передай --area work|life и одну карточку каталога {type,version,props} или дерево примитивов в --result. Используй harnessly widget check. Хаб подставит ссылку и время исходного события, если они известны. Если их нет, передай проверенную HTTPS-ссылку через --source и время события в RFC3339 через --source-at. Ссылку на готовый документ можно передать в самой карточке. Хаб покажет время по Москве. Для тишины используй --outcome quiet без карточки. Если команда вернула список ошибок и оставшиеся попытки, исправь перечисленное и снова вызови dot report.
`

const feedCorrectionPrefix = "Исправь предыдущий отчёт:"

func feedPolicy(run WorkerRun, now time.Time) (*dotreport.Policy, bool) {
	switch run.TriggerKind {
	case TriggerDelta, TriggerWake:
		var event BusDeltaContext
		_ = json.Unmarshal([]byte(run.PromptContext), &event)
		importance, _ := importanceFloor(run, 2, "")
		// A delta's report carries its layers: a deadline within 48 hours is a feed item, a decision goes into
		// its case.
		return &dotreport.Policy{Source: event.URL, At: event.At, NoLink: !dotreport.ValidSource(event.URL),
			AllowImplicitQuiet: run.TriggerKind == TriggerDelta && !workStage(run) && importance == 2,
			Layers:             run.TriggerKind == TriggerDelta && !workStage(run), Now: now.UTC().Format(time.RFC3339)}, true
	case triggerRoutine:
		var start RoutineStart
		if json.Unmarshal([]byte(run.PromptContext), &start) == nil && start.Digest == "" {
			return &dotreport.Policy{At: now.UTC().Format(time.RFC3339)}, true
		}
	}
	return nil, false
}

// retryFeed provides the same bounded correction path when an older machine relays
// a report without checking it synchronously.
func (s *Service) retryFeed(ctx context.Context, run WorkerRun, hash string, problems []string) error {
	feedback := clip(feedCorrectionPrefix+"\n- "+strings.Join(problems, "\n- "), 3000)
	res, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status=?, retry_count=COALESCE(retry_count,0)+1,
		error=?, result_token_hash='', conversation_id='', machine_id='', started_at=0, timeout_at=0
		WHERE id=? AND status=? AND result_token_hash=? AND COALESCE(retry_count,0)<?`,
		RunQueued, feedback, run.ID, RunRunning, hash, dotreport.MaxAttempts-1)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		if s.running.Load() {
			s.dispatchAsync()
		}
		return nil
	}
	return s.failWorker(ctx, run, RunRunning, hash, dotreport.Exhausted)
}

func formatFeedBody(body string, meta dotreport.Metadata) string {
	stamp, err := time.Parse(time.RFC3339, meta.At)
	if err != nil {
		return body
	}
	label := strings.TrimSpace(meta.SourceName)
	if label == "" {
		label = "источник"
	}
	origin := label
	if dotreport.ValidSource(meta.Source) {
		origin = fmt.Sprintf("[%s](%s)", label, meta.Source)
	}
	return fmt.Sprintf("%s\n\n%s\n\n_Откуда: %s · %s_",
		strings.TrimSpace(body), meta.Action, origin, mskStamp(stamp))
}
