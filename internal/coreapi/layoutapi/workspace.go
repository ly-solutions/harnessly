package layoutapi

import (
	"errors"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/state"
)

// GET, POST /api/workspace
func (a *api) workspaces(c *call) {
	switch c.r.Method {
	case "GET":
		c.reply(200, a.d.Store.Workspaces())
	case "POST":
		directory, _ := c.field("directory")
		name, _ := c.field("name")
		resume, _ := c.field("resumeSessionId")
		panelType, _ := c.field("panelType")
		var p state.Provider
		resumeID := ""
		if jsvalue.Truthy(resume) {
			pt := panelType
			if pt == nil {
				pt = "claude-code"
			}
			if p = providerOf(pt); p == "" {
				c.fail(400, "Unknown panel type for resume")
				return
			}
			if resumeID = stringOr(resume); !agents.IsUUID(resumeID) {
				c.fail(400, "Invalid session ID format")
				return
			}
			if u := a.availability(panelOf(p)); u != nil {
				c.unavailable(u)
				return
			}
		}
		dir := stringOr(directory)
		if dir == "" {
			dir = a.d.Home
		}
		var launch *agents.Launch
		layoutType := ""
		if p != "" {
			launch = a.launchForAgentSession(resumeID)
			layoutType = panelOf(p)
		}
		ws, err := a.d.Store.CreateWorkspace(dir, stringOr(name), layoutType)
		var e *state.Error
		if errors.As(err, &e) {
			c.fail(e.Status, e.Message)
			return
		}
		if err != nil {
			c.fail(500, err.Error())
			return
		}
		var tab *jsvalue.Object
		if l := a.d.Store.Layout(ws.String("id")); l != nil {
			for _, pane := range state.Panes(l) {
				if ts := state.Tabs(pane); len(ts) > 0 {
					tab = ts[0]
					break
				}
			}
		}
		if p != "" && tab != nil {
			p.WriteSessionID(tab, resumeID)
			if err := a.d.Store.UpdateTabAgentSessionID(tab.String("sessionName"), p, resumeID); err != nil {
				c.fail(500, err.Error())
				return
			}
			if launch != nil {
				if _, err := a.d.Store.UpdateTabMeta(tab.String("sessionName"), jsvalue.NewObject("launch", launchJSON(launch))); err != nil {
					c.fail(500, err.Error())
					return
				}
			}
		}
		if tab != nil {
			a.register(ws.String("id"), tab)
		}
		if p != "" && tab != nil {
			a.resumeLater(p, resumeID, ws.String("id"), tab, launch)
		}
		c.reply(200, ws)
	default:
		c.methodNotAllowed("GET, POST")
	}
}

// PATCH /api/workspace/active
func (a *api) workspaceActive(c *call) {
	if c.r.Method != "PATCH" {
		c.methodNotAllowed("PATCH")
		return
	}
	body, _ := c.body.(*jsvalue.Object)
	if body == nil {
		body = jsvalue.NewObject()
	}
	must(a.d.Store.UpdateActive(body))
	c.reply(200, jsvalue.NewObject("ok", true))
}
