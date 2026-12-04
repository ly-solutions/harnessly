package mcprecipe

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Comparison restricts the events emitted by a recipe.
type Comparison struct {
	Path  string `json:"path"`
	Op    string `json:"op"`
	Value string `json:"value"`
}

func (r Recipe) matchesValues(item any) bool {
	for _, filter := range r.Comparisons {
		value := pick(item, filter.Path)
		switch filter.Op {
		case "=":
			if value == nil || str(value) != filter.Value {
				return false
			}
		case ">":
			got, gotErr := strconv.ParseFloat(str(value), 64)
			want, wantErr := strconv.ParseFloat(filter.Value, 64)
			if gotErr != nil || wantErr != nil || !(got > want) {
				return false
			}
		}
	}
	return true
}

func (r Recipe) matchesChange(item thing, changed []string) bool {
	for _, filter := range r.Comparisons {
		if filter.Op == "changed_to" && (!slices.Contains(changed, filter.Path) || item.watch[filter.Path] != filter.Value) {
			return false
		}
	}
	return true
}

func snapshotID(item any, ignored []string) string {
	data, _ := json.Marshal(normalizeSnapshot(item, "", ignored))
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func normalizeSnapshot(value any, path string, ignored []string) any {
	switch value := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(value))
		for key, child := range value {
			field := key
			if path != "" {
				field = path + "." + key
			}
			switch strings.ToLower(key) {
			case "updated_at", "updatedat", "fetched_at", "fetchedat", "request_id", "requestid",
				"served_at", "servedat", "collected_at", "collectedat", "scraped_at", "scrapedat",
				"checked_at", "checkedat", "trace_id", "traceid", "response_time_ms", "responsetimems":
				continue
			}
			if !slices.Contains(ignored, field) {
				out[key] = normalizeSnapshot(child, field, ignored)
			}
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, child := range value {
			out[i] = normalizeSnapshot(child, path, ignored)
		}
		return out
	default:
		return value
	}
}

func scoutSummary(r Recipe, item thing) string {
	field := r.Title
	if i := strings.LastIndexByte(field, '.'); i >= 0 {
		field = field[i+1:]
	}
	if !slices.Contains([]string{"name", "title", "subject", "summary"}, strings.ToLower(field)) {
		return r.Trigger
	}
	title := strings.Map(func(ch rune) rune {
		if unicode.IsLetter(ch) || unicode.IsNumber(ch) || strings.ContainsRune(" -_.", ch) {
			return ch
		}
		return ' '
	}, item.title)
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		return r.Trigger
	}
	return r.Trigger + " · " + clip(title, 100)
}
