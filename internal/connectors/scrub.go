package connectors

import (
	"regexp"
	"strings"
)

// Scrub takes login codes, passwords, tokens, keys and card numbers out of the text of an event before it leaves the
// connector: the text goes to the hub's journal and from there to the models of the sorting, which are
// external APIs, and none of them needs a secret to judge a message. What it hides becomes «[скрыто]».
func Scrub(s string) string {
	if s == "" {
		return s
	}
	for _, r := range scrubRules {
		s = r.re.ReplaceAllString(s, r.to)
	}
	return cardNumber.ReplaceAllStringFunc(s, func(m string) string {
		if luhn(m) {
			return Hidden
		}
		return m
	})
}

// Hidden stands where Scrub took something out.
const Hidden = "[скрыто]"

var scrubRules = []struct {
	re *regexp.Regexp
	to string
}{
	// a word says that digits after it are a code: «код: 12345», «pin 4821»
	{regexp.MustCompile(`(?i)((?:код(?:\s+(?:подтверждения|входа|из\s+смс|из\s+sms))?|смс-код|sms code|one[- ]time code|verification code|login code|passcode|otp|pin(?:-код)?|cvv|cvc)[^\p{L}\d\n]{1,12})\d[\d -]{2,}\d`), "${1}" + Hidden},
	// a word says that what follows is a secret: «пароль — qwerty», «token=abc»
	{regexp.MustCompile(`(?i)((?:пароль|password|passwd|pwd|токен|token|secret|секрет|api[ _-]?key)(?:\s*[:=—–-]\s*|\s+is\s+|\s+это\s+))\S{3,}`), "${1}" + Hidden},
	// known token shapes
	{regexp.MustCompile(`\b(?:sk|pk|rk)-[A-Za-z0-9_-]{16,}`), Hidden},
	{regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|github_pat|glpat|xox[abprs]|AKIA|AIza)[-_A-Za-z0-9]{16,}`), Hidden},
	{regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{16,}`), "Bearer " + Hidden},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`), Hidden},
	{regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)`), Hidden},
	// a long hex or base64 run is a key or a hash
	{regexp.MustCompile(`\b[A-Fa-f0-9]{32,}\b`), Hidden},
	{regexp.MustCompile(`\b[A-Za-z0-9+/_-]{40,}={0,2}`), Hidden},
	// a code a service sends: «Your login code is 123-456»
	{regexp.MustCompile(`(?i)(\b(?:your|ваш)\s+\S+\s+(?:code|код)\s+(?:is|—|-|:)?\s*)\d[\d -]{3,9}\d`), "${1}" + Hidden},
}

var cardNumber = regexp.MustCompile(`\b\d(?:[ -]?\d){12,18}\b`)

// luhn says the digits of s pass the card checksum.
func luhn(s string) bool {
	var d []int
	for _, r := range s {
		if r >= '0' && r <= '9' {
			d = append(d, int(r-'0'))
		}
	}
	if len(d) < 13 || len(d) > 19 {
		return false
	}
	sum := 0
	for i := range d {
		x := d[len(d)-1-i]
		if i%2 == 1 {
			if x *= 2; x > 9 {
				x -= 9
			}
		}
		sum += x
	}
	return strings.TrimSpace(s) != "" && sum%10 == 0
}
