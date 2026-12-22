package delegation

import (
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// failTurn ends the chat's turn on a failure of its provider.
func (r *rig) failTurn(id, detail string) wire.Conversation {
	rec := r.convs.finish(id, detail)
	r.convs.mu.Lock()
	defer r.convs.mu.Unlock()
	turns := r.convs.turns[id]
	turns[len(turns)-1].Status = wire.TurnFailed
	turns[len(turns)-1].Failure = &wire.TurnFailure{Code: wire.TurnFailedApiError, Detail: &detail}
	return rec
}

func TestALastingFailureIsToldAndNotReminded(t *testing.T) {
	r := newTestRig(t)
	child := r.delegated(map[string]any{"notify": true})
	// An answer of an earlier turn does not make the failed one an answer.
	r.convs.finish(child, "Ready.\n\n"+MarkDone)
	r.svc.Observe(mustRecord(t, r.convs, child))
	r.failTurn(child, "API Error: 401 authentication_error · Please run /login")
	r.svc.Observe(mustRecord(t, r.convs, child))
	r.svc.Observe(mustRecord(t, r.convs, child))
	if told := r.convs.told[child]; len(told) != 0 {
		t.Fatalf("reminded: %v", told)
	}
	woken := r.convs.sent["tab-root"]
	if len(woken) != 2 || !strings.Contains(woken[1], "asking again would fail the same way") || !strings.Contains(woken[1], "401 authentication_error") {
		t.Fatalf("the parent: %v", woken)
	}
	// One that may pass is reminded as before.
	other := r.delegated(map[string]any{"notify": true})
	r.failTurn(other, "API Error: 529 overloaded_error")
	r.svc.Observe(mustRecord(t, r.convs, other))
	if len(r.convs.told[other]) != 1 || len(r.convs.sent["tab-root"]) != 2 {
		t.Fatalf("a passing failure: %v", r.convs.told[other])
	}
}

func TestAPlanThatRanOutIsNoQuestionToThePerson(t *testing.T) {
	r := newTestRig(t)
	child := r.delegated(map[string]any{"notify": true})
	r.convs.finish(child, "")
	rec := mustRecord(t, r.convs, child)
	rec.TerminalFailure = &wire.TerminalFailure{Kind: wire.FailureQuotaExhausted, At: 7, Detail: "insufficient_quota", Terminal: true, NeedsTarget: true}
	rec.Queue.Paused = &wire.QueuePause{Reason: wire.PausedNeedsTarget}
	// Just after the failure it may yet turn out to be a limit the chat is held on.
	rec.TerminalFailure.At = r.svc.now().UnixMilli()
	r.svc.Observe(rec)
	if len(r.convs.sent["tab-root"]) != 0 {
		t.Fatal("told too soon")
	}
	rec.TerminalFailure.At = 7
	r.svc.Observe(rec)
	r.svc.Observe(rec)
	woken := r.convs.sent["tab-root"]
	if len(woken) != 1 || !strings.Contains(woken[0], "insufficient_quota") || strings.Contains(woken[0], "a question") || len(r.convs.told[child]) != 0 {
		t.Fatalf("%v", woken)
	}
}

// Once the limit reset, the failed turn of before is no reason to stand still: the chat is reminded to go on.
func TestALimitThatPassedIsReminded(t *testing.T) {
	r := newTestRig(t)
	child := r.delegated(map[string]any{"notify": true})
	r.failTurn(child, "You've hit your weekly limit · resets 2:20am (UTC)")
	r.convs.mu.Lock()
	turns := r.convs.turns[child]
	turns[len(turns)-1].Failure.Code = wire.TurnFailedRateLimit
	r.convs.mu.Unlock()
	r.svc.Observe(mustRecord(t, r.convs, child))
	if len(r.convs.told[child]) != 1 || len(r.convs.sent["tab-root"]) != 0 {
		t.Fatalf("%v %v", r.convs.told[child], r.convs.sent["tab-root"])
	}
}

func TestTheRootHearsAFailureAsAFailure(t *testing.T) {
	text := rootText(Result{Outcome: Failed, Failure: "insufficient_quota"}, wire.Conversation{})
	if !strings.Contains(text, "insufficient_quota") || strings.Contains(text, "a question, a permission") {
		t.Fatal(text)
	}
}
