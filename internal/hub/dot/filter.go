package dot

import (
	"regexp"
	"strings"
)

// closedStatuses are external tracker/MR states that never deserve waking an LLM.
var closedStatuses = map[string]bool{
	"done":      true,
	"closed":    true,
	"merged":    true,
	"resolved":  true,
	"rejected":  true,
	"cancelled": true,
	"canceled":  true,
	"verified":  true,
	"completed": true,
	"wontfix":   true,
	"duplicate": true,
	"выполнено": true,
	"закрыта":   true,
	"закрыто":   true,
	"отклонено": true,
	"отменено":  true,
	"смержено":  true,
}

// externalSources are inputs authored by people outside our team / public internet;
// Hub enforces read-only + draft mode in code regardless of prompt text.
var externalSources = map[string]bool{
	"github":         true,
	"github-public":  true,
	"partner-tg":     true,
	"partner-mail":   true,
	"mail-external":  true,
	"telegram-group": true,
}

// NormalizeSourceKind determines whether an inbound event is "own" or "external".
func NormalizeSourceKind(source, explicit string) string {
	switch strings.ToLower(strings.TrimSpace(explicit)) {
	case SourceExternal:
		return SourceExternal
	case SourceOwn:
		return SourceOwn
	}
	if externalSources[strings.ToLower(strings.TrimSpace(source))] {
		return SourceExternal
	}
	return SourceOwn
}

// SafetyModeFor enforces read-only + draft for external inputs in code.
func SafetyModeFor(sourceKind string) string {
	if sourceKind == SourceExternal {
		return SafetyReadOnlyDraft
	}
	return SafetyFull
}

var (
	reIssueKey = regexp.MustCompile(`\b[A-Z]{2,8}-\d+\b`)
	reMRRef    = regexp.MustCompile(`(?i)\bMR\s*!\d+\b`)
	reBoardURL = regexp.MustCompile(`https?://[^/\s]+/b/[A-Za-z0-9_-]+`)
)

// ExtractRefs deterministically extracts canonical references (tracker issue keys, MR !123, board URLs)
// from text so chats/notes can auto-link to existing active cases without LLM calls or silent case creation.
func ExtractRefs(text string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			return
		}
		seen[v] = true
		out = append(out, v)
	}
	for _, m := range reIssueKey.FindAllString(text, -1) {
		add(strings.ToUpper(m))
	}
	for _, m := range reMRRef.FindAllString(text, -1) {
		add(strings.ToUpper(strings.Join(strings.Fields(m), " ")))
	}
	for _, m := range reBoardURL.FindAllString(text, -1) {
		add(m)
	}
	return out
}
