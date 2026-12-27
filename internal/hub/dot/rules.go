package dot

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// Rule scopes control where a person's custom rule is injected into Dot worker prompts.
const (
	RuleScopeAll         = "all"
	RuleScopeTriage      = "triage"
	RuleScopeInvestigate = "investigate"
	RuleScopeDrafts      = "drafts"

	maxRulesPerUser     = 50
	maxRuleTitleRunes   = 120
	maxRuleInstrRunes   = 1200
	maxRuleUpsertsInRep = 5
)

// Rule is a user-configurable instruction that shapes how Dot sorts, investigates, and writes drafts for this person.
// Rules live in dot_rules rather than being hardcoded into the hub binary, and can be edited in settings or taught
// directly in a conversation with Dot.
type Rule struct {
	ID          string `json:"id"`
	UserID      string `json:"userId,omitempty"`
	Title       string `json:"title"`
	Instruction string `json:"instruction"`
	Scope       string `json:"scope"`
	Enabled     bool   `json:"enabled"`
	PresetKey   string `json:"presetKey,omitempty"`
	CreatedAt   int64  `json:"createdAt"`
	UpdatedAt   int64  `json:"updatedAt"`
}

// RulePatch updates fields of an existing Rule.
type RulePatch struct {
	Title       *string `json:"title,omitempty"`
	Instruction *string `json:"instruction,omitempty"`
	Scope       *string `json:"scope,omitempty"`
	Enabled     *bool   `json:"enabled,omitempty"`
}

// RuleUpsertSpec is a rule proposed by a Dot worker during an own-source conversation (e.g. when the person teaches
// Dot a new preference directly in chat). Never applied from untrusted external events.
type RuleUpsertSpec struct {
	PresetKey   string `json:"presetKey,omitempty"`
	Title       string `json:"title,omitempty"`
	Instruction string `json:"instruction,omitempty"`
	Scope       string `json:"scope,omitempty"`
}

// RulePreset is a built-in optional behaviour template a person can enable with one click or customize.
type RulePreset struct {
	Key         string `json:"key"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Instruction string `json:"instruction"`
	Scope       string `json:"scope"`
}

// DefaultRulePresets returns neutral optional presets that users can turn on or customize in their settings.
func DefaultRulePresets() []RulePreset {
	return []RulePreset{
		{
			Key:         "self_investigate_issues",
			Title:       "Автопроверка жалоб и сбоев",
			Description: "При жалобе клиента или подозрении на сбой сам проверяет конкретную сущность по логам, БД и трекеру",
			Scope:       RuleScopeAll,
			Instruction: "Если приходит жалоба клиента/пользователя или подозрение на сбой (доставка, оплата, ошибки сервиса) — всегда ставь важность 4–5 (даже если коллега написал, что посмотрит позже), чтобы шаг работы сам проверил конкретную сущность (кампанию, заказ, пользователя) в логах, БД, CRM и памяти и вынес готовый вердикт («всё ок» или «вот где проблема») прямо в --summary.",
		},
		{
			Key:         "human_short_drafts",
			Title:       "Живые короткие черновики в личку",
			Description: "Пишет черновики ответов разговорно (1–2 фразы), без длинных тире и канцелярита",
			Scope:       RuleScopeDrafts,
			Instruction: "Черновики ответов в личные чаты (kind=message) пиши коротко и живо — 1–2 разговорные фразы без длинных тире, пояснений в скобках и канцелярита, чтобы читалось как человек, а не бот.",
		},
		{
			Key:         "strict_silence_no_action",
			Title:       "Строгая тишина, если ничего не нужно",
			Description: "Закрывает информационные апдейты тихо, если не требуется ответ или решение",
			Scope:       RuleScopeTriage,
			Instruction: "Если от человека сейчас не требуется ни ответ, ни решение, ни действие и нет горящего сбоя — закрывай фоновое событие тихо (--outcome quiet), не создавай карточку ради статуса.",
		},
	}
}

func findRulePreset(key string) (RulePreset, bool) {
	key = strings.TrimSpace(strings.ToLower(key))
	for _, p := range DefaultRulePresets() {
		if p.Key == key {
			return p, true
		}
	}
	return RulePreset{}, false
}

func normalizeRuleScope(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case RuleScopeTriage:
		return RuleScopeTriage
	case RuleScopeInvestigate:
		return RuleScopeInvestigate
	case RuleScopeDrafts:
		return RuleScopeDrafts
	default:
		return RuleScopeAll
	}
}

// WorkStepFloorForUser returns the user's configured importance threshold (1..5) for triggering the deep work step.
// Defaults to WorkStepFloor (4) when unset.
func (s *Service) WorkStepFloorForUser(ctx context.Context, userID string) int {
	if s.d.DB == nil || userID == "" {
		return WorkStepFloor
	}
	var floor sql.NullInt64
	err := s.d.DB.QueryRow(ctx, `SELECT work_step_floor FROM dot_settings WHERE user_id = ?`, userID).Scan(&floor)
	if err != nil || !floor.Valid || floor.Int64 < 1 || floor.Int64 > 5 {
		return WorkStepFloor
	}
	return int(floor.Int64)
}

// SetWorkStepFloor persists the user's importance threshold (1..5) for the deep work step.
func (s *Service) SetWorkStepFloor(ctx context.Context, userID string, floor int) (int, error) {
	if floor < 1 || floor > 5 {
		return 0, httpx.Invalid("workStepFloor", "Порог глубокой проверки должен быть от 1 до 5")
	}
	now := store.Ms(s.d.Now())
	_, err := s.d.DB.Exec(ctx, `INSERT INTO dot_settings (user_id, paused, updated_at, work_step_floor) VALUES (?, 0, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET work_step_floor = excluded.work_step_floor, updated_at = excluded.updated_at`,
		userID, now, floor)
	if err != nil {
		return 0, err
	}
	return floor, nil
}

// ListRules returns all configured Metis rules for userID (newest updated first).
func (s *Service) ListRules(ctx context.Context, userID string) ([]Rule, error) {
	rows, err := s.d.DB.Query(ctx, `SELECT id, user_id, title, instruction, scope, enabled, preset_key, created_at, updated_at
		FROM dot_rules WHERE user_id = ? ORDER BY enabled DESC, updated_at DESC, id ASC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		var r Rule
		var en int
		if err := rows.Scan(&r.ID, &r.UserID, &r.Title, &r.Instruction, &r.Scope, &en, &r.PresetKey, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.Enabled = en != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpsertRule creates a new rule or updates an existing one matching the same preset_key or title.
func (s *Service) UpsertRule(ctx context.Context, userID string, in Rule) (Rule, error) {
	in.PresetKey = strings.TrimSpace(strings.ToLower(in.PresetKey))
	if in.PresetKey != "" {
		if preset, ok := findRulePreset(in.PresetKey); ok {
			if strings.TrimSpace(in.Title) == "" {
				in.Title = preset.Title
			}
			if strings.TrimSpace(in.Instruction) == "" {
				in.Instruction = preset.Instruction
			}
			if strings.TrimSpace(in.Scope) == "" {
				in.Scope = preset.Scope
			}
		}
	}
	in.Title = clip(strings.TrimSpace(in.Title), maxRuleTitleRunes)
	in.Instruction = clip(strings.TrimSpace(in.Instruction), maxRuleInstrRunes)
	if in.Instruction == "" {
		return Rule{}, httpx.Invalid("instruction", "Опишите правило для Метиса")
	}
	if in.Title == "" {
		in.Title = clip(in.Instruction, 60)
	}
	in.Scope = normalizeRuleScope(in.Scope)
	now := store.Ms(s.d.Now())

	var existingID string
	if in.PresetKey != "" {
		if err := orNone(s.d.DB.QueryRow(ctx, `SELECT id FROM dot_rules WHERE user_id = ? AND preset_key = ? LIMIT 1`, userID, in.PresetKey).Scan(&existingID)); err != nil {
			return Rule{}, err
		}
	}
	if existingID == "" {
		if err := orNone(s.d.DB.QueryRow(ctx, `SELECT id FROM dot_rules WHERE user_id = ? AND LOWER(title) = LOWER(?) LIMIT 1`, userID, in.Title).Scan(&existingID)); err != nil {
			return Rule{}, err
		}
	}
	if existingID != "" {
		en := in.Enabled
		return s.UpdateRule(ctx, userID, existingID, RulePatch{
			Title:       &in.Title,
			Instruction: &in.Instruction,
			Scope:       &in.Scope,
			Enabled:     &en,
		})
	}
	var count int
	if err := s.d.DB.QueryRow(ctx, `SELECT COUNT(*) FROM dot_rules WHERE user_id = ?`, userID).Scan(&count); err != nil {
		return Rule{}, err
	}
	if count >= maxRulesPerUser {
		return Rule{}, httpx.New(http.StatusBadRequest, "rules_limit", fmt.Sprintf("Достигнут лимит правил (%d)", maxRulesPerUser))
	}
	r := Rule{
		ID:          newID("drl_"),
		UserID:      userID,
		Title:       in.Title,
		Instruction: in.Instruction,
		Scope:       in.Scope,
		Enabled:     in.Enabled,
		PresetKey:   in.PresetKey,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	en := 0
	if r.Enabled {
		en = 1
	}
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO dot_rules (id, user_id, title, instruction, scope, enabled, preset_key, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.UserID, r.Title, r.Instruction, r.Scope, en, r.PresetKey, r.CreatedAt, r.UpdatedAt); err != nil {
		return Rule{}, err
	}
	return r, nil
}

// GetRule returns a single rule owned by userID.
func (s *Service) GetRule(ctx context.Context, userID, id string) (Rule, error) {
	var r Rule
	var en int
	err := s.d.DB.QueryRow(ctx, `SELECT id, user_id, title, instruction, scope, enabled, preset_key, created_at, updated_at
		FROM dot_rules WHERE id = ? AND user_id = ?`, id, userID).Scan(
		&r.ID, &r.UserID, &r.Title, &r.Instruction, &r.Scope, &en, &r.PresetKey, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Rule{}, httpx.New(http.StatusNotFound, "not_found", "Правило не найдено")
	}
	if err != nil {
		return Rule{}, err
	}
	r.Enabled = en != 0
	return r, nil
}

// UpdateRule patches an existing rule owned by userID.
func (s *Service) UpdateRule(ctx context.Context, userID, id string, p RulePatch) (Rule, error) {
	r, err := s.GetRule(ctx, userID, id)
	if err != nil {
		return Rule{}, err
	}
	if p.Title != nil {
		t := clip(strings.TrimSpace(*p.Title), maxRuleTitleRunes)
		if t == "" {
			return Rule{}, httpx.Invalid("title", "Укажите название правила")
		}
		r.Title = t
	}
	if p.Instruction != nil {
		ins := clip(strings.TrimSpace(*p.Instruction), maxRuleInstrRunes)
		if ins == "" {
			return Rule{}, httpx.Invalid("instruction", "Опишите правило для Метиса")
		}
		r.Instruction = ins
	}
	if p.Scope != nil {
		r.Scope = normalizeRuleScope(*p.Scope)
	}
	if p.Enabled != nil {
		r.Enabled = *p.Enabled
	}
	r.UpdatedAt = store.Ms(s.d.Now())
	en := 0
	if r.Enabled {
		en = 1
	}
	if _, err := s.d.DB.Exec(ctx, `UPDATE dot_rules SET title = ?, instruction = ?, scope = ?, enabled = ?, updated_at = ?
		WHERE id = ? AND user_id = ?`, r.Title, r.Instruction, r.Scope, en, r.UpdatedAt, r.ID, userID); err != nil {
		return Rule{}, err
	}
	return r, nil
}

// DeleteRule removes a rule by id (or case-insensitive title/preset_key) owned by userID.
func (s *Service) DeleteRule(ctx context.Context, userID, ref string) error {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return httpx.Invalid("id", "Укажите правило")
	}
	res, err := s.d.DB.Exec(ctx, `DELETE FROM dot_rules WHERE user_id = ? AND (id = ? OR LOWER(preset_key) = LOWER(?) OR LOWER(title) = LOWER(?))`,
		userID, ref, ref, ref)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return httpx.New(http.StatusNotFound, "not_found", "Правило не найдено")
	}
	return nil
}

// formatActiveRules renders the person's enabled custom rules into the worker prompt.
func (s *Service) formatActiveRules(ctx context.Context, userID string) string {
	if s.d.DB == nil || userID == "" {
		return ""
	}
	rules, err := s.ListRules(ctx, userID)
	if err != nil || len(rules) == 0 {
		return ""
	}
	var lines []string
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		scopeTag := ""
		if r.Scope != "" && r.Scope != RuleScopeAll {
			scopeTag = " (" + r.Scope + ")"
		}
		lines = append(lines, fmt.Sprintf("- [%s]%s %s: %s", r.ID, scopeTag, r.Title, r.Instruction))
	}
	if len(lines) == 0 {
		return ""
	}
	return "Персональные правила человека (приоритет выше общих примеров):\n" + strings.Join(lines, "\n")
}
