package convo

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/agentstate"
	"github.com/ly-solutions/harnessly/internal/handoff"
	"github.com/ly-solutions/harnessly/internal/outbox"
	"github.com/ly-solutions/harnessly/internal/transfer"
	"github.com/ly-solutions/harnessly/internal/typist"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// A conversation moves from one agent to another inside the same chat: to another CLI, to another account or backend
// profile of the same one, there and back as often as the person likes. The phases and what each event makes of them
// are the table of internal/transfer; this file does what the table asks for.
//
// There is one way for every move: the agent the chat has comes to rest, is stopped, and what it wrote is sealed as a leg
// of the history (legs.go); the record takes the new agent; the new agent is launched as any new chat's is, in a tab of
// its own, with a first message that says where the conversation so far is. An agent the chat had before is started on the
// session it left here and told only what it was not there for. When the new agent does not come up, the record takes
// back the one the chat left: a stopped agent, which goes on with its next message.

const (
	// moveTry is how soon the old agent's box is looked at again when there was text in it.
	moveTry = 2 * time.Second
	// MoveInputWait is how long a move waits for the text somebody left in the old agent's input box: past it nobody is
	// writing there, and the person is told instead of waiting for good.
	MoveInputWait = 2 * time.Minute
	// moveOpenTurn is how long an agent at its prompt may still have an open turn on its transcript: the last lines of a
	// turn come a moment after its end.
	moveOpenTurn = 10 * time.Second
	// moveInterrupt is how long a move «now» waits for the interrupt to end the turn before it stops the agent all the same.
	moveInterrupt = 10 * time.Second
	// moveClosing is how long the stop of the old agent may take, moveStarting the start of the new one. The start's own
	// deadline (wire.LaunchDeadline, agentstate) comes first; this one is for a start whose word never came.
	moveClosing  = time.Minute
	moveStarting = 12 * time.Minute
	// moveLook is how often a chat on its way looks at what it waits for.
	moveLook = time.Second
	// takeoverID begins the client id of the message that hands the conversation to its new agent.
	takeoverID = "takeover-"
)

// SwitchModel is the local agent's request for its next turn. It never waits
// on the caller's own terminal. A profile is explicit, including "" (native).
// Keep the whole target in Do's op hash so two accounts cannot share a retry.
func (r *Runtime) SwitchModel(ctx context.Context, cmd wire.ModelCmd, provider wire.Provider, profile string) wire.CmdResult {
	if provider == "" || (cmd.Provider != "" && cmd.Provider != provider) || (cmd.Profile != "" && cmd.Profile != profile) {
		return wire.Refused(wire.RefuseBadRequest)
	}
	cmd.Provider, cmd.Profile = provider, profile
	return r.Do(ctx, "", cmd)
}

// switchTarget is the agent asked for.
type switchTarget struct {
	Provider wire.Provider   `json:"provider"`
	Model    wire.Model      `json:"model"`
	Carry    wire.ModelCarry `json:"carry,omitempty"`
	Now      bool            `json:"now,omitempty"`
}

func (t *switchTarget) command(id string) wire.ModelCmd {
	m := t.Model
	return wire.ModelCmd{ID: id, Model: m.ID, Effort: m.Effort, Fast: &m.Fast, Ultracode: &m.Ultracode}
}

// seat is the agent a chat left, as its record had it: what it takes back when the new one does not come up.
type seat struct {
	Provider        wire.Provider         `json:"provider"`
	Model           *wire.Model           `json:"model,omitempty"`
	RunsIn          wire.PermissionMode   `json:"runsIn,omitempty"`
	Session         string                `json:"session,omitempty"`
	AgentSessionID  string                `json:"agentSessionId,omitempty"`
	TranscriptPath  string                `json:"transcriptPath,omitempty"`
	Goal            *wire.Goal            `json:"goal,omitempty"`
	Limited         *wire.LimitHold       `json:"limited,omitempty"`
	TerminalFailure *wire.TerminalFailure `json:"terminalFailure,omitempty"`
	Rewinds         []rewindRec           `json:"rewinds,omitempty"`
	// Legs is how many legs the history had before this agent's own was sealed, From where that one began.
	Legs     int   `json:"legs"`
	From     int64 `json:"from,omitempty"`
	NeedsTab bool  `json:"needsTab,omitempty"`
}

// move is a chat's move to another agent, kept with the conversation: a runtime that starts again goes on with it.
type move struct {
	Phase transfer.Phase `json:"phase"`
	To    switchTarget   `json:"to"`
	// Next is a choice made while To was starting.
	Next *switchTarget `json:"next,omitempty"`
	// Since is when the move was asked for, PhaseAt when its phase began, Seated when the record took the new agent.
	Since   wire.Ms `json:"since"`
	PhaseAt wire.Ms `json:"phaseAt"`
	Seated  wire.Ms `json:"seated,omitempty"`
	From    *seat   `json:"from,omitempty"`
	// Cut: the old agent did not finish its turn, so the new one goes on with the work without being asked.
	Cut bool `json:"cut,omitempty"`
	// Kept: the new agent was started on the session it had kept here.
	Kept bool `json:"kept,omitempty"`
	// Message is the client id of the message that hands the conversation over, "" for none.
	Message string `json:"message,omitempty"`

	// wait is what a waiting move waits for; inputSince since when the old agent's box holds text; tryAt when it is
	// looked at again; openSince since when a turn stands open under a free prompt; pressedAt when the turn was
	// interrupted for a move «now», forced that the agent is stopped whatever it does.
	wait                         wire.TransferWait
	inputSince, tryAt, openSince time.Time
	pressedAt                    time.Time
	forced                       bool
	// running: a start of the runtime found the new agent in its terminal; launched: the start of the new agent was
	// asked of the launcher, so a failed state is that start's; run counts the starts, a late preparation of an earlier
	// one is dropped.
	running, launched bool
	run               int
	// refused is why the move did not go through, for the log; sealed the leg the old agent's stop gave.
	refused wire.RefuseCode
	sealed  *leg
}

// transferring: the chat is on its way to another agent. Nothing else starts, resumes or types to one meanwhile.
func (c *conv) transferring() bool { return c.mv != nil }

func (c *conv) seated(t *switchTarget) bool {
	return t.Provider == c.rec.Provider && t.Model.Profile == c.profile()
}

func (c *conv) history() history { return history{legs: c.legs, from: c.from} }

// spent: the agent the chat has can do no work now — its usage limit or its quota ran out. Nothing it has under way is
// waited for.
func (c *conv) spent() bool { return c.rec.Limited != nil || c.rec.TerminalFailure != nil }

// carryOf is how the new agent gets the conversation when the choice did not say: from an agent that ran out of its limit
// by the link — the new one reads the chat itself — and else as a file with the whole history.
func (c *conv) carryOf(t switchTarget) wire.ModelCarry {
	switch {
	case t.Carry != "":
		return t.Carry
	case c.spent():
		return wire.CarryLink
	}
	return wire.CarryHistory
}

// --- the choice ---

func (c *conv) validateSwitch(t *switchTarget) wire.RefuseCode {
	p, m := t.Provider, t.Model
	if p == wire.ProviderAntigravity && (m.Profile != "" || c.seated(t) && !c.configurable()) {
		return wire.RefuseUnsupported
	}
	// A stale saved model must never grant the replacement wider permissions.
	if m.Permission != "" && c.rec.RunsIn != "" && c.rec.RunsIn != m.Permission {
		return wire.RefuseConflict
	}
	if c.d.Moves != nil && c.d.Moves.Blocked(c.rec.ID) {
		return wire.RefuseConflict
	}
	if m.Validate() != nil {
		return wire.RefuseBadRequest
	}
	if m.Profile != "" {
		if !agents.IsProfileModelID(m.ID) {
			return wire.RefuseBadRequest
		}
		_, code := ResolveProfileModel(c.d.Profiles, p, m.Profile, m, false)
		return code
	}
	if !modelIDRe.MatchString(m.ID) || c.d.Models == nil {
		return wire.RefuseOptionUnknown
	}
	for _, choice := range c.d.Models(p) {
		if choice.ID == m.ID && (!m.Fast || choice.Fast) && (!m.Ultracode || choice.Ultracode) &&
			(m.Effort == nil || slices.Contains(choice.Efforts, *m.Effort)) {
			return ""
		}
	}
	return wire.RefuseOptionUnknown
}

// requestSwitch takes a choice that names the agent as well as the model. Another agent begins a move, or changes where
// the one under way goes; the agent the chat has calls a move off, and any other model of it is an ordinary change.
func (c *conv) requestSwitch(m wire.ModelCmd, person string, now time.Time) wire.CmdResult {
	c.mark, c.markConvs = 0, 0
	if c.deletedAt != 0 {
		return wire.Refused(wire.RefuseNotFound)
	}
	if (person != "" && c.rec.Person != "" && person != c.rec.Person) || m.Permission != nil {
		return wire.Refused(wire.RefuseForbidden)
	}
	same := m.Provider == c.rec.Provider && m.Profile == c.profile()
	if same {
		return c.requestSame(m, now)
	}
	to := wire.Model{ID: m.Model, Profile: m.Profile, Effort: m.Effort, Fast: m.FastAfter(nil), Ultracode: m.UltracodeAfter(nil),
		Permission: m.PermissionAfter(c.rec.Model)}
	if c.rec.RunsIn.Known() {
		to.Permission = c.rec.RunsIn
	}
	t := &switchTarget{Provider: m.Provider, Model: to, Carry: m.Carry, Now: m.Now}
	if code := c.validateSwitch(t); code != "" {
		return wire.Refused(code)
	}
	if c.d.Launcher == nil || c.d.Terminals == nil && c.rec.Session != "" {
		return wire.Refused(wire.RefuseUnsupported)
	}
	c.transferEvent(transfer.Ask, t, now)
	c.driveTransfer(now)
	res := c.recResult(now)
	c.save(now, true)
	return res
}

// requestSame is a choice of the agent the chat has already.
func (c *conv) requestSame(m wire.ModelCmd, now time.Time) wire.CmdResult {
	diff := c.modelDiff(m)
	if !diff.any() {
		if c.transferring() && !(c.mv.Phase == transfer.Starting && c.mv.Next == nil) {
			c.transferEvent(transfer.AskCurrent, nil, now)
		} else if !c.transferring() {
			c.dropPending()
			c.targetChosen(now)
		}
		return c.recResult(now)
	}
	if c.transferring() && c.mv.Phase == transfer.Starting {
		return wire.Refused(wire.RefuseConflict) // it is not up yet: its model is changed once it is
	}
	to := wire.Model{ID: m.Model, Profile: m.Profile, Effort: m.Effort, Fast: m.FastAfter(c.rec.Model),
		Ultracode: m.UltracodeAfter(c.rec.Model), Permission: m.PermissionAfter(c.rec.Model)}
	if c.rec.RunsIn.Known() && m.Provider == wire.ProviderCodex {
		to.Permission = c.rec.RunsIn
	}
	if modelID(c.rec.Model) == m.Model && to.Effort == nil && c.rec.Model != nil {
		to.Effort = c.rec.Model.Effort
	}
	t := &switchTarget{Provider: m.Provider, Model: to}
	if code := c.validateSwitch(t); code != "" {
		return wire.Refused(code)
	}
	c.queueModel(t.command(c.rec.ID), now, false)
	// The agent itself may be asking: it gets the answer of its tool before its pane is looked at.
	c.pendingAt = now.Add(BootSettle)
	if c.transferring() {
		c.transferEvent(transfer.AskCurrent, nil, now)
	}
	c.targetChosen(now)
	res := c.recResult(now)
	c.save(now, true)
	return res
}

// targetChosen: the person named the agent the chat has, so a queue held for that choice goes on to it — or waits for
// its limit, when that is what stands in the way.
func (c *conv) targetChosen(now time.Time) {
	if p := c.box.Paused(); p == nil || p.Reason != wire.PausedNeedsTarget || c.rec.TerminalFailure != nil {
		return
	}
	ch, _ := c.box.Resume(now)
	c.change(ch, now)
	if c.rec.Limited != nil {
		c.change(c.box.Pause(wire.PausedLimited, now), now)
	}
	c.pump(now)
}

// --- the automaton's hands ---

// transferEvent gives the table one event and does what it asks for. ask is the choice an Ask brings.
func (c *conv) transferEvent(e transfer.Event, ask *switchTarget, now time.Time) {
	from, facts := transfer.Idle, transfer.Facts{}
	if c.mv != nil {
		from, facts = c.mv.Phase, transfer.Facts{Kept: c.mv.Kept, Again: c.mv.Next != nil, Running: c.mv.running}
	}
	to, effects := transfer.Next(from, e, facts)
	if c.mv == nil {
		if to == transfer.Idle {
			return
		}
		c.mv = &move{Since: ms(now)}
	}
	mv := c.mv
	if to != from {
		mv.Phase, mv.PhaseAt, mv.wait, mv.tryAt = to, ms(now), "", time.Time{}
	}
	if slices.Contains(effects, transfer.Keep) && ask != nil {
		if from == transfer.Starting {
			mv.Next = ask
		} else {
			mv.To, mv.Since = *ask, ms(now)
			mv.pressedAt, mv.inputSince, mv.forced = time.Time{}, time.Time{}, false
		}
	}
	if slices.Contains(effects, transfer.Drop) && from == transfer.Starting {
		mv.Next = nil
	}
	if to != from && (mv.inputSince.IsZero() || e != transfer.Quiet && e != transfer.Busy) { // a box with text is looked at every moveTry
		c.d.Log.Info("chat moves to another agent", "conv", c.rec.ID, "event", string(e), "from", string(from), "to", string(to),
			"agent", string(mv.To.Provider), "profile", mv.To.Model.Profile)
	}
	c.showMove()
	// Written down before it is acted on: a runtime that dies meanwhile comes back to the row it was in. A record that
	// changes hands is written with the agent that takes it: between the two it would name the one agent and be in the
	// phase of the other.
	c.dirty = true
	if !slices.Contains(effects, transfer.Seat) && !slices.Contains(effects, transfer.Unseat) {
		c.save(now, true)
	}
	wake, outer := false, c.moving
	c.moving = true
	for _, ef := range effects {
		switch ef {
		case transfer.StopOld:
			c.stopOld(mv, now)
		case transfer.Seat:
			c.takeSeat(mv, now)
		case transfer.Start:
			c.startSeat(mv, false, now)
		case transfer.StartAfresh:
			c.startSeat(mv, true, now)
		case transfer.Finish:
			c.logSwitch(wire.ModelSwitch{At: mv.Seated, From: mv.From.Model, To: mv.To.Model, ToProvider: c.rec.Provider})
		case transfer.Unseat:
			c.giveSeatBack(mv, now)
		case transfer.Refuse:
			code := mv.refused
			if code == "" {
				code = wire.RefuseInternal
			}
			c.logSwitch(wire.ModelSwitch{At: ms(now), From: c.rec.Model, To: mv.To.Model, ToProvider: mv.To.Provider, Refused: &code})
			c.d.Log.Warn("chat not moved to the other agent", "conv", c.rec.ID, "agent", string(mv.To.Provider), "code", string(code))
		case transfer.Hold:
			// Not even a message queued later goes to the agent the person chose to leave, before they say so.
			// One that waits for its own limit waits for it still.
			why := wire.PausedNeedsTarget
			if c.rec.Limited != nil {
				why = wire.PausedLimited
			}
			if p := c.box.Paused(); p == nil || p.Reason != wire.PausedUser {
				c.change(c.box.Pause(why, now), now)
			}
		case transfer.AskNext:
			next := *mv.Next
			*mv = move{Phase: mv.Phase, PhaseAt: mv.PhaseAt, Since: mv.Since, To: next}
		case transfer.Wake:
			wake = true
		}
	}
	c.moving = outer
	if to == transfer.Idle {
		c.mv = nil
	}
	c.showMove()
	c.flush(now, true)
	c.save(now, true)
	if wake {
		c.pump(now)
	}
}

// showMove puts the move on the record the pages read.
func (c *conv) showMove() {
	var p *wire.PendingModel
	if mv := c.mv; mv != nil && mv.Phase != transfer.Idle {
		t, phase, wait := mv.To, wire.TransferPhase(mv.Phase), mv.wait
		switch {
		case mv.Next != nil:
			t, phase, wait = *mv.Next, wire.TransferWaiting, wire.TransferWaitAgent
		case mv.Phase == transfer.Closing && !mv.inputSince.IsZero():
			phase, wait = wire.TransferWaiting, wire.TransferWaitInput // the box is looked at again: nothing changed yet
		}
		m := t.Model
		p = &wire.PendingModel{ID: m.ID, Provider: t.Provider, Profile: m.Profile, Effort: m.Effort, Ultracode: m.Ultracode,
			Fast: m.Fast, Permission: m.Permission, Since: mv.Since, Applying: phase != wire.TransferWaiting, Phase: phase, Wait: wait,
			Carry: c.carryOf(t)}
	}
	if p == nil && c.rec.PendingModel != nil && c.rec.PendingModel.Provider == "" {
		return // a plain change of the model of the agent the chat has
	}
	if !reflect.DeepEqual(p, c.rec.PendingModel) {
		c.rec.PendingModel = p
		c.touch()
	}
}

// driveTransfer moves the chat on when what its phase waits for has come.
func (c *conv) driveTransfer(now time.Time) {
	mv := c.mv
	if mv == nil {
		return
	}
	if c.deletedAt != 0 || c.moving {
		return // deleted, or this is a turn of the queue inside the table's own effects
	}
	since := now.Sub(time.UnixMilli(mv.PhaseAt))
	switch mv.Phase {
	case transfer.Waiting:
		c.waitSeat(mv, now)
	case transfer.Closing:
		if since >= moveClosing {
			mv.refused = wire.RefuseTimeout
			c.transferEvent(transfer.Expired, nil, now)
		}
	case transfer.Starting:
		k := c.rec.State.K
		switch {
		case mv.Next != nil && c.startedTerminal(mv) != "":
			c.transferEvent(transfer.Unwanted, nil, now)
		case agentUp(k):
			c.transferEvent(transfer.Up, nil, now)
		case mv.launched && (k == wire.StateLaunchFailed || k == wire.StateStopped || k == wire.StateGone):
			mv.refused = refusalOfLaunch(c.rec.State)
			c.transferEvent(transfer.Failed, nil, now)
		case since >= moveStarting:
			mv.refused = wire.RefuseTimeout
			c.transferEvent(transfer.Expired, nil, now)
		}
	}
}

// refusalOfLaunch says in the words of a refusal why the new agent did not start.
func refusalOfLaunch(st wire.AgentState) wire.RefuseCode {
	switch wire.LaunchFailure(st.Reason) {
	case wire.LaunchFailedCliMissing:
		return wire.RefuseUnsupported
	case wire.LaunchFailedLoginRequired:
		return wire.RefuseForbidden
	case wire.LaunchFailedMachineBusy, wire.LaunchFailedNoPromptBox:
		return wire.RefuseTimeout
	}
	return wire.RefuseAgentGone
}

func (c *conv) waitSeat(mv *move, now time.Time) {
	if c.seated(&mv.To) {
		// The choice made meanwhile is the agent the chat has: there is nowhere to go, only its model may differ.
		if m := mv.To.command(c.rec.ID); c.modelDiff(m).any() && c.modelFits(m) == "" {
			c.queueModel(m, now, false)
		}
		c.transferEvent(transfer.AskCurrent, nil, now)
		return
	}
	if now.Before(mv.tryAt) {
		return
	}
	if wait := c.seatBusy(mv, now); wait != "" {
		mv.inputSince = time.Time{}
		if mv.wait != wait {
			mv.wait = wait
			c.showMove()
			c.flush(now, true)
		}
		return
	}
	if c.rec.RunsIn.Known() {
		mv.To.Model.Permission = c.rec.RunsIn // the mode may have been changed since the choice was made
	}
	if code := c.validateSwitch(&mv.To); code != "" {
		mv.refused = code
		c.transferEvent(transfer.Refused, nil, now)
		return
	}
	c.transferEvent(transfer.Quiet, nil, now)
}

// seatBusy is what keeps the agent the chat has from being stopped now, "" for nothing.
func (c *conv) seatBusy(mv *move, now time.Time) wire.TransferWait {
	if c.typing || c.busyGate || c.switching || c.stoppingTerm || c.rewinding {
		return wire.TransferWaitMessage // keys or the terminal are in somebody's hands, for seconds
	}
	k := c.rec.State.K
	switch k {
	case wire.StateStopped, wire.StateGone, wire.StateLaunchFailed:
		return ""
	case wire.StateStarting:
		return wire.TransferWaitAgent
	}
	wait := c.atWorkOn(mv, now)
	if wait == "" || !mv.To.Now {
		return wait
	}
	// Now: the turn is interrupted, and an agent that does not let go of it is stopped all the same.
	if mv.pressedAt.IsZero() {
		mv.pressedAt = now
		if hotAtStop(k) {
			keep := false
			c.interrupt(wire.InterruptCmd{ConversationID: c.rec.ID, PauseQueue: &keep}, now)
		}
	}
	if hotAtStop(k) && now.Sub(mv.pressedAt) < moveInterrupt {
		return wait
	}
	mv.forced = true
	return ""
}

// atWorkOn is what an agent that is up still has to do before it can be stopped without a loss.
func (c *conv) atWorkOn(mv *move, now time.Time) wire.TransferWait {
	k := c.rec.State.K
	if k == wire.StateWorking {
		return wire.TransferWaitTurn
	}
	if c.spent() || c.startupMenus && c.fd.OpenTurn() == "" && k != wire.StateUnknown {
		// It ran out, or stands at a dialog of its own start (a sign-in): whatever it asks or has left, there is no work.
		return ""
	}
	switch {
	case k == wire.StateWaitingQuestion, c.rec.Gate != nil && c.rec.Gate.Kind == wire.GateQuestion:
		return wire.TransferWaitQuestion
	case k == wire.StateWaitingPermission, c.rec.Gate != nil:
		return wire.TransferWaitPermission
	case k == wire.StateUnknown:
		return wire.TransferWaitAgent
	case c.box.InFlight() != "":
		return wire.TransferWaitMessage
	}
	if c.fd.OpenTurn() == "" {
		mv.openSince = time.Time{}
	} else {
		if mv.openSince.IsZero() {
			mv.openSince = now
		}
		if now.Sub(mv.openSince) < moveOpenTurn {
			return wire.TransferWaitTurn
		}
	}
	if c.rec.BgAgents > 0 {
		return wire.TransferWaitBackground
	}
	for _, t := range c.bg {
		if t.Status == wire.BgStatusRunning {
			return wire.TransferWaitBackground
		}
	}
	return ""
}

// stopped is what the stop of the old agent came to.
type stopped struct {
	busy wire.TransferWait
	code wire.RefuseCode
	leg  *leg
}

// stopOld stops the agent the chat has and seals its leg, off the actor.
func (c *conv) stopOld(mv *move, now time.Time) {
	old, past, to := c.rec, c.history(), mv.To
	// A box is looked at only where somebody may be writing in it: not in an agent that ran out or never came up, and not
	// when the person said «now».
	k := old.State.K
	look := !to.Now && !c.spent() && !c.antigravityStructured() && !c.startupMenus && k != wire.StateStopped && k != wire.StateLaunchFailed
	machine, terms, store, checker := c.d.Machine, c.d.Terminals, c.d.Store, c.d.Launcher
	c.switching = true
	c.spawn(func() any {
		if ch, ok := checker.(SeatChecker); ok {
			if code := ch.CheckSeat(old, to.Provider, to.Model); code != "" {
				return stopped{code: code}
			}
		}
		var pr Probe
		if old.Session != "" {
			pr = machine.Probe(old.Session)
		}
		if pr.Session {
			if terms == nil {
				return stopped{code: wire.RefuseUnsupported}
			}
			if !terms.Owned(old.Session) {
				finder, ok := terms.(SessionFinder)
				switch {
				case k == wire.StateStopped || k == wire.StateGone:
					pr.Session = false // ended already, and the list of the panes is a moment behind
				case ok && !finder.HasSession(old.Session):
					return stopped{busy: wire.TransferWaitAgent} // ended just now: its state comes with the next look
				default:
					return stopped{code: wire.RefuseUnsupported}
				}
			}
		}
		if pr.Session {
			if look && pr.Foreground {
				if pane := machine.Pane(old.Session); pane != nil {
					view := typist.Look(pane, old.Provider)
					switch {
					case view.Busy:
						return stopped{busy: wire.TransferWaitTurn}
					case !view.PromptReady(), view.Input != "", view.StartupPicker():
						return stopped{busy: wire.TransferWaitInput}
					}
				}
			}
			unlock := typist.Lock(old.Session)
			_, err := terms.Stop(old.Session)
			unlock()
			if err != nil {
				return stopped{code: wire.RefuseInternal}
			}
		}
		out := stopped{}
		if l, ok := past.seal(store, old); ok {
			out.leg = &l
		}
		return out
	}, func(r any) {
		c.switching = false
		now := c.d.Clock.Now()
		res, ok := r.(stopped)
		if !ok {
			res.code = wire.RefuseInternal
		}
		ours := c.mv == mv && mv.Phase == transfer.Closing && c.deletedAt == 0
		done := res.code == "" && res.busy == ""
		if done {
			c.oldStopped(ours, now)
		}
		switch {
		case !ours:
			// Called off meanwhile. A stopped agent goes on with the next message, as any stopped one does.
			c.flush(now, true)
			c.pump(now)
		case res.busy != "":
			if mv.inputSince.IsZero() {
				mv.inputSince = now
			}
			c.transferEvent(transfer.Busy, nil, now)
			mv.wait, mv.tryAt = res.busy, now.Add(moveTry)
			c.showMove()
			if now.Sub(mv.inputSince) >= MoveInputWait {
				mv.refused = wire.RefuseAgentWorking
				c.transferEvent(transfer.Expired, nil, now)
			}
		case !done:
			mv.refused = res.code
			c.transferEvent(transfer.Refused, nil, now)
		default:
			mv.sealed = res.leg
			c.transferEvent(transfer.Stopped, nil, now)
		}
	})
}

// oldStopped takes what the stopped agent left: its last lines, the messages it had not read, its state.
func (c *conv) oldStopped(leaves bool, now time.Time) {
	c.read(now)
	if leaves {
		c.change(c.box.Handover(c.fd.FindUser, now), now)
	}
	c.lookSeq++
	c.looking, c.lookAgain, c.look = false, false, nil
	if hotAtStop(c.rec.State.K) {
		c.input(agentstate.Input{K: agentstate.Interrupted}, now)
	}
	c.input(agentstate.Input{K: agentstate.Shell, Resumable: c.rec.AgentSessionID != "" || c.rec.TranscriptPath != ""}, now)
}

// takeSeat puts the new agent on the record.
func (c *conv) takeSeat(mv *move, now time.Time) {
	old := c.rec
	mv.To.Carry = c.carryOf(mv.To)
	mv.From = &seat{Provider: old.Provider, Model: old.Model, RunsIn: old.RunsIn, Session: old.Session, AgentSessionID: old.AgentSessionID,
		TranscriptPath: old.TranscriptPath, Goal: old.Goal, Limited: old.Limited, TerminalFailure: old.TerminalFailure, Rewinds: c.rewinds,
		Legs: len(c.legs), From: c.from, NeedsTab: c.needsTab}
	mv.Seated, mv.launched, mv.Kept = ms(now), false, false
	last := old.LastTurn
	mv.Cut = mv.forced || c.spent() || last != nil && (last.Status == wire.TurnFailed || last.Status == wire.TurnLive)
	if l := mv.sealed; l != nil {
		if last != nil {
			l.LastTurn = last.ID
		}
		c.legs = append(slices.Clone(c.legs), *l)
		mv.sealed = nil
	}
	c.forgetReaders(old)
	model := mv.To.Model
	if old.Model == nil || old.Model.ID != model.ID || old.Model.Profile != model.Profile {
		c.resetHintSource()
	}
	c.rec.Provider, c.rec.Model, c.rec.AgentSessionID, c.rec.TranscriptPath, c.from = mv.To.Provider, &model, "", "", 0
	c.freshSeat()
	c.rec.Goal, c.rec.Limited, c.rec.TerminalFailure = nil, nil, nil
	c.rewinds, c.rec.Rewinds = nil, nil
	if !c.titles.Person {
		c.titles.Native, c.titles.Ignored = "", false // the next agent names its session anew
	}
	c.reopenFeed(now)
	if p := c.box.Paused(); p != nil && p.Reason != wire.PausedUser {
		// What held the line was of the agent the chat left: its limit, its end, a stop of its turn.
		if ch, ok := c.box.Resume(now); ok {
			c.change(ch, now)
		}
	}
	if id := c.box.LostFirst(); id != "" {
		ch, _ := c.box.Retry(id, nil, now)
		c.change(ch, now)
	}
	c.touch()
}

// freshSeat forgets what the actor knew of the process the chat's agent ran in.
func (c *conv) freshSeat() {
	c.box.HookConfirms = outbox.ConfirmsByHook(c.rec.Provider)
	c.inputOff, c.inputTurns = false, false
	c.rec.TerminalStop, c.rec.HistoryGone, c.rec.BgAgents = nil, false, 0
	c.lastSeat()
	c.bgApply(nil, c.d.Clock.Now())
}

func (c *conv) lastSeat() {
	c.quietTurn, c.failedTurn, c.heldFailure = "", "", nil
	c.terminalFailureTurn, c.terminalFailures, c.limitLine = "", nil, ""
	c.promptAsked, c.dialogPlain, c.dialogSince, c.quietSince = time.Time{}, "", time.Time{}, time.Time{}
	c.interrupting, c.turnAfterStop = false, false
	c.restartCut, c.restartSent, c.lostAtWork, c.restartBg, c.bgAtStop = false, false, false, false, 0
	c.startUp, c.startGate, c.coldAtRestart, c.stoppedAtRestart, c.resumableAtRestart = false, false, false, false, false
	c.relaunchedLost, c.emptyLost, c.relaunchWanted, c.launchUltracode = false, false, false, false
	c.bgWake, c.bgCrons, c.bgDeadSeen, c.bgAliveSince = 0, 0, false, 0
	c.nowVal, c.liveNow = nil, nil
	c.throttle.Reset()
}

// reopenFeed reads the history anew over the legs and the transcript the record names; the messages keep their entries.
func (c *conv) reopenFeed(now time.Time) {
	c.openFeed()
	c.fd.Load()
	for _, m := range c.box.Messages(now) {
		if m.State.EntryID != nil {
			c.fd.SetClientID(*m.State.EntryID, m.ClientID)
		}
	}
}

// prepared is what the start of the new agent needs from the disk.
type prepared struct {
	// kept is the session the agent had here, nil for a new one; from is where its next leg begins.
	kept *leg
	from int64
	// told: something was said here that the agent does not know. file holds it, "" when it could not be written;
	// partial: a part of it is gone from the disk.
	told    bool
	file    string
	partial bool
}

func prepareSeat(past history, id string, provider wire.Provider, profile string, afresh bool, files *handoff.ArtifactStore, log Logger) prepared {
	var p prepared
	since := past.legs
	if !afresh {
		if l, after, ok := past.kept(provider, profile); ok {
			p.kept, p.from, since = &l, max(wholeSize(l.Path), l.From+l.Size), after
		}
	}
	p.told = slices.ContainsFunc(since, func(l leg) bool { return l.Size > 0 })
	if !p.told {
		return p
	}
	there, all := parts(since)
	p.partial = !all
	if files == nil || len(there) == 0 {
		return p
	}
	artifact, err := files.SnapshotParts(id, there, id)
	if err == nil {
		p.file, _, err = files.Claim(id, artifact.ID, id)
	}
	if err != nil {
		log.Warn("the chat's history was not written for its new agent", "conv", id, "err", err)
	}
	return p
}

// startedTerminal is the terminal the new agent was given, "" before the launch has made it.
func (c *conv) startedTerminal(mv *move) string {
	if mv.From == nil || c.rec.Session == mv.From.Session {
		return ""
	}
	return c.rec.Session
}

// startSeat starts the agent on the record: on the session it kept here, or on a new one.
func (c *conv) startSeat(mv *move, afresh bool, now time.Time) {
	c.liftLaunchPause(now)
	if s := c.startedTerminal(mv); s != "" {
		c.endSession(s) // the start before this one got a terminal: whatever hangs in it goes first
	}
	c.input(agentstate.Input{K: agentstate.LaunchRequested}, now)
	mv.launched, mv.Kept = false, false
	mv.run++
	run, past, id, profile, provider := mv.run, history{legs: c.legs}, c.rec.ID, c.profile(), c.rec.Provider
	files, log := c.d.Handoffs, c.d.Log
	c.spawn(func() any { return prepareSeat(past, id, provider, profile, afresh, files, log) }, func(r any) {
		now := c.d.Clock.Now()
		p, _ := r.(prepared)
		if c.mv != mv || mv.Phase != transfer.Starting || mv.run != run || c.deletedAt != 0 {
			if p.file != "" {
				_ = files.Release(id, p.file)
			}
			return
		}
		c.launchSeat(mv, p, now)
	})
}

// liftLaunchPause lets the queue go again after a start that failed: the next one is under way.
func (c *conv) liftLaunchPause(now time.Time) {
	if p := c.box.Paused(); p != nil && (p.Reason == wire.PausedLaunchFailed || p.Reason == wire.PausedAgentGone || p.Reason == wire.PausedResumeBlocked) {
		ch, _ := c.box.Resume(now)
		c.change(ch, now)
	}
}

func (c *conv) launchSeat(mv *move, p prepared, now time.Time) {
	req := LaunchRequest{ID: c.rec.ID, Cwd: c.rec.Cwd, Provider: c.rec.Provider, Model: c.rec.Model, KeptModel: true, Apps: c.rec.Apps}
	c.forgetReaders(c.rec)
	c.rec.AgentSessionID, c.rec.TranscriptPath, c.from = "", "", 0
	if p.kept != nil {
		c.rec.AgentSessionID, c.rec.TranscriptPath, c.from = p.kept.SessionID, p.kept.Path, p.from
		req.ResumeSessionID, req.TranscriptPath = p.kept.SessionID, p.kept.Path
	}
	c.reopenFeed(now)
	mv.Kept, mv.launched = p.kept != nil, true
	c.dropTakeover(mv, now)
	if p.told {
		c.queueTakeover(mv, p, now)
	}
	if p.kept == nil {
		// The first message goes with the launch, as a new chat's does: a terminal that is starting drops what is typed.
		if head := c.box.Head(); head != "" && c.box.Paused() == nil {
			ch, carried := c.box.Carry(head, now)
			c.change(ch, now)
			if m, ok := c.box.Message(head); ok && carried {
				req.First = m.Text
			}
		}
	}
	c.touch()
	c.save(now, true)
	if err := c.d.Launcher.Launch(req); err != nil {
		c.d.Log.Warn("launch failed", "conv", c.rec.ID, "err", err)
		c.input(agentstate.Input{K: agentstate.LaunchFailed, Failure: wire.LaunchFailedNoProcess}, now)
	}
	c.flush(now, true)
	c.save(now, true)
}

// queueTakeover puts the message that hands the conversation over ahead of everything that waits.
func (c *conv) queueTakeover(mv *move, p prepared, now time.Time) {
	last := c.legs[len(c.legs)-1]
	from := handoff.From{ID: c.rec.ID, Title: c.rec.Title, Provider: last.Provider, Model: modelID(last.Model),
		Cut: mv.Cut && c.box.Head() == ""} // what waits in the line says what to do next
	t := handoff.Takeover{From: from, Mode: wire.HandoffHistory, File: p.file, Returns: p.kept != nil, Partial: p.partial}
	if p.kept != nil {
		t.Since = p.kept.LastTurn
	}
	if mv.To.Carry == wire.CarryLink || p.file == "" {
		t.Mode = wire.HandoffLink
	}
	id := takeoverID + newID()
	ch, code := c.box.Send(outbox.Draft{ClientID: id, Text: t.Text(), Kind: wire.KindPrompt, Mode: wire.ModeQueue, First: true}, c.rec.State, now)
	if code != "" {
		c.d.Log.Warn("the message for the chat's new agent was not queued", "conv", c.rec.ID, "code", string(code))
		return
	}
	mv.Message = id
	c.handoffArtifact, c.handoffArtifactClientID = p.file, id
	c.change(ch, now)
}

// dropTakeover takes back what was to be told to an agent the chat had before: the message, when that agent never took it,
// and the file it named. The first message of a chat that was opened with another one's context stays, with its file: it is
// the start of this chat, whoever reads it.
func (c *conv) dropTakeover(mv *move, now time.Time) {
	told := c.handoffArtifactClientID
	if mv.Message != "" {
		told, mv.Message = mv.Message, ""
	}
	if !strings.HasPrefix(told, takeoverID) {
		return
	}
	if ch, code := c.box.Cancel(told, now); code == "" {
		c.change(ch, now)
	}
	if c.handoffArtifact != "" && c.d.Handoffs != nil {
		if err := c.d.Handoffs.Release(c.rec.ID, c.handoffArtifact); err != nil {
			c.d.Log.Warn("handoff artifact not released", "conv", c.rec.ID, "err", err)
		}
	}
	c.handoffArtifact, c.handoffArtifactClientID = "", ""
}

// holdSpent holds the line of an agent that ran out, as it was before the chat left it: nothing goes to one that cannot
// work, whatever the person does next.
func (c *conv) holdSpent(now time.Time) {
	why := wire.PausedNeedsTarget
	switch {
	case !c.spent():
		return
	case c.rec.Limited != nil:
		why = wire.PausedLimited
	}
	if p := c.box.Paused(); p == nil || p.Reason != wire.PausedUser {
		c.change(c.box.Pause(why, now), now)
	}
}

// giveSeatBack takes the new agent, which did not come up, off the record and puts back the one the chat left, stopped.
func (c *conv) giveSeatBack(mv *move, now time.Time) {
	s, failed := mv.From, c.rec
	if s == nil {
		return
	}
	// Its transcript goes with it: whatever it was given goes back to the line, though it may have read it.
	c.change(c.box.TakeBack(now), now)
	c.dropTakeover(mv, now)
	if started := c.startedTerminal(mv); started != "" {
		// The new agent got a tab: it goes, and the old one, whose tab the launch took out of the layout, makes its own.
		c.endSession(started)
		c.needsTab = true
	} else {
		c.needsTab = s.NeedsTab
	}
	c.forgetReaders(failed)
	c.legs, c.from = slices.Clone(c.legs[:min(s.Legs, len(c.legs))]), s.From
	c.rec.Provider, c.rec.Model, c.rec.RunsIn = s.Provider, s.Model, s.RunsIn
	c.rec.AgentSessionID, c.rec.TranscriptPath = s.AgentSessionID, s.TranscriptPath
	c.freshSeat()
	c.rec.Goal, c.rec.Limited, c.rec.TerminalFailure = s.Goal, s.Limited, s.TerminalFailure
	c.holdSpent(now)
	c.rewinds = s.Rewinds
	c.rec.Rewinds = c.marks()
	c.reopenFeed(now)
	if failed.TranscriptPath != "" {
		c.feedAnew() // what the new agent wrote before it was given up is no part of the chat
	}
	c.lastTurn()
	c.lookSeq++
	c.looking, c.lookAgain, c.look, c.looked, c.probe = false, false, nil, false, Probe{}
	if s.AgentSessionID != "" || s.TranscriptPath != "" {
		c.input(agentstate.Input{K: agentstate.Restart}, now)
		c.input(agentstate.Input{K: agentstate.Shell, Resumable: true}, now)
	} else if c.rec.State.K != wire.StateLaunchFailed {
		// There was no session to go back to: the next message launches the agent anew.
		c.input(agentstate.Input{K: agentstate.Restart}, now)
		c.input(agentstate.Input{K: agentstate.LaunchRequested}, now)
		c.input(agentstate.Input{K: agentstate.LaunchFailed, Failure: wire.LaunchFailedNoProcess}, now)
	}
	c.touch()
}

// --- the runtime's start and the chat's end ---

// restoreMove takes back the move a conversation was in when it was written. A runtime before the table wrote only the
// choice, with the agent's name in it.
func (c *conv) restoreMove(m *move) {
	if m != nil && m.Phase != transfer.Idle {
		c.mv = m
		return
	}
	p := c.rec.PendingModel
	if p == nil || p.Provider == "" {
		return
	}
	t := switchTarget{Provider: p.Provider, Carry: p.Carry, Model: wire.Model{ID: p.ID, Profile: p.Profile, Effort: p.Effort,
		Fast: p.Fast, Ultracode: p.Ultracode, Permission: p.Permission}}
	if c.seated(&t) {
		plain := *p
		plain.Provider, plain.Profile, plain.Phase, plain.Wait, plain.Carry, plain.Applying = "", "", "", "", "", false
		c.rec.PendingModel = &plain
		return
	}
	c.mv = &move{Phase: transfer.Waiting, To: t, Since: p.Since, PhaseAt: p.Since}
}

// transferRestarted goes on with the move the runtime went down in.
func (c *conv) transferRestarted(now time.Time) {
	mv := c.mv
	if mv == nil || c.deletedAt != 0 {
		return
	}
	mv.running = false
	if mv.Phase == transfer.Starting && mv.From != nil && c.rec.Session != "" && c.rec.Session != mv.From.Session {
		mv.running = c.d.Machine.Probe(c.rec.Session).Session
	}
	mv.launched = mv.running
	c.transferEvent(transfer.Restarted, nil, now)
}

// abandonMove ends the move of a chat that is being deleted: restored later, it has the agent it had.
func (c *conv) abandonMove(now time.Time) {
	mv := c.mv
	if mv == nil {
		return
	}
	if mv.Phase == transfer.Starting {
		c.giveSeatBack(mv, now)
	}
	c.mv = nil
	c.showMove()
}
