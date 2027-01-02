package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
)

const feedReportInstructions = `
Для этого запуска действие передаётся только в --action. В --summary напиши, что случилось и почему это важно. Шаг, который может сделать только сам человек, передай отдельным --action, например --action "Выбери день выката". Проверку и починку не поручай: их делаешь ты. Решать нечего — без --action. Не повторяй призыв в --summary. Передай --area work|life и одну карточку каталога {type,version,props} или дерево примитивов в --result. Используй harnessly widget check. Хаб подставит ссылку и время исходного события, если они известны. Если их нет, передай проверенную HTTPS-ссылку через --source и время события в RFC3339 через --source-at. Ссылку на готовый документ можно передать в самой карточке. Хаб покажет время по Москве. Для тишины используй --outcome quiet без карточки. Если команда вернула список ошибок и оставшиеся попытки, исправь только перечисленное и снова вызови dot report со всеми остальными полями. В частности, при правке карточки сохрани уже проверенные сроки и факты в --layers.
`

const feedCorrectionPrefix = "Исправь предыдущий отчёт:"

func feedPolicy(run WorkerRun, now time.Time) (*dotreport.Policy, bool) {
	switch run.TriggerKind {
	case TriggerDelta, TriggerWake:
		var event BusDeltaContext
		_ = json.Unmarshal([]byte(run.PromptContext), &event)
		// A case alarm has a WatchItem payload rather than the message that
		// originally opened the case. Its own timestamp is authoritative.
		if run.TriggerKind == TriggerWake && run.WatchItemID != "" {
			var wake struct {
				Event BusDeltaContext `json:"event"`
			}
			if scopedRun(run) && json.Unmarshal([]byte(run.PromptContext), &wake) == nil && wake.Event.EventID != "" {
				event = wake.Event
			}
			var it WatchItem
			if json.Unmarshal([]byte(run.PromptContext), &it) == nil && it.ID == run.WatchItemID && it.WakeAt > 0 {
				event.At = time.UnixMilli(it.WakeAt).UTC().Format(time.RFC3339)
				event.URL = it.ExternalRef
			}
		}
		importance, _ := importanceFloor(run, 2, "")
		// A delta's report carries its layers: a deadline within 48 hours is a feed item, a decision goes into
		// its case.
		return &dotreport.Policy{Source: event.URL, At: event.At, NoLink: !dotreport.ValidSource(event.URL),
			AllowImplicitQuiet: run.TriggerKind == TriggerDelta && !workStage(run) && importance == 2,
			Layers:             run.TriggerKind == TriggerDelta && !workStage(run), Now: now.UTC().Format(time.RFC3339)}, true
	case triggerRoutine:
		var start RoutineStart
		if json.Unmarshal([]byte(run.PromptContext), &start) == nil && start.Digest == "" {
			return &dotreport.Policy{At: now.UTC().Format(time.RFC3339), Workflow: start.Workflow != nil, NoLink: start.Workflow != nil}, true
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
	hint := clip(strings.Join(problems, "; "), 500)
	_, _ = s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET error_hint=? WHERE id=? AND status=? AND result_token_hash=?`,
		hint, run.ID, RunRunning, hash)
	return s.failWorker(ctx, run, RunRunning, hash, dotreport.Exhausted)
}

func formatFeedBodyWithFallback(body string, meta dotreport.Metadata, fallbackLabel string) string {
	stamp, err := time.Parse(time.RFC3339, meta.At)
	if err != nil {
		return body
	}
	label := strings.TrimSpace(meta.SourceName)
	if label == "" || strings.EqualFold(label, "источник") {
		label = strings.TrimSpace(fallbackLabel)
	}
	if label == "" || strings.EqualFold(label, "источник") {
		label = sourceLabelFromURL(meta.Source)
	}
	if label == "" {
		label = "источник"
	}
	origin := label
	if dotreport.ValidSource(meta.Source) {
		origin = fmt.Sprintf("[%s](%s)", label, meta.Source)
	}
	text := strings.TrimSpace(body)
	if meta.Action != "" {
		text += "\n\n" + meta.Action
	}
	return fmt.Sprintf("%s\n\n_Откуда: %s · %s_", text, origin, mskStamp(stamp))
}

// KindNextStep is the button of a card's one action: it opens the source, or a reply when there is no link. The body
// keeps the same words for the places without buttons (Telegram, the digest); the page shows them once.
const KindNextStep = "next_step"

// withNextStep adds the button of the report's action. A card with a button of its own (a draft to send, a task to
// start) keeps that one: two are a choice, not a step.
func withNextStep(actions []ActionButton, meta dotreport.Metadata) []ActionButton {
	if meta.Action == "" {
		return actions
	}
	for _, a := range actions {
		if a.Kind != "edit" && a.Kind != "dismiss" && a.Kind != "ack" {
			return actions
		}
	}
	step := ActionButton{ID: KindNextStep, Kind: KindNextStep, Label: meta.Action, Primary: true}
	if dotreport.ValidSource(meta.Source) {
		step.Payload = meta.Source
	}
	return append([]ActionButton{step}, actions...)
}

func sourceLabelFromURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if !dotreport.ValidSource(raw) {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if host == "t.me" || host == "telegram.me" {
		if len(parts) > 0 && parts[0] != "" && parts[0] != "c" {
			return "Telegram (@" + parts[0] + ")"
		}
		return "Telegram"
	}
	if len(parts) >= 2 && strings.EqualFold(parts[0], "issue") && parts[1] != "" {
		return "задача " + parts[1]
	}
	return host
}
