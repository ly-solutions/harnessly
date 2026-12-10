package automations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

const dotMachine = ":dot"

func (s *Service) UseDot(service *dot.Service) { s.dot = service }

func (s *Service) dotRoutine(ctx context.Context, rule Rule) bool {
	return rule.Routine != nil && s.dot != nil && s.dot.RoutinesEnabled(ctx, rule.OwnerID)
}

func (s *Service) routineMachineFor(ctx context.Context, rule Rule) (string, error) {
	if strings.HasPrefix(rule.ID, digestRulePrefix) && !s.dotRoutine(ctx, rule) {
		return "", errNoMachine
	}
	if s.dotRoutine(ctx, rule) {
		paused, err := s.dot.IsPaused(ctx, rule.OwnerID)
		if err != nil {
			return "", err
		}
		if paused {
			return "", errNoMachine
		}
		return dotMachine, nil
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
	var state string
	err := s.db.QueryRow(ctx, `SELECT COALESCE(i.routine_state, '') FROM dot_routines d JOIN dot_watch_items i ON i.id = d.item_id
		WHERE d.rule_id = ? AND i.user_id = ?`, rule.ID, rule.OwnerID).Scan(&state)
	if err == nil {
		rule.State = state
	} else if !errors.Is(err, sql.ErrNoRows) {
		s.release(final, run.ID, err.Error())
		return false
	}
	if gate.Gate != nil && gate.GateJS == "" {
		s.failStart(final, run.ID, "Предусловие нужно перенести с shell на JS для Дота")
		return false
	}
	if gate.GateJS != "" {
		var event any
		_ = json.Unmarshal(run.EventPayload, &event)
		wake, err := s.dot.FilterRoutine(ctx, rule.OwnerID, rule.ID, gate.GateJS, gate.GateConnections,
			map[string]any{"event": event, "state": rule.State})
		if err != nil {
			s.failStart(final, run.ID, "Предусловие: "+err.Error())
			return false
		}
		s.countGate(final, rule.ID, gateDecision{Wake: wake})
		if !wake {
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
	start := dot.RoutineStart{RunID: run.ID, RuleID: rule.ID, Name: rule.Name, Prompt: prompt, Model: model,
		Autonomy: autonomy, BudgetUSD: budget, Long: isLong}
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
	run, err := s.saveRoutineReport(ctx, rule, Report{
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
	if run.Outcome == OutcomeQuiet {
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
