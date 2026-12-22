package agentproblem

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// The table is shared with the page's reading (error-text.test.ts reads the same file).
func TestTheSharedTable(t *testing.T) {
	raw, err := os.ReadFile("testdata/errors.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		From, Text string
		Kind       Kind
		Status     int
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if got := Read(r.Text); got.Kind != r.Kind || got.Status != r.Status {
			t.Errorf("%s: %q is %s (%d), want %s (%d)", r.From, r.Text, got.Kind, got.Status, r.Kind, r.Status)
		}
	}
}

func TestTurnCodes(t *testing.T) {
	for kind, want := range map[Kind]wire.TurnFailureCode{
		Limit: wire.TurnFailedRateLimit, RateLimit: wire.TurnFailedApiError, Context: wire.TurnFailedContextOverflow,
		Login: wire.TurnFailedApiError, Unknown: wire.TurnFailedUnknown,
	} {
		if got := kind.Turn(); got != want {
			t.Errorf("%s ends a turn as %s, want %s", kind, got, want)
		}
	}
}

func TestResetIn(t *testing.T) {
	for text, want := range map[string]time.Duration{
		"Your quota will reset after 3h12m5s.":                          3*time.Hour + 12*time.Minute + 5*time.Second,
		"Quota exceeded, resets in 2 days 1 hour":                       49 * time.Hour,
		"You've hit your session limit · resets 11:50pm (UTC)":          0,
		"Quota exceeded. Check your plan and billing details.":          0,
		"quota will reset after 99999999999999999999999999999999999 h.": 0,
	} {
		if got := ResetIn(text); got != want {
			t.Errorf("%q resets in %s, want %s", text, got, want)
		}
	}
}
