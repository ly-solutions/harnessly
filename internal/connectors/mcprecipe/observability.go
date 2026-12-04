package mcprecipe

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/connectors"
)

func (r Recipe) grafanaIncidents() bool {
	return r.Trigger == "incident.state" && r.Tool == "list_incidents" && r.Items == "incidents"
}

// The ES tool renders a table with occurrences, service and normalized signature.
func logGroups(text string) (any, error) {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) < 2 || !strings.Contains(lines[0], "occurrences") || !strings.Contains(lines[0], "signature") {
		return nil, connectors.Sayf("Expected grouped errors from ES")
	}
	var groups []any
	for _, line := range lines[2:] {
		columns := strings.SplitN(line, "|", 3)
		if len(columns) != 3 {
			continue
		}
		count, err := strconv.Atoi(strings.TrimSpace(columns[0]))
		service, signature := strings.TrimSpace(columns[1]), strings.TrimSpace(columns[2])
		if err != nil || count <= 0 || signature == "" {
			continue
		}
		id := snapshotID([]string{service, signature}, nil)
		groups = append(groups, map[string]any{"id": id, "name": fmt.Sprintf("%s · %d за час", service, count), "service": service, "occurrences": count})
	}
	return groups, nil
}

// Metric compares a scalar to upper and lower boundaries. With BaselinePath the
// boundaries are multipliers of a second scalar returned in the same response.
type Metric struct {
	Path         string  `json:"path,omitempty"`
	BaselinePath string  `json:"baselinePath,omitempty"`
	Above        float64 `json:"above"`
	ResetBelow   float64 `json:"resetBelow"`
	Cooldown     string  `json:"cooldown"`
}

type metricMemory struct {
	Active  bool  `json:"active"`
	Last    int64 `json:"last"`
	Sampled bool  `json:"sampled"`
}

func (m Metric) validate() error {
	cooldown, err := time.ParseDuration(m.Cooldown)
	if err != nil || cooldown < time.Minute || cooldown > 7*24*time.Hour || m.Above <= m.ResetBelow {
		return connectors.Sayf("A metric needs above > resetBelow and a cooldown from 1m to 168h")
	}
	return nil
}

func metricNumber(value any) (float64, bool) {
	f, err := strconv.ParseFloat(str(value), 64)
	return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
}

func (m Metric) evaluate(body any, raw *json.RawMessage, now time.Time) ([]any, error) {
	if value, ok := body.(string); ok {
		// The scalar HogQL command renders a header and a single value.
		rows := strings.Split(strings.TrimSpace(value), "\n")
		if len(rows) == 2 && strings.TrimSpace(rows[0]) == "value" {
			body = map[string]any{"value": strings.TrimSpace(rows[1])}
		}
	}
	value, ok := metricNumber(pick(body, m.Path))
	if !ok {
		return nil, connectors.Sayf("The metric did not return one finite number")
	}
	scale := 1.0
	if m.BaselinePath != "" {
		scale, ok = metricNumber(pick(body, m.BaselinePath))
		if !ok || scale <= 0 {
			return nil, connectors.Sayf("The metric baseline must be a positive finite number")
		}
	}
	var state metricMemory
	_ = json.Unmarshal(*raw, &state)
	first := !state.Sampled
	state.Sampled = true
	if value <= m.ResetBelow*scale {
		state.Active = false
	}
	cooldown, _ := time.ParseDuration(m.Cooldown)
	breach := !state.Active && value >= m.Above*scale && now.UnixMilli()-state.Last >= cooldown.Milliseconds()
	if breach {
		state.Active = true
		state.Last = now.UnixMilli()
	}
	*raw, _ = json.Marshal(state)
	if !first && !breach {
		return nil, nil
	}
	title := fmt.Sprintf("Значение метрики %g", value)
	id := "baseline"
	if breach {
		title = fmt.Sprintf("Метрика %g достигла порога %g", value, m.Above*scale)
		id = "breach-" + strconv.FormatInt(state.Last, 10)
	}
	return []any{map[string]any{"id": id, "title": title, "value": value}}, nil
}

// errorGroupSpikes keeps one bounded sample of group counts and emits at most one
// spike per signature per hour. Ordinary fluctuations leave the group ID alone.
func (r Recipe) errorGroupSpikes(list []any, raw *json.RawMessage, now time.Time) []any {
	var previous map[string]float64
	_ = json.Unmarshal(*raw, &previous)
	next := make(map[string]float64)
	out := append([]any(nil), list...)
	for _, item := range list {
		group, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id := field(group, r.ID)
		count, ok := metricNumber(pick(group, "occurrences"))
		if !ok {
			count, ok = metricNumber(pick(group, "aggregations.occurrences"))
		}
		if id == "" || !ok || count <= 0 {
			continue
		}
		next[id] = count
		if base := previous[id]; base > 0 && count >= 5*base {
			failures := maps.Clone(group)
			failures["id"] = id + "-spike-" + strconv.FormatInt(now.Unix()/3600, 10)
			failures["name"] = fmt.Sprintf("%s · всплеск ×%g", field(group, "name"), math.Round(count/base*10)/10)
			out = append(out, failures)
		}
	}
	*raw, _ = json.Marshal(next)
	return out
}
