package convo

import (
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// failedOver is a turn of Antigravity that the bridge ended on an error, and the chat after it.
func failedOver(t *testing.T, detail string) (*agyChat, wire.Turn) {
	t.Helper()
	a := newAgyChat(t)
	if err := a.rt.InputTurnEnded(a.id, true, detail); err != nil {
		t.Fatal(err)
	}
	turns := a.snap().Turns
	if len(turns) == 0 || turns[len(turns)-1].Status != wire.TurnFailed || turns[len(turns)-1].Failure == nil {
		t.Fatalf("turns: %+v", turns)
	}
	return a, turns[len(turns)-1]
}

// Antigravity's turn failures come over the bridge and in its transcript there is no line about them: the text is all
// there is, and it must name the same trouble it names for the other agents.
func TestAFailureOverTheChannelIsNamed(t *testing.T) {
	for detail, want := range map[string]wire.TurnFailureCode{
		"Authentication required":                      wire.TurnFailedApiError,
		"The input exceeds the model's context window": wire.TurnFailedContextOverflow,
		"Something went wrong":                         wire.TurnFailedUnknown,
	} {
		r, turn := failedOver(t, detail)
		if turn.Failure.Code != want || turn.Failure.Detail == nil || *turn.Failure.Detail != detail {
			t.Errorf("%q: %+v, want %s", detail, turn.Failure, want)
		}
		if limited := r.rec().Limited; limited != nil {
			t.Errorf("%q holds the chat on a limit: %+v", detail, limited)
		}
	}
}

func TestAQuotaOverTheChannelHoldsTheChatUntilItsReset(t *testing.T) {
	r, turn := failedOver(t, "You have exhausted your capacity on this model. Your quota will reset after 3h12m.")
	want := r.clock.Now().Add(3*time.Hour + 12*time.Minute).UnixMilli()
	if turn.Failure.Code != wire.TurnFailedRateLimit || turn.Failure.RetryAt == nil || *turn.Failure.RetryAt != want {
		t.Fatalf("failure: %+v, want the reset at %d", turn.Failure, want)
	}
	limited := r.rec().Limited
	if limited == nil || limited.ResetsAt == nil || *limited.ResetsAt != want {
		t.Fatalf("the chat is not held until the reset: %+v", limited)
	}
}

// Words that name the limit and no time still get the reset the plan last reported.
func TestALimitWithoutATimeTakesThePlansReset(t *testing.T) {
	r := newRig(t)
	r.deps = func(d *Deps) {
		d.LimitReset = func(_ wire.Provider, _ string, now time.Time) wire.Ms { return now.Add(time.Hour).UnixMilli() }
	}
	r.rt = r.runtime()
	r.working("hello")
	if err := r.rt.Hook(r.id, Hook{Kind: "stop-failure", Failure: wire.TurnFailedRateLimit, Detail: "You have reached your usage limit"}); err != nil {
		t.Fatal(err)
	}
	turns := r.snap().Turns
	if len(turns) != 1 || turns[0].Failure == nil || turns[0].Failure.RetryAt == nil {
		t.Fatalf("the turn does not say when to come back: %+v", turns)
	}
	if limited := r.rec().Limited; limited == nil || limited.ResetsAt == nil {
		t.Fatalf("the chat is not held until the reset: %+v", limited)
	}
}

// A plan that ran out does not explain a turn that failed on something it names itself: the person has to sign in, and
// waiting for the reset would not help.
func TestAnotherTroubleIsNotTheLimit(t *testing.T) {
	r := newRig(t)
	r.deps = func(d *Deps) {
		d.LimitReset = func(_ wire.Provider, _ string, now time.Time) wire.Ms { return now.Add(time.Hour).UnixMilli() }
	}
	r.rt = r.runtime()
	r.working("hello")
	if err := r.rt.Hook(r.id, Hook{Kind: "stop-failure", Failure: wire.TurnFailedApiError, Detail: "Login expired · Please run /login"}); err != nil {
		t.Fatal(err)
	}
	if limited := r.rec().Limited; limited != nil {
		t.Fatalf("a lost sign-in holds the chat on the limit: %+v", limited)
	}
	if turns := r.snap().Turns; len(turns) != 1 || turns[0].Failure == nil || turns[0].Failure.Code != wire.TurnFailedApiError {
		t.Fatalf("turns: %+v", turns)
	}
}
