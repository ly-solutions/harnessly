package sources

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/connectors/mcprecipe"
)

func scoutDirectory(tool string) bool {
	switch strings.ToLower(tool) {
	case "list_services", "find_projects", "find_user_groups":
		return true
	}
	return false
}

func scoutToolLabel(tool, fallback string) string {
	switch tool {
	case "get_changes":
		return "Изменения ресурсов"
	case "get_events":
		return "События кластера"
	case "list_alert_groups":
		return "Группы алертов"
	case "list_incidents":
		return "Инциденты"
	}
	return fallback
}

// ScoutPoll describes an active poll in the owner's Dot controls.
type ScoutPoll struct {
	ID, Connection, Name, Label string
	Recipe                      mcprecipe.Recipe
}

func (s *Service) ScoutPolls(ctx context.Context, owner string) ([]ScoutPoll, error) {
	rows, err := s.db.Query(ctx, `SELECT src.id,c.id,c.name,v.spec FROM dot_scout_sources d
		JOIN sources src ON src.id=d.source_id JOIN connections c ON c.id=d.connection_id
		JOIN source_versions v ON v.source_id=src.id AND v.hash=src.approved_version
		WHERE src.owner_id=? AND c.owner_id=? AND c.managed=1 AND src.enabled=1
		ORDER BY c.name,src.id`, owner, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ScoutPoll
	for rows.Next() {
		var poll ScoutPoll
		var raw string
		if err := rows.Scan(&poll.ID, &poll.Connection, &poll.Name, &raw); err != nil {
			return nil, err
		}
		var spec connectors.SourceSpec
		if json.Unmarshal([]byte(raw), &spec) != nil || json.Unmarshal(spec.Recipe, &poll.Recipe) != nil {
			continue
		}
		label := poll.Recipe.Trigger
		switch poll.Recipe.Trigger {
		case "deal.new":
			label = "Сделки"
		case "person.new":
			label = "Новые люди и лиды"
		case "task.new":
			label = "Новые задачи"
		case "issue.assigned":
			label = "Назначенные мне задачи"
		case "issue.mention":
			label = "Упоминания"
		case "issue.changed":
			label = "Изменения задач"
		}
		poll.Label = scoutToolLabel(poll.Recipe.Tool, label)
		out = append(out, poll)
	}
	return out, rows.Err()
}

// RetireScoutDirectories pauses directory polls that scout should no longer choose.
func (s *Service) RetireScoutDirectories(ctx context.Context, owner string) ([]ScoutPoll, error) {
	polls, err := s.ScoutPolls(ctx, owner)
	if err != nil {
		return nil, err
	}
	var retired []ScoutPoll
	for _, p := range polls {
		if !scoutDirectory(p.Recipe.Tool) {
			continue
		}
		if err := s.SetSourceEnabled(ctx, p.ID, false); err != nil {
			return retired, err
		}
		retired = append(retired, p)
	}
	if len(retired) > 0 {
		s.syncOwner(ctx, owner)
	}
	return retired, nil
}

func (s *Service) FilterScoutPoll(ctx context.Context, owner, id, path, value string) error {
	var specRaw string
	err := s.db.QueryRow(ctx, `SELECT v.spec FROM dot_scout_sources d JOIN sources src ON src.id=d.source_id
		JOIN source_versions v ON v.source_id=src.id AND v.hash=src.approved_version
		WHERE d.source_id=? AND src.owner_id=? AND src.enabled=1`, id, owner).Scan(&specRaw)
	if err != nil {
		return err
	}
	var spec connectors.SourceSpec
	var recipe mcprecipe.Recipe
	if err := json.Unmarshal([]byte(specRaw), &spec); err != nil {
		return err
	}
	if err := json.Unmarshal(spec.Recipe, &recipe); err != nil {
		return err
	}
	recipe.Comparisons = slices.DeleteFunc(recipe.Comparisons, func(current mcprecipe.Comparison) bool {
		return current.Path == path && current.Op == "="
	})
	recipe.Comparisons = append(recipe.Comparisons, mcprecipe.Comparison{Path: path, Op: "=", Value: value})
	spec.Recipe, err = json.Marshal(recipe)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	hash, err := s.ProposeVersion(ctx, id, raw, []string{recipe.Tool})
	if err != nil {
		return err
	}
	if err := s.ApproveVersion(ctx, id, hash, owner); err != nil {
		return err
	}
	s.syncOwner(ctx, owner)
	return nil
}
