package layoutapi

import (
	"context"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/launch"
	"github.com/ly-solutions/harnessly/internal/state"
	"github.com/ly-solutions/harnessly/internal/typist"
)

// must turns an unexpected store error into the 500 the previous runtime gave an exception.
func must(err error) {
	if err != nil {
		panic(err)
	}
}

func firstDir(ws *jsvalue.Object) string {
	if dirs := ws.Array("directories"); len(dirs) > 0 {
		s, _ := dirs[0].(string)
		return s
	}
	return ""
}

// stringOr is v when it is a string, else "".
func stringOr(v any) string { s, _ := v.(string); return s }

func launchOf(o *jsvalue.Object) *agents.Launch {
	if o == nil {
		return nil
	}
	l := &agents.Launch{}
	if m, ok := func() (string, bool) { v, _ := o.Get("model"); s, ok := v.(string); return s, ok }(); ok {
		l.Model = &m
	}
	if e, ok := func() (string, bool) { v, _ := o.Get("effort"); s, ok := v.(string); return s, ok }(); ok {
		l.Effort = &e
	}
	if v, _ := o.Get("profile"); v != nil {
		l.Profile, _ = v.(string)
	}
	l.Fast, l.Permission = launch.ModesOf(o)
	return l
}

func launchJSON(l *agents.Launch) *jsvalue.Object {
	if l == nil {
		return nil
	}
	o := jsvalue.NewObject("model", nil, "effort", nil)
	if l.Model != nil {
		o.Set("model", *l.Model)
	}
	if l.Effort != nil {
		o.Set("effort", *l.Effort)
	}
	// Only a chat on a backend profile remembers one: the launch of every other is stored as it always was.
	if l.Profile != "" {
		o.Set("profile", l.Profile)
	}
	if l.Fast {
		o.Set("fast", true)
	}
	if l.Permission != "" {
		o.Set("permission", string(l.Permission))
	}
	return o
}

// launchForAgentSession is the launch of the newest tab that ran this agent session and remembers one.
func (a *api) launchForAgentSession(sessionID string) *agents.Launch {
	tabs := a.d.Store.WorkspaceTabs()
	for i := len(tabs) - 1; i >= 0; i-- {
		t := tabs[i].Tab
		var stored any
		if st := t.Object("agentState"); st != nil {
			stored, _ = st.Get("sessionId")
		}
		if stored == nil {
			stored, _ = t.Get("claudeSessionId")
		}
		if stored != sessionID {
			continue
		}
		if l := a.d.Store.TabLaunch(t); l != nil {
			return launchOf(l)
		}
	}
	return nil
}

func (a *api) availability(panelType string) *Unavailable {
	if a.d.Agents == nil {
		return nil
	}
	return a.d.Agents.Availability(panelType)
}

func (c *call) unavailable(u *Unavailable) {
	c.reply(409, jsvalue.NewObject("error", u.Code, "providerId", u.ProviderID, "providerDisplayName", u.ProviderDisplayName,
		"panelType", u.PanelType, "suggestedCommand", u.SuggestedCommand))
}

func providerOf(panelType any) state.Provider { return state.ProviderOfPanel(panelType) }

func providerID(p state.Provider) any {
	if p == "" {
		return nil
	}
	return string(p)
}

func agentSessionID(p state.Provider, tab *jsvalue.Object) any {
	if p == "" {
		return nil
	}
	return p.SessionID(tab)
}

// register tells the status keeper of a new tab with a terminal.
func (a *api) register(wsID string, tab *jsvalue.Object) {
	panelType, _ := tab.Get("panelType")
	if a.d.Status == nil || panelType == "web-browser" {
		return
	}
	p := providerOf(panelType)
	a.d.Status.RegisterTab(tab.String("id"), TabEntry{CliState: "inactive", WorkspaceID: wsID, TabName: tab.String("name"),
		TmuxSession: tab.String("sessionName"), PanelType: panelType, AgentProviderID: string(p), AgentSessionID: agentSessionID(p, tab)})
}

func (a *api) markLaunch(tabID string, reset bool) {
	if a.d.Status != nil {
		a.d.Status.MarkAgentLaunch(tabID, reset)
	}
}

// resumeLater types the resume line once the new tab's shell is up.
func (a *api) resumeLater(p state.Provider, sessionID, wsID string, tab *jsvalue.Object, launch *agents.Launch) {
	if a.d.Agents == nil {
		return
	}
	time.AfterFunc(a.d.ShellReady, func() {
		line, err := a.d.Agents.ResumeLine(string(p), sessionID, wsID, launch)
		if err == nil {
			err = typist.Write(context.Background(), a.d.Tmux, tab.String("sessionName"), func(context.Context) error { return a.d.Tmux.SendKeys(tab.String("sessionName"), line) })
		}
		if err != nil {
			agent.Log("warn", "resume sendKeys failed", agent.F{K: "error", V: err.Error()})
			return
		}
		a.markLaunch(tab.String("id"), false)
	})
}

func panelOf(p state.Provider) string {
	if p == state.Codex {
		return "codex-cli"
	}
	return "claude-code"
}
