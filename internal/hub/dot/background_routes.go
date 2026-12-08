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
	return []string{"claude", "gpt", "codex-exec", "antigravity", "qwen"}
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
	return err
}
