package coreapi

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/status"
	"github.com/ly-solutions/harnessly/internal/typist"
)

// ErrResumeLine: the resume line could not be built (a stored id that is no session id, a launcher not written yet);
// trying again does not help, unlike a tmux call that failed.
var ErrResumeLine = errors.New("resume line not built")

// Resume types the resume line of the tab's session into its pane: "resumed", "running" (the agent already runs),
// "no-session" (nothing to resume) or "busy-shell" (something else holds the terminal).
func (c *Config) Resume(found FoundTab) (string, error) {
	t := found.Tab
	providerID := agents.ProviderOfPanel(t.PanelType.Value())
	agent, ok := c.Agents[providerID]
	if !ok {
		return "no-session", nil
	}
	sessionID := ""
	if agent.ReadSessionID != nil {
		sessionID = agent.ReadSessionID(t.Agent)
	}
	if sessionID == "" && c.RecoverSession != nil {
		sessionID, _ = c.RecoverSession(t.SessionName, providerID)
	}
	if sessionID == "" {
		return "no-session", nil
	}
	timings := c.Timings.withDefaults()
	// A machine that rebooted has no tmux session for the tab until someone opens it.
	if !c.Panes.HasSession(t.SessionName) {
		cwd := found.Cwd
		if cwd == "" && len(found.Directories) > 0 {
			cwd = found.Directories[0]
		}
		if err := c.Panes.CreateSession(t.SessionName, 80, 24, cwd); err != nil {
			return "", err
		}
		time.Sleep(timings.ShellReady)
	}
	// A shell still starting (its rc files run programs of their own) or the stopped agent still on its way out holds
	// the terminal for a moment: it is looked at again for a while before the resume gives up as busy-shell.
	settle := time.Now().Add(timings.ShellSettle)
	for {
		if pane := c.Panes.PanePID(t.SessionName); pane > 0 && agent.Running(pane) {
			return "running", nil
		}
		if safe, _ := c.Panes.CheckTerminalProcess(t.SessionName); safe {
			break
		}
		if !time.Now().Before(settle) {
			return "busy-shell", nil
		}
		time.Sleep(timings.ShellPoll)
	}
	var launch *agents.Launch
	if c.LaunchOf != nil {
		launch = c.LaunchOf(t.SessionName)
	}
	line, err := agent.ResumeCommand(sessionID, found.WorkspaceID, launch)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrResumeLine, err)
	}
	if err := typist.Write(context.Background(), c.Panes, t.SessionName, func(context.Context) error { return c.Panes.SendResumeLine(t.SessionName, line) }); err != nil {
		return "", err
	}
	c.Keeper.MarkAgentLaunch(t.ID, false)
	go c.backstopSessionStart(t.ID, t.SessionName, agent.Running, timings)
	return "resumed", nil
}

// backstopSessionStart: the composer holds the prompt until the SessionStart hook; a hook lost under load would leave it
// waiting, so once the resumed agent has run for a few seconds without one, the event is synthesized.
func (c *Config) backstopSessionStart(tabID, session string, running func(int) bool, t Timings) {
	seqOf := func() (int, string, bool) {
		for _, s := range c.Keeper.AgentSources() {
			if s.TabID == tabID {
				return s.EventSeq, s.CliState, true
			}
		}
		return 0, "", false
	}
	start, _, _ := seqOf()
	for waited := time.Duration(0); waited < t.BackstopWait; waited += t.BackstopPoll {
		time.Sleep(t.BackstopPoll)
		if pane := c.Panes.PanePID(session); pane > 0 && running(pane) {
			break
		}
	}
	time.Sleep(t.BackstopGrace)
	if seq, state, ok := seqOf(); ok && state == status.Inactive && seq == start {
		c.Keeper.SynthesizeEvent(session, status.EventSessionStart)
	}
}
