package transfer

import (
	"slices"
	"testing"
)

// world is the chat around the automaton, as small as the invariants need: which agent the record names, which agents
// run, what the person asked last. It carries the effects out the way the conversation's actor does.
type world struct {
	phase      Phase
	record     string // the agent on the record
	running    string // the agent that runs, "" for none
	from       string // the agent the chat leaves, while Starting
	want       string // the choice under way
	next       string // the choice made while Starting
	keptStart  bool   // the start under way is on a kept session
	held       bool   // the queue waits for the person
	refused    int
	finished   int
	conflicted int
}

func (w *world) facts() Facts {
	return Facts{Kept: w.keptStart, Again: w.next != "", Running: w.phase == Starting && w.running == w.record && w.running != ""}
}

func (w *world) apply(t *testing.T, e Event, ask string, trace []step) {
	t.Helper()
	switch e {
	// What the event itself says of the world.
	case Stopped:
		w.running = ""
	case Up:
		w.running = w.record
	case Failed, Expired, Unwanted:
		if w.phase == Starting && (e != Unwanted || w.next != "") {
			w.running = "" // its terminal is ended with the seat
		}
	}
	phase, effects := Next(w.phase, e, w.facts())
	before := w.phase
	w.phase = phase
	for _, x := range effects {
		switch x {
		case Keep:
			if before == Starting {
				w.next = ask
			} else {
				w.want = ask
			}
			w.held = false
		case Drop:
			if before == Starting {
				w.next = ""
			} else {
				w.want = ""
			}
		case StopOld, Refuse, Conflict, Wake, Hold:
			switch x {
			case Refuse:
				w.refused++
			case Conflict:
				w.conflicted++
			case Hold:
				w.held = true
			}
		case Seat:
			w.from, w.record = w.record, w.want
			w.keptStart = w.record == "kept"
		case Start, StartAfresh:
			if w.running != "" {
				t.Fatalf("%v: a second agent is started beside %s", trace, w.running)
			}
			if x == StartAfresh {
				w.keptStart = false
			}
		case Finish:
			w.finished++
			w.want, w.from = "", ""
		case Unseat:
			w.record, w.from, w.want, w.running = w.from, "", "", ""
		case AskNext:
			w.want, w.next = w.next, ""
		}
	}
}

type step struct {
	e   Event
	ask string
}

// possible is whether the event can happen in this world at all.
func (w *world) possible(s step) bool {
	switch s.e {
	case Ask:
		return s.ask != w.record
	case Quiet, Refused:
		return w.phase == Waiting || w.phase == Closing && s.e == Refused
	case Busy, Stopped:
		return w.phase == Closing
	case Up, Failed, Unwanted:
		return w.phase == Starting
	}
	return true
}

func (w *world) check(t *testing.T, trace []step) {
	t.Helper()
	if w.record == "" {
		t.Fatalf("%v: no agent on the record", trace)
	}
	if w.running != "" && w.running != w.record {
		t.Fatalf("%v: %s runs in a chat of %s", trace, w.running, w.record)
	}
	if (w.phase == Waiting || w.phase == Closing || w.phase == Starting) && w.want == "" {
		t.Fatalf("%v: %s with nothing chosen", trace, w.phase)
	}
	if w.phase == Idle && (w.want != "" || w.next != "" || w.from != "") {
		t.Fatalf("%v: a move that is over left %+v", trace, *w)
	}
	if w.phase != Starting && w.next != "" {
		t.Fatalf("%v: a second choice waits in %s", trace, w.phase)
	}
}

// Every order of six events, from a chat whose agent runs and from one whose agent does not.
func TestEveryOrderKeepsTheInvariants(t *testing.T) {
	var steps []step
	for _, e := range Events {
		if e == Ask {
			steps = append(steps, step{Ask, "kept"}, step{Ask, "fresh"}, step{Ask, "first"})
			continue
		}
		steps = append(steps, step{e: e})
	}
	seen := 0
	var walk func(w world, trace []step)
	walk = func(w world, trace []step) {
		seen++
		if len(trace) == 6 {
			return
		}
		for _, s := range steps {
			if !w.possible(s) {
				continue
			}
			next := w
			tr := append(slices.Clone(trace), s)
			next.apply(t, s.e, s.ask, tr)
			next.check(t, tr)
			walk(next, tr)
		}
	}
	for _, running := range []string{"first", ""} {
		walk(world{record: "first", running: running}, nil)
	}
	t.Logf("%d orders walked", seen)
}

// Whatever phase a move is in, the clock ends it, and a refusal is said.
func TestTheClockEndsEveryPhase(t *testing.T) {
	for _, p := range Phases {
		if p == Idle {
			continue
		}
		for _, again := range []bool{false, true} {
			next, effects := Next(p, Expired, Facts{Again: again && p == Starting})
			if again && p == Starting {
				if next != Waiting {
					t.Errorf("%s with a second choice expires to %q", p, next)
				}
			} else if next != Idle || !slices.Contains(effects, Hold) {
				t.Errorf("%s expires to %q with %v", p, next, effects)
			}
			if !slices.Contains(effects, Refuse) {
				t.Errorf("%s expires without a word: %v", p, effects)
			}
		}
	}
}

// Every row of the table is taken by some fact, and no two rows of one phase and event hide each other.
func TestEveryRowIsReachable(t *testing.T) {
	taken := make([]bool, len(Rules))
	for _, p := range Phases {
		for _, e := range Events {
			for i := range 8 {
				f := Facts{Kept: i&1 != 0, Again: i&2 != 0, Running: i&4 != 0}
				for n, r := range Rules {
					if r.From == p && r.On == e && (r.Guard == nil || r.Guard(f)) {
						taken[n] = true
						break
					}
				}
			}
		}
	}
	for i, ok := range taken {
		if !ok {
			t.Errorf("row %d (%s on %s) is never taken", i, Rules[i].From, Rules[i].On)
		}
	}
}

// The person's last word wins: from any phase a new choice is kept, and one taken back before the old agent stopped
// leaves the chat where it was.
func TestTheLastWordWins(t *testing.T) {
	for _, p := range Phases {
		next, effects := Next(p, Ask, Facts{})
		if !slices.Contains(effects, Keep) || next == Idle {
			t.Errorf("%s: a choice goes to %q with %v", p, next, effects)
		}
	}
	for _, p := range []Phase{Waiting, Closing} {
		next, effects := Next(p, AskCurrent, Facts{})
		if next != Idle || !slices.Contains(effects, Drop) || slices.Contains(effects, Refuse) {
			t.Errorf("%s: taken back goes to %q with %v", p, next, effects)
		}
	}
}

// A restart of the runtime in any phase leaves the move where it can go on.
func TestARestartGoesOn(t *testing.T) {
	for _, tc := range []struct {
		from, to Phase
		f        Facts
		effects  []Effect
	}{
		{Waiting, Waiting, Facts{}, nil},
		{Closing, Waiting, Facts{}, nil},
		{Starting, Starting, Facts{Running: true}, nil},
		{Starting, Starting, Facts{}, []Effect{Start}},
		{Starting, Waiting, Facts{Again: true, Running: true}, []Effect{Unseat, AskNext}},
	} {
		if to, effects := Next(tc.from, Restarted, tc.f); to != tc.to || !slices.Equal(effects, tc.effects) {
			t.Errorf("%s %+v: %q %v", tc.from, tc.f, to, effects)
		}
	}
}
