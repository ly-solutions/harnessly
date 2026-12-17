package screen

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

var retryAttempt = re(`(?i)retrying(?: in [^·\n(]{1,40})?(?:…|\.\.\.)?\s*(?:·|\()\s*attempt\s+([1-9][0-9]{0,2})/([1-9][0-9]{0,2})\)?\s*$`)

// ClaudeRetry reads only the current spinner above the input. Never forward
// the terminal's free-form error (which can include private request data).
func ClaudeRetry(plain string) (reason string, attempt, total int) {
	if !strings.Contains(plain, "etrying") {
		return "", 0, 0
	}
	lines := tail(trimEndLines(plain), busyTailLines)
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "· attempt") || strings.HasPrefix(line, "· retrying") {
			continue
		}
		first, _ := utf8.DecodeRuneInString(line)
		if !strings.ContainsRune("·✢✳✶✻✽*", first) {
			continue
		}
		// A narrow pane wraps the error and the attempt counter.
		for j := i; j < min(i+4, len(lines)); j++ {
			msg := strings.Join(lines[i:j+1], " ")
			m := retryAttempt.FindStringSubmatch(msg)
			if m == nil {
				continue
			}
			attempt, _ = strconv.Atoi(m[1])
			total, _ = strconv.Atoi(m[2])
			if attempt > total {
				break
			}
			lower := strings.ToLower(msg)
			switch {
			case strings.Contains(lower, "econnrefused"), strings.Contains(lower, "connection refused"):
				reason = "refused"
			case strings.Contains(lower, "timed out"), strings.Contains(lower, "timeout"):
				reason = "timeout"
			default:
				reason = "request"
			}
			return reason, attempt, total
		}
		break
	}
	return "", 0, 0
}
