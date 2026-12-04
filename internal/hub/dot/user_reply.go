package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

var (
	scoutReplyWords  = regexp.MustCompile(`[\p{L}\p{N}_-]+`)
	scoutReplyFilter = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_.-]{0,80})\s*=\s*(.{1,120})$`)
)

type scoutReplyConnection struct {
	scoutTarget
	Name string
}

func (s *Service) scoutReplyConnections(ctx context.Context, owner string) ([]scoutReplyConnection, error) {
	rows, err := s.d.DB.Query(ctx, `SELECT c.id,c.name,c.version,b.machine_id,t.hash
		FROM connections c JOIN connection_bindings b ON b.connection_id=c.id
		JOIN connection_tools t ON t.connection_id=c.id AND t.epoch=b.epoch
		WHERE c.owner_id=? AND c.scope='user' AND c.managed=1 ORDER BY c.updated_at DESC,c.id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []scoutReplyConnection
	for rows.Next() {
		var c scoutReplyConnection
		if err := rows.Scan(&c.Connection, &c.Name, &c.Version, &c.MachineID, &c.CatalogHash); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Service) scoutReplyReason(ctx context.Context, user, name string) (string, error) {
	if strings.EqualFold(name, "posthog") {
		return "PostHog отдаёт запросы через шлюз-команду. Разведка пока не умеет безопасно выбрать из неё отдельный опрос ошибок. Поддержка этого шлюза запланирована в HRN-1950. Пока могу показать, какие опросы уже работают.", nil
	}
	var raw string
	err := s.d.DB.QueryRow(ctx, "SELECT attachment_json FROM dot_messages WHERE id=? AND user_id=?", scoutSummaryID(user), user).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if err != nil {
		return "", err
	}
	var att Attachment
	var groups map[string]scoutSummaryEntry
	if json.Unmarshal([]byte(raw), &att) == nil && json.Unmarshal([]byte(att.Meta["groups"]), &groups) == nil {
		for _, g := range groups {
			if strings.EqualFold(g.Name, name) && g.Reason != "" && len(g.Labels) == 0 {
				return g.Name + ": " + g.Reason + ". Могу повторить разведку с твоей подсказкой.", nil
			}
		}
	}
	return name + ": активного опроса пока нет. Скажи, какие изменения нужны, и я запущу разведку ещё раз.", nil
}

func (s *Service) replyScout(ctx context.Context, owner, text, related string) (string, error) {
	if s.d.Sources == nil {
		return "", nil
	}
	lower := strings.ToLower(strings.TrimSpace(text))
	words := scoutReplyWords.FindAllString(lower, -1)
	if len(words) == 0 {
		return "", nil
	}
	why := words[0] == "почему" || words[0] == "зачем" || strings.Contains(lower, "нечего отслеживать")
	list := strings.Contains(lower, "за чем следишь") || strings.HasPrefix(lower, "покажи опросы") || strings.HasPrefix(lower, "покажи источники") || strings.Contains(lower, "какие ожидания") || strings.HasPrefix(lower, "покажи ожидания") || strings.Contains(lower, "чего ждёшь")
	if strings.HasPrefix(lower, "добавь ожидание") || strings.HasPrefix(lower, "поставь ожидание") {
		if _, err := s.RequestWatch(ctx, owner, text); err != nil {
			return "", err
		}
		return "Собираю ожидание. Покажу условия, когда проверю его на примерах.", nil
	}
	action := ""
	switch words[0] {
	case "выключи", "отключи":
		action = "scout_off"
	case "чаще":
		action = "scout_faster"
	case "реже":
		action = "scout_slower"
	case "следи", "отслеживай", "перезапусти":
		action = "scout_again"
	case "сузь":
		action = "filter"
	}
	if !why && !list && action == "" {
		return "", nil
	}

	polls, err := s.d.Sources.ScoutPolls(ctx, owner)
	if err != nil {
		return "", err
	}
	if list {
		items, err := s.ListWatchItems(ctx, owner)
		if err != nil {
			return "", err
		}
		return scoutInventoryText(polls, items), nil
	}
	conns, err := s.scoutReplyConnections(ctx, owner)
	if err != nil {
		return "", err
	}
	matches := func(name string) bool {
		needle := strings.ToLower(name)
		return slices.Contains(words, needle) || strings.Contains(" "+lower+" ", " "+needle+" ") ||
			(related != "" && strings.Contains(strings.ToLower(related), "подключил "+needle+" —"))
	}
	for _, c := range conns {
		if !matches(c.Name) {
			continue
		}
		if strings.EqualFold(c.Name, "posthog") && (why || action == "scout_again") {
			return s.scoutReplyReason(ctx, owner, c.Name)
		}
		if action == "scout_again" {
			c.Hint = clip(text, 500)
			payload, _ := json.Marshal(c.scoutTarget)
			if _, err := s.QueueRun(ctx, owner, TriggerScout, SourceExternal, "scout:manual:"+c.Connection+":"+store.RandomBase32(8), "", string(payload)); err != nil {
				return "", err
			}
			s.dispatchAsync()
			return "Смотрю " + c.Name + " с учётом твоей подсказки. Запишу результат в сводку.", nil
		}
		if why {
			for _, p := range polls {
				if strings.EqualFold(p.Name, c.Name) {
					return c.Name + ": слежу за «" + p.Label + "», базовый интервал — " + p.Recipe.Every + ".", nil
				}
			}
			return s.scoutReplyReason(ctx, owner, c.Name)
		}
	}

	var done []string
	changed := make(map[string]string)
	for _, p := range polls {
		if !matches(p.Name) && !(strings.Contains(lower, "сделк") && p.Recipe.Trigger == "deal.new") &&
			!(strings.Contains(lower, "лид") && p.Recipe.Trigger == "person.new") {
			continue
		}
		if action == "filter" {
			parts := scoutReplyFilter.FindStringSubmatch(text)
			if len(parts) != 3 {
				return "Укажи подключение и условие в виде «сузь CRM: stage = NEW».", nil
			}
			err = s.d.Sources.FilterScoutPoll(ctx, owner, p.ID, parts[1], strings.Trim(strings.TrimSpace(parts[2]), "\"'«»"))
		} else if action != "" {
			err = s.d.Sources.ScoutAction(ctx, owner, p.ID, action)
		}
		if err != nil {
			return "", err
		}
		done = append(done, p.Name+" — "+p.Label)
		changed[p.Connection] = p.Name
	}
	if len(done) > 0 {
		if action == "scout_off" {
			if err := s.refreshScoutSummaryControls(ctx, owner, changed, "опрос выключен по просьбе владельца"); err != nil {
				return "", err
			}
		}
		label := map[string]string{"scout_off": "Выключил", "scout_faster": "Установил базовый интервал 15 минут", "scout_slower": "Установил базовый интервал 1 час", "filter": "Обновил фильтр"}[action]
		return label + ": " + strings.Join(done, "; ") + ".", nil
	}
	if action != "" && action != "scout_again" {
		return "Активного опроса с таким названием нет. Спроси «за чем следишь?», чтобы увидеть список.", nil
	}
	return "", nil
}

func scoutInventoryText(polls []sources.ScoutPoll, items []WatchItem) string {
	var lines []string
	for _, p := range polls {
		lines = append(lines, p.Name+" — "+p.Label+" ("+p.Recipe.Every+")")
	}
	body := "Активных опросов пока нет."
	if len(lines) > 0 {
		body = "Слежу: " + strings.Join(lines, "; ") + "."
	}
	var watched []string
	for _, it := range items {
		if it.Status == StatusActive {
			watched = append(watched, plainScoutLine(it.Title))
		}
	}
	if len(watched) > 0 {
		body += "\nНа контроле: " + strings.Join(watched, "; ") + "."
	}
	return body
}

func (s *Service) scoutContextForReply(ctx context.Context, owner string) string {
	var polls []sources.ScoutPoll
	if s.d.Sources != nil {
		polls, _ = s.d.Sources.ScoutPolls(ctx, owner)
	}
	items, _ := s.ListWatchItems(ctx, owner)
	var summary string
	_ = s.d.DB.QueryRow(ctx, "SELECT body FROM dot_messages WHERE id=? AND user_id=?", scoutSummaryID(owner), owner).Scan(&summary)
	return scoutInventoryText(polls, items) + "\nПоследняя сводка разведки:\n" + clip(summary, 3000)
}

func (s *Service) retireScoutDirectories(ctx context.Context) error {
	rows, err := s.d.DB.Query(ctx, `SELECT DISTINCT src.owner_id FROM dot_scout_sources d JOIN sources src ON src.id=d.source_id
		WHERE src.enabled=1 AND (d.tool_key IN ('list_services','find_projects','find_user_groups')
		OR d.tool_key LIKE 'list_services:%' OR d.tool_key LIKE 'find_projects:%' OR d.tool_key LIKE 'find_user_groups:%')`)
	if err != nil {
		return err
	}
	var owners []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		owners = append(owners, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, owner := range owners {
		if !s.isEnabledForUser(ctx, owner) {
			continue
		}
		polls, err := s.d.Sources.RetireScoutDirectories(ctx, owner)
		if err != nil {
			return err
		}
		changed := make(map[string]string, len(polls))
		for _, p := range polls {
			changed[p.Connection] = p.Name
		}
		if err := s.refreshScoutSummaryControls(ctx, owner, changed, "это справочник, в нём редко появляются полезные обновления"); err != nil {
			return err
		}

	}
	return nil
}

func (s *Service) refreshScoutSummaryControls(ctx context.Context, owner string, changed map[string]string, reason string) error {
	if len(changed) == 0 {
		return nil
	}
	active, err := s.d.Sources.ScoutPolls(ctx, owner)
	if err != nil {
		return err
	}
	for _, poll := range active {
		changed[poll.Connection] = poll.Name
	}
	for id, name := range changed {
		entry := scoutSummaryEntry{Name: plainScoutLine(name), Reason: reason}
		for _, poll := range active {
			if poll.Connection != id {
				continue
			}
			entry.Labels = append(entry.Labels, plainScoutLine(poll.Label))
			entry.Actions = append(entry.Actions, scoutSourceActions(name, poll.ID, poll.Label)...)
		}
		if _, err := s.updateScoutSummary(ctx, owner, id, entry); err != nil {
			return err
		}
	}
	return nil
}
