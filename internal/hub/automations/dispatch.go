package automations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// DispatchEvery is how often the dispatcher looks for a queued run.
const DispatchEvery = 15 * time.Second

const (
	startOp  = "conversations.start"
	startFor = 60 * time.Second
	// startLease is how long a taken run may stay without its conversation started before it is taken to be
	// abandoned (the hub that took it stopped) and goes back to the queue: the start's own time and a margin.
	startLease = startFor + 30*time.Second
	// maxAttempts is how many times a run is taken before it is given up as failed.
	maxAttempts = 3
	// queuedFor is how long a run waits for its machine before it is given up.
	queuedFor = 24 * time.Hour
)

// Coalesce bursts. This is only a latency optimization. A different leader
// or a restarted process discovers committed work on its next periodic pass.
func (s *Service) wakeDispatcher() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run fires the schedules and waits that came due and starts the queued runs, one at a time, until ctx ends.
func (s *Service) Run(ctx context.Context) {
	if !s.Enabled() {
		return
	}
	t := time.NewTicker(DispatchEvery)
	defer t.Stop()
	s.wakeDispatcher()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Fire(ctx)
			s.reap(ctx)
		case <-s.wake:
		}
		// Take a bounded batch of distinct runnable rules without charging the
		// whole queue a fifteen-second tick per item. One dispatch leader at a time.
		for i := 0; i < 8 && ctx.Err() == nil; i++ {
			if !s.dispatchOne(ctx) {
				break
			}
		}
		if err := s.dispatchReply(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("automation reply reconciliation failed", "error", err)
		}
	}
}

// promptEvent drops `raw` (a sender's whole webhook body repeats what the event already carries).
func promptEvent(event json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(event, &m) != nil {
		return string(event)
	}
	delete(m, "raw")
	b, _ := json.MarshalIndent(m, "", "  ")
	return string(b)
}

// buildPrompt is the task the conversation gets. The token and the agent's port reach it as environment variables, never
// as text: the prompt ends up in the transcript.
func (s *Service) buildPrompt(rule Rule, run Run) string {
	port, tokenEnv := s.cfg.AutomationsPortEnv, s.cfg.AutomationsTokenEnv
	rendered := strings.Replace(rule.PromptTemplate, "{{event}}", promptEvent(run.EventPayload), 1)
	return fmt.Sprintf(`Это автоматизация «%s», запущена без участия человека по событию из %s.
Никогда не мерджи и не выкатывай сам: решение принимает человек.

%s

Когда закончишь (успешно или нет), отправь итог одним запросом. Токен лежит в переменной окружения $%s — не печатай и не логируй его значение, подставь саму переменную:

curl -sS -X POST "http://127.0.0.1:$%s/automations/report" \
  -H 'content-type: application/json' \
  -d "{\"runId\":\"%s\",\"resultToken\":\"$%s\",\"summary\":\"<короткая сводка>\",\"bugIssueId\":\"<ключ карточки или пусто>\",\"mrUrl\":\"<ссылка на MR или пусто>\"}"
`, rule.Name, rule.Trigger.Source, rendered, tokenEnv, port, run.ID, tokenEnv)
}

// runsFolder is the mark of a run's chat (wire.ChatFrom): the routines' and the triggers' chats stand in one folder of
// the person's sidebar, «Регулярные», each named after its rule. A runtime that does not know the
// mark starts the chat without it.
const (
	runsFolderApp   = "routines"
	runsFolderLabel = "Регулярные"
)

func runFrom(rule Rule) map[string]string {
	return map[string]string{"app": runsFolderApp, "label": runsFolderLabel, "title": rule.Name}
}

// chatGone is why the machine refused a run into a chat because the chat (or its agent) is no more, "" for any other
// error.
func chatGone(err error) string {
	var he *httpx.Error
	if !errors.As(err, &he) || he.Code != "not_found" {
		return ""
	}
	why, _ := he.Details["agentError"].(string)
	if why == hubproto.SendChatGone || why == hubproto.SendAgentGone {
		return why
	}
	return ""
}

// pauseChatGone fails the run and turns the routine off with the reason, one notice: its chat was deleted (or its agent
// cannot be resumed), so no run can go there until the person points it at another chat or a new one each time.
func (s *Service) pauseChatGone(ctx context.Context, rule Rule, run Run, why string) {
	reason := "Чат задачи удалён: укажи другой чат или запускай в новом"
	if why == hubproto.SendAgentGone {
		reason = "Агент в чате задачи не запускается: укажи другой чат или запускай в новом"
	}
	res, _ := json.Marshal(RoutineResult{Error: reason})
	if _, err := s.db.Exec(ctx, `UPDATE automation_runs SET status = 'failed', outcome = 'failed', result = ?, lease_until = NULL, error = ?, finished_at = ?
		WHERE id = ? AND status = 'running'`, string(res), reason, store.Ms(s.now()), run.ID); err != nil {
		s.log.Warn("automation run not marked failed", "run", run.ID, "error", err)
	}
	if err := s.updateRoutineProgress(ctx, rule, "enabled=0, paused_reason=?", reason); err != nil {
		s.log.Warn("routine not paused", "rule", rule.ID, "error", err)
		return
	}
	s.ring(ctx, rule, "routine-paused:"+run.ID, "«"+rule.Name+"» на паузе", reason, "alert-triangle")
}

// errNoMachine says a rule has no machine to run on just now.
var errNoMachine = errors.New("no machine")

// machineFor is the machine that runs a rule: the one it names, else the first connected machine of its owner. A named
// machine is the owner's own, or one of somebody else's they may still give tasks (Deps.Operates): handed over, with the
// rule's owner left on it.
func (s *Service) machineFor(ctx context.Context, rule Rule) (string, error) {
	// Only a machine that is still the rule owner's own, with keys they accepted, and while their account works.
	const own = `SELECT m.id FROM machines m JOIN users u ON u.id = m.created_by AND u.disabled_at IS NULL
		WHERE m.created_by = ? AND ` + store.SQLOwnKeys + ` AND m.revoked_at IS NULL AND m.disabled_at IS NULL`
	if rule.MachineID != "" {
		var n int
		if err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM (`+own+` AND m.id = ?) x`, rule.OwnerID, rule.MachineID).Scan(&n); err != nil {
			return "", err
		}
		if n == 0 {
			ok, err := s.operatesOthers(ctx, rule.OwnerID, rule.MachineID)
			if err != nil {
				return "", err
			}
			if !ok {
				return "", fmt.Errorf("machine %s is not the owner's to use: %w", rule.MachineID, errNoMachine)
			}
		}
		if s.links.Get(rule.MachineID) == nil {
			return "", fmt.Errorf("machine %s is not connected: %w", rule.MachineID, errNoMachine)
		}
		return rule.MachineID, nil
	}
	rows, err := s.db.Query(ctx, own+` ORDER BY m.created_at, m.id`, rule.OwnerID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	// The machine the person works on comes first: a run elsewhere starts a chat they do not see (and where their
	// Claude account may not be), so the oldest machine is only the fallback.
	prefer := ""
	if rule.Routine != nil {
		prefer = rule.Routine.Machine
	}
	// A routine that continues a chat runs where the chat is, or waits for that machine.
	strict := rule.Routine.continues() && prefer != ""
	first := ""
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return "", err
		}
		if s.links.Get(id) == nil {
			continue
		}
		if id == prefer {
			return id, nil
		}
		if first == "" && !strict {
			first = id
		}
	}
	if first != "" {
		return first, rows.Err()
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("no connected machine of the owner: %w", errNoMachine)
}

// operatesOthers says whether the rule's owner may give tasks to a machine that is not their own, while their account
// works. Their own machine is never taken this way: one whose keys they have not accepted stays off.
func (s *Service) operatesOthers(ctx context.Context, userID, machineID string) (bool, error) {
	if s.operates == nil {
		return false, nil
	}
	st := s.db.S()
	m, err := st.MachineByID(ctx, machineID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil || m.CreatedBy == userID || m.RevokedAt != nil || m.DisabledAt != nil {
		return false, err
	}
	u, err := st.UserByID(ctx, userID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil || u.DisabledAt != nil {
		return false, err
	}
	return s.operates(ctx, userID, m), nil
}

// Dispatch is one pass: it puts back the runs whose start was abandoned, then takes one queued run whose machine is
// connected and starts its conversation. It returns whether a run was started.
func (s *Service) Dispatch(ctx context.Context) bool {
	s.reap(ctx)
	return s.dispatchOne(ctx)
}

func (s *Service) dispatchOne(ctx context.Context) bool {
	// A run waits for its machine in `queued`: the machine is looked for first, and the run is taken only when there
	// is somewhere to run it.
	run, rule, token, machine, err := s.claim(ctx, s.routineMachineFor)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) && ctx.Err() == nil {
			s.log.Error("automation run not claimed", "error", err)
		}
		return false
	}
	fctx := context.WithoutCancel(ctx)
	if machine == dotMachine {
		return s.dispatchDotRoutine(ctx, fctx, rule, run)
	}
	gateSaid := ""
	if gated(rule, run) {
		d, err := s.runGate(ctx, rule, run, machine)
		switch {
		case errors.Is(err, errGateUnknown):
			// Do not turn a conditional instruction into an unconditional action
			// when a rolling upgrade leaves one older machine connected.
			s.failStart(fctx, run.ID, "Предусловие не проверено. Обновите агент на машине исполнителя.")
			return false
		case errors.Is(err, httpx.ErrMachineOffline):
			s.release(fctx, run.ID, err.Error())
			return false
		case err != nil:
			// The gate failed: the run fails as one that did not start, and counts toward the pause after three.
			s.failStart(fctx, run.ID, "Предусловие: "+err.Error())
			s.log.Warn("routine gate failed", "rule", rule.ID, "run", run.ID, "error", err)
			return false
		default:
			s.countGate(fctx, rule, d)
			if !d.Wake {
				s.skipRun(fctx, run.ID)
				s.log.Info("routine gate let the agent sleep", "rule", rule.ID, "run", run.ID)
				return false
			}
			if d.State != nil {
				rule.State = *d.State
			}
			gateSaid = d.Message
		}
	}
	prompt, model := s.buildPrompt(rule, run), rule.Model
	if rule.Routine != nil {
		prompt, model = s.buildRoutinePrompt(rule, run, gateSaid), s.routineModel(rule)
	}
	op, params := startOp, map[string]any{
		"workspaceId": nil, "prompt": prompt, "model": model, "cwd": nil,
		"runId": run.ID, "resultToken": token, "env": map[string]string{s.cfg.AutomationsTokenEnv: token},
		"from": runFrom(rule),
	}
	if rule.Routine.continues() {
		// Into the chat the routine was made in, after the turn that runs there. Its model is the chat's.
		op = hubproto.OpConversationsSend
		params = map[string]any{"conversationId": rule.Routine.ChatID, "prompt": prompt, "runId": run.ID, "resultToken": token,
			"env": map[string]string{s.cfg.AutomationsTokenEnv: token}, "from": runFrom(rule)}
	}
	raw, err := s.links.Do(ctx, machine, op, params, startFor)
	if err != nil {
		if why := chatGone(err); why != "" {
			s.pauseChatGone(fctx, rule, run, why)
			s.log.Warn("routine paused: its chat is gone", "rule", rule.ID, "run", run.ID, "machine", machine)
			return false
		}
		if errors.Is(err, httpx.ErrMachineOffline) {
			// The machine went away between the look and the start, so it was never asked: the run waits for the
			// next pass.
			s.release(fctx, run.ID, err.Error())
		} else {
			// The machine may have started the conversation and not said so in time: a second start would do the
			// work twice, so the run is failed and not tried again.
			s.failStart(fctx, run.ID, err.Error())
		}
		s.log.Warn("automation not dispatched", "rule", rule.ID, "run", run.ID, "machine", machine, "error", err)
		return false
	}
	var started struct {
		ConversationID string `json:"conversationId"`
	}
	_ = json.Unmarshal(raw, &started)
	if err := s.markDispatched(fctx, run.ID, started.ConversationID, machine); err != nil {
		s.log.Warn("automation dispatched but not recorded", "run", run.ID, "error", err)
	}
	s.log.Info("automation dispatched", "rule", rule.ID, "run", run.ID, "machine", machine, "conversation", started.ConversationID)
	return true
}
