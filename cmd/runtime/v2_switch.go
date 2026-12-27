package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/convo"
	"github.com/ly-solutions/harnessly/internal/launch"
	"github.com/ly-solutions/harnessly/internal/status"
	"github.com/ly-solutions/harnessly/internal/tmux"
	"github.com/ly-solutions/harnessly/internal/typist"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// A candidate is a detached terminal, never a layout tab or a second
// conversation. Its login shell already has the destination tab's identity.
type stagedProvider struct {
	l                                     *v2Launcher
	tm                                    *tmux.Tmux
	old                                   wire.Conversation
	provider                              wire.Provider
	launch                                *agents.Launch
	ws, tab, stage, previousPane, newPane string
	resume                                bool
}

var errSwitchUnavailable = errors.New("agent replacement unavailable")

// A staged CLI can report SessionStart before it displays a usable prompt.
// Never let that rebind the original tab. Its first submission reports its
// session again. A real turn in the old pane must still reach the actor.
func (l *v2Launcher) staging(session, provider, sid string, start bool) bool {
	value, ok := l.preparing.Load(session)
	if !ok {
		return false
	}
	r := value.(*stagedProvider)
	return provider == string(r.provider) && (start || r.provider != r.old.Provider || sid != "" && sid != r.old.AgentSessionID)
}

func (l *v2Launcher) PrepareReplacement(ctx context.Context, old wire.Conversation, p wire.Provider, m wire.Model, resume bool) (convo.Replacement, error) {
	c := l.v.c
	tm := c.cfg.Tmux
	if tm == nil || c.agents == nil || !c.agents.launching() || (p != wire.ProviderCodex && p != wire.ProviderClaude) ||
		tm.SocketOf(old.Session) != tm.Names().Socket || !newV2Stopper(l.v, tm).Owned(old.Session) {
		return nil, errSwitchUnavailable
	}
	ws, _, tab, ok := tm.ParseSessionName(old.Session)
	if !ok || l.v.rt.ConvOfSession(old.Session) != old.ID || c.agents.Availability(agents.PanelOf(string(p))) != nil {
		return nil, errSwitchUnavailable
	}
	before := c.tabLaunch(old.Session)
	if before.ReadOnly || before.Light || before.SubscriptionOnly || before.Profile != modelProfile(old.Model) {
		return nil, errSwitchUnavailable
	}
	var effort any
	if m.Effort != nil {
		effort = string(*m.Effort)
	}
	var line, why string
	var chosen *agents.Launch
	if m.Profile != "" {
		chosen, why = c.agents.ValidateProfileLaunch(string(p), m.Profile, m.ID, effort)
	} else {
		chosen, why = c.agents.ValidateLaunch(string(p), m.ID, effort)
	}
	if why != "" || chosen == nil || chosen.Profile != m.Profile {
		return nil, errSwitchUnavailable
	}
	chosen.Conversation, chosen.Apps = tab, old.Apps
	chosen.Ultracode = m.Ultracode
	if l.lean != nil && p == wire.ProviderClaude {
		chosen.Lean = l.lean(old.ID)
	}
	chosen.Permission = old.RunsIn
	if chosen.Permission == "" {
		chosen.Permission = before.Permission
	}
	if m.Permission == "" && chosen.Permission == "" {
		chosen.Permission = wire.PermissionAsk
	}
	l.v.applyLaunchModes(chosen, p, &m)
	if agents.CheckLaunch(chosen) != nil || c.budgetAdmit(string(p), chosen) != "" {
		return nil, errSwitchUnavailable
	}
	var err error
	if resume {
		line, err = c.agents.ResumeLine(string(p), old.AgentSessionID, ws, chosen)
	} else {
		line, err = c.agents.LaunchLine(string(p), ws, chosen)
	}
	if err != nil || line == "" {
		return nil, errSwitchUnavailable
	}
	r := &stagedProvider{l: l, tm: tm, old: old, provider: p, launch: chosen, ws: ws, tab: tab, resume: resume, stage: tm.NewSessionName()}
	r.previousPane = r.pane(old.Session)
	if r.previousPane == "" || !r.free(old.Session, old.Provider) {
		return nil, typist.ErrInputOccupied
	}
	if _, exists := l.preparing.LoadOrStore(old.Session, r); exists {
		return nil, errSwitchUnavailable
	}
	if err = tm.StageSession(r.stage, old.Session, old.Cwd); err != nil {
		l.preparing.CompareAndDelete(old.Session, r)
		return nil, errSwitchUnavailable
	}
	ready := false
	defer func() {
		if !ready {
			r.Abort()
		}
	}()
	r.newPane = r.pane(r.stage)
	if r.newPane == "" {
		return nil, errSwitchUnavailable
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(500 * time.Millisecond):
	}
	if err = r.start(ctx, line); err != nil {
		return nil, errSwitchUnavailable
	}
	var idle time.Time
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
		if !r.free(r.stage, p) {
			idle = time.Time{}
			continue
		}
		if idle.IsZero() {
			idle = time.Now()
			continue
		}
		if time.Since(idle) >= convo.BootSettle {
			ready = true
			return r, nil
		}
	}
}

// The launch command is written to the candidate, not the live conversation.
// Recheck its pane under that session's own lock before typing anything.
func (r *stagedProvider) start(ctx context.Context, line string) error {
	held, unlock, err := typist.Hold(ctx, r.stage)
	if err != nil {
		return err
	}
	defer unlock()
	if held.Err() != nil || r.newPane == "" || r.pane(r.stage) != r.newPane {
		return errSwitchUnavailable
	}
	return r.tm.With(held).SendLiteralThenEnter(r.stage, line)
}

func modelProfile(m *wire.Model) string {
	if m == nil {
		return ""
	}
	return m.Profile
}

func (r *stagedProvider) pane(name string) string {
	id, err := r.tm.Command(name, "display-message", "-p", "-t", name, "#{pane_id}")
	if err != nil || !strings.HasPrefix(id, "%") {
		return ""
	}
	return strings.TrimSpace(id)
}

func (r *stagedProvider) free(name string, p wire.Provider) bool {
	cmd, err := r.tm.Command(name, "display-message", "-p", "-t", name, "#{pane_current_command}")
	if err != nil || strings.TrimSpace(cmd) == "" || tmux.SafeShells[strings.TrimSpace(cmd)] {
		return false
	}
	styled, err := r.tm.Command(name, "capture-pane", "-p", "-e", "-t", name)
	if err != nil {
		return false
	}
	s := typist.Read(styled, p)
	return s.PromptReady() && s.Input == "" && !s.Panel && !s.StartupPicker()
}

func (r *stagedProvider) Abort() {
	defer r.l.preparing.CompareAndDelete(r.old.Session, r)
	// A timed-out swap has an uncertain outcome. Never kill the original
	// process by guessing which of the two pane ids a session contains.
	if r.newPane == "" || r.pane(r.stage) == r.newPane {
		r.tm.KillSession(r.stage)
	}
}

func (r *stagedProvider) Commit() error {
	c := r.l.v.c
	session := r.old.Session
	unlock, ok := typist.TryLock(session)
	if !ok {
		return typist.ErrInputOccupied
	}
	defer unlock()
	if r.pane(session) != r.previousPane || r.pane(r.stage) != r.newPane || !r.free(r.stage, r.provider) {
		return errSwitchUnavailable
	}
	if !r.free(session, r.old.Provider) {
		return typist.ErrInputOccupied
	}
	swap := func() error {
		_, err := r.tm.Command(session, "swap-pane", "-d", "-s", r.newPane, "-t", r.previousPane)
		return err
	}
	if err := swap(); err != nil && r.pane(session) != r.newPane {
		return errSwitchUnavailable
	}
	panel := agents.PanelOf(string(r.provider))
	if err := c.store.ReplaceAgent(session, agents.PanelOf(string(r.old.Provider)), modelProfile(r.old.Model), panel, launch.ReplacementLaunch(r.launch), !r.resume); err != nil {
		_ = swap()
		return errSwitchUnavailable
	}
	if keeper := c.manager(); keeper != nil {
		entry := status.Entry{CliState: status.Idle, WorkspaceID: r.ws, TabName: r.old.Title, TmuxSession: session, PanelType: status.Some(panel), AgentProviderID: status.Some(string(r.provider)), AgentSessionID: status.Null[string](), LastEvent: status.Null[status.LastEvent]()}
		if r.resume {
			entry.AgentSessionID = status.Some(r.old.AgentSessionID)
			entry.JSONLPath = r.old.TranscriptPath
		}
		keeper.RegisterTab(r.tab, entry)
	}
	if r.pane(r.stage) == r.previousPane {
		r.tm.KillSession(r.stage)
	}
	r.l.preparing.CompareAndDelete(session, r)
	return nil
}
