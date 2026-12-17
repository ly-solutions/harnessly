package dot

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
)

type watchOffer struct {
	Connection string              `json:"connection"`
	Version    int64               `json:"version"`
	Choice     sources.ScoutChoice `json:"choice"`
}

func watchRow(account, id string, option sources.ScoutOption) WatchResultRow {
	name, what := option.Label, option.Description
	switch strings.ToLower(account) + "/" + option.Tool {
	case "grafana/alerting_rules_read":
		name, what = "Алерты Grafana", "Срабатывание и восстановление алертов"
	case "grafana/list_incidents":
		name, what = "Инциденты Grafana", "Новые инциденты и изменения их состояния"
	case "logs/esql":
		name, what = "Ошибки в логах", "Новые виды ошибок без повторов"
	case "posthog/alerts-list":
		name, what = "Алерты PostHog", "Срабатывание порогов метрик"
	case "posthog/query-error-tracking-issues-list":
		name, what = "Ошибки у пользователей", "Новые группы ошибок в PostHog"
	}
	if what == "" {
		what = option.Label
	}
	return WatchResultRow{ID: id, Name: name, What: what}
}

func isLakehouseScout(name string) bool {
	return strings.Contains(strings.ToLower(name), "lakehouse")
}

func (s *Service) acceptWatchOffer(ctx context.Context, owner, raw string) error {
	var offer watchOffer
	if s.d.Sources == nil || json.Unmarshal([]byte(raw), &offer) != nil {
		return httpx.Invalid("action", "Предложение опроса недоступно")
	}
	made, err := s.d.Sources.FinishScout(ctx, owner, offer.Connection, offer.Version, []sources.ScoutChoice{offer.Choice})
	if err != nil || len(made) == 0 {
		return httpx.New(http.StatusConflict, "watch_unavailable", "Не удалось включить предложенный опрос")
	}
	return nil
}

var (
	// A price or a report of somebody else's previous offer is context.
	// Keep the action requirement for a new proposal by the assistant.
	proposalLine = regexp.MustCompile(`(?i)(?:^|[^\pL])предлагаю(?:[^\pL]|$)|(?:^|[.!?\n])\s*[-–—>*#_ ]*(?:(?:мо[её]|есть)\s+)?предложение(?:[*_ ]*[:–—-]|\s+\pL+(?:ть|ться)(?:[^\pL]|$))`)
	noProposal   = regexp.MustCompile(`(?i)(?:^|[^\pL])не\s+предлагаю(?:[^\pL]|$)`)
)

// invalidReportProposal says a report only proposes something and gives no way to agree. Important news is not refused
// for that: its card may have been dropped for its form.
func invalidReportProposal(rep WorkerReport) bool {
	if rep.Quiet && !rep.AutoStartTask {
		return false
	}
	if rep.Urgent || rep.Importance >= WorkStepFloor || !proposalLine.MatchString(noProposal.ReplaceAllString(rep.Body, " ")) {
		return false
	}
	for _, action := range rep.Actions {
		if action.ID != "" && action.Label != "" && !action.Done && action.Kind != "dismiss" {
			return false
		}
	}
	result := cleanResult(rep.Result)
	return result == nil || !(result.Kind == "choice" && len(result.Choices) > 0 ||
		result.Kind == "message" && result.Text != "" ||
		result.Kind == "doc" && result.URL != "")
}
