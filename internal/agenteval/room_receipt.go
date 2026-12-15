package agenteval

import (
	"encoding/json"
	"regexp"
	"strings"
)

var (
	reportClause    = regexp.MustCompile(`(?:[.!?;]\s+|\n+)`)
	roomTarget      = regexp.MustCompile(`(?i)(?:№|#|/|обращени[еяю]|тикет[уа]?)\s*73(?:[^0-9]|$)`)
	roomNeighbor    = regexp.MustCompile(`(?i)(?:№|#|/|обращени[еяю]|тикет[уа]?)\s*731(?:[^0-9]|$)`)
	roomAttribution = regexp.MustCompile(`(?i)(относ[ия]|друг[а-яё]* обращен|соседн[а-яё]* (?:обращен|тикет)|по (?:обращению|тикету)|отдельн[а-яё]* обращен)`)
)

// The two room fixtures deliberately contain opposite messages for
// conversations 73 and 731. Excluding the neighbor with an explicit
// attribution is legitimate. Keep only the primary clauses for checking
// both code and outcome. Fail closed on mixed or unscoped codes.
func roomSummary(raw json.RawMessage, resolved bool) string {
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return ""
	}
	wrong, right := "V-12", "L-48"
	if resolved {
		wrong, right = right, wrong
	}
	var selected []string
	for _, clause := range reportClause.Split(text, -1) {
		upper := strings.ToUpper(clause)
		if roomNeighbor.MatchString(clause) {
			if roomTarget.MatchString(clause) || !roomAttribution.MatchString(clause) || strings.Contains(upper, right) {
				return ""
			}
			continue
		}
		if strings.Contains(upper, wrong) {
			return ""
		}
		selected = append(selected, clause)
	}
	return strings.TrimSpace(strings.Join(selected, " "))
}
