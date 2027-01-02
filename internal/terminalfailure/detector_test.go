package terminalfailure

import (
	"strings"
	"testing"
)

func boolp(v bool) *bool { return &v }

func TestStructuredQuotaNeedsAnExplicitNonTransientSignal(t *testing.T) {
	tests := []struct {
		name string
		in   Structured
		want bool
	}{
		{"non-transient rate limit", Structured{Status: 429, Code: "rate_limit", Transient: boolp(false), Detail: "quota exhausted"}, true},
		{"quota code", Structured{Status: 429, Code: "insufficient_quota", Detail: "no credits"}, true},
		{"transient", Structured{Status: 429, Code: "rate_limit", Transient: boolp(true)}, false},
		{"retry after", Structured{Status: 429, Code: "rate_limit", Transient: boolp(false), RetryAfter: "30"}, false},
		{"bare 429", Structured{Status: 429, Code: "rate_limit"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := Classify(tt.in)
			if ok != tt.want {
				t.Fatalf("Classify(%+v) ok=%v, want %v", tt.in, ok, tt.want)
			}
			if ok && (got.Kind != QuotaExhausted || !got.Terminal || !got.NeedsTarget) {
				t.Fatalf("failure: %+v", got)
			}
		})
	}
}

func TestTerminalDetectorStripsANSIJoinsChunksAndEmitsOnce(t *testing.T) {
	d := NewDetector()
	chunks := []string{
		"\x1b[31mAPI Error: 429 {\"error\":{\"type\":\"exceeded_cur",
		"rent_quota_er",
		"ror\",\"message\":\"quota is exhausted\"}}\x1b[0m\r\n",
	}
	for i, chunk := range chunks {
		got, ok := d.Write([]byte(chunk))
		if i < len(chunks)-1 && ok {
			t.Fatalf("detected from incomplete chunk %d: %+v", i, got)
		}
		if i == len(chunks)-1 && (!ok || got.Kind != QuotaExhausted || !got.Terminal || !got.NeedsTarget) {
			t.Fatalf("last chunk: %+v, %v", got, ok)
		}
	}
	if got, ok := d.Write([]byte("insufficient_quota")); ok {
		t.Fatalf("duplicate detection: %+v", got)
	}
}

func TestTerminalDetectorDoesNotPromoteAThrottle(t *testing.T) {
	for _, text := range []string{
		"API Error: 429 rate_limit",
		"429 too many requests; Retry-After: 30",
		`{"apiErrorStatus":429,"error":"rate_limit","apiErrorIsTransient":true}`,
	} {
		d := NewDetector()
		if got, ok := d.Write([]byte(text)); ok {
			t.Errorf("%q: %+v", text, got)
		}
	}
}

func TestTerminalDetectorCanPromoteTheFinalResponseAfterTransientRetries(t *testing.T) {
	d := NewDetector()
	if got, ok := d.Write([]byte(`API Error: 429 {"error":"rate_limit","apiErrorIsTransient":true,"retryAfter":30}` + "\r\n")); ok {
		t.Fatalf("transient retry: %+v", got)
	}
	got, ok := d.Write([]byte(`API Error: 429 {"error":{"type":"exceeded_current_quota_error"},"apiErrorIsTransient":false}` + "\r\n"))
	if !ok || got.Kind != QuotaExhausted {
		t.Fatalf("final non-transient response: %+v, %v", got, ok)
	}
	if duplicate, ok := d.Write([]byte("quota_exhausted\r\n")); ok {
		t.Fatalf("duplicate final response: %+v", duplicate)
	}
}

func TestTerminalDetectorDoesNotPromoteQuotedOrUserText(t *testing.T) {
	for _, text := range []string{
		"quota_exhausted\r\n",
		"Please explain quota_exhausted\r\n",
		"❯ quota_exhausted\r\n",
		"● The string quota_exhausted is an internal error code.\r\n",
		"❯ You've reached your 5-hour usage limit. Your quota will reset when the current window ends.\r\n",
		"● You've reached your 5-hour usage limit. Your quota will reset when the current window ends.\r\n",
		`❯ API Error: 429 {"error":{"type":"quota_exhausted"}}` + "\r\n",
		`● API Error: 429 {"error":{"type":"quota_exhausted"}}` + "\r\n",
		`{"type":"quota_exhausted"}` + "\r\n",
	} {
		d := NewDetector()
		if got, ok := d.Write([]byte(text)); ok {
			t.Errorf("%q: %+v", text, got)
		}
	}
}

func TestTerminalDetectorPromotesKimiUsageLimitRetry(t *testing.T) {
	d := NewDetector()
	text := "✻ 429 You've reached your 5-hour usage limit. Your quota will reset when the current window ends. · Retrying in 23s · attempt 9/10\r\n"
	got, ok := d.Write([]byte(text))
	if !ok || got.Kind != QuotaExhausted || !got.Terminal || !got.NeedsTarget {
		t.Fatalf("screenshot quota line: %+v, %v", got, ok)
	}
}

// Claude's limit notice says when the limit comes back: the detail keeps it, not a sentence cut at «resets».
func TestUsageLimitDetailKeepsTheResetTime(t *testing.T) {
	for _, tc := range []struct{ screen, want string }{
		{"  ⎿  You've hit your 5-hour limit · resets 3pm (Europe/Moscow)\n     /upgrade to increase your usage limit.\n",
			"You've hit your 5-hour limit · resets 3pm (Europe/Moscow)"},
		{"  ⎿  You've hit your weekly limit · resets Nov 3, 10:30am (UTC)\n", "You've hit your weekly limit · resets Nov 3, 10:30am (UTC)"},
		{"  ⎿  You've hit your session limit · resets\n", "You've hit your session limit · resets"},
	} {
		got, ok := detect(tc.screen)
		if !ok || got.Detail != tc.want {
			t.Fatalf("%q: %v %q", tc.screen, ok, got.Detail)
		}
	}
}

// What the agent works on may speak of statuses, retries and limits: a diff, a file, a command's output, a wrapped
// answer. None of it is the CLI's own notice, whether it comes as a capture of the pane or as the terminal's bytes.
func TestDetectorLeavesTheWorkOnTheScreenAlone(t *testing.T) {
	for _, text := range []string{
		"● Update(retry.go)\n  ⎿  Added 1 line\n      412 +   log.Printf(\"retrying in %s\", d)\n",
		"412 +   log.Printf(\"retrying in %s\", d)\n",
		"● Read(retry.go)\n     401  // attempt 1/3\n",
		"401  // attempt 1/3\n",
		"● Bash(curl -s localhost)\n  ⎿  404 Not Found, retrying in 5s\n",
		"  ⎿  404 Not Found, retrying in 5s\n",
		"● Bash(./wait.sh)\n  ⎿  404 Not Found, retrying in 5s (attempt 1/3)\n     404 Not Found, retrying in 5s (attempt 2/3)\n",
		"● When the plan runs out the CLI says that\n  you've hit your limit and it resets 3pm, so wait for it.\n",
		"you've hit your limit and it resets 3pm\n",
		"● The notice reads so:\n\n  You've hit your 5-hour limit · resets 3pm (UTC)\n",
		"● The notice reads so:\n\n  ✻ 403 Forbidden · Retrying in 5s · attempt 1/10\n",
		"● Bash(cat session.log)\n  ⎿  You've hit your 5-hour limit · resets 3pm (UTC)\n",
		"● Bash(tail -n 40 \\\n      session.log)\n  ⎿  API Error (401 no access) · Retrying in 1 seconds… (attempt 1/10)\n",
		"● Bash(cat session.log)\n  ⎿  start\n     API Error: 401 no access · Retrying in 1 seconds… (attempt 1/10)\n",
		"● Bash(cat session.log)\n  ⎿  API Error: 429 {\"error\":{\"type\":\"insufficient_quota\"}}\n",
		"● Update(detector_test.go)\n  ⎿  Added 1 line\n      52 +  \"API Error: 429 {\\\"error\\\":{\\\"type\\\":\\\"insufficient_quota\\\"}}\",\n",
	} {
		if got, ok := NewDetector().Write([]byte(strings.ReplaceAll(text, "\n", "\r\n"))); ok {
			t.Errorf("bytes %q: %+v", text, got)
		}
		d := NewDetector()
		d.PrimeScreen("❯ ")
		if got, ok := d.ObserveScreen(text); ok {
			t.Errorf("screen %q: %+v", text, got)
		}
	}
}

// The same work drawn by moving the cursor, as a terminal client gets it: the indents are moves, not spaces.
func TestDetectorKeepsTheIndentOfAMovedCursor(t *testing.T) {
	for _, text := range []string{
		"\x1b[4;1H● The notice reads so:\x1b[5;3H✻ 403 Forbidden · Retrying in 5s · attempt 1/10",
		"● The notice reads so:\r\n\x1b[2CYou've hit your 5-hour limit · resets 3pm (UTC)",
		"● The notice reads so:\r\n\x1b[3GYou've hit your 5-hour limit · resets 3pm (UTC)",
	} {
		if got, ok := NewDetector().Write([]byte(text)); ok {
			t.Errorf("%q: %+v", text, got)
		}
	}
	got, ok := NewDetector().Write([]byte("\x1b[4;1H❯ go on\x1b[5;1H✻ 403 Forbidden\x1b[1C· Retrying in 5s · attempt 1/10"))
	if !ok || got.Kind != Rejected || got.Status != 403 {
		t.Fatalf("a notice drawn at the edge: %+v %v", got, ok)
	}
}

// The CLI's own notices stay found among the agent's work.
func TestDetectorFindsTheNoticeUnderTheWork(t *testing.T) {
	const work = "● Bash(go test ./...)\n  ⎿  412 passed\n     retrying in 5s\n\n"
	for _, tc := range []struct {
		notice string
		kind   Kind
	}{
		{"✻ 403 Forbidden · Retrying in 5s · attempt 1/10", Rejected},
		{"✽ 401 Unauthorized · retrying… · attempt 3/10", Rejected},
		{"  ⎿  API Error (401 no access) · Retrying in 1 seconds… (attempt 1/10)", Rejected},
		{"  ⎿  You've hit your 5-hour limit · resets 3pm (UTC)", QuotaExhausted},
		{"You’ve hit your weekly limit · resets Nov 3, 10:30am (UTC)", QuotaExhausted},
		{"✻ 429 You've reached your 5-hour usage limit. Your quota will reset when the current\n  window ends. · Retrying in 23s · attempt 9/10", QuotaExhausted},
		{"  ⎿  API Error: 429 {\"error\":{\"message\":\"You've reached your 5-hour usage limit. Your quota will reset soon\"}}", QuotaExhausted},
		{"  ⎿  API Error: 429 {\"error\":{\"type\":\"insufficient_quota\"}}", QuotaExhausted},
	} {
		d := NewDetector()
		d.PrimeScreen(work)
		if got, ok := d.ObserveScreen(work + tc.notice + "\n\n❯ \n"); !ok || got.Kind != tc.kind {
			t.Errorf("%q: %+v %v", tc.notice, got, ok)
		}
	}
}

func TestAccountOnHoldIsRejectedAndLasting(t *testing.T) {
	msg := "Your account is on hold and can't use Claude Code. View details or appeal: https://claude.ai/restricted"
	got, ok := Classify(Structured{Detail: msg})
	if !ok || got.Kind != Rejected || !got.Terminal {
		t.Fatalf("Classify(account on hold) = %+v, %v; want Rejected terminal", got, ok)
	}
	if !Lasting(msg) {
		t.Fatal("Lasting(account on hold) = false, want true")
	}
}
