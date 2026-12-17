package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// Guard only an explicit prerequisite on one identified object. A question,
// an ordinary "if", a system incident, a batch or a reminder is not such a
// restriction. The reference is extracted from the event, never from a model.
var onlyWhen = regexp.MustCompile(`(?i)(?:^|[^\pL\pN])(?:только (?:если|при условии|в случае|когда)|лишь (?:если|когда)|only (?:if|when))(?:[^\pL\pN]|$)`)

func (s *Service) conditionRef(ctx context.Context, r WorkerRun) string {
	if !lightStep(r) || strings.HasPrefix(r.ID, replayWorkerPrefix) || r.RecoverAt > 0 {
		return ""
	}
	var e BusDeltaContext
	if json.Unmarshal([]byte(r.PromptContext), &e) != nil || e.EventID == "" || e.Mine || e.Type != "chat.message" || e.Joined != "" || len(e.Batch) > 0 || e.Facts["bot"] == "true" || e.Facts["forwarded"] == "true" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	body := strings.Join(strings.Fields(s.runText(ctx, r)), " ")
	if !onlyWhen.MatchString(body) {
		return ""
	}
	refs := ExtractRefs(strings.ToUpper(body))
	if len(refs) == 1 && len(refs[0]) <= 40 && reIssueKey.FindString(refs[0]) == refs[0] {
		return refs[0]
	}
	return ""
}

// AssessmentPolicy is computed before dispatch. The machine, the hub and
// the isolated eval all use the same condition and validation rules.
func (s *Service) AssessmentPolicy(ctx context.Context, r WorkerRun, now time.Time) (*dotreport.Policy, bool) {
	p, ok := feedPolicy(r, now)
	if !ok || p == nil {
		return p, ok
	}
	s.markOwnPolicy(ctx, r, p)
	p.ConditionRef = s.conditionRef(ctx, r)
	p.Investigation = probeOf(r) != nil
	return p, true
}

func assessmentStep(r WorkerRun, floor int, p *dotreport.Policy) string {
	text := stagePrompt(r, floor)
	if p == nil || p.ConditionRef == "" {
		return text
	}
	return fmt.Sprintf(`Запрос с явным условием по %[1]s. Сначала установи, выполнено ли оно. До вывода вызови harnessly dot search %[1]s --need "проверяемый факт" с конкретной формулировкой. Там есть сообщения и прямые ответы даже при недоступном трекере. Выбери дополнительные чтения по результату. Пустой список коннекторов не исключает данные журнала.
Срок условного действия сам по себе не повод отвлечь человека. Не переносить условие в список безусловных дедлайнов. Сопоставь автора (поле actor), объект, время, ответ по replyToRef и смысл. Операционный статус и исход для человека могут различаться. Отсутствие результата не означает ни успех, ни проблему.
В --layers помимо attention укажи review. Подтверждение из чтения: {"v":14,"subjectRef":"%[1]s","status":"verified","quote":"дословные слова из источника","stopReason":"answered","card":"upsert","notify":"normal"}. Показывай только при доказанном условии, которое требует действия человека. При снятом условии сохрани подтверждение с card=quiet, notify=none и --outcome quiet. При нехватке подтверждения status=unknown или conflicting, card=quiet, notify=none и --outcome quiet. Для решения, которое ещё можно проверить, допускается одна фоновая проверка.

`, p.ConditionRef) + text
}

// An incoming conditional request cannot be its own proof. Even if a
// worker marked it urgent or forged "verified", publication requires a
// matching signed read of this run and of a different statement.
func (s *Service) checkCondition(ctx context.Context, r WorkerRun, p dotreport.Policy, rep *WorkerReport) (bool, error) {
	if p.ConditionRef == "" || rep.Error != "" {
		return false, nil
	}
	plan := reviewOf(rep)
	reason := "unverified"
	if plan != nil && plan.SubjectRef == p.ConditionRef && plan.Status == "verified" && plan.StopReason == "answered" && strings.TrimSpace(plan.Quote) != "" {
		quote := normalizeEvidence(plan.Quote)
		if len(strings.Fields(quote)) >= 2 && quote != normalizeEvidence(p.ConditionRef) && !strings.Contains(normalizeEvidence(s.runText(ctx, r)), quote) && !wrongPredicate(rep.Body, plan.Quote) {
			receipts, err := s.ListRunEvidence(ctx, r.UserID, r.ID)
			if err != nil {
				return false, err
			}
			if verifiedFor(r, p.ConditionRef, dotreport.Item{Quote: plan.Quote, EvidenceRef: plan.EvidenceRef}, receipts) != "" {
				if !rep.Quiet && plan.Card == "upsert" && plan.Notify == "normal" {
					reason = "met"
				} else {
					reason = "quiet"
				}
			}
		}
	}
	if err := recordDecision(ctx, s.d.DB, r, "", "condition", reason, 0, store.Ms(s.d.Now())); err != nil {
		return false, err
	}
	if reason == "met" {
		return false, nil
	}
	rep.Quiet = true
	rep.Urgent = false
	if reason == "quiet" {
		rep.AutoStartTask = false
		rep.RuleUpserts, rep.RuleDeletes = nil, nil
		rep.WatchUpserts, rep.WatchDone = nil, nil
		rep.Attachment, rep.Result, rep.Actions = nil, nil, nil
		return false, nil
	}
	return true, nil
}
