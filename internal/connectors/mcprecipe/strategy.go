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

// snapVersion is the version of snapshotID: raise it when what the id is made of changes.
const snapVersion = 2

// volatileKeys change at every poll of a thing that did not change: a k8s event's count and its last time, an age.
// Kept in the id, a chronic warning is «new» every poll (12 posts on the same failing backup in two hours).
var volatileKeys = map[string]bool{
	"count": true, "lasttimestamp": true, "last_timestamp": true, "firsttimestamp": true, "first_timestamp": true,
	"eventtime": true, "event_time": true, "lastseen": true, "last_seen": true, "firstseen": true, "first_seen": true,
	"resourceversion": true, "resource_version": true, "managedfields": true, "series": true, "age": true,
	"lastobservedtime": true, "last_observed_time": true, "deprecatedcount": true, "deprecatedlasttimestamp": true,
	"deprecatedfirsttimestamp": true,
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
			if volatileKeys[strings.ToLower(key)] {
				continue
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

// headlineFields are the fields whose text is the headline of a thing: an event's message or text is its headline too
// (radar's events, grafana's annotations: HRN-1983), while a body, content or prompt stays at the machine.
var headlineFields = []string{"name", "title", "subject", "summary", "message", "text", "description"}

// factKey is a field's path as the key of a fact: the journal takes no dots, and an event's facts with them were dropped
// on the way ("customFields.State" → "customFields_State").
func factKey(path string) string { return strings.ReplaceAll(path, ".", "_") }

func scoutSummary(r Recipe, item thing) string {
	field := r.Title
	if r.Trigger == "annotation.new" && r.Tool == "get_annotations" && field == "" {
		field = "text"
	}
	if i := strings.LastIndexByte(field, '.'); i >= 0 {
		field = field[i+1:]
	}
	// A headline-like field only.
	if !slices.Contains(headlineFields, strings.ToLower(field)) {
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
	return r.Trigger + " · " + clip(title, 160)
}
