package sources

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/connectors/mcprecipe"
	"github.com/ly-solutions/harnessly/internal/hub/store"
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
	case "query-error-tracking-issues-list":
		return "Новые группы ошибок PostHog"
	case "alerts-list":
		return "Состояния алертов PostHog"
	case "alerting_rules_read":
		return "Состояния алертов Grafana"
	case "esql":
		return "Новые типы ошибок в логах"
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
	Enabled, Broken             bool
}

func (s *Service) ScoutPolls(ctx context.Context, owner string) ([]ScoutPoll, error) {
	return s.scoutPolls(ctx, owner, false)
}

func (s *Service) AllScoutPolls(ctx context.Context, owner string) ([]ScoutPoll, error) {
	return s.scoutPolls(ctx, owner, true)
}

func (s *Service) scoutPolls(ctx context.Context, owner string, includeDisabled bool) ([]ScoutPoll, error) {
	rows, err := s.db.Query(ctx, `SELECT src.id,c.id,c.name,v.spec,src.enabled,COALESCE(ss.last_error, '') FROM dot_scout_sources d
		JOIN sources src ON src.id=d.source_id JOIN connections c ON c.id=d.connection_id
		JOIN source_versions v ON v.source_id=src.id AND v.hash=src.approved_version
		LEFT JOIN source_state ss ON ss.source_id=src.id
 WHERE src.owner_id=? AND c.owner_id=? AND c.managed=1 AND (? OR src.enabled=1)
		ORDER BY c.name,src.id`, owner, owner, includeDisabled)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ScoutPoll
	for rows.Next() {
		var poll ScoutPoll
		var raw, lastError string
		if err := rows.Scan(&poll.ID, &poll.Connection, &poll.Name, &raw, &poll.Enabled, &lastError); err != nil {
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
		poll.Broken = poll.Enabled && lastError != ""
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

// RepairScoutPoll verifies an updated recipe against the same approved read and keeps the existing source.
func (s *Service) RepairScoutPoll(ctx context.Context, owner, connection string, version int64, source string, choice ScoutChoice) error {
	c, err := s.scoutConnection(ctx, owner, connection, version)
	if err != nil {
		return err
	}
	var raw, approved string
	err = s.db.QueryRow(ctx, `SELECT v.spec,src.approved_version FROM dot_scout_sources d JOIN sources src ON src.id=d.source_id
		JOIN source_versions v ON v.source_id=src.id AND v.hash=src.approved_version
		WHERE d.source_id=? AND d.connection_id=? AND src.owner_id=? AND src.enabled=1`, source, connection, owner).Scan(&raw, &approved)
	if err != nil {
		return err
	}
	var spec connectors.SourceSpec
	var old mcprecipe.Recipe
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		return err
	}
	if err := json.Unmarshal(spec.Recipe, &old); err != nil {
		return err
	}
	options, err := s.ScoutOptions(ctx, owner, connection, version)
	if err != nil {
		return err
	}
	match := slices.IndexFunc(options, func(option ScoutOption) bool { return option.ID == choice.ID })
	if match == -1 {
		return ErrNotFound
	}
	ctx = mcprecipe.WithMCP(ctx, scoutMCP{s, c})
	next, _, err := scoutRecipe(ctx, connection, options[match], choice.Arguments)
	if err != nil {
		return err
	}
	// A choice with a different identity or cutoff needs a new source, not a repair.
	if next.Tool != old.Tool || next.ID != old.ID || next.Strategy != old.Strategy || next.Cursor != old.Cursor || old.Ack || old.Script != "" {
		return errors.New("scout repair changed the tool or cutoff")
	}
	next.Every, next.Mode, next.Trigger = old.Every, old.Mode, old.Trigger
	next.Args, next.Next, next.PageCursor = old.Args, old.Next, old.PageCursor
	next.Watch, next.Facts, next.Ignore = old.Watch, old.Facts, old.Ignore
	next.Filter, next.Comparisons = old.Filter, old.Comparisons
	next.Version = old.Version + 1
	if _, err := mcprecipe.Verify(ctx, connection, next, spec.Config["unmarked"] == "yes"); err != nil {
		return err
	}
	spec.Recipe, err = json.Marshal(next)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	hash, err := s.ProposeVersion(ctx, source, payload, []string{next.Tool})
	if err != nil {
		return err
	}
	now := msNow(s)
	if err := s.db.TxRetry(ctx, func(st store.Store) error {
		q := st.Q()
		res, err := q.Exec(ctx, `UPDATE sources SET approved_version=?,updated_at=?
            WHERE id=? AND owner_id=? AND approved_version=? AND enabled=1`, hash, now, source, owner, approved)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return store.ErrConflict
		}
		_, err = q.Exec(ctx, `UPDATE source_versions SET approved_by='dot-scout-repair',approved_at=?
            WHERE source_id=? AND hash=?`, now, source, hash)
		return err
	}); err != nil {
		return err
	}
	s.syncOwner(ctx, owner)
	return nil
}
