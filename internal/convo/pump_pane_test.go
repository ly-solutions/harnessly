package convo

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/typist"
	"github.com/ly-solutions/harnessly/internal/wire"
)

type paneCountingMachine struct {
	Machine
	paneCalls atomic.Int64
}

func (m *paneCountingMachine) Pane(session string) typist.Pane {
	m.paneCalls.Add(1)
	return m.Machine.Pane(session)
}

func TestPumpSkipsPaneWhenQueueEmptyAndStopped(t *testing.T) {
	r := newRig(t)
	cm := &paneCountingMachine{Machine: r.machine}
	r.deps = func(d *Deps) { d.Machine = cm }
	r.rt = r.runtime()
	// Inactive conversation: no tmux session running, empty queue.
	r.machine.probes["s1"] = Probe{Session: false, Foreground: false}
	r.open()
	r.tick(15 * time.Second)
	if k := r.state().K; k != wire.StateGone && k != wire.StateStopped {
		t.Fatalf("expected gone or stopped, got %s", k)
	}
	cm.paneCalls.Store(0)

	// Repeated ticks/observes on an inactive chat with an empty queue must not touch Machine.Pane.
	for range 5 {
		r.tick(15 * time.Second)
	}
	if n := cm.paneCalls.Load(); n != 0 {
		t.Fatalf("expected 0 Machine.Pane calls for inactive chat with empty queue, got %d", n)
	}

	// Bring the session back with an empty queue: pumping without queued work still skips Machine.Pane.
	r.machine.probes["s1"] = Probe{Session: true, Foreground: true}
	r.settle(wire.StateReady)
	r.agentTakes()
	cm.paneCalls.Store(0)

	// Send a message: now Machine.Pane must be acquired so the prompt is looked at and typed.
	res := r.send("m1", "hello after lazy pane", wire.ModeQueue)
	if res.R != wire.ResultQueued {
		t.Fatalf("send: %+v", res)
	}
	if n := cm.paneCalls.Load(); n == 0 {
		t.Fatalf("expected Machine.Pane to be called when sending a queued message")
	}
}
