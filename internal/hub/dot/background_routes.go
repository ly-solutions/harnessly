package dot

import (
	"context"
	"encoding/json"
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
	// Default cascade: prefer benchmarked Antigravity (gemini-4-hydrogen-medium)
	// and Codex (gpt-6.1-terra) before Claude when the machine supports them; machines without
	// agyExec/codexExec automatically fall through to Claude.
	return []string{"antigravity", "codex-exec", "claude", "gpt", "qwen"}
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
// and DB provider circuit-breakers when configured, falling back to workerRoutes(r).
func (s *Service) workerRoutesForRun(ctx context.Context, r WorkerRun) ([]string, map[string]ModelChainStep) {
	stepByRoute := map[string]ModelChainStep{}
	if s == nil || s.d.DB == nil {
		return workerRoutes(r), stepByRoute
	}
	// If the person, their org, or system saved a custom chain policy, honour it (with DB breaker filtering).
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
				return routes, stepByRoute
			}
		}
	}
	// Default path: keep workerRoutes(r) order, but skip providers whose DB circuit-breaker is open.
	base := workerRoutes(r)
	nowMs := s.d.Now().UnixMilli()
	var filtered []string
	for _, rt := range base {
		prov := rt
		if rt == "codex-exec" {
			prov = "codex"
		}
		if br, ok := s.getBreaker(ctx, personalPayerKey(r.UserID), prov); ok && br.State == "open" && br.CooldownUntil > nowMs {
			continue
		}
		filtered = append(filtered, rt)
	}
	if len(filtered) == 0 {
		return base, stepByRoute
	}
	return filtered, stepByRoute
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
	if !isRouteError(code) || r.BackgroundProvider == "" || r.MachineID == "" {
		return nil
	}
	machine := r.MachineID
	if code == "quota" {
		machine = ""
	}
	if delay <= 0 {
		delay = 5 * time.Minute
	}
	delay = min(delay, 30*24*time.Hour)
	_, err := s.d.DB.Exec(ctx, `INSERT INTO dot_provider_holds(user_id,machine_id,provider,reason,until_at) SELECT ?,?,?,?,? WHERE EXISTS(SELECT 1 FROM dot_worker_runs WHERE id=? AND user_id=? AND result_token_hash=? AND status='running') ON CONFLICT(user_id,machine_id,provider) DO UPDATE SET until_at=excluded.until_at,reason=excluded.reason WHERE excluded.until_at>dot_provider_holds.until_at`, r.UserID, machine, r.BackgroundProvider, code, s.d.Now().Add(delay).UnixMilli(), r.ID, r.UserID, hash)
	// Record account-wide DB circuit-breaker only for account-wide quota exhaustion;
	// machine-local failures (no_login, single-machine rate_limit) stay scoped to
	// dot_provider_holds so healthy backup machines of the same user can still run.
	if err == nil && code == "quota" {
		prov := r.BackgroundProvider
		if prov == "codex-exec" {
			prov = "codex"
		}
		_ = s.RecordProviderFailure(ctx, personalPayerKey(r.UserID), prov, code, int(delay.Seconds()))
	}
	return err
}
