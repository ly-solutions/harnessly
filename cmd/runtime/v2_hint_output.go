package main

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

const (
	hintNone          = "NONE"
	hintMinConfidence = 0.65
)

type hintJSON struct {
	Prompt      string      `json:"prompt"`
	Confidence  json.Number `json:"confidence"`
	Reason      string      `json:"reason"`
	SafetyClass string      `json:"safety_class"`
	SafetyCamel string      `json:"safetyClass"`
	Partial     bool        `json:"partial"`
	Truncated   bool        `json:"truncated"`
	Status      string      `json:"status"`
}

// parseHintOutput parses structured JSON (preferred) or plain-text fallback from the small model.
// Returns "" when the model explicitly signals done, low confidence, or NONE.
func parseHintOutput(raw string) string {
	if !utf8.ValidString(raw) {
		return ""
	}
	text := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "\ufeff"))
	if strings.HasPrefix(text, "```") {
		first, rest, ok := strings.Cut(text, "\n")
		if !ok || !strings.HasSuffix(rest, "```") || !strings.EqualFold(strings.TrimSpace(first), "```json") && strings.TrimSpace(first) != "```" {
			return ""
		}
		text = strings.TrimSpace(strings.TrimSuffix(rest, "```"))
		if !strings.HasPrefix(text, "{") {
			return ""
		}
	}
	if strings.HasPrefix(text, "{") {
		var parsed hintJSON
		if json.Unmarshal([]byte(text), &parsed) != nil || parsed.Truncated || parsed.Partial {
			return ""
		}
		switch strings.ToLower(strings.TrimSpace(parsed.Status)) {
		case "", "completed", "complete", "success":
		default:
			return ""
		}
		confidence, err := parsed.Confidence.Float64()
		if err != nil || confidence < hintMinConfidence || confidence > 1 {
			return ""
		}
		switch strings.ToLower(strings.TrimSpace(parsed.Reason)) {
		case "next_step", "nextstep", "blocker", "check":
		default:
			return ""
		}
		if parsed.SafetyCamel != "" {
			if parsed.SafetyClass != "" && parsed.SafetyClass != parsed.SafetyCamel {
				return ""
			}
			parsed.SafetyClass = parsed.SafetyCamel
		}
		switch strings.ToLower(strings.TrimSpace(parsed.SafetyClass)) {
		case "read_only", "local_edit", "readonly", "localedit":
		default:
			return ""
		}
		text = strings.TrimSpace(parsed.Prompt)
	}
	// Older backends reply with one unstructured line. Never turn a broken
	// envelope, array, refusal or a truncated JSON answer into that line.
	if strings.ContainsAny(text, "{}[]\r\n") || strings.Contains(text, "```") || strings.HasPrefix(text, "<") {
		return ""
	}
	line := strings.Trim(text, " \"'*«»“”")
	if strings.HasSuffix(line, "…") || strings.HasSuffix(line, "...") || strings.ContainsRune(line, utf8.RuneError) {
		return ""
	}
	switch strings.ToUpper(strings.Trim(line, " .")) {
	case "", hintNone, "DONE", "NULL":
		return ""
	}
	return text
}
