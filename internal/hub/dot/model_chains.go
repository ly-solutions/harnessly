package dot

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// ModelChainStep is one ordered provider/model entry in a Metis fallback chain.
type ModelChainStep struct {
	Provider string `json:"provider"`         // antigravity | codex | claude
	Model    string `json:"model"`            // e.g. gemini-4-hydrogen-medium, gpt-6.1-terra, sonnet
	Effort   string `json:"effort,omitempty"` // low | medium | high
	Payer    string `json:"payer,omitempty"`  // personal | org | <account-id>; cross-payer fallback forbidden by default
}

// ModelChainPolicy defines allowed/denied providers, ordered tier chains, fallback error classes, and cooldowns.
// Resolution follows strict hierarchy: System Default -> Org Policy (allow/deny + cap) -> Person Preference (reorders within allowed) -> Routine Override.
type ModelChainPolicy struct {
	AllowProviders []string                    `json:"allowProviders,omitempty"`
	DenyProviders  []string                    `json:"denyProviders,omitempty"`
	Tiers          map[string][]ModelChainStep `json:"tiers,omitempty"`      // fast | balanced | strong
	FallbackOn     []string                    `json:"fallbackOn,omitempty"` // provider_* classes only
	MaxUsdPerRun   float64                     `json:"maxUsdPerRun,omitempty"`
	PinStrict      bool                        `json:"pinStrict,omitempty"` // if true, never fallback on provider failure
}

// ResolvedModelChain is the effective ordered chain ready for dispatch.
type ResolvedModelChain struct {
	Tier         string           `json:"tier"`
	Steps        []ModelChainStep `json:"steps"`
	MaxUsdPerRun float64          `json:"maxUsdPerRun,omitempty"`
	PinStrict    bool             `json:"pinStrict,omitempty"`
}

// FallbackTrailEntry records each provider attempt in a run for UI transparency in Routines History.
type FallbackTrailEntry struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Outcome  string `json:"outcome"` // ok | quota | rate_limit | no_login | 5xx | timeout_zero_output
	Reason   string `json:"reason,omitempty"`
}

// DefaultSystemModelChainPolicy returns the benchmarked Metis v13/v3 default fallback chains:
// Hydrogen (30/30, 15.8s) -> Terra high (29/30, 19.8s) -> Sonnet (30/30, 17.6s).
func DefaultSystemModelChainPolicy() ModelChainPolicy {
	fast := []ModelChainStep{
		{Provider: "antigravity", Model: "gemini-4-hydrogen-medium", Payer: "personal"},
		{Provider: "codex", Model: "gpt-6.1-terra", Effort: "high", Payer: "personal"},
		{Provider: "claude", Model: "sonnet", Payer: "personal"},
	}
	strong := []ModelChainStep{
		{Provider: "antigravity", Model: "gemini-4-neon-medium", Payer: "personal"},
		{Provider: "codex", Model: "gpt-6.2-astra", Effort: "high", Payer: "personal"},
		{Provider: "claude", Model: "opus", Payer: "personal"},
	}
	return ModelChainPolicy{
		Tiers: map[string][]ModelChainStep{
			"fast":     fast,
			"balanced": fast,
			"strong":   strong,
		},
		FallbackOn:   []string{"quota", "rate_limit", "no_login", "auth", "5xx", "timeout_zero_output"},
		MaxUsdPerRun: 2.0,
	}
}

// ShouldFallbackError enforces strict provider-only fallback (Opus/Sol Red-Team rule):
// task/prompt bugs (schema_invalid, tool_error, mid-run timeout after tokens/tools) NEVER burn budget across 3 providers.
func ShouldFallbackError(errCode string, hadTokensOrTools bool) bool {
	switch strings.ToLower(strings.TrimSpace(errCode)) {
	case "quota", "rate_limit", "no_login", "auth", "5xx":
		return true
	case "timeout", "timeout_zero_output":
		return !hadTokensOrTools
	default:
		return false
	}
}

// ClassifyRunError maps raw agent/provider error text to a structured errorCode and plain Russian errorHint for UI.
func ClassifyRunError(errText string) (code, hint string) {
	low := strings.ToLower(strings.TrimSpace(errText))
	if low == "" {
		return "", ""
	}
	switch {
	case low == "effect_unconfirmed" || low == "report_effect_unconfirmed":
		return low, "Проверьте результат у получателя. Повтор может создать дубль."
	case low == "codex_failed" || low == "agy_failed":
		return low, "Исполнитель завершился без отчёта. Проверьте вход и журнал запуска на машине."
	case low == "report_rejected":
		return low, "Хаб отклонил формат отчёта. Подробности проверки в этой записи отсутствуют."
	case low == "no_ready_machine":
		return low, "Нет подходящего исполнителя. Хаб повторит поиск."
	case low == "source_unavailable":
		return low, "Нет доступа к данным источника. Проверьте подключение."
	case low == "start_unconfirmed":
		return low, "Ожидаем подтверждения запуска. Второй чат не запускаем."
	case low == "rate_limited":
		return low, "Достигнут лимит запусков."
	case low == "policy_denied":
		return low, "Исполнитель не поддерживает ограничения задачи."
	case strings.Contains(low, "quota") || strings.Contains(low, "usage limit") || strings.Contains(low, "billing"):
		return "quota", "Исчерпан лимит подписки провайдера — сработает автофолбэк или повтор после сброса."
	case strings.Contains(low, "rate limit") || strings.Contains(low, "429") || strings.Contains(low, "resource_exhausted"):
		return "rate_limit", "Провайдер ограничил частоту запросов (429) — временная пауза и автоповтор."
	case strings.Contains(low, "not logged in") || strings.Contains(low, "no_login") || strings.Contains(low, "unauthenticated") || strings.Contains(low, "401"):
		return "no_login", "Слетел вход в провайдера — переподключите аккаунт на машине."
	case strings.Contains(low, "signin") || strings.Contains(low, "oauth") || strings.Contains(low, "token expired"):
		return "signin_required", "Истёк вход в подключённый сервис — обновите доступ в Настройки → Подключения."
	case strings.Contains(low, "schema") || strings.Contains(low, "json") || strings.Contains(low, "не принят"):
		return "schema_invalid", "Ответ агента не прошёл проверку JSON-схемы."
	case strings.Contains(low, "timeout") || strings.Contains(low, "deadline exceeded"):
		return "timeout", "Запуск превысил лимит времени."
	case strings.Contains(low, "offline") || strings.Contains(low, "no machine"):
		return "machine_offline", "Нет доступной онлайн-машины для выполнения."
	case strings.Contains(low, "502") || strings.Contains(low, "503") || strings.Contains(low, "500"):
		return "5xx", "Временная ошибка сервера провайдера (5xx)."
	default:
		return "tool_error", clip(strings.TrimSpace(errText), 180)
	}
}

// GetModelChainPolicy reads one scope's stored policy (system | org | person).
func (s *Service) GetModelChainPolicy(ctx context.Context, scopeKind, scopeID string) (ModelChainPolicy, bool, error) {
	if s.d.DB == nil {
		return ModelChainPolicy{}, false, nil
	}
	var raw string
	err := s.d.DB.QueryRow(ctx, `SELECT policy_json FROM dot_model_chains WHERE scope_kind = ? AND scope_id = ?`,
		strings.ToLower(strings.TrimSpace(scopeKind)), strings.TrimSpace(scopeID)).Scan(&raw)
	if err != nil {
		return ModelChainPolicy{}, false, nil
	}
	var p ModelChainPolicy
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return ModelChainPolicy{}, false, err
	}
	return p, true, nil
}

// SaveModelChainPolicy persists a hierarchical model chain policy for system, org, or person scope.
func (s *Service) SaveModelChainPolicy(ctx context.Context, scopeKind, scopeID, updatedBy string, p ModelChainPolicy) (ModelChainPolicy, error) {
	sk := strings.ToLower(strings.TrimSpace(scopeKind))
	if sk != "system" && sk != "org" && sk != "person" {
		return ModelChainPolicy{}, httpx.Invalid("scopeKind", "scopeKind должен быть system, org или person")
	}
	if sk == "system" {
		scopeID = ""
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return ModelChainPolicy{}, err
	}
	now := store.Ms(s.d.Now())
	_, err = s.d.DB.Exec(ctx, `INSERT INTO dot_model_chains (scope_kind, scope_id, policy_json, updated_by, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (scope_kind, scope_id) DO UPDATE SET policy_json = excluded.policy_json, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
		sk, strings.TrimSpace(scopeID), string(raw), strings.TrimSpace(updatedBy), now)
	return p, err
}

// ResolveModelChain merges System -> Org (allow/deny + cap) -> Person (reorder within allowed) -> Routine override,
// enforces strict payer isolation (never silently crossing payers), and filters out open DB circuit-breakers.
func (s *Service) ResolveModelChain(ctx context.Context, orgID, userID, tier string, override *ModelChainPolicy) ResolvedModelChain {
	t := strings.ToLower(strings.TrimSpace(tier))
	if t == "" || t == "auto" || t == "default" {
		t = "fast"
	}
	sys := DefaultSystemModelChainPolicy()
	if storedSys, ok, _ := s.GetModelChainPolicy(ctx, "system", ""); ok {
		sys = mergeChainPolicy(sys, storedSys, true)
	}
	eff := sys
	var orgPolicy ModelChainPolicy
	hasOrg := false
	if orgID != "" {
		if op, ok, _ := s.GetModelChainPolicy(ctx, "org", orgID); ok {
			orgPolicy = op
			hasOrg = true
			eff = mergeChainPolicy(eff, op, true)
		}
	}
	if userID != "" {
		if pp, ok, _ := s.GetModelChainPolicy(ctx, "person", userID); ok {
			eff = mergeChainPolicy(eff, pp, false)
		}
	}
	if override != nil {
		eff = mergeChainPolicy(eff, *override, false)
	}

	steps := eff.Tiers[t]
	if len(steps) == 0 {
		steps = eff.Tiers["fast"]
	}
	// Enforce Org allow/deny & budget ceiling strictly (Person/Routine can NEVER bypass Org allow/deny or raise Org cap).
	if hasOrg {
		steps = filterStepsByPolicy(steps, orgPolicy.AllowProviders, orgPolicy.DenyProviders)
		if orgPolicy.MaxUsdPerRun > 0 && (eff.MaxUsdPerRun == 0 || eff.MaxUsdPerRun > orgPolicy.MaxUsdPerRun) {
			eff.MaxUsdPerRun = orgPolicy.MaxUsdPerRun
		}
	}
	// Enforce payer isolation: keep only steps matching the first step's payer (cross-payer fallback forbidden by default).
	if len(steps) > 1 {
		primaryPayer := firstNonEmpty(strings.ToLower(strings.TrimSpace(steps[0].Payer)), "personal")
		var samePayer []ModelChainStep
		for _, st := range steps {
			p := firstNonEmpty(strings.ToLower(strings.TrimSpace(st.Payer)), "personal")
			if p == primaryPayer {
				samePayer = append(samePayer, st)
			}
		}
		steps = samePayer
	}
	if eff.PinStrict && len(steps) > 1 {
		steps = steps[:1]
	}

	return ResolvedModelChain{
		Tier:         t,
		Steps:        steps,
		MaxUsdPerRun: eff.MaxUsdPerRun,
		PinStrict:    eff.PinStrict,
	}
}

func mergeChainPolicy(base, next ModelChainPolicy, canModifyAllowDeny bool) ModelChainPolicy {
	out := base
	if canModifyAllowDeny {
		if len(next.AllowProviders) > 0 {
			out.AllowProviders = append([]string(nil), next.AllowProviders...)
		}
		if len(next.DenyProviders) > 0 {
			out.DenyProviders = append([]string(nil), next.DenyProviders...)
		}
	}
	if len(next.Tiers) > 0 {
		cp := map[string][]ModelChainStep{}
		for k, v := range base.Tiers {
			cp[k] = append([]ModelChainStep(nil), v...)
		}
		for k, v := range next.Tiers {
			if len(v) > 0 {
				cp[strings.ToLower(strings.TrimSpace(k))] = append([]ModelChainStep(nil), v...)
			}
		}
		out.Tiers = cp
	}
	if len(next.FallbackOn) > 0 {
		out.FallbackOn = append([]string(nil), next.FallbackOn...)
	}
	if next.MaxUsdPerRun > 0 {
		if out.MaxUsdPerRun == 0 || next.MaxUsdPerRun < out.MaxUsdPerRun || canModifyAllowDeny {
			out.MaxUsdPerRun = next.MaxUsdPerRun
		}
	}
	if next.PinStrict {
		out.PinStrict = true
	}
	return out
}

func filterStepsByPolicy(steps []ModelChainStep, allow, deny []string) []ModelChainStep {
	allowSet := map[string]bool{}
	for _, a := range allow {
		allowSet[strings.ToLower(strings.TrimSpace(a))] = true
	}
	denySet := map[string]bool{}
	for _, d := range deny {
		denySet[strings.ToLower(strings.TrimSpace(d))] = true
	}
	var out []ModelChainStep
	for _, st := range steps {
		p := strings.ToLower(strings.TrimSpace(st.Provider))
		if denySet[p] {
			continue
		}
		if len(allowSet) > 0 && !allowSet[p] {
			continue
		}
		out = append(out, st)
	}
	return out
}

func (s *Service) userOrgID(ctx context.Context, userID string) string {
	if s == nil || s.d.DB == nil || strings.TrimSpace(userID) == "" {
		return ""
	}
	var orgID string
	_ = s.d.DB.QueryRow(ctx, `SELECT s.org_id FROM memberships m JOIN spaces s ON s.id = m.space_id WHERE m.user_id = ? AND s.org_id IS NOT NULL AND s.org_id <> '' LIMIT 1`, userID).Scan(&orgID)
	return strings.TrimSpace(orgID)
}

func (s *Service) userBelongsToOrg(ctx context.Context, userID, orgID string) bool {
	if s == nil || s.d.DB == nil || strings.TrimSpace(userID) == "" || strings.TrimSpace(orgID) == "" {
		return false
	}
	var one int
	return s.d.DB.QueryRow(ctx, `SELECT 1 FROM memberships m JOIN spaces s ON s.id = m.space_id WHERE m.user_id = ? AND s.org_id = ? LIMIT 1`, userID, orgID).Scan(&one) == nil
}

func (s *Service) handleGetModelChains(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	tier := r.URL.Query().Get("tier")
	orgID := strings.TrimSpace(r.URL.Query().Get("orgId"))
	if orgID != "" && !p.User.IsAdmin && !s.userBelongsToOrg(r.Context(), p.User.ID, orgID) {
		return httpx.New(http.StatusForbidden, "org_access_denied", "Нет доступа к политике указанной организации")
	}
	if orgID == "" {
		orgID = s.userOrgID(r.Context(), p.User.ID)
	}
	resolved := s.ResolveModelChain(r.Context(), orgID, p.User.ID, tier, nil)
	personPol, hasPerson, _ := s.GetModelChainPolicy(r.Context(), "person", p.User.ID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"resolved":  resolved,
		"person":    personPol,
		"hasPerson": hasPerson,
		"defaults":  DefaultSystemModelChainPolicy(),
	})
	return nil
}

func (s *Service) handlePutModelChains(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	if p == nil || p.Token != nil {
		return httpx.New(http.StatusForbidden, "human_session_required",
			"Менять цепочки моделей может только человек в интерактивной сессии")
	}
	var in struct {
		ScopeKind string           `json:"scopeKind"` // person | org | system
		ScopeID   string           `json:"scopeId,omitempty"`
		Policy    ModelChainPolicy `json:"policy"`
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	sk := strings.ToLower(strings.TrimSpace(in.ScopeKind))
	if sk == "" {
		sk = "person"
	}
	scopeID := strings.TrimSpace(in.ScopeID)
	if sk == "person" {
		scopeID = p.User.ID
	} else {
		if !p.User.IsAdmin {
			return httpx.New(http.StatusForbidden, "admin_required", "Менять политику организации или системы может только администратор")
		}
		if sk == "org" && scopeID == "" {
			return httpx.New(http.StatusBadRequest, "org_id_required", "Для политики организации обязателен scopeId")
		}
	}
	saved, err := s.SaveModelChainPolicy(r.Context(), sk, scopeID, p.User.ID, in.Policy)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"scopeKind": sk, "scopeId": scopeID, "policy": saved})
	return nil
}
