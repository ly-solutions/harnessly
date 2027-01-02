package outbox

import (
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/typist"
	"github.com/ly-solutions/harnessly/internal/wire"
)

func holdBox(t *testing.T, now time.Time, ids ...string) *Box {
	t.Helper()
	b := New("tab-1", wire.DefaultLimits, nil)
	for _, id := range ids {
		if _, code := b.Send(Draft{ClientID: id, Text: "say " + id, Mode: wire.ModeQueue}, wire.AgentState{K: wire.StateWorking}, now); code != "" {
			t.Fatalf("send %s: %s", id, code)
		}
	}
	return b
}

// What the agent must have first goes ahead of the whole line, a message sent «now» too, is taken by a full line, and
// what is sent «now» after it does not pass it.
func TestADraftMarkedFirstGoesAheadOfTheLine(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	b := New("tab-1", wire.Limits{MaxQueue: 2, MaxText: 1000, MaxAttachments: 1}, nil)
	working := wire.AgentState{K: wire.StateWorking}
	for i, mode := range []wire.MessageMode{wire.ModeQueue, wire.ModeQueue} {
		if _, code := b.Send(Draft{ClientID: string(rune('a' + i)), Text: "x", Mode: mode}, working, now); code != "" {
			t.Fatal(code)
		}
	}
	later := now.Add(time.Minute)
	if _, code := b.Send(Draft{ClientID: "c", Text: "x", Mode: wire.ModeQueue}, working, later); code != wire.RefuseQueueFull {
		t.Fatalf("a full line took an ordinary message: %q", code)
	}
	ch, code := b.Send(Draft{ClientID: "context", Text: "what was said", Mode: wire.ModeQueue, Kind: wire.KindPrompt, First: true}, working, later)
	if code != "" {
		t.Fatal(code)
	}
	for _, e := range ch.Events {
		if err := e.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	if q := b.Queue().Items; len(q) != 3 || q[0] != "context" || q[1] != "a" || q[2] != "b" {
		t.Fatalf("the line: %v", q)
	}
	if m, _ := b.Message("context"); m.State.Position != 1 || m.CreatedAt != ms(now) {
		t.Fatalf("the first message: %+v", m)
	}
	b.Cancel("a", later)
	b.Cancel("b", later)
	if _, code := b.Send(Draft{ClientID: "urgent", Text: "x", Mode: wire.ModeNow, KeepQueue: true}, working, later); code != "" {
		t.Fatal(code)
	}
	if q := b.Queue().Items; q[0] != "context" || q[1] != "urgent" {
		t.Fatalf("an urgent message passed the first one: %v", q)
	}
}

// A queue held on a used-up limit, or until the person says which agent takes it, stays held so while the agent
// exits, is stopped or does not start: the lift of those once let the messages go to the account they were held from.
func TestAHoldIsNotOverwrittenByWhatHappensToTheAgent(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	passing := []wire.PauseReason{wire.PausedAgentGone, wire.PausedLaunchFailed}
	for _, tc := range []struct {
		held wire.PauseReason
		keep []wire.PauseReason
		take []wire.PauseReason
	}{
		{wire.PausedNeedsTarget, append([]wire.PauseReason{wire.PausedLimited}, passing...), nil},
		{wire.PausedLimited, passing, []wire.PauseReason{wire.PausedNeedsTarget}},
		{wire.PausedAgentGone, nil, []wire.PauseReason{wire.PausedLimited, wire.PausedNeedsTarget, wire.PausedLaunchFailed}},
	} {
		for _, next := range tc.keep {
			b := holdBox(t, now, "m")
			b.Pause(tc.held, now)
			if ch := b.Pause(next, now); len(ch.Events) != 0 || b.Queue().Paused.Reason != tc.held {
				t.Errorf("%s then %s: %+v", tc.held, next, b.Queue().Paused)
			}
		}
		for _, next := range tc.take {
			b := holdBox(t, now, "m")
			b.Pause(tc.held, now)
			if b.Pause(next, now); b.Queue().Paused.Reason != next {
				t.Errorf("%s then %s: %+v", tc.held, next, b.Queue().Paused)
			}
		}
	}
	// What the failed launch was to carry is back in the line under the standing hold.
	b := holdBox(t, now, "m")
	b.Carry("m", now)
	b.Pause(wire.PausedNeedsTarget, now)
	b.Pause(wire.PausedLaunchFailed, now)
	if b.Head() != "m" {
		t.Fatalf("carried under a hold: head %q", b.Head())
	}
}

// A message that waits for the person to choose the agent has no term: it did not fail, nobody was asked for it yet.
func TestAMessageWaitsForTheChoiceOfTheAgentWithoutATerm(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	b := holdBox(t, now, "m")
	b.Pause(wire.PausedNeedsTarget, now)
	if m, _ := b.Message("m"); m.State.Reason != wire.QueuedPaused || m.State.Wait != nil {
		t.Fatalf("held: %+v", m.State)
	}
	b.Tick(now.Add(48 * time.Hour))
	if m, _ := b.Message("m"); m.State.K != wire.MsgQueued {
		t.Fatalf("two days later: %+v", m.State)
	}
	// An ordinary pause still has its term.
	b = holdBox(t, now, "m")
	b.Pause(wire.PausedAgentGone, now)
	b.Tick(now.Add(QueuedTTL + time.Minute))
	if m, _ := b.Message("m"); m.State.K != wire.MsgFailed || m.State.Code != wire.MsgFailedExpired {
		t.Fatalf("under an ordinary pause: %+v", m.State)
	}
}

// Another agent takes the line: what the one before it had taken stays taken, what it had not goes ahead of the rest as
// if it had never been typed.
func TestTheLineGoesToAnotherAgent(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	b := New("tab-1", wire.DefaultLimits, nil)
	b.Transcript = func(_ int64, _ wire.Ms, text string) (string, bool) { return "x:12#0", text == "say taken" }
	agent := Agent{State: wire.AgentState{K: wire.StateIdle}, Foreground: true, Provider: wire.ProviderClaude}
	for _, id := range []string{"taken", "typed", "waits"} {
		if _, code := b.Send(Draft{ClientID: id, Text: "say " + id, Mode: wire.ModeQueue}, agent.State, now); code != "" {
			t.Fatal(code)
		}
	}
	for _, id := range []string{"taken", "typed"} {
		// Both are left in the agent's box, its word on them not come: the first by a turn that began, then the second.
		job, _ := b.Pump(agent, 10, now)
		if job == nil || job.ClientID != id {
			t.Fatalf("typed: %+v, not %s", job, id)
		}
		b.Typed(id, typist.Result{Outcome: typist.Sent, Typed: true}, now)
		if id == "taken" {
			b.flight = ""
		}
	}
	b.recs["waits"].Stalled = true
	later := now.Add(time.Second)
	ch := b.Handover(nil, later)
	for _, e := range ch.Events {
		if err := e.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	if m, _ := b.Message("taken"); m.State.K != wire.MsgAccepted || m.State.EntryID == nil {
		t.Errorf("the message the agent had: %+v", m.State)
	}
	if q := b.Queue(); len(q.Items) != 2 || q.Items[0] != "typed" || q.Items[1] != "waits" || len(q.Stalled) != 0 {
		t.Errorf("the line: %+v", q)
	}
	if m, _ := b.Message("typed"); m.State.K != wire.MsgQueued || m.State.Reason != wire.QueuedLaunching {
		t.Errorf("the message it had not taken: %+v", m.State)
	}
	if job, _ := b.Pump(agent, 0, later); job == nil || job.ClientID != "typed" || job.Message.EnterOnly {
		t.Errorf("the next agent gets %+v", job)
	}
}

// The agent said it has the message, and its transcript does not show it: the next agent would never hear of it. One the
// transcript shows, and a command of the CLI's own, stay with the agent that is gone — unless its transcript is given up.
func TestWhatTheOldAgentNeverWroteDownGoesToTheNext(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	for _, tc := range []struct {
		name, text string
		kind       wire.MessageKind
		shown      bool
		back, all  int // how many are in the line after Handover, after TakeBack
	}{
		{"never written down", "say it", wire.KindPrompt, false, 1, 1},
		{"in the transcript", "say it", wire.KindPrompt, true, 0, 1},
		{"a command", "/compact", wire.KindPrompt, false, 0, 1},
		{"a command by its kind", "compact", wire.KindCommand, false, 0, 1},
	} {
		for _, takeBack := range []bool{false, true} {
			b := New("tab-1", wire.DefaultLimits, nil)
			b.Transcript = func(int64, wire.Ms, string) (string, bool) { return "x:12#0", tc.shown }
			agent := Agent{State: wire.AgentState{K: wire.StateIdle}, Foreground: true, Provider: wire.ProviderCodex}
			if _, code := b.Send(Draft{ClientID: "m", Text: tc.text, Kind: tc.kind, Mode: wire.ModeQueue}, agent.State, now); code != "" {
				t.Fatal(code)
			}
			if job, _ := b.Pump(agent, 10, now); job == nil {
				t.Fatal("nothing was typed")
			}
			b.Typed("m", typist.Result{Outcome: typist.Sent, Typed: true}, now)
			b.Delivered("m", nil, now)
			if m, _ := b.Message("m"); m.State.K != wire.MsgAccepted {
				t.Fatalf("%s: %+v", tc.name, m.State)
			}
			want := tc.back
			if takeBack {
				// That it finished the turn changes nothing.
				b.TurnStarted("x:1#0", now)
				b.TurnEnded("x:1#0", now)
				b.TakeBack(now)
				want = tc.all
			} else {
				b.Handover(nil, now)
			}
			if got := len(b.Queue().Items); got != want {
				t.Errorf("%s, taken back %v: %d in the line, want %d", tc.name, takeBack, got, want)
			}
			// What stayed with the agent that is gone is not the next one's to give back.
			if b.TakeBack(now); len(b.Queue().Items) != want {
				t.Errorf("%s: %d in the line after the next agent was given up, want %d", tc.name, len(b.Queue().Items), want)
			}
		}
	}
}

// What the agent must have first does not fail and let the rest pass: it stalls, and the line waits behind it.
func TestADraftMarkedFirstStallsInsteadOfFailing(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	b := holdBox(t, now, "next")
	starting := wire.AgentState{K: wire.StateStarting}
	if _, code := b.Send(Draft{ClientID: "context", Text: "what was said", Mode: wire.ModeQueue, First: true}, starting, now); code != "" {
		t.Fatal(code)
	}
	b.Pump(Agent{State: starting}, 0, now)
	later := now.Add(QueuedTTL + time.Minute)
	b.Tick(later)
	if q := b.Queue(); len(q.Items) != 2 || q.Items[0] != "context" || len(q.Stalled) != 1 {
		t.Fatalf("past its term: %+v", q)
	}
	idle := Agent{State: wire.AgentState{K: wire.StateIdle}, Foreground: true, Provider: wire.ProviderClaude}
	if job, _ := b.Pump(idle, 0, later); job != nil {
		t.Fatalf("the line went on without it: %+v", job)
	}
	if _, code := b.Retry("context", nil, later); code != "" {
		t.Fatal(code)
	}
	if job, _ := b.Pump(idle, 0, later); job == nil || job.ClientID != "context" {
		t.Fatalf("retried: %+v", job)
	}
	// Cancelled, it lets the rest go.
	b = holdBox(t, now, "next")
	b.Send(Draft{ClientID: "context", Text: "what was said", Mode: wire.ModeQueue, First: true}, starting, now)
	b.Tick(later)
	if _, code := b.Cancel("context", later); code != "" || b.Head() != "next" {
		t.Fatalf("cancelled: %s, head %s", code, b.Head())
	}
}

// Nobody drags a message ahead of what the agent must have first, nor that one down the line.
func TestTheOrderOfTheLineKeepsWhatIsFirst(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	b := holdBox(t, now, "a", "b")
	if _, code := b.Send(Draft{ClientID: "context", Text: "what was said", Mode: wire.ModeQueue, First: true}, wire.AgentState{K: wire.StateWorking}, now); code != "" {
		t.Fatal(code)
	}
	for _, m := range [][2]string{{"b", "context"}, {"context", ""}, {"context", "b"}} {
		if _, code := b.Move(m[0], m[1], now); code != wire.RefuseConflict {
			t.Errorf("%s before %q: %q", m[0], m[1], code)
		}
	}
	if _, code := b.Move("b", "a", now); code != "" {
		t.Fatalf("the rest of the line is the person's: %q", code)
	}
	if q := b.Queue().Items; len(q) != 3 || q[0] != "context" || q[1] != "b" || q[2] != "a" {
		t.Fatalf("%v", q)
	}
}
