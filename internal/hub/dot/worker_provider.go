package dot

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

const workerProviderProbeTimeout = 5 * time.Second
const providerSampleMaxAge = 5 * time.Minute

type workerProviderState struct {
	ready         bool
	noLogin       bool
	fallbackReady bool
	remaining     float64
}

func (s *Service) workerProviderState(ctx context.Context, machine string) workerProviderState {
	windows, err := s.d.DB.S().ProviderWindowsOfMachine(ctx, machine)
	if err != nil {
		return workerProviderState{}
	}
	remaining := workerProviderRemaining(windows, hubproto.ProviderClaude, s.d.Now())
	raw, err := s.d.Links.Do(ctx, machine, hubproto.OpAgentsStatus,
		map[string]any{"providers": []string{hubproto.ProviderClaude}}, workerProviderProbeTimeout)
	if err != nil {
		return workerProviderState{}
	}
	var answer struct {
		Agents       []hubproto.AgentStatus `json:"agents"`
		TierFallback bool                   `json:"tierFallback"`
	}
	if json.Unmarshal(raw, &answer) != nil {
		return workerProviderState{}
	}
	for _, agent := range answer.Agents {
		if agent.Provider == hubproto.ProviderClaude {
			return workerProviderState{
				ready:         remaining != 0 && agent.Installed && agent.Login == hubproto.LoggedIn,
				noLogin:       agent.Installed && agent.Login == hubproto.LoggedOut,
				fallbackReady: agent.Installed && answer.TierFallback,
				remaining:     remaining,
			}
		}
	}
	return workerProviderState{}
}

// A stale or reset measurement is unknown. A known balance takes priority over an unknown one.
func workerProviderRemaining(windows []store.ProviderWindow, provider string, now time.Time) float64 {
	remaining := -1.0
	for _, w := range windows {
		if w.Provider != provider || w.SampledAt < now.Add(-providerSampleMaxAge).UnixMilli() ||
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

func workerRetryCode(message string) string {
	code, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(message)), ":")
	switch code {
	case "no_login", "rate_limit", "quota", "timeout", "machine_timeout", "timeout_15m":
		return code
	}
	return ""
}

func (s *Service) retryWorker(ctx context.Context, run WorkerRun, hash, code string) error {
	res, err := s.d.DB.Exec(ctx, `UPDATE dot_worker_runs SET status=?, retry_count=COALESCE(retry_count,0)+1,
		error=?, result_token_hash='', conversation_id='', started_at=0, timeout_at=0
		WHERE id=? AND status=? AND result_token_hash=? AND COALESCE(retry_count,0)<2`, RunQueued, code, run.ID, RunRunning, hash)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	return s.failWorker(ctx, run, RunRunning, hash, code)
}

func (s *Service) failWorker(ctx context.Context, run WorkerRun, status, hash, code string) error {
	now := store.Ms(s.d.Now())
	failed := false
	err := s.d.DB.TxRetry(ctx, func(tx store.Store) error {
		failed = false
		q := tx.Q()
		res, err := q.Exec(ctx, `UPDATE dot_worker_runs SET status=?,error=?,finished_at=?,result_token_hash=''
			WHERE id=? AND status=? AND result_token_hash=?`, RunFailed, code, now, run.ID, status, hash)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		message := "Метис не смог завершить проверку. Результат этой проверки недоступен."
		if code == "no_login" {
			message = "Метис не смог выполнить проверку: Claude сейчас недоступен."
		}
		_, err = s.appendMessage(ctx, q, Message{UserID: run.UserID, Role: RoleDot, Body: message, SourceKind: run.SourceKind, WatchItemID: run.WatchItemID})
		failed = err == nil
		return err
	})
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
