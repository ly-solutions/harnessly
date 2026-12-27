package convo

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/handoff"
	"github.com/ly-solutions/harnessly/internal/outbox"
	"github.com/ly-solutions/harnessly/internal/typist"
	"github.com/ly-solutions/harnessly/internal/wire"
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

// switchTarget is restored from PendingModel. The active identity on the
// public record is never speculative, even across a runtime restart.
type switchTarget struct {
	Provider wire.Provider `json:"provider"`
	Model    wire.Model    `json:"model"`
}

// Replacement is a new, idle process with no prompt of its own. Commit
// swaps it into the original tab. Abort only disposes the candidate.
type Replacement interface {
	Commit() error
	Abort()
}

type replacementLauncher interface {
	PrepareReplacement(context.Context, wire.Conversation, wire.Provider, wire.Model, bool) (Replacement, error)
}

func (c *conv) validateSwitch(t *switchTarget) wire.RefuseCode {
	p, m := t.Provider, t.Model
	if (p == wire.ProviderAntigravity || c.rec.Provider == wire.ProviderAntigravity) && (p != c.rec.Provider || !c.configurable() || m.Profile != "") {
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

func (c *conv) requestSwitch(m wire.ModelCmd, person string, now time.Time) wire.CmdResult {
	c.mark, c.markConvs = 0, 0
	if c.deletedAt != 0 {
		return wire.Refused(wire.RefuseNotFound)
	}
	if (person != "" && c.rec.Person != "" && person != c.rec.Person) || m.Permission != nil {
		return wire.Refused(wire.RefuseForbidden)
	}
	if c.switching || c.stoppingTerm || c.rewinding || c.rec.PendingModel != nil {
		return wire.Refused(wire.RefuseConflict)
	}
	same := m.Provider == c.rec.Provider && m.Profile == c.profile()
	var base *wire.Model
	if same {
		base = c.rec.Model
	}
	to := wire.Model{ID: m.Model, Profile: m.Profile, Effort: m.Effort, Fast: m.FastAfter(base), Ultracode: m.UltracodeAfter(base), Permission: m.PermissionAfter(c.rec.Model)}
	if c.rec.RunsIn.Known() && (!same || m.Provider == wire.ProviderCodex) {
		to.Permission = c.rec.RunsIn
	}
	if base != nil && modelID(base) == m.Model && to.Effort == nil {
		to.Effort = base.Effort
	}
	t := &switchTarget{Provider: m.Provider, Model: to}
	if code := c.validateSwitch(t); code != "" {
		return wire.Refused(code)
	}
	if same && !c.modelDiff(m).any() {
		c.dropPending()
		c.switchTo = nil
		return c.recResult(now)
	}
	if c.rec.Session == "" || c.rec.State.K == wire.StateGone || c.rec.State.K == wire.StateLaunchFailed || c.rec.State.K == wire.StateStopped {
		return wire.Refused(wire.RefuseAgentGone)
	}
	if !same || m.Provider == wire.ProviderCodex {
		if _, ok := c.d.Launcher.(replacementLauncher); !ok {
			return wire.Refused(wire.RefuseUnsupported)
		}
	}
	c.queueModel(t.command(c.rec.ID), now, false)
	c.switchTo = t
	c.rec.PendingModel.Provider, c.rec.PendingModel.Profile = t.Provider, t.Model.Profile
	c.rec.PendingModel.Permission = t.Model.Permission
	// Return the tool result to the running agent before even probing its pane.
	c.pendingAt = now.Add(BootSettle)
	res := c.recResult(now)
	c.save(now, true)
	return res
}

func (t *switchTarget) command(id string) wire.ModelCmd {
	m := t.Model
	return wire.ModelCmd{ID: id, Model: m.ID, Effort: m.Effort, Fast: &m.Fast, Ultracode: &m.Ultracode}
}

func (c *conv) switchFailure(t *switchTarget, code wire.RefuseCode, now time.Time) {
	if c.switchTo != t {
		return
	}
	c.switchTo = nil
	c.dropPending()
	c.logSwitch(wire.ModelSwitch{At: ms(now), From: c.rec.Model, To: t.Model, ToProvider: t.Provider, Refused: &code})
	// Do not drain even a subsequently queued message to the previous account.
	if pause := c.box.Paused(); pause == nil || pause.Reason == wire.PausedInterrupted || pause.Reason == wire.PausedLimited {
		// A new send lifts an interrupt and a quota reset lifts a limit.
		// Neither is a decision to fall back to the original account.
		c.change(c.box.Pause(wire.PausedNeedsTarget, now), now)
	}
	c.flush(now, true)
	c.save(now, true)
}

func (c *conv) switchIdle() bool {
	if c.deletedAt != 0 || c.typing || c.busyGate || c.interrupting || c.stoppingTerm || c.box.InFlight() != "" ||
		c.rec.Gate != nil || c.rewinding || c.rec.BgAgents > 0 || c.bgCrons > 0 || c.fd.OpenTurn() != "" {
		return false
	}
	for _, task := range c.bg {
		if task.Status == wire.BgStatusRunning {
			return false
		}
	}
	return c.rec.State.K == wire.StateReady || c.rec.State.K == wire.StateIdle
}

func (c *conv) switchWait(now time.Time) {
	if p := c.rec.PendingModel; p != nil && p.Applying {
		copy := *p
		copy.Applying = false
		c.rec.PendingModel = &copy
		c.touch()
		c.flush(now, true)
	}
	c.pendingAt = now.Add(2 * time.Second)
}

// A pending agent request is a delivery barrier. In particular a steer may
// not overtake it while the requesting tool still has to return.
func (c *conv) applySwitch(t *switchTarget, now time.Time) {
	if c.switching || now.Before(c.pendingAt) {
		return
	}
	if !c.switchIdle() {
		switch c.rec.State.K {
		case wire.StateGone, wire.StateLaunchFailed, wire.StateStopped:
			c.switchFailure(t, wire.RefuseAgentGone, now)
		}
		return
	}
	if code := c.validateSwitch(t); code != "" {
		c.switchFailure(t, code, now)
		return
	}
	p := *c.rec.PendingModel
	p.Applying = true
	c.rec.PendingModel = &p
	c.touch()
	c.flush(now, true)
	same := t.Provider == c.rec.Provider && t.Model.Profile == c.profile()
	if same && t.Provider != wire.ProviderCodex {
		if !c.canSwitchNow() {
			c.switchWait(now)
			return
		}
		m := t.command(c.rec.ID)
		diff := c.modelDiff(m)
		if !diff.any() {
			c.applied(&t.Model, now)
			c.switchSuccess(now)
			return
		}
		c.typeModel(m, diff, func(err error, at time.Time) {
			switch {
			case err == nil && c.rec.PendingModel == nil:
				c.switchSuccess(at)
			case errors.Is(err, typist.ErrNotAtPrompt), errors.Is(err, typist.ErrInputOccupied):
				if c.rec.PendingModel != nil {
					c.switchWait(at)
					return
				}
				c.switchFailure(t, modelRefusal(err), at)
			default:
				c.switchFailure(t, modelRefusal(err), at)
			}
		})
		return
	}
	launcher, ok := c.d.Launcher.(replacementLauncher)
	if !ok {
		c.switchFailure(t, wire.RefuseUnsupported, now)
		return
	}
	old := c.rec
	resume := same && old.AgentSessionID != ""
	history := slices.Clone(c.previous)
	lifetime, cancelPreparation := context.WithCancel(context.Background())
	c.cancelPreparation = cancelPreparation
	c.switching = true
	c.spawn(func() any {
		var r preparedSwitch
		ctx, cancel := context.WithTimeout(lifetime, 45*time.Second)
		defer cancel()
		// Avoid building a history artifact while a person is editing the pane.
		pane := c.d.Machine.Pane(old.Session)
		if pane == nil {
			return preparedSwitch{err: errNoRestart}
		}
		view := typist.Look(pane, old.Provider)
		if !view.PromptReady() || view.Input != "" || view.StartupPicker() {
			return preparedSwitch{err: typist.ErrInputOccupied}
		}
		if !resume {
			r.segment.SessionID = old.AgentSessionID
			if old.TranscriptPath == "" && old.LastTurn != nil {
				return preparedSwitch{err: ErrNoTranscript}
			}
			if old.TranscriptPath != "" {
				stamp, ok := stampFile(old.TranscriptPath)
				if !ok || stamp.Size == 0 && old.LastTurn != nil {
					return preparedSwitch{err: ErrNoTranscript}
				}
				r.stamp = stamp
				r.segment = previousTranscript{Provider: old.Provider, Path: old.TranscriptPath, SessionID: old.AgentSessionID, Size: stamp.Size}
				if stamp.Size > 0 {
					history = append(history, r.segment)
				}
			}
			if len(history) > 0 {
				r.artifact, r.err = switchHistory(c.d.Handoffs, old.ID, history)
				if r.err != nil {
					return r
				}
			}
		}
		if ctx.Err() == nil {
			r.candidate, r.err = launcher.PrepareReplacement(ctx, old, t.Provider, t.Model, resume)
		} else {
			r.err = ctx.Err()
		}
		// The actor may exit before taking this result from its mailbox.
		// Transfer ownership only when the callback actually starts.
		r.guard(lifetime, c.d.Handoffs, old.ID)
		return r
	}, func(result any) {
		c.switching = false
		c.cancelPreparation = nil
		defer cancelPreparation()
		at := c.d.Clock.Now()
		r, ok := result.(preparedSwitch)
		if !ok {
			c.switchFailure(t, wire.RefuseInternal, at)
			return
		}
		if r.claim != nil && !r.claim() {
			return
		}
		defer r.release(c.d.Handoffs, old.ID)
		if c.switchTo != t || c.deletedAt != 0 {
			return
		}
		if old.RunsIn != c.rec.RunsIn || old.Person != c.rec.Person {
			c.switchFailure(t, wire.RefuseConflict, at)
			return
		}
		if !c.switchIdle() || old.Session != c.rec.Session || old.TranscriptPath != c.rec.TranscriptPath || old.AgentSessionID != c.rec.AgentSessionID ||
			!slices.Equal(old.Apps, c.rec.Apps) || errors.Is(r.err, typist.ErrInputOccupied) || errors.Is(r.err, typist.ErrNotAtPrompt) {
			c.switchWait(at)
			return
		}
		if r.err != nil || r.candidate == nil {
			c.switchFailure(t, modelRefusal(r.err), at)
			return
		}
		if code := c.validateSwitch(t); code != "" {
			c.switchFailure(t, code, at)
			return
		}
		if !resume && old.TranscriptPath != "" {
			stamp, ok := stampFile(old.TranscriptPath)
			if !ok || stamp != r.stamp {
				c.switchWait(at)
				return
			}
		}
		if r.artifact != "" && (c.handoffArtifact != "" || c.box.Summary().Count >= c.d.Limits.MaxQueue) {
			c.switchFailure(t, wire.RefuseConflict, at)
			return
		}
		if err := r.candidate.Commit(); err != nil {
			if errors.Is(err, typist.ErrInputOccupied) || errors.Is(err, typist.ErrNotAtPrompt) {
				c.switchWait(at)
				return
			}
			c.switchFailure(t, modelRefusal(err), at)
			return
		}
		r.candidate = nil
		c.lookSeq++
		c.looking, c.lookAgain, c.look = false, false, nil
		c.rec.Provider = t.Provider
		c.inputOff, c.inputTurns = true, false // the candidate has its own terminal, never the previous app-server
		c.box.HookConfirms = outbox.ConfirmsByHook(t.Provider)
		c.applied(&t.Model, at)
		if !resume {
			if r.segment.Size > 0 || r.segment.SessionID != "" {
				c.previous = append(c.previous, r.segment)
			}
			c.forgetReaders(old)
			c.rec.AgentSessionID, c.rec.TranscriptPath = "", ""
			c.openFeed()
			c.fd.Load()
			c.rec.Goal = nil
			c.rewinds, c.rec.Rewinds = nil, nil
			for _, m := range c.box.Messages(at) {
				if m.State.EntryID != nil {
					c.fd.SetClientID(*m.State.EntryID, m.ClientID)
				}
			}
			if r.artifact != "" {
				if code := c.queueHistory(old, r.artifact, at); code != "" {
					c.switchFailure(t, code, at)
					return
				}
				r.artifact = ""
			}
		}
		c.switchSuccess(at)
		c.pump(at)
	})
}

func (c *conv) cancelPendingPreparation() {
	if c.cancelPreparation != nil {
		c.cancelPreparation()
	}
}

type preparedSwitch struct {
	claim     func() bool
	candidate Replacement
	artifact  string
	stamp     fileStamp
	segment   previousTranscript
	err       error
}

func (r *preparedSwitch) guard(ctx context.Context, store *handoff.ArtifactStore, id string) {
	held := *r
	r.claim = context.AfterFunc(ctx, func() { held.release(store, id) })
}

func (r *preparedSwitch) release(store *handoff.ArtifactStore, id string) {
	if r.candidate != nil {
		r.candidate.Abort()
	}
	if r.artifact != "" {
		_ = store.Release(id, r.artifact)
	}
}

func (c *conv) switchSuccess(now time.Time) {
	c.switchTo = nil
	if p := c.box.Paused(); p != nil && (p.Reason == wire.PausedNeedsTarget || p.Reason == wire.PausedLimited) {
		c.rec.Limited = nil
		c.rec.TerminalFailure = nil
		if ch, ok := c.box.Resume(now); ok {
			c.change(ch, now)
		}
	}
	c.flush(now, true)
	c.save(now, true)
}

func (c *conv) queueHistory(old wire.Conversation, path string, now time.Time) wire.RefuseCode {
	id := "history-" + newID()
	text := handoff.Bootstrap(fromOf(old), wire.HandoffHistory, false, path)
	ch, code := c.box.Send(outbox.Draft{ClientID: id, Text: text, Kind: wire.KindPrompt, Mode: wire.ModeQueue}, c.rec.State, now)
	if code != "" {
		return code
	}
	c.handoffArtifact, c.handoffArtifactClientID = path, id
	c.change(ch, now)
	// Mark this as the first prompt. The replacement is already at its
	// prompt, so place it at the head instead of handing it to a launch line.
	ch, ok := c.box.Carry(id, now)
	if !ok {
		return wire.RefuseInternal
	}
	c.box.Uncarry(&ch, now)
	c.change(ch, now)
	return ""
}
