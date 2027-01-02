// Package transfer is the automaton of a conversation's move from one agent to another (Claude Code, Codex,
// Antigravity, an account or a backend profile of theirs) inside the same chat: where the move is and what one event
// makes of it.
//
// Next is a pure function over the Rules table, as agentstate.Next is: the same phase and event give the same phase and
// effects, nothing is read or written. The conversation's actor (internal/convo/seat.go) feeds it, writes the phase down
// with the conversation before it acts on the effects, and so goes on from the same row after a restart of the runtime.
//
// The invariants the table keeps, whatever the order of events (transfer_test.go walks every one of them):
//
//   - one agent at a time: the new one starts only after the old one has stopped;
//   - the chat always has an agent on its record: the one it leaves until the old one has stopped, the new one after
//     that, and the one it left again when the new one did not start;
//   - a move ends: every phase has an event of the clock, and no phase waits for one that may never come;
//   - what the person asked last is what happens, and an ask taken back before the old agent stopped leaves no trace.
package transfer

import "slices"

// Phase is where a move is. The zero value is a chat that is not moving.
type Phase string

const (
	// Idle: no move.
	Idle Phase = ""
	// Waiting: asked for, and the agent that runs is not at rest yet (a turn, a question, background work, text in its
	// input box).
	Waiting Phase = "waiting"
	// Closing: the old agent is being stopped and what it wrote is being sealed.
	Closing Phase = "closing"
	// Starting: the record names the new agent, and it has not come up yet.
	Starting Phase = "starting"
)

// Phases is every Phase.
var Phases = []Phase{Idle, Waiting, Closing, Starting}

// Event is one thing that happened to a move.
type Event string

const (
	// Ask: the person (or the chat's own agent on their word) chose another agent.
	Ask Event = "ask"
	// AskCurrent: the choice is the agent the record names, or the move was called off.
	AskCurrent Event = "ask-current"
	// Quiet: the old agent is at rest, or not running at all.
	Quiet Event = "quiet"
	// Busy: the look right before the stop found the old agent at work after all, or text in its box.
	Busy Event = "busy"
	// Stopped: the old agent is stopped and its part of the history sealed.
	Stopped Event = "stopped"
	// Refused: the move cannot go on: the choice does not hold any more, the old agent could not be stopped.
	Refused Event = "refused"
	// Expired: the clock of the phase ran out.
	Expired Event = "expired"
	// Up: the new agent is up.
	Up Event = "up"
	// Failed: the new agent did not start.
	Failed Event = "failed"
	// Unwanted: the new agent has its terminal, so it can be ended, and another choice was made while it was starting:
	// nothing it could say is waited for.
	Unwanted Event = "unwanted"
	// Restarted: the runtime started again with this move under way.
	Restarted Event = "restarted"
)

// Events is every Event.
var Events = []Event{Ask, AskCurrent, Quiet, Busy, Stopped, Refused, Expired, Up, Failed, Unwanted, Restarted}

// Effect is one thing the actor does after a transition, in the order given.
type Effect string

const (
	// Keep: the choice is written down as the one the move is for (or, from Starting, as the one after it).
	Keep Effect = "keep"
	// Drop: the choice is forgotten.
	Drop Effect = "drop"
	// StopOld: the old agent is stopped, its history sealed.
	StopOld Effect = "stop-old"
	// Seat: the record takes the new agent.
	Seat Effect = "seat"
	// Start: the agent on the record is started.
	Start Effect = "start"
	// StartAfresh: the session the new agent kept does not open: it is started on a new one, with the whole history.
	StartAfresh Effect = "start-afresh"
	// Finish: the move is over, the log says so.
	Finish Effect = "finish"
	// Unseat: the record takes back the agent the chat left.
	Unseat Effect = "unseat"
	// Refuse: the log says why the move did not happen.
	Refuse Effect = "refuse"
	// Hold: the queue waits until the person says which agent takes it.
	Hold Effect = "hold"
	// AskNext: the choice made while the new agent was starting is asked for now.
	AskNext Effect = "ask-next"
	// Wake: the queue goes on.
	Wake Effect = "wake"
	// Conflict: the ask is refused, it came too late.
	Conflict Effect = "conflict"
)

// Facts are what a row may ask of the move besides its phase.
type Facts struct {
	// Kept: the new agent was started on a session of its own it had kept.
	Kept bool
	// Again: a choice made while the new agent was starting waits.
	Again bool
	// Running: the new agent was found in its terminal (Restarted).
	Running bool
}

// Rule is one row: in From, On the event, where Guard holds, the move goes To and asks for Effects. The first row that
// matches wins; an event no row takes changes nothing.
type Rule struct {
	From    Phase
	On      Event
	Guard   func(Facts) bool
	To      Phase
	Effects []Effect
}

func kept(f Facts) bool    { return f.Kept }
func again(f Facts) bool   { return f.Again }
func running(f Facts) bool { return f.Running }

// Rules is the whole of a move.
var Rules = []Rule{
	{From: Idle, On: Ask, To: Waiting, Effects: []Effect{Keep}},

	{From: Waiting, On: Ask, To: Waiting, Effects: []Effect{Keep}},
	{From: Waiting, On: AskCurrent, To: Idle, Effects: []Effect{Drop, Wake}},
	{From: Waiting, On: Quiet, To: Closing, Effects: []Effect{StopOld}},
	{From: Waiting, On: Refused, To: Idle, Effects: []Effect{Drop, Refuse, Hold}},
	{From: Waiting, On: Expired, To: Idle, Effects: []Effect{Drop, Refuse, Hold}},
	{From: Waiting, On: Restarted, To: Waiting},

	// The old agent is on its way out: another choice only changes who comes next, and a choice taken back leaves the
	// chat with the old agent, stopped, which its next message resumes.
	{From: Closing, On: Ask, To: Closing, Effects: []Effect{Keep}},
	{From: Closing, On: AskCurrent, To: Idle, Effects: []Effect{Drop}},
	{From: Closing, On: Busy, To: Waiting},
	{From: Closing, On: Stopped, To: Starting, Effects: []Effect{Seat, Start}},
	{From: Closing, On: Refused, To: Idle, Effects: []Effect{Drop, Refuse, Hold}},
	{From: Closing, On: Expired, To: Idle, Effects: []Effect{Drop, Refuse, Hold}},
	// Stopping is done again from the start: a stopped agent is at rest.
	{From: Closing, On: Restarted, To: Waiting},

	{From: Starting, On: Ask, To: Starting, Effects: []Effect{Keep}},
	{From: Starting, On: AskCurrent, Guard: again, To: Starting, Effects: []Effect{Drop}},
	{From: Starting, On: AskCurrent, To: Starting, Effects: []Effect{Conflict}},
	{From: Starting, On: Up, Guard: again, To: Waiting, Effects: []Effect{Unseat, AskNext}},
	{From: Starting, On: Up, To: Idle, Effects: []Effect{Finish, Wake}},
	{From: Starting, On: Unwanted, Guard: again, To: Waiting, Effects: []Effect{Unseat, AskNext}},
	{From: Starting, On: Failed, Guard: again, To: Waiting, Effects: []Effect{Unseat, Refuse, AskNext}},
	{From: Starting, On: Failed, Guard: kept, To: Starting, Effects: []Effect{StartAfresh}},
	{From: Starting, On: Failed, To: Idle, Effects: []Effect{Unseat, Refuse, Hold}},
	{From: Starting, On: Expired, Guard: again, To: Waiting, Effects: []Effect{Unseat, Refuse, AskNext}},
	{From: Starting, On: Expired, To: Idle, Effects: []Effect{Unseat, Refuse, Hold}},
	{From: Starting, On: Restarted, Guard: again, To: Waiting, Effects: []Effect{Unseat, AskNext}},
	{From: Starting, On: Restarted, Guard: running, To: Starting},
	{From: Starting, On: Restarted, To: Starting, Effects: []Effect{Start}},
}

// Next is the phase after the event and what to do about it.
func Next(p Phase, e Event, f Facts) (Phase, []Effect) {
	for _, r := range Rules {
		if r.From == p && r.On == e && (r.Guard == nil || r.Guard(f)) {
			return r.To, slices.Clone(r.Effects)
		}
	}
	return p, nil
}
