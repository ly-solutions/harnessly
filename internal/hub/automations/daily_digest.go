package automations

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
)

const digestRulePrefix = "metis_brief_"

type digestRule struct {
	kind, title, prompt string
	hour                int
}

var digestRules = []digestRule{
	{dot.DigestMorning, "Утренняя сводка", "Проверь, что изменилось после вчерашней вечерней сводки и что важно сегодня: ближайшие сроки, встречи, конфликты, подготовка и люди, которым пора ответить.", 9},
	{dot.DigestEvening, "Вечерняя сводка", "Проверь день с 00:00 МСК. Собери, что сделано, что сдвинулось, кто ждёт ответа и к чему нужно подготовиться завтра. Повторяй утренний пункт только при существенном изменении.", 21},
}

func (r digestRule) id(owner string) string { return digestRulePrefix + r.kind + "_" + owner }

func (s *Service) ensureDigestRules(ctx context.Context, owner string) error {
	if s.dot == nil || !s.dot.RoutinesEnabled(ctx, owner) {
		return nil
	}
	for _, spec := range digestRules {
		id := spec.id(owner)
		var present int
		if err := s.db.QueryRow(ctx, "SELECT COUNT(*) FROM automation_rules WHERE id = ?", id).Scan(&present); err != nil {
			return err
		}
		if present > 0 {
			continue
		}
		rule := Rule{ID: id, OwnerID: owner, Name: spec.title + " Метиса", Enabled: true, PromptTemplate: spec.prompt,
			Trigger: Trigger{Source: SourceSchedule, Schedule: &Schedule{Cron: fmt.Sprintf("0 %d * * *", spec.hour), TZ: "Europe/Moscow"}},
			Routine: &Routine{Autonomy: "read", Delivery: Delivery{When: DeliverNever}}}
		routineDefaults(&rule)
		if _, _, err := s.addRule(ctx, rule); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) seedDailyDigests(ctx context.Context) error {
	if s.dot == nil {
		return nil
	}
	rows, err := s.db.Query(ctx, `SELECT id FROM users u WHERE disabled_at IS NULL AND
		(SELECT COUNT(*) FROM automation_rules r WHERE r.owner_id=u.id AND r.id IN (? || u.id, ? || u.id)) < 2`,
		digestRulePrefix+dot.DigestMorning+"_", digestRulePrefix+dot.DigestEvening+"_")
	if err != nil {
		return err
	}
	var owners []string
	for rows.Next() {
		var owner string
		if err := rows.Scan(&owner); err != nil {
			rows.Close()
			return err
		}
		owners = append(owners, owner)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, owner := range owners {
		if err := s.ensureDigestRules(ctx, owner); err != nil {
			return err
		}
	}
	return nil
}

type digestSettings struct {
	Kind    string `json:"kind"`
	Time    string `json:"time"`
	Enabled bool   `json:"enabled"`
}

var digestClock = regexp.MustCompile(`^([01][0-9]|2[0-3]):([0-5][0-9])$`)

func (s *Service) digestSettings(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	ctx, owner := r.Context(), p.User.ID
	if s.dot == nil || !s.dot.RoutinesEnabled(ctx, owner) {
		return httpx.New(http.StatusNotFound, "dot_disabled", "Метис недоступен")
	}
	if err := s.ensureDigestRules(ctx, owner); err != nil {
		return err
	}
	var patch digestSettings
	if r.Method == http.MethodPatch {
		if err := httpx.Decode(r, &patch); err != nil {
			return err
		}
		if (patch.Kind != dot.DigestMorning && patch.Kind != dot.DigestEvening) || !digestClock.MatchString(patch.Time) {
			return invalid("Укажи время сводки в формате ЧЧ:ММ")
		}
	}
	settings := make([]digestSettings, 0, len(digestRules))
	for _, spec := range digestRules {
		rule, err := s.ruleOf(ctx, spec.id(owner), owner)
		if err != nil {
			return err
		}
		if patch.Kind == spec.kind {
			parts := strings.Split(patch.Time, ":")
			hour, _ := strconv.Atoi(parts[0])
			minute, _ := strconv.Atoi(parts[1])
			rule.Trigger.Schedule.Cron = fmt.Sprintf("%d %d * * *", minute, hour)
			rule.Enabled = patch.Enabled
			rule.FailStreak, rule.PausedReason = 0, ""
			if err := s.saveRule(ctx, rule); err != nil {
				return err
			}
		}
		var hour, minute int
		if _, err := fmt.Sscanf(rule.Trigger.Schedule.Cron, "%d %d * * *", &minute, &hour); err != nil {
			return fmt.Errorf("read digest schedule %s: %w", rule.ID, err)
		}
		settings = append(settings, digestSettings{spec.kind, fmt.Sprintf("%02d:%02d", hour, minute), rule.Enabled})
	}
	httpx.WriteJSON(w, http.StatusOK, settings)
	return nil
}
