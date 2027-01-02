// Package agentproblem says what is wrong with an agent in one set of words for every agent CLI. Claude Code, Codex and
// Antigravity each print a failure their own way; the chat, the machine's checks and the queue must name the same
// trouble by the same name, because the next step hangs on it.
//
// The page has the same reading for the texts it shows (web/app/next/features/chat/error-text.ts). testdata/errors.json
// is the contract between the two: both tests read it, so a text cannot be one thing here and another there.
//
// It reads a text that is known to be a failure. Whether the agent failed at all is not its question, and an agent
// that works is never given to it.
package agentproblem

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// Kind is what went wrong, by what cures it.
type Kind string

const (
	// Login: the sign-in is gone (expired, revoked, never made); signing in cures it.
	Login Kind = "login"
	// Guard: a security filter on the way to the model refused the request.
	Guard Kind = "guard"
	// Proxy: the proxy itself refused to carry the request (407, no tunnel).
	Proxy Kind = "proxy"
	// Blocked: a network shield or a corporate filter answered with a page of its own.
	Blocked Kind = "blocked"
	// Limit: the plan's quota is used up until it resets.
	Limit Kind = "limit"
	// Billing: the balance or the plan does not cover the request; no reset brings that back.
	Billing Kind = "billing"
	// RateLimit: too many requests at once; the next one may pass.
	RateLimit  Kind = "rate-limit"
	Overloaded Kind = "overloaded"
	Server     Kind = "server"
	Network    Kind = "network"
	// Context: the conversation no longer fits into the model.
	Context Kind = "context"
	// Model: the chosen model is not there for this account.
	Model Kind = "model"
	// Request: the model refused the request itself.
	Request Kind = "request"
	// Denied: a 403 that is neither a filter nor a sign-in.
	Denied  Kind = "denied"
	Unknown Kind = "unknown"
)

// Problem is one failure's text, read.
type Problem struct {
	Kind Kind
	// Status is the HTTP status the text names, 0 when it names none.
	Status int
}

// scanMax: an error says what it is at its start.
const scanMax = 4000

const loginHint = "please run /login"

var (
	guardRE   = regexp.MustCompile(`(?i)guardrail|malicious|invalid tools?:|security (filter|policy)|blocked by policy`)
	proxyRE   = regexp.MustCompile(`(?i)proxy[ -]authenticat|proxy authorization|proxy (connection|connect|response)\b|proxy refused|tunneling socket|tunnel (error|connection failed)|unsuccessful tunnel`)
	blockRE   = regexp.MustCompile(`(?i)cloudflare|attention required|just a moment\b|captcha|ddos protection|<!doctype html|<html[\s>]|<head[\s>]|<title[\s>]|<body[\s>]`)
	loginRE   = regexp.MustCompile(`(?i)login expired|not logged in|oauth token (has )?(been )?(expired|revoked)|authentication_error|authentication required|invalid (x-)?api[- ]key|invalid bearer token|(sign|log) ?in again|logged out|token could not be refreshed|account is on hold|claude\.ai/restricted`)
	billingRE = regexp.MustCompile(`(?i)credit balance is too low|check your plan and billing|reached its spend limit|insufficient_quota|billing_error|payment required`)
	limitRE   = regexp.MustCompile(`(?i)hit your (\S+ ){0,2}limit\b|usage limit reached|reached your usage limit|quota exceeded|exceeded_current_quota|exhausted your (capacity|quota)|quota (will reset|exhausted)`)
	rateRE    = regexp.MustCompile(`(?i)rate limit exceeded|too many requests|resource_exhausted`)
	busyRE    = regexp.MustCompile(`(?i)\boverloaded\b|\bat capacity\b|high demand`)
	contextRE = regexp.MustCompile(`(?i)prompt is too long|prompt_too_long|context window|context limit|context_length_exceeded|maximum context length`)
	modelRE   = regexp.MustCompile(`(?i)model_not_found|selected model\b.{0,120}(not exist|not have access)|\bmodel\b[^.]{0,80}(does not exist|not found|is not supported|is not available)`)
	filterRE  = regexp.MustCompile(`(?i)content_filter`)
	networkRE = regexp.MustCompile(`(?i)econn\w+|etimedout|enotfound|eai_again|fetch failed|connection (error|failed|refused|reset|closed)|error sending request|stream disconnected|socket hang up|timed? ?out|network (error|is unreachable)|no such host|dns error|\btls\b|\bcertificate\b`)

	statusREs = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bapi error:?\s*\(?(\d{3})\b`),
		regexp.MustCompile(`(?i)\\*"status(?:_?code)?\\*"\s*:\s*(\d{3})\b`),
		regexp.MustCompile(`(?i)\b(?:http|status(?: code)?)[ :=]+(\d{3})\b`),
		regexp.MustCompile(`^\s*(\d{3})\b`),
	}
	typeRE = regexp.MustCompile(`\\*"type\\*"\s*:\s*\\*"(\w+)`)
)

func statusOf(text string) int {
	for _, re := range statusREs {
		if m := re.FindStringSubmatch(text); m != nil {
			if n, _ := strconv.Atoi(m[1]); n >= 400 && n <= 599 {
				return n
			}
			return 0
		}
	}
	return 0
}

// Read says what a failure's text is. A text of no known shape is Unknown, never a guess.
func Read(text string) Problem {
	text = strings.TrimSpace(text)
	if len(text) > scanMax {
		text = text[:scanMax]
	}
	if text == "" {
		return Problem{Kind: Unknown}
	}
	hinted := strings.Contains(strings.ToLower(text), loginHint)
	types := map[string]bool{}
	for _, m := range typeRE.FindAllStringSubmatch(text, -1) {
		types[m[1]] = true
	}
	p := Problem{Status: statusOf(text)}
	p.Kind = kindOf(p.Status, text, types, hinted)
	return p
}

// kindOf goes from the surest sign to the weakest, in the order the page's kindOf does.
func kindOf(status int, text string, types map[string]bool, hinted bool) Kind {
	switch {
	case guardRE.MatchString(text):
		return Guard
	case status == 407, proxyRE.MatchString(text):
		return Proxy
	case blockRE.MatchString(text):
		return Blocked
	case status == 401, loginRE.MatchString(text), types["authentication_error"]:
		return Login
	case status == 403 && types["permission_error"]:
		return Login
	case status == 402, billingRE.MatchString(text):
		return Billing
	case limitRE.MatchString(text):
		return Limit
	case status == 429, types["rate_limit_error"], rateRE.MatchString(text):
		return RateLimit
	case status == 529, types["overloaded_error"], busyRE.MatchString(text):
		return Overloaded
	case contextRE.MatchString(text):
		return Context
	case status >= 500, types["api_error"]:
		return Server
	case modelRE.MatchString(text):
		return Model
	case filterRE.MatchString(text):
		return Request
	case networkRE.MatchString(text):
		return Network
	case status == 403:
		return Denied
	case status != 0, types["invalid_request_error"]:
		return Request
	case hinted:
		return Login
	}
	return Unknown
}

// Turn is the code of a turn that ended on this problem. «rate-limit» is only the plan's quota, which holds the chat
// until it resets; a plain 429 is a failed call like any other.
func (k Kind) Turn() wire.TurnFailureCode {
	switch k {
	case Limit:
		return wire.TurnFailedRateLimit
	case Context:
		return wire.TurnFailedContextOverflow
	case Unknown, "":
		return wire.TurnFailedUnknown
	}
	return wire.TurnFailedApiError
}

var (
	resetInRE   = regexp.MustCompile(`(?i)reset(?:s)?\s+(?:in|after)\s+((?:\d+\s*(?:days?|d|hours?|hr|h|minutes?|min|m|seconds?|sec|s)[\s,]*)+)`)
	resetPartRE = regexp.MustCompile(`(?i)(\d+)\s*(d|h|m|s)`)
)

// ResetIn is how long after the text a quota comes back when it says so in a span («resets in 162h 5m», «Your quota
// will reset after 3h12m»); 0 when it does not. The times of day Claude Code and Codex print are read by internal/feed.
func ResetIn(text string) time.Duration {
	m := resetInRE.FindStringSubmatch(text)
	if m == nil {
		return 0
	}
	units := map[string]time.Duration{"d": 24 * time.Hour, "h": time.Hour, "m": time.Minute, "s": time.Second}
	var sum time.Duration
	for _, p := range resetPartRE.FindAllStringSubmatch(m[1], -1) {
		n, err := strconv.Atoi(p[1])
		if err != nil || n > 10_000 {
			return 0
		}
		sum += time.Duration(n) * units[strings.ToLower(p[2])]
	}
	return sum
}
