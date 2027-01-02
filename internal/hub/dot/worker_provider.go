package dot

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/automationdef"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

const workerProviderProbeTimeout = 5 * time.Second
const providerSampleMaxAge = 5 * time.Minute

type workerProviderState struct {
	promptOnly            bool
	probedCatalog         bool
	automationModels      []automationdef.ModelChoice
	backgroundRouteV1     bool
	qwenReady             bool
	ready                 bool
	fallbackReady         bool
	readOnlyFallbackReady bool
	// codexReadOnlyReady: the machine can run a read-only run through `codex exec --sandbox read-only`.
	codexReadOnlyReady bool
	// agyReadOnlyReady: the machine can run a read-only run through `agy`, with the tools that read (Gemini).
	agyReadOnlyReady bool
	remaining        float64
}

func (s *Service) workerProviderState(ctx context.Context, machine string) workerProviderState {
	return s.probeWorker(ctx, machine, false)
}
func (s *Service) probeWorker(ctx context.Context, machine string, catalog bool) workerProviderState {
	windows, err := s.d.DB.S().ProviderWindowsOfMachine(ctx, machine)
	if err != nil {
		return workerProviderState{}
	}
	remaining := workerProviderRemaining(windows, hubproto.ProviderClaude, s.d.Now())
	// A fresh Claude limit sample means Claude answers on this machine: when the login probe cannot tell
	// (it runs the account's login shell, and a profile account's shell may be nologin), the sample decides.
	reserved := claudeBackgroundReserved(windows, s.d.Now())
	measured := workerProviderState{ready: !reserved && remaining > 0, remaining: remaining}
	raw, err := s.d.Links.Do(ctx, machine, hubproto.OpAgentsStatus,
		map[string]any{"automationCatalog": catalog, "providers": []string{hubproto.ProviderClaude, hubproto.ProviderCodex, hubproto.ProviderAntigravity}}, workerProviderProbeTimeout)
	if err != nil {
		return measured
	}
	var answer struct {
		AutomationsServed    *bool                       `json:"automationsServed"`
		BackgroundClaude     *bool                       `json:"backgroundClaude"`
		PromptOnly           bool                        `json:"promptOnlyV1"`
		AutomationModels     []automationdef.ModelChoice `json:"automationModels"`
		Agents               []hubproto.AgentStatus      `json:"agents"`
		TierFallback         bool                        `json:"tierFallback"`
		ReadOnlyTierFallback bool                        `json:"readOnlyTierFallback"`
		BackgroundRouteV1    bool                        `json:"backgroundRouteV1"`
		BackgroundGPT        bool                        `json:"backgroundGPT"`
		BackgroundQwen       bool                        `json:"backgroundQwen"`
		CodexExec            bool                        `json:"codexExec"`
		AgyTools             bool                        `json:"agyTools"`
	}
	if json.Unmarshal(raw, &answer) != nil {
		return measured
	}
	// An interactive login alone cannot attest that the runtime can start
	// a restricted background session. Explicit denials override cached quota.
	if answer.AutomationsServed != nil && !*answer.AutomationsServed {
		return workerProviderState{}
	}
	claudeAllowed := answer.BackgroundClaude == nil || *answer.BackgroundClaude
	measured.ready = measured.ready && claudeAllowed
	// An older machine does not know codexExec/agyTools: it never starts a Codex or Antigravity run.
	codexRemaining := workerProviderRemaining(windows, hubproto.ProviderCodex, s.d.Now())
	agyRemaining := workerProviderRemaining(windows, hubproto.ProviderAntigravity, s.d.Now())
	codexReady, agyReady := false, false
	for _, agent := range answer.Agents {
		switch agent.Provider {
		case hubproto.ProviderCodex:
			codexReady = codexRemaining != 0 && answer.CodexExec && agent.Installed && agent.Login == hubproto.LoggedIn
		case hubproto.ProviderAntigravity:
			agyReady = agyRemaining != 0 && answer.AgyTools && agent.Installed && agent.Login == hubproto.LoggedIn
		}
	}
	measured.promptOnly = answer.PromptOnly
	measured.automationModels = answer.AutomationModels
	measured.codexReadOnlyReady = codexReady
	measured.agyReadOnlyReady = agyReady
	for _, agent := range answer.Agents {
		if agent.Provider == hubproto.ProviderClaude {
			if !agent.Installed && agent.Login == hubproto.LoginUnknown {
				return measured
			}
			return workerProviderState{
				promptOnly: answer.PromptOnly, automationModels: answer.AutomationModels, backgroundRouteV1: answer.BackgroundRouteV1, qwenReady: agent.Installed && answer.BackgroundRouteV1 && answer.BackgroundQwen,
				ready:                 claudeAllowed && !reserved && remaining != 0 && agent.Installed && agent.Login == hubproto.LoggedIn,
				fallbackReady:         answer.BackgroundRouteV1 && agent.Installed && answer.BackgroundGPT && codexRemaining != 0,
				readOnlyFallbackReady: answer.ReadOnlyTierFallback && answer.BackgroundRouteV1 && agent.Installed && answer.BackgroundGPT && codexRemaining != 0,
				codexReadOnlyReady:    codexReady,
				agyReadOnlyReady:      agyReady,
				remaining:             remaining,
			}
		}
	}
	return measured
}

// A known low window latches the reserve until the machine replaces that window's
// reading. Neither a stale sample nor a predicted reset proves quota has returned.
// This affects hidden workers only, not the person's interactive sessions.
func claudeBackgroundReserved(windows []store.ProviderWindow, now time.Time) bool {
	for _, w := range windows {
		if w.Provider == hubproto.ProviderClaude && w.SampledAt <= now.UnixMilli() && w.UsedPct > 70 {
			return true
		}
	}
	return false
}

// A stale or reset measurement is unknown. A known balance takes priority over an unknown one.
func workerProviderRemaining(windows []store.ProviderWindow, provider string, now time.Time) float64 {
	remaining := -1.0
	for _, w := range windows {
		// A full window with a known future reset remains a negative signal even
		// when an idle runner stops refreshing its sample. Never infer readiness from it.
		exhausted := w.UsedPct >= 100 && w.ResetsAt > now.Unix()
		if w.Provider != provider || (!exhausted && w.SampledAt < now.Add(-providerSampleMaxAge).UnixMilli()) ||
			w.SampledAt > now.UnixMilli() || (w.ResetsAt != 0 && w.ResetsAt <= now.Unix()) {
			continue
		}
		balance := max(0, 100-w.UsedPct)
		if remaining < 0 || balance < remaining {
			remaining = balance
		}
	}
	return remaining
}

func isRouteError(code string) bool {
	switch code {
	case "quota", "no_login", "model_unavailable", "rate_limit", "codex_failed", "agy_failed":
		return true
	}
	return false
}

func workerRetryCode(message string) string {
	low := strings.ToLower(strings.TrimSpace(message))
	// Match only provider errors, never substrings of arbitrary event or report text.
	switch {
	case strings.HasPrefix(low, "you've hit your weekly limit"), strings.HasPrefix(low, "you've hit your usage limit"), strings.HasPrefix(low, "you've hit your 5-hour limit"):
		return "quota"
	case strings.HasPrefix(low, "there's an issue with the selected model ("):
		return "model_unavailable"
	case strings.Contains(low, "account is on hold") || strings.Contains(low, "claude.ai/restricted"):
		return "no_login"
	}
	code, _, _ := strings.Cut(low, ":")
	switch code {
	case "no_login", "rate_limit", "quota", "model_unavailable", "timeout", "machine_timeout", "timeout_15m", "source_unavailable", "read_timeout", "source_rate_limit", "codex_failed", "agy_failed":
		return code
	}
	return ""
}

// startRetryCode extracts a retryable error code from a conversations.start RPC
// error, including *httpx.Error values mapped by link.MapError (which put the
// agent's error text in Details["agentError"]).
func startRetryCode(err error) string {
	if err == nil {
		return ""
	}
	if code := workerRetryCode(err.Error()); code != "" {
		return code
	}
	var he *httpx.Error
	if errors.As(err, &he) {
		switch he.Code {
		case "busy", "provider_off":
			return he.Code
		case "conflict":
			if reason, _ := he.Details["reason"].(string); reason == "busy" {
				return "busy"
			}
		}
		if agentErr, _ := he.Details["agentError"].(string); agentErr != "" {
			if code := workerRetryCode(agentErr); code != "" {
				return code
			}
		}
	}
	var remote *hubproto.Error
	if errors.As(err, &remote) {
		switch remote.Code {
		case hubproto.CodeBusy:
			return "busy"
		case hubproto.CodeUnsupported:
			return "provider_off"
		}
		if code := workerRetryCode(remote.Text); code != "" {
			return code
		}
	}
	return ""
}

// isNegativeStartAck reports whether err is a typed refusal from the machine's
// start handler before a conversation started (never a network drop or timeout).
func isNegativeStartAck(err error, code string) bool {
	var remote *hubproto.Error
	if errors.As(err, &remote) {
		switch remote.Code {
		case hubproto.CodeNoLogin, hubproto.CodeBusy, hubproto.CodeUnsupported:
			return true
		case hubproto.CodeFailed:
			return isScopedPreflightCode(code)
		}
		return false
	}
	var he *httpx.Error
	if errors.As(err, &he) {
		switch he.Code {
		case hubproto.CodeNoLogin, "busy", "provider_off":
			return true
		case "conflict":
			reason, _ := he.Details["reason"].(string)
			return reason == "busy"
		case "machine_error":
			return isScopedPreflightCode(code)
		}
	}
	return false
}

func (s *Service) retryWorker(ctx context.Context, run WorkerRun, hash, code string) error {
	return s.retryWorkerAfter(ctx, run, hash, code, 0)
}
func (s *Service) retryWorkerAfter(ctx context.Context, run WorkerRun, hash, code string, minimum time.Duration) error {
	if handled, err := s.scopedFailure(ctx, run, RunRunning, hash, code, minimum, true); handled || err != nil {
		return err
	}
	if run.TriggerKind == TriggerDelta {
		handled, err := s.deferAccepted(ctx, run, hash, code, minimum)
		if handled || err != nil {
			return err
		}
	}
	return s.retryWorkerWithPrompt(ctx, run, hash, code, nil)
}

func (s *Service) retryWorkerWithPrompt(ctx context.Context, run WorkerRun, hash, feedback string, prompt *string) error {
	var retried bool
	err := s.d.DB.TxRetry(ctx, func(tx store.Store) error {
		q := tx.Q()
		res, err := q.Exec(ctx, `UPDATE dot_worker_runs SET status=?, retry_count=COALESCE(retry_count,0)+1,
			error=?, prompt_context=COALESCE(?,prompt_context), result_token_hash='', conversation_id='', started_at=0, timeout_at=0
			WHERE id=? AND status=? AND result_token_hash=? AND COALESCE(retry_count,0)<2`,
			RunQueued, feedback, prompt, run.ID, RunRunning, hash)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		retried = n > 0
		if err != nil || !retried {
			return err
		}
		return recordWorkerTimeout(ctx, q, run.ID, hash, feedback, store.Ms(s.d.Now()))
	})
	if err != nil || retried {
		return err
	}
	return s.failWorker(ctx, run, RunRunning, hash, feedback)
}

// A digest retries the same slot. Only digestProblems' bounded structural
// findings can cross into the next attempt. Never forward the failed report.
func (s *Service) retryDigest(ctx context.Context, run WorkerRun, hash string, start RoutineStart, problems []string) error {
	start.DigestFeedback = clip("Исправь ошибки предыдущей сводки. "+strings.Join(problems[:min(6, len(problems))], ". "), 900)
	_, err := s.transitionScoped(ctx, run, RunRunning, hash, "report_rejected", 0, true, false, &start)
	return err
}

func (s *Service) failWorker(ctx context.Context, run WorkerRun, status, hash, code string) error {
	if handled, err := s.scopedFailure(ctx, run, status, hash, code, 0, false); handled || err != nil {
		return err
	}
	now := store.Ms(s.d.Now())
	failed := false
	err := s.d.DB.TxRetry(ctx, func(tx store.Store) error {
		failed = false
		q := tx.Q()
		res, err := q.Exec(ctx, `UPDATE dot_worker_runs SET status=CASE WHEN accepted_as<>'' THEN 'attention' ELSE ? END,error=?,finished_at=?,result_token_hash=''
			WHERE id=? AND status=? AND result_token_hash=?`, RunFailed, code, now, run.ID, status, hash)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}

		failed = true
		return recordWorkerTimeout(ctx, q, run.ID, hash, code, now)
	})
	if err == nil && failed {
		s.ringSorted(ctx, run)
	}
	if err == nil && failed && run.TriggerKind == TriggerUserReply {
		return s.tellReplyFailed(ctx, run, code)
	}
	if err == nil && failed && run.TriggerKind != triggerRoutine {
		return s.remindAfterFailedWake(ctx, run.ID)
	}
	if err != nil || !failed || run.TriggerKind != triggerRoutine || s.d.RoutineResult == nil {
		return err
	}
	var start RoutineStart
	if json.Unmarshal([]byte(run.PromptContext), &start) != nil {
		return nil
	}
	_, err = s.d.RoutineResult(ctx, RoutineResult{LegacyRunID: start.RunID, WorkerRunID: run.ID, Owner: run.UserID, Error: code})
	return err
}

func recordWorkerTimeout(ctx context.Context, q store.Q, runID, attemptID, code string, now int64) error {
	switch code {
	case "timeout", "machine_timeout", "timeout_15m":
		_, err := q.Exec(ctx, `INSERT INTO dot_worker_timeouts (attempt_id, user_id, machine_id, finished_at)
			SELECT ?, user_id, machine_id, ? FROM dot_worker_runs WHERE id=? AND machine_id<>''`,
			attemptID, now, runID)
		return err
	default:
		return nil
	}
}

const workerTimeoutCooldown = time.Hour

// Only a finished run clears the penalty: a failure of any kind (no machine, quota, another timeout) proves nothing.
func (s *Service) coolingWorkerMachines(ctx context.Context, userID string) (map[string]bool, error) {
	rows, err := s.d.DB.Query(ctx, `SELECT t.machine_id
		FROM dot_worker_timeouts t
		WHERE t.user_id=? AND t.finished_at>? AND NOT EXISTS (
			SELECT 1 FROM dot_worker_runs r WHERE r.user_id=t.user_id AND r.machine_id=t.machine_id
			AND r.status=? AND r.finished_at>=t.finished_at
		)
		GROUP BY t.machine_id HAVING COUNT(*)>=2 AND MAX(t.finished_at)>?`,
		userID, store.Ms(s.d.Now().Add(-2*workerTimeoutCooldown)), RunDone,
		store.Ms(s.d.Now().Add(-workerTimeoutCooldown)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cooling := map[string]bool{}
	for rows.Next() {
		var machine string
		if err := rows.Scan(&machine); err != nil {
			return nil, err
		}
		cooling[machine] = true
	}
	return cooling, rows.Err()
}

// A fresh positive balance outranks an unknown one even during a cooldown.
func workerMachineScore(remaining float64, cooling bool) float64 {
	score := -2.0
	if remaining > 0 {
		score = min(remaining, 100) / 100
	}
	if !cooling {
		score++
	}
	return score
}
