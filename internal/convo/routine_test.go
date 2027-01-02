package convo

import (
	"context"
	"slices"

	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// A routine's run into a chat whose terminal the idle stop ended wakes it: the agent is resumed once and the
// run is typed as a turn of its own.
func TestRoutineRunWakesASleepingChat(t *testing.T) {
	r := newReapRig(t)
	r.agentTakes()
	if took := r.sweeps(4*time.Hour, nil); took == 0 {
		t.Fatal("never stopped")
	}
	if k := r.state().K; k != wire.StateStopped {
		t.Fatalf("asleep: %s", k)
	}
	typed := len(r.pane.calls)
	res := r.rt.DeliverRoutine(context.Background(), r.id, "run-1", "проверь выкат")
	if res.R == wire.ResultRefused {
		t.Fatalf("deliver: %+v", res)
	}
	if m := r.message("routine-run-1"); m.Mode != wire.ModeSteer || m.Kind != wire.KindPrompt {
		t.Fatalf("message: %+v", m)
	}
	for range 5 {
		r.tick(time.Second)
	}
	if !slices.Equal(r.launcher.resumed, []string{r.id}) {
		t.Fatalf("resumed %v", r.launcher.resumed)
	}
	r.sessionBack()
	r.settle(wire.StateWorking)
	if lines := r.typedLines(typed); !slices.Equal(lines, []string{"проверь выкат"}) {
		t.Fatalf("typed %v", lines)
	}
}

func TestRoutineRunSteersOnceWithoutTakingQueuedDrafts(t *testing.T) {
	r := newRig(t)
	r.user("first")
	r.busy()
	r.open()
	r.settle(wire.StateWorking)
	r.send("draft", "later", wire.ModeQueue)
	typed := len(r.pane.calls)
	const text = "<app-task app=\"routines\" label=\"x\">\nзадача\n</app-task>"
	for range 2 {
		if res := r.rt.DeliverRoutine(context.Background(), r.id, "run-2", text); res.R == wire.ResultRefused {
			t.Fatalf("deliver: %+v", res)
		}
	}
	r.tick(time.Second)
	if m := r.message("routine-run-2"); m.Mode != wire.ModeSteer || m.Text != text {
		t.Fatalf("run: %+v", m)
	}
	if got := r.typedLines(typed); !slices.Equal(got, []string{text}) {
		t.Fatalf("typed during the turn: %q", got)
	}
	if m := r.message("draft"); m.State.K != wire.MsgQueued {
		t.Fatalf("draft: %+v", m)
	}
	n := 0
	for _, m := range r.snap().Messages {
		if m.ClientID == "routine-run-2" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d messages for one run", n)
	}
}

func TestRoutineRunRefusals(t *testing.T) {
	r := newRig(t)
	r.open()
	r.settle(wire.StateReady)
	if res := r.rt.DeliverRoutine(context.Background(), r.id, "", "x"); res.R != wire.ResultRefused {
		t.Fatalf("no run id: %+v", res)
	}
	if res := r.rt.DeliverRoutine(context.Background(), r.id[:len(r.id)-1]+"z", "run-3", "x"); res.R != wire.ResultRefused || res.Code != wire.RefuseNotFound {
		t.Fatalf("no chat: %+v", res)
	}
}
