package convo

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// What a slow folder and a slow stop do to a rewind: the runtime on its goroutines, over the transcript of the rig.

// live hands the rig's chat to a runtime on its goroutines with a short budget; second is the message to go back to.
func (r *rewindRig) live(budget time.Duration) (rt *Runtime, second string) {
	r.t.Helper()
	r.turn("one", "1")
	r.rw.snaps = []Snapshot{{Tab: r.id, Cwd: "/w", ID: "100-turn", At: ms(r.clock.Now())}}
	r.tick(5 * time.Second)
	second = r.turn("two", "2")
	r.settle(wire.StateReady)
	r.rt.Stop()
	limits := wire.DefaultLimits
	limits.CmdBudgetMs = budget.Milliseconds()
	rt = New(Deps{MachineID: "m1", Publisher: r.pub, Machine: r.machine, Launcher: r.launcher,
		Store: NewStore(filepath.Join(r.dir, "v2")), Limits: limits, Log: r.log, Terminals: r.terms, Rewinder: r.rw})
	if err := rt.Start(context.Background()); err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(rt.Stop)
	return rt, second
}

func TestThePlanStandsWithoutTheFiles(t *testing.T) {
	r := newRewindRig(t)
	r.turn("one", "1")
	r.rw.snaps = []Snapshot{{Tab: r.id, Cwd: "/w", ID: "100-turn", At: ms(r.clock.Now())}}
	r.tick(5 * time.Second)
	second := r.turn("two", "2")
	r.settle(wire.StateReady)
	r.rw.count = func(context.Context) ([]wire.RewindChange, int, error) { return nil, 0, wire.ErrRewindTooManyFiles }
	plan, err := r.rt.Plan(context.Background(), r.id, second)
	var files *wire.RewindFilesError
	if !errors.As(err, &files) || !errors.Is(err, wire.ErrRewindTooManyFiles) || plan.Turns != 1 || plan.EntryID != second || plan.Files != nil {
		t.Fatalf("plan = %+v, %v: the turns that go are known whatever the folder", plan, err)
	}
}

func TestASlowCountHoldsNobodyAndEndsWithThePage(t *testing.T) {
	r := newRewindRig(t)
	rt, second := r.live(2 * time.Second)
	counting, ended := make(chan struct{}), make(chan struct{})
	r.rw.count = func(ctx context.Context) ([]wire.RewindChange, int, error) {
		close(counting)
		<-ctx.Done()
		close(ended)
		return nil, 0, ctx.Err()
	}
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	answered := make(chan error, 1)
	go func() { _, err := rt.Plan(ctx, r.id, second); answered <- err }()
	<-counting
	if res := rt.Do(context.Background(), "d", wire.ConversationPinCmd{OpID: "pin", ID: r.id, Pinned: true}); res.R != wire.ResultAccepted {
		t.Fatalf("a command beside the count = %+v", res)
	}
	leave()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the count goes on after the page has left")
	}
	if err := <-answered; !errors.Is(err, context.Canceled) {
		t.Fatalf("plan = %v", err)
	}
}

// The machine is not done when the page has waited out its answer: the same operation asked again waits for the one
// under way and gets its answer, and the folder is returned once.
func TestARewindPastTheBudgetIsDoneOnce(t *testing.T) {
	r := newRewindRig(t)
	rt, second := r.live(300 * time.Millisecond)
	release := make(chan struct{})
	r.rw.restoring = func() { <-release }
	cmd := wire.RewindCmd{OpID: "rw-1", ID: r.id, EntryID: second, Text: "two, differently", Files: true}
	if res := rt.Do(context.Background(), "d", cmd); res.Code != wire.RefuseTimeout {
		t.Fatalf("past the budget = %+v", res)
	}
	other := cmd
	other.OpID = "rw-2"
	if res := rt.Do(context.Background(), "d", other); res.Code != wire.RefuseAgentWorking {
		t.Fatalf("another rewind beside it = %+v", res)
	}
	close(release)
	res := rt.Do(context.Background(), "d", cmd)
	for end := time.Now().Add(5 * time.Second); res.Code == wire.RefuseTimeout && time.Now().Before(end); {
		res = rt.Do(context.Background(), "d", cmd)
	}
	if res.R != wire.ResultQueued {
		t.Fatalf("the same operation again = %+v", res)
	}
	if !slices.Equal(r.rw.restored, []string{"100-turn"}) || len(r.rw.bound) != 1 {
		t.Fatalf("restored %v, bound %v: done more than once", r.rw.restored, r.rw.bound)
	}
}
