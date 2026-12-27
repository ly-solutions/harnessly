package convo

import (
	"context"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/typist"
	"github.com/ly-solutions/harnessly/internal/wire"
)

func TestCodexPhaseSurvivesSnapshotAndClearsWithTheIndicator(t *testing.T) {
	r := newRig(t)
	r.user("work")
	r.busy()
	r.open()
	r.settle(wire.StateWorking)
	for _, tt := range []struct{ line, want string }{
		{"• Preparing admin overlay (42m 39s • esc to interrupt) · Running hooks", "hooks"},
		{"• Running tests (42m 41s • esc to interrupt)", "checking"},
		{"• Working (42m 42s • esc to interrupt)", ""},
	} {
		if err := r.rt.call(context.Background(), r.id, func(c *conv, now time.Time) {
			c.rec.Provider = wire.ProviderCodex
			c.look = &typist.Screen{Readable: true, Busy: true, Plain: tt.line}
			c.updateNow(now)
		}); err != nil {
			t.Fatal(err)
		}
		if v := r.snap().Now; v == nil || v.Phase != tt.want || v.Word != nil {
			t.Fatalf("expected phase %q and no copied screen text; got %+v", tt.want, v)
		}
	}
}

func TestTurnExplainsLostTerminal(t *testing.T) {
	for _, tc := range []struct {
		name  string
		probe Probe
		want  wire.TurnExitCause
	}{
		{"session lost", Probe{}, wire.ExitTerminalLost},
		{"fresh memory pressure", Probe{OOMDuringLoss: true}, wire.ExitMemoryPressure},
		{"process exited normally to shell", Probe{Session: true, Shell: true}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.user("work")
			r.busy()
			r.open()
			r.settle(wire.StateWorking)
			r.machine.probes["s1"] = tc.probe
			r.tick(time.Second)
			turns := r.snap().Turns
			if len(turns) != 1 || turns[0].Failure == nil {
				t.Fatalf("expected one failed turn, got %+v", turns)
			}
			f := turns[0].Failure
			if f.Code != wire.TurnFailedAgentExited || f.ExitCause != tc.want || f.Detail != nil {
				t.Fatalf("wrong failure: %+v", f)
			}
			if n := len(r.events(wire.EvTurnFailed)); n != 1 {
				t.Fatalf("%d failures sent", n)
			}
		})
	}
}
