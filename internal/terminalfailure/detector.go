// Package terminalfailure normalizes provider failures that a coding-agent CLI cannot recover from by retrying.
package terminalfailure

import (
	"regexp"
	"strconv"
	"strings"
)

type Kind string

const QuotaExhausted Kind = "quota_exhausted"

type Failure struct {
	Kind   Kind
	Detail string
	// Status is the HTTP status the gateway answered, when the failure is a refused call (Rejected).
	Status int
	// Line is the screen's own record of the failure, by which a notice still on screen from before is recognized.
	Line        string
	Terminal    bool
	NeedsTarget bool
}

type Structured struct {
	Status     int
	Code       string
	Transient  *bool
	RetryAfter string
	Detail     string
}

var terminalCodes = map[string]bool{
	"exceeded_current_quota_error": true,
	"insufficient_quota":           true,
	"quota_exhausted":              true,
}

func Classify(in Structured) (Failure, bool) {
	code := strings.ToLower(strings.TrimSpace(in.Code))
	if in.RetryAfter != "" || in.Transient != nil && *in.Transient {
		return Failure{}, false
	}
	low := strings.ToLower(in.Detail)
	if strings.Contains(low, "account is on hold") || strings.Contains(low, "claude.ai/restricted") {
		return Failure{Kind: Rejected, Detail: in.Detail, Terminal: true}, true
	}
	terminal := terminalCodes[code] || in.Status == 429 && code == "rate_limit" && in.Transient != nil && !*in.Transient
	if !terminal {
		return Failure{}, false
	}
	return Failure{Kind: QuotaExhausted, Detail: in.Detail, Terminal: true, NeedsTarget: true}, true
}

const tailLimit = 16 << 10

var (
	ansiRE             = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\-_]`)
	spacesRE           = regexp.MustCompile(`\s+`)
	printedStatusRE    = regexp.MustCompile(`(?i)["']?apiErrorStatus["']?\s*[:=]\s*429\b`)
	printedRateLimitRE = regexp.MustCompile(`(?i)["']?(?:error|code)["']?\s*[:=]\s*["']?rate_limit\b`)
	printedFinalRE     = regexp.MustCompile(`(?i)["']?apiErrorIsTransient["']?\s*[:=]\s*false\b`)
	printedRetryRE     = regexp.MustCompile(`(?i)retry[-_ ]?after\s*[:=]`)
	printedTransientRE = regexp.MustCompile(`(?i)["']?apiErrorIsTransient["']?\s*[:=]\s*true\b`)
	apiError429RE      = regexp.MustCompile(`(?i)\bapi\s*error\s*:\s*429\b`)
	terminalCodeRE     = regexp.MustCompile(`(?i)\b(?:exceeded_current_quota_error|insufficient_quota|quota_exhausted)\b`)
	printedCodeFieldRE = regexp.MustCompile(`(?i)["']?(?:type|code|error)["']?\s*[:=]\s*["']?(?:exceeded_current_quota_error|insufficient_quota|quota_exhausted)\b`)
	// These are the user-facing terminal notices emitted by Claude/Codex and compatible backends (including Kimi's
	// retry loop). Requiring both the usage-limit sentence and its reset sentence keeps ordinary discussion of the
	// internal quota_exhausted code from becoming a provider failure.
	//
	// The sentence opens the notice: alone, or after the notice's mark and the gateway's status («✻ 429 You've …»,
	// «⎿  API Error: 429 … You've …»). In the middle of a line it is somebody's words about a limit.
	usageLimitRE = regexp.MustCompile(`^(?:[` + noticeMarks + `]\s*(?:\d{3}\b.{0,80}?)?|⎿\s*)?(?:(?i:api\s*error)\b.{0,320}?)?\b(You(?i:['’]?ve\s+(?:reached|hit)\s+your\s+(?:(?:\d+[ -]hour|session|weekly|daily|opus|sonnet)\s+)*(?:usage\s+)?limit\b.{0,320}\b(?:your\s+quota\s+will\s+reset|resets?\b(?:\s+(?:at\s+)?(?:[a-z]{3,9}\s+\d{1,2},?\s+)?\d{1,2}(?::\d{2})?\s*(?:[ap]m)?(?:\s+\([^)]{1,40}\))?)?)))`)
	// A terminal client is drawn by moving the cursor. A move to a column starts a piece of the screen of its own
	// there, a step to the right stands for spaces: what is indented on the screen stays indented in the text.
	cursorColRE   = regexp.MustCompile(`\x1b\[(?:\d*;(\d*)[Hf]|(\d*)G|\d*[Hf])`)
	cursorRightRE = regexp.MustCompile(`\x1b\[(\d*)C`)
	// toolHeadRE is the line that names a tool call: «● Bash(go test ./...)», «● github - get_file (MCP)(…)».
	toolHeadRE = regexp.MustCompile(`^[●⏺]\s*[\w:.-]+(?:\s+-\s+[\w:.-]+)?(?:\s+\(MCP\))?\(`)
)

// noticeMarks open a line of the CLI's own at the edge of the screen: the frames of Claude's spinner, Codex's marks of
// an error and a warning.
const noticeMarks = `·✢✳✶✻✽*■⚠`

type Detector struct {
	tail       string
	lastScreen string
	emitted    bool
}

func NewDetector() *Detector { return &Detector{} }

func failure(detail string) (Failure, bool) {
	detail = strings.TrimSpace(spacesRE.ReplaceAllString(detail, " "))
	if chars := []rune(detail); len(chars) > 512 {
		detail = string(chars[len(chars)-512:])
	}
	return Failure{Kind: QuotaExhausted, Detail: detail, Terminal: true, NeedsTarget: true}, true
}

func conversationLine(line string) bool {
	line = strings.TrimSpace(line)
	return strings.HasPrefix(line, "❯") || strings.HasPrefix(line, "●")
}

// plainText is what the bytes of a terminal show, without its control sequences.
func plainText(raw string) string {
	raw = cursorColRE.ReplaceAllStringFunc(raw, func(move string) string {
		m := cursorColRE.FindStringSubmatch(move)
		return "\n" + strings.Repeat(" ", max(cells(m[1]+m[2]), 1)-1)
	})
	raw = cursorRightRE.ReplaceAllStringFunc(raw, func(move string) string {
		return strings.Repeat(" ", max(cells(cursorRightRE.FindStringSubmatch(move)[1]), 1))
	})
	return ansiRE.ReplaceAllString(raw, "")
}

// cells is the number of a cursor move, no more than a wide screen has columns.
func cells(s string) int {
	n, _ := strconv.Atoi(s)
	return min(n, 1000)
}

// cliNotice: the CLI itself may have written this line about the model's gateway. Its notices stand at the edge of the
// screen or on a ⎿ line of their own. What a tool printed is indented under the tool's ⎿, a file or a diff shows its
// line numbers there, and a wrapped answer is indented under its bullet: a failure named there is the work, not the
// turn's end.
func cliNotice(records []string, i int) bool {
	line := records[i]
	if strings.TrimSpace(line) == "" || conversationLine(line) {
		return false
	}
	if !strings.HasPrefix(strings.TrimSpace(line), "⎿") {
		return line[0] != ' ' && line[0] != '\t'
	}
	// The first ⎿ under a tool's call is that tool's output; the call itself may take several rows.
	for j := i - 1; j >= 0; j-- {
		above := records[j]
		if strings.HasPrefix(strings.TrimSpace(above), "⎿") {
			return true
		}
		if above != "" && above[0] != ' ' && above[0] != '\t' {
			return !toolHeadRE.MatchString(above)
		}
	}
	return true
}

func usageLimitDetail(records []string) string {
	for i := len(records) - 1; i >= 0; i-- {
		if !cliNotice(records, i) {
			continue
		}
		end := min(len(records), i+4)
		joined := strings.TrimSpace(spacesRE.ReplaceAllString(strings.Join(records[i:end], " "), " "))
		if m := usageLimitRE.FindStringSubmatch(joined); m != nil {
			return m[1]
		}
	}
	return ""
}

func detect(plain string) (Failure, bool) {
	// A CLI can print several retries in one turn. Classify the latest failure-shaped terminal record, rather than
	// letting an earlier transient response poison every later response still present in the rolling tail.
	records := strings.FieldsFunc(plain, func(r rune) bool { return r == '\n' || r == '\r' })
	// A wrapped TUI notice is one sentence even when tmux captured it on several rows. Prompt and assistant bullets
	// are conversation content, not terminal status, even when somebody quoted the notice verbatim.
	if detail := usageLimitDetail(records); detail != "" {
		return failure(detail)
	}
	for i := len(records) - 1; i >= 0; i-- {
		record := records[i]
		if conversationLine(record) {
			continue
		}
		own := cliNotice(records, i)
		f, notice, rejected := retryNotice(record, own)
		if rejected {
			return f, true
		}
		candidate := printedStatusRE.MatchString(record) || apiError429RE.MatchString(record) ||
			printedCodeFieldRE.MatchString(record) || printedRateLimitRE.MatchString(record) ||
			printedFinalRE.MatchString(record) || printedRetryRE.MatchString(record) || printedTransientRE.MatchString(record)
		if notice && !candidate {
			return Failure{}, false
		}
		if !candidate {
			continue
		}
		if printedRetryRE.MatchString(record) || printedTransientRE.MatchString(record) {
			return Failure{}, false
		}
		if !own {
			continue
		}
		terminalCode := terminalCodeRE.MatchString(record) && (apiError429RE.MatchString(record) || printedStatusRE.MatchString(record))
		if terminalCode || printedStatusRE.MatchString(record) && printedRateLimitRE.MatchString(record) && printedFinalRE.MatchString(record) {
			return failure(record)
		}
		break
	}
	return Failure{}, false
}

func (d *Detector) Write(chunk []byte) (Failure, bool) {
	if d.emitted || len(chunk) == 0 {
		return Failure{}, false
	}
	d.tail += string(chunk)
	if len(d.tail) > tailLimit {
		d.tail = d.tail[len(d.tail)-tailLimit:]
	}
	plain := plainText(d.tail)
	f, ok := detect(plain)
	if !ok {
		return Failure{}, false
	}
	d.emitted = true
	return f, true
}

// PrimeScreen records the pane before a turn starts, so an old failure still visible in scrollback is not attributed
// to the new turn.
func (d *Detector) PrimeScreen(screen string) {
	d.lastScreen = ansiRE.ReplaceAllString(screen, "")
}

// ObserveScreen classifies a new failure notice in the server's tmux pane snapshots. Unlike Write, this is fed whole
// captures by the conversation actor and therefore works without a browser terminal websocket.
func (d *Detector) ObserveScreen(screen string) (Failure, bool) {
	if d.emitted || screen == "" {
		return Failure{}, false
	}
	plain := ansiRE.ReplaceAllString(screen, "")
	previous := d.lastScreen
	d.lastScreen = plain
	f, ok := detect(plain)
	seen := f.Detail
	if f.Line != "" {
		seen = f.Line
	}
	if !ok || previous != "" && strings.Contains(strings.TrimSpace(spacesRE.ReplaceAllString(previous, " ")), seen) {
		return Failure{}, false
	}
	d.emitted = true
	return f, true
}
