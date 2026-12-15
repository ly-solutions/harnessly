package automations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/automationdef"
	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/scriptbox"
)

var errRevision = httpx.New(http.StatusConflict, "revision_conflict", "Настройки изменились. Обновите автоматизацию.")

func revisionTime(ms int64) string { return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano) }

type WorkflowCapabilities struct {
	Version      int                         `json:"workflowVersion"`
	Features     []string                    `json:"features"`
	Restrictions []string                    `json:"restrictions"`
	Models       []automationdef.ModelChoice `json:"models"`
}

// ExplicitEnabled is independent of the proactive rollout and its personal pause.
func (s *Service) ExplicitEnabled(ctx context.Context, owner string) bool {
	if !s.Enabled() {
		return false
	}
	if s.gate == nil {
		return true
	}
	var email string
	if err := s.db.QueryRow(ctx, `SELECT email FROM users WHERE id=? AND disabled_at IS NULL`, owner).Scan(&email); err != nil || email == "" {
		return false
	}
	return !s.gate.On(ctx, "hub-automations-paused", strings.ToLower(email), "")
}

func (s *Service) capabilities(ctx context.Context, owner, machine string) WorkflowCapabilities {
	c := WorkflowCapabilities{Version: 1, Features: []string{"signal", "history", "report_checks"}, Restrictions: []string{}, Models: []automationdef.ModelChoice{}}
	if !s.ExplicitEnabled(ctx, owner) {
		c.Restrictions = append(c.Restrictions, "automations_paused")
	}
	if s.triggersOn(ctx, owner) {
		c.Features = append(c.Features, "schedule")
	} else {
		c.Restrictions = append(c.Restrictions, "schedule_disabled")
	}
	if s.bus != nil {
		c.Features = append(c.Features, "events")
	} else {
		c.Restrictions = append(c.Restrictions, "event_bus_disabled")
	}
	if s.dot != nil {
		c.Features = append(c.Features, "workflow")
		if scriptbox.Available() {
			c.Features = append(c.Features, "gate_js", "script")
		} else {
			c.Restrictions = append(c.Restrictions, "script_unavailable")
		}
		c.Restrictions = append(c.Restrictions, "scoped_writes_require_approval")
		c.Models = s.dot.AutomationModels(ctx, owner, machine)
		if len(c.Models) == 0 {
			c.Restrictions = append(c.Restrictions, "no_ready_model")
		}
	} else {
		c.Restrictions = append(c.Restrictions, "worker_unavailable")
	}
	return c
}

func (s *Service) validateWorkflow(ctx context.Context, r Rule) error {
	rt := r.Routine
	if rt == nil {
		return nil
	}
	if len(rt.ModelChain) > 0 {
		if rt.continues() || rt.Gate != nil {
			return invalid("Сначала переведите запуск из старого чата или shell в автоматизацию")
		}
		if s.dot == nil || !s.dot.AutomationChainAllowed(ctx, r.OwnerID, rt.ModelChain) {
			return invalid("Цепочка моделей недоступна по политике владельца или организации")
		}
		if r.Model != "" && r.Model != "default" && r.Model != "auto" {
			return invalid("Задайте model или modelChain, только один вариант")
		}
	}
	w := rt.Workflow
	if w == nil {
		return nil
	}
	if s.dot == nil {
		return invalid("Исполнитель автоматизаций недоступен")
	}
	if rt.continues() || rt.Gate != nil {
		return invalid("Для workflow нужен отдельный исполнитель без shell и без доступа к исходному чату")
	}
	if rt.GateJS != "" && !scriptbox.Available() {
		return invalid("Для gateJs недоступна изолированная среда исполнения")
	}
	if w.Execution == "script" {
		if rt.GateJS == "" || len(rt.ModelChain) > 0 || r.Model != "" && r.Model != "default" && r.Model != "auto" {
			return invalid("Сценарию script нужен gateJs без модели")
		}
		if rt.Autonomy == "act" {
			return invalid("Скрипт проверки не может выполнять внешние действия")
		}
		for _, ch := range rt.Delivery.Channels {
			if ch != "notice" {
				return invalid("Скрипты возвращают отчёт и уведомление владельцу")
			}
		}
	}
	if w.Listen != nil {
		if s.bus == nil {
			return invalid("Для входящих событий требуется шина хаба")
		}
		if r.Trigger.Source != "signal" || r.Trigger.Schedule != nil || r.Trigger.Wait != nil {
			return invalid("У автоматизации одно условие запуска: событие или расписание")
		}
		if err := s.dot.CheckListener(ctx, r.OwnerID, w.Listen); err != nil {
			return invalid(err.Error())
		}
	}
	if w.Listen != nil || len(w.Grants) > 0 {
		if r.Model != "" && r.Model != "default" && r.Model != "auto" || slices.ContainsFunc(rt.ModelChain, func(m automationdef.ModelChoice) bool { return m.Provider != "antigravity" }) {
			return invalid("С этими доступами нужен изолированный исполнитель Antigravity из capabilities.models")
		}
		if rt.Autonomy == "act" {
			if !replyScope(r) || s.replies == nil {
				return invalid("Автоответ требует одной группы управляемого Telegram-бота и разрешения владельца")
			}
			c, err := s.replies.Connection(ctx, w.Listen.Connection)
			if err != nil || c.Owner != r.OwnerID || !c.Managed || c.Config["connector"] != "telegram-bot" {
				return invalid("Нужно собственное подключение Telegram-бота")
			}
		}
		if rt.Gate != nil {
			return invalid("Ограниченная задача не запускает shell")
		}
		for _, id := range rt.GateConnections {
			if !slices.ContainsFunc(w.Grants, func(g automationdef.Grant) bool { return g.Connection == id }) {
				return invalid("Нет разрешения на подключение фильтра")
			}
		}
		if err := s.dot.CheckWorkflowGrants(ctx, r.OwnerID, w); err != nil {
			return invalid(err.Error())
		}
	}
	return nil
}

// SubscribeWorkflows resumes a single persistent consumer. FromEnd only
// applies on first installation. Existing cursors survive leader changes.
func (s *Service) SubscribeWorkflows(ctx context.Context) error {
	if !s.Enabled() || s.bus == nil {
		return nil
	}
	const consumer = "user-workflows"
	s.bus.Consume(consumer, func(ctx context.Context, _ eventbus.Subscription, e eventbus.Event) error {
		return s.QueueEvent(ctx, e)
	})
	_, err := s.bus.Subscribe(ctx, eventbus.Subscription{Consumer: consumer, Name: "explicit"}, eventbus.FromEnd)
	return err
}

// QueueEvent records only the reference. The subscription may replay this event
// after a crash between this transaction and the cursor acknowledgement.
func (s *Service) QueueEvent(ctx context.Context, e eventbus.Event) error {
	if !s.Enabled() || s.bus == nil || e.Owner == "" || e.ID == "" || e.Mine || e.Facts["sent_by"] == "metis" || e.Facts["caused_by"] == "metis" {
		return nil
	}
	rows, err := s.db.Query(ctx, `SELECT `+ruleReadCols+` FROM automation_rules WHERE owner_id=? AND enabled=1 AND routine IS NOT NULL AND routine LIKE '%"listen":%'`, e.Owner)
	if err != nil {
		return err
	}
	var matched []Rule
	for rows.Next() {
		rule, err := readStoredRule(rows)
		if err == errStoredRule {
			continue
		}
		if err != nil {
			rows.Close()
			return err
		}
		if rule.Routine == nil || rule.Routine.Workflow == nil {
			continue
		}
		w := rule.Routine.Workflow
		if !matchesListener(w.Listen, e) {
			continue
		}
		created, err := time.Parse(time.RFC3339, rule.CreatedAt)
		if err != nil || e.Received.Before(created) {
			continue
		}
		matched = append(matched, rule)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range matched {
		payload, _ := json.Marshal(workflowInput{Seq: e.Seq, ID: e.ID})
		out, err := s.queueRun(ctx, r, "event:"+e.ID, payload)
		if err != nil {
			return err
		}
		if out.Reason == "rate_limited" {
			// Do not block all owners' deliveries on one exhausted rule. Make the
			// missed input visible, with the same fingerprint as a normal acceptance.
			_, err = s.db.Exec(ctx, `INSERT INTO automation_runs(id,rule_id,fingerprint,status,event_payload,created_at,finished_at,error,error_code,error_hint)
    VALUES(?,?,?,'skipped',?,?,?,?,?,?) ON CONFLICT(rule_id,fingerprint) DO NOTHING`, store.NewID(), r.ID, "event:"+e.ID, string(payload), store.Ms(s.now()), store.Ms(s.now()), "rate_limited", "rate_limited", "Событие пропущено из-за лимита запусков")
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func matchesListener(l *automationdef.Listen, e eventbus.Event) bool {
	return l != nil && e.Connection != "" && l.Connection == e.Connection && slices.Contains(l.Types, e.Type) && slices.Contains(l.Threads, e.Thread)
}

type workflowInput struct {
	Seq int64  `json:"seq"`
	ID  string `json:"eventId"`
}

// loadEvent rechecks the owner and selector upon dispatch. Never replay a
// previously accepted event against a wider or unrelated, edited selector.
func (s *Service) loadEvent(ctx context.Context, rule Rule, run Run) (eventbus.Event, error) {
	var in workflowInput
	if !strings.HasPrefix(run.Fingerprint, "event:") || json.Unmarshal(run.EventPayload, &in) != nil || s.bus == nil || rule.Routine == nil || rule.Routine.Workflow == nil {
		return eventbus.Event{}, fmt.Errorf("Для этой задачи нужно входящее событие")
	}
	e, err := s.bus.Get(ctx, rule.OwnerID, in.Seq)
	if err != nil || e.Owner != rule.OwnerID || e.ID != in.ID || !matchesListener(rule.Routine.Workflow.Listen, e) {
		return eventbus.Event{}, fmt.Errorf("Событие недоступно или условия изменились")
	}
	return e, nil
}

func (s *Service) routineHistory(ctx context.Context, owner, rule string, limit int) ([]Run, error) {
	rows, err := s.db.Query(ctx, `SELECT `+prefixCols("a.", runCols)+`,COALESCE(a.attempts,0),
 COALESCE(d.status,''),COALESCE(d.retry_count,0),COALESCE(d.recover_at,0),
 COALESCE(d.machine_id,''),COALESCE(d.conversation_id,''),COALESCE(d.error,''),COALESCE(d.actual_provider,''),COALESCE(d.actual_model,''),COALESCE(d.fallback_trail_json,''),COALESCE(o.status,''),COALESCE(o.receipt,''),COALESCE(d.dedupe_key,'')
 FROM automation_runs a JOIN automation_rules ar ON ar.id=a.rule_id
 LEFT JOIN dot_worker_runs d ON d.id=a.dot_worker_id AND d.user_id=ar.owner_id
 LEFT JOIN automation_reply_outbox o ON o.run_id=a.id AND o.owner_id=ar.owner_id
 WHERE ar.owner_id=? AND ar.id=? ORDER BY a.created_at DESC,a.id DESC LIMIT ?`, owner, rule, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		var attempts, retries int
		var due int64
		var state, machine, chat, reason, provider, model, trail, delivery, receipt, session string
		run, err := scanRun(alsoScan{rows, []any{&attempts, &state, &retries, &due, &machine, &chat, &reason, &provider, &model, &trail, &delivery, &receipt, &session}})
		if err != nil {
			return nil, err
		}
		if id, ok := strings.CutPrefix(session, "workflow:"); ok {
			run.SessionID = id
		}
		run.Attempts = attempts
		if state != "" {
			run.WorkerStatus = state
			run.MachineID, run.ConversationID = machine, chat
			run.ActualProvider = firstNonEmpty(run.ActualProvider, provider)
			run.ActualModel = firstNonEmpty(run.ActualModel, model)
			if json.Valid([]byte(trail)) {
				run.FallbackTrail = json.RawMessage(trail)
			}
			run.Attempts = max(attempts, retries+1)
			if state == "retry_wait" || state == "wait_route" {
				if due > 0 {
					run.RetryAt = iso(due)
				}
				run.Attempts = retries
			}
		}
		if run.ErrorCode == "" {
			code := firstNonEmpty(run.Error, reason)
			if code != "" {
				run.ErrorCode, run.ErrorHint = dot.ClassifyRunError(code)
			}
		}
		if run.Outcome == OutcomeFailed && (run.ErrorCode == "" || run.ErrorCode == "tool_error") && len(run.Result) > 0 {
			var result RoutineResult
			if json.Unmarshal(run.Result, &result) == nil {
				for _, check := range result.Checks {
					if !check.OK {
						run.ErrorCode = "check_failed"
						run.ErrorHint = firstNonEmpty(check.Out, check.Label)
						break
					}
				}
			}
		}
		if delivery != "" {
			run.DeliveryStatus = delivery
			run.Status, run.Outcome, run.ErrorCode = replyStatus(delivery, run.Status, run.Outcome, run.ErrorCode)
			var result RoutineResult
			if json.Unmarshal(run.Result, &result) == nil {
				switch delivery {
				case "accepted":
					result.Delivered = []string{"telegram"}
					result.Artifacts = append(result.Artifacts, Artifact{Kind: "receipt", Title: "Telegram · " + receipt})
					result.Summary = "Ответ отправлен в Telegram"
				case "unconfirmed":
					run.Error = "effect_unconfirmed"
					_, run.ErrorHint = dot.ClassifyRunError(run.Error)
					result.Summary = "Telegram не подтвердил отправку"
				case "pending", "sending":
					run.WorkerStatus = "awaiting_delivery"
					run.FinishedAt = ""
				case "cancelled":
					run.ErrorHint = "Отправка отменена. Сохранён черновик."
					result.Summary = run.ErrorHint
				}
				run.Summary = result.Summary
				run.Result, _ = json.Marshal(result)
			}
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

// workflowAccess verifies the owner's saved scope against the same broker
// predicates as dispatch. It never accepts target names from the browser,
// reads a document, starts the model or changes a consent.
func (s *Service) workflowAccess(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	ctx := r.Context()
	rule, err := s.ruleOf(ctx, r.PathValue("id"), p.User.ID)
	if err != nil {
		return noRule(err)
	}
	if rule.Routine == nil || rule.Routine.Workflow == nil || s.dot == nil {
		return errNoRule
	}
	plan := rule.Routine.Workflow
	checks := make([]bool, len(plan.Grants))
	for i, g := range plan.Grants {
		checks[i] = s.dot.CheckWorkflowGrants(ctx, rule.OwnerID, &automationdef.Workflow{Grants: []automationdef.Grant{g}}) == nil
	}
	view := map[string]any{"updatedAt": rule.UpdatedAt, "grants": plan.Grants, "checks": checks}
	if plan.Listen != nil {
		view["listen"] = plan.Listen
		view["matched"] = s.bus != nil && s.dot.CheckListener(ctx, rule.OwnerID, plan.Listen) == nil
	}
	w.Header().Set("Cache-Control", "private, no-store")
	httpx.WriteJSON(w, http.StatusOK, view)
	return nil
}
