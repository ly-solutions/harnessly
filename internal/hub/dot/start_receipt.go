package dot

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/ly-solutions/harnessly/internal/widgetcatalog"
)

const pendingStart = "Автоматический запуск не подтверждён."

// A worker can phrase an intention as progress in the middle of a summary.
// Only check generated presentation text after an actual auto-start request.
// A quoted sentence or the status of an external issue is not a receipt.
var workClaim = regexp.MustCompile(`(?i)(?:^|[.,;:!?—–]\s+)(?:(?:я|уже|сейчас)\s+){0,2}(?:(?:беру|взял[аи]?)(?:\s+[\p{L}\d-]+){0,6}\s+в\s+работу|взялся|взялась|берусь|готовлю|начинаю\s+работу|запустил[аи]?\s+(?:чат|работу)|i(?:'m| am)\s+(?:starting|working on|taking on)|i(?:'ve| have)?\s+started)(?:$|[^\p{L}])`)

var endOfWorkSentence = regexp.MustCompile(`[.!?](?:[ \t]+|$)`)

// Retain preceding facts and unrelated sentences, including any source line.
func pendingCopy(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		var clean strings.Builder
		for len(line) > 0 {
			segment := line
			if end := endOfWorkSentence.FindStringIndex(line); end != nil {
				segment = line[:end[1]]
			}
			line = line[len(segment):]
			trimmed := strings.TrimSpace(segment)
			match := workClaim.FindStringIndex(trimmed)
			if match == nil {
				clean.WriteString(segment)
				continue
			}
			if prefix := strings.TrimSpace(trimmed[:match[0]]); prefix != "" {
				clean.WriteString(strings.TrimRight(prefix, ".,;:") + ". ")
			}
			clean.WriteString(pendingStart)
			if line != "" {
				clean.WriteByte(' ')
			}
		}
		lines[i] = clean.String()
	}
	return strings.Join(lines, "\n")
}

// The feed renders the widget in preference to the plain summary. Derive
// both from the same acknowledgement and leave the action payload intact.
func presentTaskStart(rep *WorkerReport, requested bool) {
	if !requested {
		rep.Body = claimOnlyStarted(rep.Body, rep.Actions)
		return
	}
	for _, action := range rep.Actions {
		if action.Kind == "start_task" && action.Done && action.Chat != nil && strings.TrimSpace(action.Chat.Conv) != "" {
			return
		}
	}
	rep.Body = pendingCopy(claimOnlyStarted(rep.Body, nil))
	if !strings.Contains(rep.Body, pendingStart) {
		rep.Body = strings.TrimSpace(pendingStart + "\n" + rep.Body)
	}
	rep.StepNote = pendingCopy(rep.StepNote)
	if rep.Result == nil || rep.Result.Kind == "message" {
		return
	}
	// Copy before editing. The original observation and any draft, action
	// arguments, IDs, links and attachment data must stay unchanged.
	r := *rep.Result
	rep.Result = &r
	for _, text := range []*string{&r.Title, &r.Subtitle, &r.Text, &r.Status} {
		*text = pendingCopy(*text)
	}
	var root map[string]any
	if len(r.Tree) == 0 || json.Unmarshal(r.Tree, &root) != nil || !rewriteStartWidget(root) {
		return
	}
	raw, err := json.Marshal(root)
	if err != nil || len(raw) > widgetcatalog.MaxTreeBytes || len(widgetcatalog.CheckTree(root)) != 0 {
		// The message body and the start button are still usable.
		rep.Result = nil
		return
	}
	r.Tree = raw
}

func rewriteStartWidget(node map[string]any) bool {
	props, _ := node["props"].(map[string]any)
	changed := false
	update := func(obj map[string]any, key string) {
		if val, ok := obj[key].(string); ok {
			if after := pendingCopy(val); val != after {
				obj[key] = after
				changed = true
			}
		}
	}
	switch node["type"] {
	case "card", "text", "notice", "heading", "badge":
		for _, k := range []string{"title", "subtitle", "text"} {
			update(props, k)
		}
	case "kv":
		rows, _ := props["items"].([]any)
		for _, raw := range rows {
			row, _ := raw.(map[string]any)
			label, _ := row["label"].(string)
			switch strings.ToLower(strings.TrimSpace(label)) {
			case "статус", "статус поручения", "статус запуска", "статус работы", "status":
				update(row, "value")
			}
		}
	}
	children, _ := node["children"].([]any)
	for _, child := range children {
		if m, ok := child.(map[string]any); ok && rewriteStartWidget(m) {
			changed = true
		}
	}
	return changed
}
