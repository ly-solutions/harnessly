package dot

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

type holdKey struct{ machine, provider string }

// A model named by the owner selects both the initial provider and the capability
// class; untrusted event text never chooses a stronger model or another account.
func routineModelName(r WorkerRun) string {
	if r.TriggerKind != triggerRoutine {
		return ""
	}
	var v RoutineStart
	if json.Unmarshal([]byte(r.PromptContext), &v) != nil {
		return ""
	}
	return strings.ToLower(v.Model)
}
func workerRoutes(r WorkerRun) []string {
	m := routineModelName(r)
	if strings.HasPrefix(m, "gpt-") {
		return []string{"gpt", "codex-exec", "antigravity", "qwen"}
	}
	if strings.HasPrefix(m, "gemini-") {
		return []string{"antigravity", "claude", "gpt", "codex-exec", "qwen"}
	}
	if m == "qwen4-max" {
		return []string{"qwen"}
	}
	if m == "sonnet" || m == "haiku" || m == "opus" || strings.HasPrefix(m, "claude-") {
		return []string{"claude", "gpt", "codex-exec", "antigravity", "qwen"}
	}
	// The work step researches and writes: it starts where the person's whole environment is.
	if r.TriggerKind == TriggerDelta && workStage(r) {
		return []string{"claude", "gpt", "antigravity", "codex-exec", "qwen"}
	}
	// Default cascade: prefer benchmarked Antigravity (gemini-4-hydrogen-medium)
	// and Codex (gpt-6.1-terra) before Claude when the machine supports them; machines without
	// agyTools/codexExec automatically fall through to Claude.
	return []string{"antigravity", "codex-exec", "claude", "gpt", "qwen"}
}

// readsChat is the sorting of a chat message.
func readsChat(r WorkerRun) bool {
	var e BusDeltaContext
	return r.TriggerKind == TriggerDelta && json.Unmarshal([]byte(r.PromptContext), &e) == nil && e.Type == "chat.message"
}

// Both routes use the personal GPT account. A stand-alone Codex execution
// is explicitly told not to use the hub or the CLI. Keep its place for
// text-only triage. For a required read, prefer the existing read-only
// chat route at the same provider position, with the same model policy.
// The dispatcher still checks availability, quota, holds and permissions.
func routesForReads(r WorkerRun, routes []string) []string {
	if r.TriggerKind != TriggerDelta || r.SafetyMode != SafetyReadOnlyDraft {
		return routes
	}
	var e BusDeltaContext
	if json.Unmarshal([]byte(r.PromptContext), &e) != nil || e.EventID == "" {
		return routes
	}
	probe := probeOf(r) != nil
	if !probe && e.Stage != "work" && strings.TrimSpace(e.Ref) == "" && r.WatchItemID == "" {
		return routes
	}
	idx, chat := slices.Index(routes, "codex-exec"), slices.Index(routes, "gpt")
	if idx == -1 || chat == -1 {
		return routes
	}
	out := slices.Clone(routes)
	if idx < chat {
		copy(out[idx+1:chat+1], out[idx:chat])
		out[idx] = "gpt"
		idx++
	}
	if probe {
		// This child can succeed only by returning evidence of a fresh read.
		// The isolated process cannot provide that evidence even as a fallback.
		out = slices.Delete(out, idx, idx+1)
	}
	return out
}

func chainProviderToRoutes(provider string) []string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "antigravity":
		return []string{"antigravity"}
	case "codex":
		return []string{"codex-exec", "gpt"}
	case "gpt":
		return []string{"gpt", "codex-exec"}
	case "claude":
		return []string{"claude"}
	case "qwen":
		return []string{"qwen"}
	default:
		return nil
	}
}

// workerRoutesForRun resolves the route order using hierarchical dot_model_chains
// when configured, falling back to workerRoutes(r). A provider that refused is skipped by dot_provider_holds.
func (s *Service) workerRoutesForRun(ctx context.Context, r WorkerRun) ([]string, map[string]ModelChainStep) {
	stepByRoute := map[string]ModelChainStep{}
	if s == nil || s.d.DB == nil {
		return routesForReads(r, workerRoutes(r)), stepByRoute
	}
	// If the person, their org, or system saved a custom chain policy, honour it.
	orgID := s.userOrgID(ctx, r.UserID)
	var customCount int
	_ = s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_model_chains WHERE (scope_kind='person' AND scope_id=?) OR (scope_kind='org' AND scope_id=?) OR scope_kind='system'`, r.UserID, orgID).Scan(&customCount)
	if customCount > 0 && routineModelName(r) == "" {
		tier, _ := workerTierAndModel(r)
		if tier != "strong" {
			tier = "fast"
		}
		resolved := s.ResolveModelChain(ctx, orgID, r.UserID, tier, nil)
		if len(resolved.Steps) > 0 {
			seen := map[string]bool{}
			var routes []string
			for _, st := range resolved.Steps {
				for _, rt := range chainProviderToRoutes(st.Provider) {
					if !seen[rt] {
						seen[rt] = true
						routes = append(routes, rt)
						stepByRoute[rt] = st
					}
				}
			}
			if len(routes) > 0 {
				return routesForReads(r, routes), stepByRoute
			}
		}
	}
	return routesForReads(r, workerRoutes(r)), stepByRoute
}

func (s *Service) providerHolds(ctx context.Context, user string) (map[holdKey]bool, error) {
	rows, err := s.d.DB.Query(ctx, `SELECT machine_id,provider FROM dot_provider_holds WHERE user_id=? AND until_at>?`, user, s.d.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[holdKey]bool{}
	for rows.Next() {
		var k holdKey
		if err := rows.Scan(&k.machine, &k.provider); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}

// Holds apply to background work only. A definite quota is scoped conservatively
// to the owner/provider; machine-local login and transport failures are not.
func (s *Service) holdProvider(ctx context.Context, r WorkerRun, hash, code string, delay time.Duration) error {
	if (!isRouteError(code) && code != "start_failed") || r.BackgroundProvider == "" || r.MachineID == "" {
		return nil
	}
	machine := r.MachineID
	if code == "quota" {
		machine = ""
	}
	if delay <= 0 {
		if code == "no_login" {
			delay = 2 * time.Hour
		} else {
			delay = 5 * time.Minute
		}
	}
	delay = min(delay, 30*24*time.Hour)
	_, err := s.d.DB.Exec(ctx, `INSERT INTO dot_provider_holds(user_id,machine_id,provider,reason,until_at) SELECT ?,?,?,?,? WHERE EXISTS(SELECT 1 FROM dot_worker_runs WHERE id=? AND user_id=? AND result_token_hash=? AND status='running') ON CONFLICT(user_id,machine_id,provider) DO UPDATE SET until_at=excluded.until_at,reason=excluded.reason WHERE excluded.until_at>dot_provider_holds.until_at`, r.UserID, machine, r.BackgroundProvider, code, s.d.Now().Add(delay).UnixMilli(), r.ID, r.UserID, hash)
	return err
}

const providerTimeoutHold = 2 * time.Hour

// holdProviderOnTimeout puts (machine, provider) on hold after repeated timeout_15m
// without an intervening successful completion (including retries of the same work run),
// so subsequent attempts fall back to another live provider instead of timing out 100% of work runs.
func (s *Service) holdProviderOnTimeout(ctx context.Context, r WorkerRun, hash string) error {
	if r.BackgroundProvider == "" || r.MachineID == "" {
		return nil
	}
	now := s.d.Now()
	since := now.Add(-max(workerTimeoutCooldown, providerTimeoutHold)).UnixMilli()
	var prevTimeout int64
	_ = s.d.DB.QueryRow(ctx, `SELECT COALESCE(MAX(finished_at), 0) FROM dot_worker_runs
		WHERE user_id=? AND machine_id=? AND background_provider=? AND error='timeout_15m' AND finished_at>?`,
		r.UserID, r.MachineID, r.BackgroundProvider, since).Scan(&prevTimeout)
	if prevTimeout == 0 {
		return nil
	}
	var recovered int64
	_ = s.d.DB.QueryRow(ctx, `SELECT COALESCE(MAX(finished_at), 0) FROM dot_worker_runs
		WHERE user_id=? AND machine_id=? AND background_provider=? AND status=? AND finished_at>=?`,
		r.UserID, r.MachineID, r.BackgroundProvider, RunDone, prevTimeout).Scan(&recovered)
	if recovered >= prevTimeout {
		return nil
	}
	_, err := s.d.DB.Exec(ctx, `INSERT INTO dot_provider_holds(user_id,machine_id,provider,reason,until_at)
		SELECT ?,?,?,?,? WHERE EXISTS(SELECT 1 FROM dot_worker_runs WHERE id=? AND user_id=? AND result_token_hash=? AND status='running')
		ON CONFLICT(user_id,machine_id,provider) DO UPDATE SET until_at=excluded.until_at,reason=excluded.reason WHERE excluded.until_at>dot_provider_holds.until_at`,
		r.UserID, r.MachineID, r.BackgroundProvider, "timeout_15m", now.Add(providerTimeoutHold).UnixMilli(), r.ID, r.UserID, hash)
	return err
}
