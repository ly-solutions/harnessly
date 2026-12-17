package convo

import (
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

func (r *rig) stopFailure(code wire.TurnFailureCode) {
	r.t.Helper()
	if err := r.rt.Hook(r.id, Hook{Kind: "stop-failure", Failure: code}); err != nil {
		r.t.Fatal(err)
	}
}

// A StopFailure while Claude compacts (a failed call of the compaction, tried again) does not end the turn: the
// compaction goes on and so does the turn.
func TestStopFailureWhileCompactingKeepsTheTurn(t *testing.T) {
	r := compactTurn(t)
	turn := r.snap().Turns[0].ID
	r.hook("pre-compact")
	r.compactingScreen()
	r.tick(time.Second)
	r.stopFailure(wire.TurnFailedUnknown)
	for range 30 {
		r.tick(time.Second)
	}
	st := r.state()
	if st.K != wire.StateWorking || !st.Compacting || st.TurnID == nil || *st.TurnID != turn {
		t.Fatalf("after a stop-failure mid-compaction: %+v", st)
	}
	if n := len(r.events(wire.EvTurnFailed)); n != 0 {
		t.Fatalf("the turn failed %d times while compacting", n)
	}
	r.compactBoundary(48000)
	r.compactSummary()
	r.hook("post-compact")
	r.say("Back to it.")
	r.turnEnd()
	r.hook("stop")
	r.idle()
	r.tick(time.Second)
	if fin := r.events(wire.EvTurnFinished); len(fin) != 1 || fin[0].e.(wire.TurnFinishedEv).Turn.Status != wire.TurnDone {
		t.Fatalf("the turn finished as %+v", fin)
	}
}

// A compaction that failed for good leaves the agent at its prompt: once the hold lets go, the turn ends on the failure
// the compaction ran into, not as done.
func TestHeldStopFailureEndsTheTurnWhenTheCompactionGivesUp(t *testing.T) {
	r := compactTurn(t)
	r.hook("pre-compact")
	r.stopFailure(wire.TurnFailedApiError)
	r.done()
	for range 11 {
		r.tick(time.Minute)
	}
	for range 30 {
		r.tick(time.Second)
	}
	if k := r.state().K; k == wire.StateWorking {
		t.Fatalf("past the hold: %s", k)
	}
	if s := r.snap().Turns[0]; s.Status != wire.TurnFailed || wire.FailureCode(s) != wire.TurnFailedApiError {
		t.Fatalf("the turn ended as %s %+v", s.Status, s.Failure)
	}
}

// Claude ends the call on a context too long (StopFailure), then compacts and tries again: the failed turn opens again.
func TestPreCompactReopensTurnJustFailed(t *testing.T) {
	r := compactTurn(t)
	turn := r.snap().Turns[0].ID
	r.stopFailure(wire.TurnFailedContextOverflow)
	if s := r.snap().Turns[0].Status; s != wire.TurnFailed {
		t.Fatalf("after the stop-failure the turn is %s", s)
	}
	r.tick(time.Second)
	r.hook("pre-compact")
	st := r.state()
	if st.K != wire.StateWorking || !st.Compacting || st.TurnID == nil || *st.TurnID != turn {
		t.Fatalf("after pre-compact: %+v", st)
	}
	if s := r.snap().Turns[0]; s.Status != wire.TurnLive || s.Failure != nil {
		t.Fatalf("the turn is %s %+v", s.Status, s.Failure)
	}
}

// A compaction long after the failure (the person typed /compact) leaves the failed turn as it was.
func TestLateCompactionLeavesFailedTurn(t *testing.T) {
	r := compactTurn(t)
	r.stopFailure(wire.TurnFailedApiError)
	r.tick(time.Minute)
	r.hook("pre-compact")
	if s := r.snap().Turns[0].Status; s != wire.TurnFailed {
		t.Fatalf("the turn is %s", s)
	}
}

func TestStopFailureCode(t *testing.T) {
	for _, c := range []struct {
		err, details string
		want         wire.TurnFailureCode
	}{
		{"", "", ""},
		{"rate_limit", "You've hit your 5-hour limit", wire.TurnFailedRateLimit},
		{"invalid_request", "Prompt is too long: 1012345 tokens > 1000000 maximum", wire.TurnFailedContextOverflow},
		{"invalid_request", "bad tool schema", wire.TurnFailedApiError},
		{"server_error", "", wire.TurnFailedApiError},
		{"unknown", "", wire.TurnFailedUnknown},
	} {
		if got := StopFailureCode(c.err, c.details); got != c.want {
			t.Errorf("StopFailureCode(%q, %q) = %q, want %q", c.err, c.details, got, c.want)
		}
	}
}

func TestCompactRetryLive(t *testing.T) {
	r := compactTurn(t)
	r.hook("pre-compact")
	r.pane.screen = "✻ Request timed out · retrying… · attempt 4/10"
	r.tick(time.Second)
	n := r.snap().Now
	if n == nil || n.Retry == nil || n.Retry.Attempt != 4 || n.Retry.Reason != "timeout" || !r.state().Compacting {
		t.Fatalf("retry missing: %+v", n)
	}
	r.compactingScreen()
	r.tick(time.Second)
	if n = r.snap().Now; n == nil || n.Retry != nil {
		t.Fatalf("stale retry: %+v", n)
	}
}
