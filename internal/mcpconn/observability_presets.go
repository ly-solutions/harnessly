package mcpconn

import (
	"slices"
	"strings"
)

// ObservabilityPresets uses recognizable tool names to offer bounded, curated reads.
// The recipe guard still validates each tool on the selected account.
func observabilityPresets(server Server, tools []string) []TriggerPreset {
	var out []TriggerPreset
	add := func(tool, id, label, title string, recipe R) {
		if slices.Contains(tools, tool) {
			out = append(out, TriggerPreset{ID: id, Name: label, NameRu: title, Recipe: rcp(recipe)})
		}
	}
	via := R{"list": "exec", "call": "exec", "command": "posthog"}
	if len(tools) == 1 && tools[0] == "exec" && (strings.EqualFold(server.Name, "posthog") ||
		slices.ContainsFunc(server.Tools, func(t Tool) bool { return t.Name == "exec" && postHogCLI(t.Description) })) {
		add("exec", "posthog-errors", "PostHog error groups", "Новые группы ошибок PostHog",
			R{"trigger": "error.group", "tool": "query-error-tracking-issues-list", "via": via,
				"args": R{"dateRange": R{"date_from": "-1h"}, "limit": 50}, "items": "results",
				"id": "id", "title": "name", "url": "_posthogUrl", "facts": []string{"aggregations.occurrences"},
				"strategy": "unique-ids"})
		add("exec", "posthog-alerts", "PostHog alert states", "Состояния алертов PostHog",
			R{"trigger": "alert.state", "tool": "alerts-list", "via": via, "items": "results", "id": "id",
				"title": "name", "url": "_posthogUrl", "at": "last_checked_at", "watch": []string{"state", "enabled"}, "strategy": "unique-ids"})
	}
	if slices.Contains(tools, "query_prometheus") {
		add("alerting_rules_read", "grafana-alerts", "Grafana alert states", "Состояния алертов Grafana",
			R{"trigger": "alert.state", "tool": "alerting_rules_read", "args": R{"operation": "list", "limit_alerts": 0},
				"id": "uid", "title": "title", "at": "last_evaluation", "watch": []string{"state"}, "strategy": "unique-ids"})
		add("list_incidents", "grafana-incidents", "Grafana incident states", "Инциденты Grafana",
			R{"trigger": "incident.state", "tool": "list_incidents", "args": R{"limit": 20}, "items": "incidents",
				"id": "id", "title": "title", "watch": []string{"status"}, "strategy": "unique-ids"})
	}
	if slices.Contains(tools, "search_logs") && slices.Contains(tools, "count_logs") {
		add("esql", "logs-error-groups", "Error signatures in logs", "Новые типы ошибок в логах",
			R{"trigger": "error.group", "tool": "esql", "format": "error-groups",
				"args": R{"query": `FROM *-logs-app | WHERE @timestamp >= NOW() - 1 hour AND log.level == "error" | EVAL signature = SUBSTRING(REPLACE(REPLACE(message, "[0-9]+", "#"), "[\\r\\n|]", " "), 1, 150) | STATS occurrences = COUNT(*) BY service.name, signature | SORT occurrences DESC | LIMIT 50`},
				"id":   "id", "title": "name", "facts": []string{"occurrences", "service"},
				"strategy": "unique-ids"})
		if len(out) > 0 && out[len(out)-1].ID == "logs-error-groups" {
			out[len(out)-1].Unmarked = true
		}
	}
	return out
}
