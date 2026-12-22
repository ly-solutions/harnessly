package convo

import (
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// Only an answer proves that the way to the model is open: neither an agent at work nor a failed turn does.
func TestAnsweredIsAFinishedTurnOfTheProvider(t *testing.T) {
	r := newRig(t)
	r.working("hello")
	since := r.clock.Now().Add(-time.Minute)
	if r.rt.Answered(wire.ProviderClaude, since) {
		t.Fatal("an agent at work has not answered yet")
	}
	r.say("done")
	r.turnEnd()
	r.idle()
	r.hook("stop")
	if !r.rt.Answered(wire.ProviderClaude, since) {
		t.Fatal("a finished turn is an answer")
	}
	if r.rt.Answered(wire.ProviderCodex, since) {
		t.Fatal("it says nothing of another agent")
	}
	if r.rt.Answered(wire.ProviderClaude, r.clock.Now().Add(time.Minute)) {
		t.Fatal("an answer from before does not count")
	}
}
