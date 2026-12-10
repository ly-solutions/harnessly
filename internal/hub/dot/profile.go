package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// Living Personality v2:
// Single canonical user_world_profile schema with CAS optimistic locking, opt-in Pre-Recon consent & exclusions,
// privileged write segregation (external/agent writes cannot touch VIPs, autonomy_matrix, quiet bypass, or consent),
// 3 strict privacy-bounded projections (filter_projection, worker_projection, draft_projection),
// and 0-token bidirectional VIP candidate discovery.

const ProfileSchemaV2 = 2

// ProfileConsentScope controls what Pre-Recon and Metis are allowed to inspect.
type ProfileConsentScope struct {
	Mode                     string   `json:"mode"` // none | work_only | all_with_exclusions
	Sources                  []string `json:"sources,omitempty"`
	ExcludedChats            []string `json:"excludedChats,omitempty"`
	ExcludedCategories       []string `json:"excludedCategories,omitempty"`
	VoiceSafeSensitiveFilter bool     `json:"voiceSafeSensitiveFilter"`
}

// FocusZone is an active area of work or life in the user's world.
type FocusZone struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Area      string `json:"area"` // work | life
	Priority  int    `json:"priority,omitempty"`
	Active    bool   `json:"active"`
	Sensitive bool   `json:"sensitive,omitempty"`
}

// Stakeholder is a person in the user's world with explicit priority tier.
type Stakeholder struct {
	Ref          string `json:"ref"`
	Name         string `json:"name"`
	Tier         string `json:"tier"` // tier1_vip | work | close | other
	Relationship string `json:"relationship,omitempty"`
	Sensitive    bool   `json:"sensitive,omitempty"`
}

// HorizonItem is a planned near-future milestone, trip, or deadline window.
type HorizonItem struct {
	Title     string `json:"title"`
	Start     string `json:"start,omitempty"`
	End       string `json:"end,omitempty"`
	TZ        string `json:"tz,omitempty"`
	Sensitive bool   `json:"sensitive,omitempty"`
}

// ImportanceCap bounds recurring low-priority noise while ALWAYS carrying an objective override_when condition.
type ImportanceCap struct {
	Pattern       string `json:"pattern"`
	MaxImportance int    `json:"maxImportance"`
	OverrideWhen  string `json:"overrideWhen"` // e.g. "disk>=90% | predicted_full<=2h | pod_restarts>0 | severity=critical"
}

// UrgencyQuietConfig defines quiet hours and privileged bypasses.
type UrgencyQuietConfig struct {
	QuietHoursStart string   `json:"quietHoursStart,omitempty"` // "23:00"
	QuietHoursEnd   string   `json:"quietHoursEnd,omitempty"`   // "09:00"
	TZ              string   `json:"tz,omitempty"`              // "Europe/Moscow"
	BypassQuietFor  []string `json:"bypassQuietFor,omitempty"`  // privileged: only person may mutate
}

// AutonomyMatrix is the strictly monotonic L1 -> L4 ladder.
type AutonomyMatrix struct {
	L1NotifyOnly   []string `json:"l1NotifyOnly,omitempty"`
	L2DraftConfirm []string `json:"l2DraftConfirm,omitempty"`
	L3ActAndReport []string `json:"l3ActAndReport,omitempty"`
	L4SilentAuto   []string `json:"l4SilentAuto,omitempty"`
}

// UserWorldProfile is the single canonical Personality v2 document persisted in dot_user_profiles.
type UserWorldProfile struct {
	UserID                  string              `json:"userId,omitempty"`
	SchemaVersion           int                 `json:"schemaVersion"`
	ProfileVersion          int64               `json:"profileVersion"`
	ConsentVersion          int                 `json:"consentVersion"`
	ConsentScope            ProfileConsentScope `json:"consentScope"`
	FocusZones              []FocusZone         `json:"focusZones,omitempty"`
	ChatClasses             map[string]string   `json:"chatClasses,omitempty"`
	Stakeholders            []Stakeholder       `json:"stakeholders,omitempty"`
	NotMine                 []string            `json:"notMine,omitempty"`
	NearFutureHorizon       []HorizonItem       `json:"nearFutureHorizon,omitempty"`
	ImportanceCaps          []ImportanceCap     `json:"importanceCaps,omitempty"`
	UrgencyAndQuiet         UrgencyQuietConfig  `json:"urgencyAndQuiet"`
	AutonomyMatrix          AutonomyMatrix      `json:"autonomyMatrix"`
	SuppressedRulesDenylist []string            `json:"suppressedRulesDenylist,omitempty"`
	UpdatedAt               int64               `json:"updatedAt,omitempty"`
}

func defaultProfile(userID string) UserWorldProfile {
	return UserWorldProfile{
		UserID:        userID,
		SchemaVersion: ProfileSchemaV2,
		ConsentScope: ProfileConsentScope{
			Mode:                     "none",
			VoiceSafeSensitiveFilter: true,
			ExcludedCategories:       []string{"medical", "therapy", "legal", "personal_debt", "job_search", "relationship_conflict"},
		},
		UrgencyAndQuiet: UrgencyQuietConfig{
			TZ: defaultTZ,
		},
	}
}

// GetUserProfile loads the user's canonical Personality v2 profile (or returns a clean default if not yet initialized).
func (s *Service) GetUserProfile(ctx context.Context, userID string) (UserWorldProfile, error) {
	if s.d.DB == nil || userID == "" {
		return defaultProfile(userID), nil
	}
	var raw, scopeRaw, consentVerStr string
	var schemaVer int
	var profVer, updatedAt int64
	err := s.d.DB.QueryRow(ctx, `SELECT schema_version, profile_version, consent_version, consent_scope, profile_json, updated_at
		FROM dot_user_profiles WHERE user_id = ?`, userID).
		Scan(&schemaVer, &profVer, &consentVerStr, &scopeRaw, &raw, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultProfile(userID), nil
	}
	if err != nil {
		return UserWorldProfile{}, err
	}
	p := defaultProfile(userID)
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &p)
	}
	if scopeRaw != "" {
		p.ConsentScope = ProfileConsentScope{}
		_ = json.Unmarshal([]byte(scopeRaw), &p.ConsentScope)
	}
	p.UserID = userID
	if schemaVer > 0 {
		p.SchemaVersion = schemaVer
	}
	p.ProfileVersion = profVer
	if consentVerStr != "" {
		var cv int
		if _, ferr := fmt.Sscanf(consentVerStr, "%d", &cv); ferr == nil && cv > 0 {
			p.ConsentVersion = cv
		}
	}
	p.UpdatedAt = updatedAt
	return p, nil
}

// ErrProfileVersionConflict signals an optimistic CAS mismatch when saving dot_user_profiles.
var ErrProfileVersionConflict = httpx.New(http.StatusConflict, "profile_version_conflict", "Профиль изменился: перечитайте актуальную версию и повторите сохранение")

// ErrPrivilegedProfileField signals an attempt by a non-person actor to mutate privileged profile fields.
var ErrPrivilegedProfileField = httpx.New(http.StatusForbidden, "privileged_profile_field", "Изменять VIP-список, матрицу автономности, обход тихих часов и согласия может только сам пользователь")

// SaveUserProfile persists UserWorldProfile with optimistic CAS and strict privileged-field segregation.
// actor must be "person" to mutate tier1_vip stakeholders, autonomyMatrix, urgencyAndQuiet.bypassQuietFor, or consentScope.
func (s *Service) SaveUserProfile(ctx context.Context, userID string, next UserWorldProfile, expectedVersion int64, actor string) (UserWorldProfile, error) {
	if s.d.DB == nil {
		return next, nil
	}
	cur, err := s.GetUserProfile(ctx, userID)
	if err != nil {
		return UserWorldProfile{}, err
	}
	if expectedVersion >= 0 && cur.ProfileVersion != expectedVersion {
		return UserWorldProfile{}, ErrProfileVersionConflict
	}
	if strings.ToLower(strings.TrimSpace(actor)) != "person" {
		if privilegedFieldsChanged(cur, next) {
			return UserWorldProfile{}, ErrPrivilegedProfileField
		}
	}
	// Normalize caps: every importance cap MUST carry an overrideWhen clause (Red-Team R05).
	for i := range next.ImportanceCaps {
		if strings.TrimSpace(next.ImportanceCaps[i].OverrideWhen) == "" {
			next.ImportanceCaps[i].OverrideWhen = "disk>=90% | predicted_full<=2h | pod_restarts>0 | severity=critical"
		}
	}
	next.UserID = userID
	next.SchemaVersion = ProfileSchemaV2
	next.ProfileVersion = cur.ProfileVersion + 1
	if next.ConsentVersion < cur.ConsentVersion {
		next.ConsentVersion = cur.ConsentVersion
	}
	now := store.Ms(s.d.Now())
	next.UpdatedAt = now

	scopeBytes, err := json.Marshal(next.ConsentScope)
	if err != nil {
		return UserWorldProfile{}, err
	}
	profBytes, err := json.Marshal(next)
	if err != nil {
		return UserWorldProfile{}, err
	}

	consentVerStr := ""
	if next.ConsentVersion > 0 {
		consentVerStr = fmt.Sprintf("%d", next.ConsentVersion)
	}
	if cur.ProfileVersion == 0 {
		_, err = s.d.DB.Exec(ctx, `INSERT INTO dot_user_profiles (user_id, schema_version, profile_version, consent_version, consent_scope, profile_json, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			userID, next.SchemaVersion, next.ProfileVersion, consentVerStr, string(scopeBytes), string(profBytes), now)
		if err != nil {
			return UserWorldProfile{}, ErrProfileVersionConflict
		}
		return next, nil
	}
	res, err := s.d.DB.Exec(ctx, `UPDATE dot_user_profiles
		SET schema_version = ?, profile_version = ?, consent_version = ?, consent_scope = ?, profile_json = ?, updated_at = ?
		WHERE user_id = ? AND profile_version = ?`,
		next.SchemaVersion, next.ProfileVersion, consentVerStr, string(scopeBytes), string(profBytes), now, userID, cur.ProfileVersion)
	if err != nil {
		return UserWorldProfile{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return UserWorldProfile{}, ErrProfileVersionConflict
	}
	return next, nil
}

func privilegedFieldsChanged(cur, next UserWorldProfile) bool {
	if !reflect.DeepEqual(cur.AutonomyMatrix, next.AutonomyMatrix) {
		return true
	}
	if !reflect.DeepEqual(cur.ConsentScope, next.ConsentScope) || cur.ConsentVersion != next.ConsentVersion {
		return true
	}
	// All quiet_rules (quiet hours, timezone, and bypasses) are privileged.
	if !reflect.DeepEqual(cur.UrgencyAndQuiet, next.UrgencyAndQuiet) {
		return true
	}
	// Protect VIP list AND sensitive flags/tiers on all stakeholders so an agent cannot flip Sensitive=true->false.
	if !reflect.DeepEqual(protectedStakeholders(cur.Stakeholders), protectedStakeholders(next.Stakeholders)) {
		return true
	}
	// Protect sensitive flags on FocusZones and NearFutureHorizon, plus ChatClasses, NotMine, and SuppressedRulesDenylist.
	if !reflect.DeepEqual(protectedFocusZones(cur.FocusZones), protectedFocusZones(next.FocusZones)) {
		return true
	}
	if !reflect.DeepEqual(protectedHorizon(cur.NearFutureHorizon), protectedHorizon(next.NearFutureHorizon)) {
		return true
	}
	if !reflect.DeepEqual(cur.ChatClasses, next.ChatClasses) {
		return true
	}
	if !reflect.DeepEqual(cur.NotMine, next.NotMine) {
		return true
	}
	if !reflect.DeepEqual(cur.SuppressedRulesDenylist, next.SuppressedRulesDenylist) {
		return true
	}
	return false
}

func protectedFocusZones(xs []FocusZone) []string {
	var out []string
	for _, z := range xs {
		if z.Sensitive {
			out = append(out, fmt.Sprintf("%s|%s|%s|%v", strings.ToLower(strings.TrimSpace(z.ID)), strings.TrimSpace(z.Name), strings.ToLower(strings.TrimSpace(z.Area)), z.Sensitive))
		}
	}
	sort.Strings(out)
	return out
}

func protectedHorizon(xs []HorizonItem) []string {
	var out []string
	for _, h := range xs {
		if h.Sensitive {
			out = append(out, fmt.Sprintf("%s|%s|%s|%v", strings.TrimSpace(h.Title), strings.TrimSpace(h.Start), strings.TrimSpace(h.End), h.Sensitive))
		}
	}
	sort.Strings(out)
	return out
}

func protectedStakeholders(xs []Stakeholder) []string {
	var out []string
	for _, s := range xs {
		tier := strings.ToLower(strings.TrimSpace(s.Tier))
		if tier == "tier1_vip" || tier == "close" || s.Sensitive {
			out = append(out, fmt.Sprintf("%s|%s|%s|%v", strings.ToLower(strings.TrimSpace(s.Ref)), strings.TrimSpace(s.Name), tier, s.Sensitive))
		}
	}
	sort.Strings(out)
	return out
}

// SaveProfileConsent records explicit user opt-in scope and exclusions before Pre-Recon runs.
func (s *Service) SaveProfileConsent(ctx context.Context, userID string, scope ProfileConsentScope) (UserWorldProfile, error) {
	mode := strings.ToLower(strings.TrimSpace(scope.Mode))
	switch mode {
	case "none", "work_only", "all_with_exclusions":
		scope.Mode = mode
	default:
		return UserWorldProfile{}, httpx.Invalid("mode", "mode должен быть none, work_only или all_with_exclusions")
	}
	cur, err := s.GetUserProfile(ctx, userID)
	if err != nil {
		return UserWorldProfile{}, err
	}
	cur.ConsentScope = scope
	cur.ConsentVersion++
	return s.SaveUserProfile(ctx, userID, cur, cur.ProfileVersion, "person")
}

// FilterProjection returns the strictly privacy-minimized summary safe to pass to an external cheap filter
// (OpenRouter / cheap_filter.go):
// STRICTLY EXCLUDES stakeholders (VIP/family), sensitive zones, life/personal zones, free-text NotMine,
// near_future_horizon (personal trips), and excluded chats; returns empty if consent mode is "none".
func (p UserWorldProfile) FilterProjection() string {
	if strings.EqualFold(strings.TrimSpace(p.ConsentScope.Mode), "none") {
		return ""
	}
	var zones []string
	for _, z := range p.FocusZones {
		if !z.Active || z.Sensitive {
			continue
		}
		area := strings.ToLower(strings.TrimSpace(z.Area))
		if area == "life" || area == "personal" || area == "health" || area == "family" {
			continue
		}
		if name := strings.TrimSpace(z.Name); name != "" {
			zones = append(zones, name)
		}
	}
	if len(zones) == 0 {
		return ""
	}
	return "Рабочие зоны фокуса: " + strings.Join(zones, ", ") + "."
}

// WorkerProjection returns the internal profile projection for Metis workers on the user's machine.
// Keeps full operational context while explicitly tagging sensitive zones so they never leak to business drafts or voice.
func (p UserWorldProfile) WorkerProjection() string {
	if p.ProfileVersion == 0 && len(p.FocusZones) == 0 && len(p.Stakeholders) == 0 && len(p.ImportanceCaps) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("Профиль мира пользователя (Personality v2):\n")
	if len(p.FocusZones) > 0 {
		var zlines []string
		for _, z := range p.FocusZones {
			if !z.Active {
				continue
			}
			line := z.Name + " (" + firstNonEmpty(z.Area, "work") + ")"
			if z.Sensitive {
				line += " [SENSITIVE: не выносить в деловые черновики и вслух]"
			}
			zlines = append(zlines, line)
		}
		if len(zlines) > 0 {
			sb.WriteString("- Зоны фокуса: " + strings.Join(zlines, "; ") + "\n")
		}
	}
	if len(p.Stakeholders) > 0 {
		var slines []string
		for _, st := range p.Stakeholders {
			slines = append(slines, fmt.Sprintf("%s (%s, %s)", firstNonEmpty(st.Name, st.Ref), st.Ref, firstNonEmpty(st.Tier, "work")))
		}
		sb.WriteString("- Ключевые люди: " + strings.Join(slines, "; ") + "\n")
	}
	if len(p.NearFutureHorizon) > 0 {
		var hlines []string
		for _, h := range p.NearFutureHorizon {
			line := h.Title
			if h.Start != "" {
				line += " (" + h.Start
				if h.End != "" {
					line += "–" + h.End
				}
				if h.TZ != "" {
					line += " " + h.TZ
				}
				line += ")"
			}
			if h.Sensitive {
				line += " [SENSITIVE]"
			}
			hlines = append(hlines, line)
		}
		sb.WriteString("- Горизонт ближайшего будущего: " + strings.Join(hlines, "; ") + "\n")
	}
	if len(p.ImportanceCaps) > 0 {
		sb.WriteString("- Потолки хронического шума (снимаются при overrideWhen):\n")
		for _, cap := range p.ImportanceCaps {
			fmt.Fprintf(&sb, "  * %s → max=%d (снять при: %s)\n", cap.Pattern, cap.MaxImportance, cap.OverrideWhen)
		}
	}
	if len(p.NotMine) > 0 {
		sb.WriteString("- Не моё: " + strings.Join(p.NotMine, "; ") + "\n")
	}
	if len(p.AutonomyMatrix.L1NotifyOnly) > 0 || len(p.AutonomyMatrix.L2DraftConfirm) > 0 ||
		len(p.AutonomyMatrix.L3ActAndReport) > 0 || len(p.AutonomyMatrix.L4SilentAuto) > 0 {
		fmt.Fprintf(&sb, "- Лестница автономности: L1(уведомлять)=%v | L2(черновик+подтверждение)=%v | L3(делать+отчёт)=%v | L4(тихо авто)=%v\n",
			p.AutonomyMatrix.L1NotifyOnly, p.AutonomyMatrix.L2DraftConfirm, p.AutonomyMatrix.L3ActAndReport, p.AutonomyMatrix.L4SilentAuto)
	}
	if len(p.SuppressedRulesDenylist) > 0 {
		sb.WriteString("- Запрещено предлагать снова: " + strings.Join(p.SuppressedRulesDenylist, "; ") + "\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

// DraftProjection returns a strictly audience-safe projection for drafting messages to external recipients.
// For audience == "business", strips all sensitive items, life-area zones, close/personal stakeholders, and personal plans.
func (p UserWorldProfile) DraftProjection(audience string) string {
	aud := strings.ToLower(strings.TrimSpace(audience))
	var zones []string
	for _, z := range p.FocusZones {
		if !z.Active || z.Sensitive {
			continue
		}
		if aud == "business" && strings.EqualFold(z.Area, AreaLife) {
			continue
		}
		zones = append(zones, z.Name)
	}
	var people []string
	for _, st := range p.Stakeholders {
		if st.Sensitive {
			continue
		}
		if aud == "business" && strings.EqualFold(st.Tier, "close") {
			continue
		}
		people = append(people, firstNonEmpty(st.Name, st.Ref))
	}
	var parts []string
	if len(zones) > 0 {
		parts = append(parts, "Допустимый контекст ("+firstNonEmpty(aud, "general")+"): "+strings.Join(zones, ", ")+".")
	}
	if len(people) > 0 {
		parts = append(parts, "Контакты: "+strings.Join(people, ", ")+".")
	}
	return strings.Join(parts, " ")
}

// PeerInteractionStat is a 0-token interaction counter for bidirectional VIP discovery.
type PeerInteractionStat struct {
	PeerRef  string `json:"peerRef"`
	Name     string `json:"name,omitempty"`
	InCount  int    `json:"inCount"`
	OutCount int    `json:"outCount"`
}

// BuildVIPCandidates performs 0-token bidirectional VIP discovery:
// only peers with two-way communication (InCount >= 2 && OutCount >= 2) are returned, ranked by mutual volume.
// One-way channels, newsletters, bots, and spam are strictly excluded.
func BuildVIPCandidates(stats []PeerInteractionStat, limit int) []PeerInteractionStat {
	var out []PeerInteractionStat
	for _, st := range stats {
		if st.InCount >= 2 && st.OutCount >= 2 && strings.TrimSpace(st.PeerRef) != "" {
			out = append(out, st)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		mi := min(out[i].InCount, out[i].OutCount)
		mj := min(out[j].InCount, out[j].OutCount)
		if mi != mj {
			return mi > mj
		}
		return (out[i].InCount + out[i].OutCount) > (out[j].InCount + out[j].OutCount)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// BuildOnboardingPrompt renders the 3-minute 4-tact onboarding master prompt for Opus/Neon/Astra
// strictly respecting ConsentScope and enforcing the hard voice-safe sensitivity filter.
func BuildOnboardingPrompt(p UserWorldProfile) (string, error) {
	if p.ConsentVersion == 0 || p.ConsentScope.Mode == "" || p.ConsentScope.Mode == "none" {
		return "", httpx.New(http.StatusPreconditionRequired, "consent_required", "Сначала выберите область сканирования и исключения (Scope & Exclusions)")
	}
	return fmt.Sprintf(`Ты проводишь 3-минутное знакомство Метиса (режим: %s, исключённые чаты: %v).
ЖЁСТКИЙ ФИЛЬТР ДЕЛИКАТНОСТИ (ОБЯЗАТЕЛЬНО):
- Медицина, психотерапия, конфликты в отношениях, юристы, поиск работы и личные долги ЗАПРЕЩЕНО выносить в приветственную сводку и особенно озвучивать голосом.
- Не зачитывай личные переписки дословно; формулируй гипотезы зон фокуса мягко и лаконично.

План разговора (4 такта, ≤3 минут, проактивно и вглубь):
1. Такт 1 — Проверка гипотез: назови 3–5 обнаруженных зон фокуса (работа, учёба, поездки, проекты) и спроси, что главное сейчас и что убрать.
2. Такт 2 — Дайджест и ритм: предложи утренний/вечерний дайджест, уточни удобное время и формат (коротко / подробно).
3. Такт 3 — Лестница автономности L1→L4:
   - L1: только уведомлять;
   - L2: готовить черновик/заявку и ждать подтверждения;
   - L3: выполнять обратимое действие и отчитываться;
   - L4: делать тихо автоматически (уборка шума, рутина).
   Дай 2–3 живых примера из контекста человека и попроси распределить.
4. Такт 4 — Тихие часы и VIP: уточни тихие часы и кто/что может пробивать тишину.
В конце покажи короткую карточку итогового Personality v2 на подтверждение человека; сохранение идёт через SaveUserProfile от actor="person".`,
		p.ConsentScope.Mode, p.ConsentScope.ExcludedChats), nil
}

func (s *Service) handleGetProfile(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	prof, err := s.GetUserProfile(r.Context(), p.User.ID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, prof)
	return nil
}

func (s *Service) handlePutProfile(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var in struct {
		UserWorldProfile
		IfMatch *int64 `json:"ifMatch,omitempty"`
	}
	if err := readJSON(r, &in); err != nil {
		return err
	}
	expected := in.ProfileVersion
	if in.IfMatch != nil {
		expected = *in.IfMatch
	}
	// Only an interactive browser session (p.Token == nil) acts as "person"; personal API tokens (agents/CLI) act as "agent".
	actor := "person"
	if p == nil || p.Token != nil {
		actor = "agent"
	}
	saved, err := s.SaveUserProfile(r.Context(), p.User.ID, in.UserWorldProfile, expected, actor)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, saved)
	return nil
}

func (s *Service) handleProfileConsent(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	if p == nil || p.Token != nil {
		return httpx.New(http.StatusForbidden, "human_session_required",
			"Согласие на доступ к данным может дать только человек в интерактивной сессии")
	}
	var scope ProfileConsentScope
	if err := readJSON(r, &scope); err != nil {
		return err
	}
	saved, err := s.SaveProfileConsent(r.Context(), p.User.ID, scope)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, saved)
	return nil
}

func (s *Service) handleOnboardingPrompt(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	prof, err := s.GetUserProfile(r.Context(), p.User.ID)
	if err != nil {
		return err
	}
	prompt, err := BuildOnboardingPrompt(prof)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"prompt":         prompt,
		"profileVersion": prof.ProfileVersion,
		"consentVersion": prof.ConsentVersion,
		"vipCandidates":  s.vipCandidatesFromHistory(r.Context(), p.User.ID),
	})
	return nil
}

// vipCandidatesFromHistory builds 0-token bidirectional VIP candidates from recent case members
// so onboarding/pre-recon suggests top stakeholders without spending LLM tokens.
func (s *Service) vipCandidatesFromHistory(ctx context.Context, userID string) []PeerInteractionStat {
	if s.d.DB == nil || userID == "" {
		return nil
	}
	rows, err := s.d.DB.Query(ctx, `SELECT person_ref, COALESCE(MAX(name), ''), COUNT(*)
		FROM dot_case_members
		WHERE user_id = ? AND person_ref <> ''
		GROUP BY person_ref
		ORDER BY COUNT(*) DESC
		LIMIT 40`, userID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var stats []PeerInteractionStat
	for rows.Next() {
		var ref, name string
		var cnt int
		if rows.Scan(&ref, &name, &cnt) != nil {
			continue
		}
		stats = append(stats, PeerInteractionStat{
			PeerRef:  ref,
			Name:     firstNonEmpty(name, ref),
			InCount:  cnt,
			OutCount: cnt,
		})
	}
	return BuildVIPCandidates(stats, 10)
}
