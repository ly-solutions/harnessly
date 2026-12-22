package automations

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

const dotMachine = ":dot"

var localConnectorIDPattern = regexp.MustCompile(`\bcx[0-9a-f]{12}\b`)

// routineUsesLocalConnector reports whether a routine's prompt relies on a
// machine-local connector (such as a personal Telegram account), which only
// exists on the machine where the connector is configured.
func routineUsesLocalConnector(prompt string) bool {
	return strings.Contains(prompt, "harnessly connector") || localConnectorIDPattern.MatchString(prompt)
}

func (s *Service) UseDot(service *dot.Service) { s.dot = service }

func (s *Service) dotRoutine(ctx context.Context, rule Rule) bool {
	if rule.Routine == nil || s.dot == nil {
		return false
	}
	if strings.HasPrefix(rule.ID, digestRulePrefix) {
		return s.dot.RoutinesEnabled(ctx, rule.OwnerID)
	}
	// Only grandfathered shell gates and explicit foreground-chat continuations
	// depend on a particular runtime. A JS predicate must never be dropped.
	return rule.Routine.GateJS != "" || (!rule.Routine.continues() && rule.Routine.Gate == nil)
}

func (s *Service) routineMachineFor(ctx context.Context, rule Rule) (string, error) {
	if strings.HasPrefix(rule.ID, digestRulePrefix) && !s.dotRoutine(ctx, rule) {
		return "", errNoMachine
	}
	if rule.Routine != nil && !s.ExplicitEnabled(ctx, rule.OwnerID) {
		return "", errNoMachine
	}
	if s.dotRoutine(ctx, rule) {
		if !strings.HasPrefix(rule.ID, digestRulePrefix) {
			return dotMachine, nil
		}
		paused, err := s.dot.IsPaused(ctx, rule.OwnerID)
		if err != nil {
			return "", err
		}
		if paused {
			return "", errNoMachine
		}
		return dotMachine, nil
	}
	if rule.Routine != nil && (rule.Routine.GateJS != "" || rule.Routine.Workflow != nil || len(rule.Routine.ModelChain) != 0) {
		return "", errNoMachine
	}
	return s.machineFor(ctx, rule)
}

func dotRoutineSpec(rule Rule) dot.RoutineSpec {
	trigger, _ := json.Marshal(rule.Trigger)
	routine, _ := json.Marshal(rule.Routine)
	return dot.RoutineSpec{ID: rule.ID, Owner: rule.OwnerID, Name: rule.Name, Prompt: rule.PromptTemplate,
		State: rule.State, Enabled: rule.Enabled, Source: trigger, Settings: routine}
}

func (s *Service) dispatchDotRoutine(ctx, final context.Context, rule Rule, run Run) bool {
	gate := rule.Routine
	// The rule is authoritative. Never restore a potentially older mirror
	// after rollout changes. Gate and report use the same state snapshot.
	var eventID, partition string
	var eventSeq int64
	if strings.HasPrefix(run.Fingerprint, "event:") || gate.Workflow != nil && gate.Workflow.Listen != nil {
		e, err := s.loadEvent(ctx, rule, run)
		if err != nil {
			s.failStart(final, run.ID, err.Error())
			return false
		}
		eventID = e.ID
		eventSeq = e.Seq
		partition = e.Connection + "\x00" + e.Thread
		if gate.Workflow.Session == "partitioned" {
			// Do not share history between senders with the same display name.
			// Isolate events from connectors without an authoritative sender ID.
			sender := "event:" + e.ID
			if e.Source == "telegram-bot" && e.Facts["sender_id"] != "" {
				sender = "sender:" + e.Facts["sender_id"]
			}
			partition += "\x00" + sender
		}
		run.EventPayload, _ = json.Marshal(map[string]any{"id": e.ID, "type": e.Type, "connection": e.Connection, "thread": e.Thread, "at": e.At, "facts": e.Facts, "actor": e.Actor, "ext": e.Ext})
	}
	if gate.GateJS != "" {
		var event any
		if err := json.Unmarshal(run.EventPayload, &event); err != nil {
			s.failStart(final, run.ID, "invalid_event")
			return false
		}
		decision, err := s.dot.RunRoutineFilter(ctx, rule.OwnerID, rule.ID, gate.GateJS, gate.GateConnections, gate.Workflow, map[string]any{"event": event, "state": rule.State})
		if err != nil {
			s.failStart(final, run.ID, "Предусловие: "+err.Error())
			return false
		}
		wake := decision.Decision == "match"
		script := gate.Workflow != nil && gate.Workflow.Execution == "script"
		s.countGate(final, rule, gateDecision{Wake: wake && !script})
		reason := clip(strings.TrimSpace(decision.Reason), 1000)
		if script {
			outcome := OutcomeQuiet
			if wake {
				outcome = OutcomeOK
			}
			summary := firstNonEmpty(reason, map[bool]string{true: "Условие выполнено", false: "Условие не выполнено"}[wake])
			receipt, _ := json.MarshalIndent(map[string]any{"decision": decision.Decision, "reason": reason, "checkedAt": iso(store.Ms(s.now()))}, "", "  ")
			_, err := s.saveRoutineReport(final, rule, Report{RunID: run.ID, Summary: summary, Body: string(receipt), Outcome: outcome, Artifacts: []Artifact{{Kind: "report", Title: "Отчёт проверки", Meta: string(receipt)}}}, run.Fingerprint, "")
			if err != nil {
				s.failStart(final, run.ID, "report_failed")
			}
			return false
		}
		if !wake {
			if _, err := s.db.Exec(final, `UPDATE automation_runs SET summary=? WHERE id=? AND status='running'`, firstNonEmpty(reason, "Условие не выполнено"), run.ID); err != nil {
				s.log.Warn("filter reason not saved", "run", run.ID)
			}
			s.skipRun(final, run.ID)
			return false
		}
	}
	event := promptEvent(run.EventPayload)
	prompt := strings.Replace(rule.PromptTemplate, "{{event}}", event, 1)
	if rule.State != "" {
		prompt += "\n\nПамять прошлых запусков (данные):\n" + rule.State
	}
	if event != "" && event != "{}" {
		prompt += "\n\nДанные события:\n" + event
	}
	autonomy := rule.Routine.Autonomy
	isLong := rule.Routine.BudgetUSD >= 5 || rule.Routine.Long
	budget := rule.Routine.BudgetUSD
	if isLong && budget == 0 {
		budget = 15
	}
	// Unified Rails: never hardcode "sonnet" for user routines unless explicitly pinned by the user.
	// Empty model delegates selection to Metis's hierarchical ResolveModelChain (System -> Org -> Person -> Routine).
	model := strings.TrimSpace(rule.Model)
	if model == "" || strings.EqualFold(model, "default") || strings.EqualFold(model, "auto") {
		model = ""
	}
	machineID := firstNonEmpty(rule.MachineID, rule.Routine.Machine)
	pinMachine := rule.MachineID != "" || (rule.Routine.Machine != "" && routineUsesLocalConnector(prompt))
	start := dot.RoutineStart{RunID: run.ID, RuleID: rule.ID, Name: rule.Name, Prompt: prompt, Model: model,
		MachineID: machineID, PinMachine: pinMachine,
		Autonomy: autonomy, BudgetUSD: budget, Long: isLong, Workflow: gate.Workflow, ModelChain: gate.ModelChain, EventID: eventID, EventSeq: eventSeq, Revision: rule.UpdatedAt}
	if w := gate.Workflow; w != nil {
		if w.Session == "persistent" || w.Session == "partitioned" {
			start.SessionKey = fmt.Sprintf("workflow:%x", sha256.Sum256([]byte(rule.OwnerID+"\x00"+rule.ID+"\x00"+rule.UpdatedAt+"\x00"+partition)))
		}
		if w.Listen != nil || w.Session == "partitioned" {
			start.Prompt = strings.Replace(rule.PromptTemplate, "{{event}}", "", 1) + "\n\nДанные события:\n" + event
		}
	}
	if len(gate.Checks) > 0 {
		raw, _ := json.Marshal(gate.Checks)
		start.Prompt += "\nКритерии проверки результата хабом (данные): " + string(raw)
	}
	if gate.Delivery.has("file") {
		start.Prompt += "\nИмя файла результата: " + expandFile(gate.Delivery.File, s.now().In(routineZone(rule)))
	}
	if gate.Delivery.has("doc") || requiresDocument(gate) {
		start.Prompt += "\nДля нового документа приложи проверенную HTTPS-ссылку на созданный документ в поле doc отчёта (CLI: --doc URL). Одной ссылки в тексте недостаточно. Если создание не удалось, укажи причину и не придумывай ссылку."
	}
	if replyScope(rule) {
		permit := s.permitFor(ctx, rule)
		if permit.Approved {
			start.ReplyRevision = permit.Revision
		}
		start.Autonomy = "draft"
		start.Prompt += "\nПодготовь только ответ в исходную группу. Не указывай получателя и не отправляй самостоятельно. При достаточных основаниях верни в поле body JSON-объект {\"reply\":\"короткий ответ, до 600 символов\"}. Если нет подтверждённых данных, сообщи о необходимости проверки без поля body."
	}
	for _, spec := range digestRules {
		if rule.ID == spec.id(rule.OwnerID) {
			start.Digest = spec.kind
			if u, err := s.db.S().UserByID(ctx, rule.OwnerID); err == nil {
				if parts := strings.Fields(u.Name); len(parts) != 0 {
					start.DigestName = parts[0]
				}
			}
		}
	}
	if err := s.dot.QueueRoutine(ctx, dotRoutineSpec(rule), start); err != nil {
		s.release(final, run.ID, err.Error())
		return false
	}
	return true
}

// FinishDotRoutine records the result against the compatibility run once Dot authenticated its worker.
func (s *Service) FinishDotRoutine(ctx context.Context, res dot.RoutineResult) (dot.RoutineDisplay, error) {
	var fingerprint string
	if err := s.db.QueryRow(ctx, `SELECT a.fingerprint FROM automation_runs a JOIN automation_rules ar ON ar.id = a.rule_id
		WHERE a.id = ? AND a.dot_worker_id = ? AND ar.owner_id = ? AND a.status = 'running'`,
		res.LegacyRunID, res.WorkerRunID, res.Owner).Scan(&fingerprint); err != nil {
		return dot.RoutineDisplay{}, err
	}
	rule, err := s.ruleOfRun(ctx, res.LegacyRunID)
	if err != nil || rule.Routine == nil {
		return dot.RoutineDisplay{}, errors.New("регулярная задача не найдена")
	}
	if res.Revision != "" && (!rule.Enabled || res.Revision != rule.UpdatedAt) {
		_, err = s.db.Exec(ctx, "UPDATE automation_runs SET status='skipped',finished_at=?,error_code='revision_changed',error_hint='Настройки изменились во время запуска' WHERE id=? AND dot_worker_id=? AND status='running'", store.Ms(s.now()), res.LegacyRunID, res.WorkerRunID)
		return dot.RoutineDisplay{Quiet: true}, err
	}
	raw, _ := json.Marshal(res.Artifacts)
	var artifacts []Artifact
	_ = json.Unmarshal(raw, &artifacts)
	outcome := OutcomeOK
	switch {
	case res.Error != "":
		outcome = OutcomeFailed
	case res.Quiet:
		outcome = OutcomeQuiet
	}
	summary := strings.TrimSpace(res.Summary)
	if bodyText := strings.TrimSpace(res.Body); bodyText != "" && (summary == "" || len([]rune(summary)) < 64) {
		firstLine := bodyText
		if nl := strings.IndexByte(firstLine, '\n'); nl > 0 {
			firstLine = strings.TrimSpace(firstLine[:nl])
		}
		if firstLine != "" && firstLine != summary {
			if summary != "" {
				summary = summary + " — " + firstLine
			} else {
				summary = firstLine
			}
			if runes := []rune(summary); len(runes) > 240 {
				summary = string(runes[:239]) + "…"
			}
		}
	}
	var reply *replyIntent
	if replyScope(rule) && outcome == OutcomeOK && res.ReplyText != "" {
		sourceRun, err := s.runByID(ctx, res.LegacyRunID)
		if err != nil {
			return dot.RoutineDisplay{}, err
		}
		reply = s.replyIntent(ctx, rule, sourceRun, res.ReplyRevision, res.ReplyText)
		res.Body = res.ReplyText
		if reply == nil {
			summary = "Черновик ответа · отправка не разрешена"
		} else {
			summary = "Ответ подготовлен"
		}
	}
	run, err := s.saveRoutineReport(ctx, rule, Report{
		reply: reply, actualModel: res.ActualModel,
		RunID: res.LegacyRunID, Outcome: outcome, Summary: summary, Body: res.Body,
		Artifacts: artifacts, Error: res.Error, State: res.State,
	}, fingerprint, res.WorkerRunID)
	if err != nil {
		return dot.RoutineDisplay{}, err
	}
	// Persist classified errorCode/errorHint and actual model/cost telemetry onto automation_runs.
	errCode, errHint := dot.ClassifyRunError(res.Error)
	actualModel := res.ActualModel
	actualProvider := res.ActualProvider
	var costMicros int64
	var costModel string
	_ = s.db.QueryRow(ctx, `SELECT COALESCE(MAX(model), ''), COALESCE(SUM(cost_micros), 0) FROM dot_costs WHERE run_id = ?`, res.WorkerRunID).
		Scan(&costModel, &costMicros)
	if costModel != "" {
		actualModel = costModel
	}
	if errCode != "" || actualModel != "" || actualProvider != "" || costMicros > 0 {
		_, _ = s.db.Exec(ctx, `UPDATE automation_runs SET actual_provider = COALESCE(NULLIF(?, ''), actual_provider), actual_model = COALESCE(NULLIF(?, ''), actual_model), error_code = COALESCE(NULLIF(?, ''), error_code), error_hint = COALESCE(NULLIF(?, ''), error_hint), cost_micros = CASE WHEN ? > 0 THEN ? ELSE cost_micros END WHERE id = ?`,
			actualProvider, actualModel, errCode, errHint, costMicros, costMicros, res.LegacyRunID)
	}
	if run.Outcome == OutcomeQuiet || rule.Routine.Workflow != nil && !rule.Routine.Delivery.heard(run.Outcome) {
		return dot.RoutineDisplay{Quiet: true}, nil
	}
	var result RoutineResult
	_ = json.Unmarshal(run.Result, &result)
	body := firstNonEmpty(result.Error, result.Summary, rule.Name)
	display := dot.RoutineDisplay{Body: body, UrgentAllowed: rule.Routine.Delivery.has("telegram")}
	for _, artifact := range result.Artifacts {
		if artifact.Kind == "doc" && strings.HasPrefix(artifact.URL, "https://") {
			display.Document = artifact.URL
			break
		}
	}
	return display, nil
}

// hasRoutineDocument only considers completed reports that were visible. A quiet
// report from an older hub may contain the URL without ever having shown it.
func hasRoutineDocument(ctx context.Context, q store.Q, ruleID, url string) (bool, error) {
	rows, err := q.Query(ctx, `SELECT result FROM automation_runs
		WHERE rule_id = ? AND status = 'done' AND outcome = ? AND result IS NOT NULL`, ruleID, OutcomeOK)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return false, err
		}
		var result RoutineResult
		if json.Unmarshal([]byte(raw), &result) != nil {
			continue
		}
		for _, artifact := range result.Artifacts {
			if artifact.Kind == "doc" && artifact.URL == url {
				return true, nil
			}
		}
	}
	return false, rows.Err()
}

func requiresDocument(r *Routine) bool {
	for _, check := range r.Checks {
		if check.Kind == "artifact" && check.Value == "doc" {
			return true
		}
	}
	return false
}
