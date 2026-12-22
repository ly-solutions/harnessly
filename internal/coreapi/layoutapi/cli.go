package layoutapi

import (
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/delivery"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/paneauto"
	"github.com/ly-solutions/harnessly/internal/paneintents"
	"github.com/ly-solutions/harnessly/internal/panel"
	"github.com/ly-solutions/harnessly/internal/state"
	"github.com/ly-solutions/harnessly/internal/typist"
	"github.com/ly-solutions/harnessly/internal/vault"
)

var (
	validPanelTypes = []string{"terminal", "claude-code", "codex-cli", "antigravity-cli", "agent-sessions", "web-browser", "diff"}
	agentSessionRe  = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
)

type tabLocation struct {
	paneID string
	tab    *jsvalue.Object
}

// findTab is a tab of a workspace that exists; the workspace's layout is created when it has none.
func (a *api) findTab(wsID, tabID string) *tabLocation {
	if found := a.findTabByID(wsID, tabID); found != nil {
		return found
	}
	// A chat the CLI started (tab create --prompt) is named by the chat's id, which is not its tab's.
	if a.d.ChatTab != nil {
		if tab := a.d.ChatTab(tabID); tab != "" && tab != tabID {
			return a.findTabByID(wsID, tab)
		}
	}
	return nil
}

func (a *api) findTabByID(wsID, tabID string) *tabLocation {
	ws := a.d.Store.Workspace(wsID)
	if ws == nil {
		return nil
	}
	l, err := a.d.Store.GetLayout(wsID, "")
	must(err)
	for _, pane := range state.Panes(l) {
		for _, t := range state.Tabs(pane) {
			if t.String("id") == tabID {
				return &tabLocation{paneID: pane.String("id"), tab: t}
			}
		}
	}
	return nil
}

func (c *call) cliToken() bool {
	if !c.a.d.CLIToken(c.r) {
		c.fail(403, "Forbidden")
		return false
	}
	return true
}

// workspaceParam is ?workspaceId= as one string; answers 400 when there is none.
func (c *call) workspaceParam() (string, bool) {
	ws, ok := c.qString("workspaceId")
	if !ok || ws == "" {
		c.fail(400, "workspaceId is required")
		return "", false
	}
	return ws, true
}

// GET /api/cli/workspaces
func (a *api) cliWorkspaces(c *call) {
	if c.r.Method != "GET" {
		c.methodNotAllowed("GET")
		return
	}
	if !c.cliToken() {
		return
	}
	list := []any{}
	for _, w := range a.d.Store.Workspaces().Array("workspaces") {
		ws, _ := w.(*jsvalue.Object)
		id, _ := ws.Get("id")
		name, _ := ws.Get("name")
		dirs, _ := ws.Get("directories")
		o := jsvalue.NewObject("id", id, "name", name)
		if dirs != nil || ws.Has("directories") {
			o.Set("directories", dirs)
		}
		list = append(list, o)
	}
	c.reply(200, jsvalue.NewObject("workspaces", list))
}

func tabJSON(wsID string, tab *jsvalue.Object, paneID string) *jsvalue.Object {
	panelType, _ := tab.Get("panelType")
	p := providerOf(panelType)
	o := jsvalue.NewObject("tabId", tab.String("id"), "workspaceId", wsID)
	if paneID != "" {
		o.Set("paneId", paneID)
	}
	name, _ := tab.Get("name")
	o.Set("name", name)
	session, _ := tab.Get("sessionName")
	o.Set("sessionName", session)
	if panelType != nil || tab.Has("panelType") {
		o.Set("panelType", panelType)
	}
	o.Set("agentProviderId", providerID(p))
	o.Set("agentSessionId", agentSessionID(p, tab))
	return o
}

// GET, POST /api/cli/tabs
func (a *api) cliTabs(c *call) {
	if !c.cliToken() {
		return
	}
	switch c.r.Method {
	case "GET":
		var ids []string
		if ws, ok := c.qString("workspaceId"); ok && ws != "" {
			ids = []string{ws}
		} else {
			for _, w := range a.d.Store.Workspaces().Array("workspaces") {
				ids = append(ids, w.(*jsvalue.Object).String("id"))
			}
		}
		tabs := []any{}
		for _, id := range ids {
			if a.d.Store.Workspace(id) == nil {
				continue
			}
			l, err := a.d.Store.GetLayout(id, "")
			must(err)
			for _, pane := range state.Panes(l) {
				for _, t := range state.Tabs(pane) {
					o := tabJSON(id, t, "")
					tabs = append(tabs, o)
				}
			}
		}
		c.reply(200, jsvalue.NewObject("tabs", tabs))
	case "POST":
		a.cliTabCreate(c)
	default:
		c.methodNotAllowed("GET, POST")
	}
}

// cliDelegate hands an agent tab's first message to a chat nested under the chat of the asking terminal, as delegate_task
// does: the person sees it under that chat, and it can be read, waited for and woken on. It answers and returns
// true when it did (or was refused); false leaves the tab to be made the old way, with the reason on c.noParent when the
// caller asked from a terminal that is no chat's.
func (a *api) cliDelegate(c *call, provider, panelType, workspaceID string, prompt, model, effort, name any) bool {
	text, _ := prompt.(string)
	if provider == "" || strings.TrimSpace(text) == "" {
		return false
	}
	session, _ := c.field("session")
	notify, _ := c.field("notify")
	test, _ := c.field("test")
	profile, _ := c.field("profile")
	// A caller that sends no session is an older CLI or a script: its tab is made as it always was, without a word.
	if s, _ := session.(string); strings.TrimSpace(s) == "" {
		return false
	}
	if a.d.Delegate == nil {
		c.noParent = "this runtime has no nested chats"
		return false
	}
	res, err := a.d.Delegate(c.r.Context(), DelegateRequest{Session: stringOr(session), Provider: provider, Model: stringOr(model),
		Profile: stringOr(profile), Effort: stringOr(effort), Prompt: text, Title: stringOr(name), Notify: notify == true, Test: test == true})
	var none *ErrNoParent
	var refused *DelegateRefused
	switch {
	case errors.As(err, &none):
		c.noParent = none.Reason
		return false
	case errors.As(err, &refused):
		c.fail(409, refused.Msg)
		return true
	case err != nil:
		c.fail(500, err.Error())
		return true
	}
	out := jsvalue.NewObject("tabId", res.ChatID, "chatId", res.ChatID, "workspaceId", workspaceID, "paneId", nil, "sessionName", nil, "name", nil)
	if n := stringOr(name); n != "" {
		out.Set("name", n)
	}
	out.Set("panelType", panelType)
	out.Set("agentProviderId", provider)
	out.Set("agentSessionId", nil)
	out.Set("launched", true)
	out.Set("delegated", true)
	out.Set("parentChatId", res.ParentID)
	out.Set("model", res.Model)
	out.Set("notify", notify == true)
	if len(res.Notes) > 0 {
		out.Set("modelNotes", res.Notes)
	}
	c.reply(201, out)
	return true
}

func (a *api) cliTabCreate(c *call) {
	if c.body == nil {
		panic("body is null")
	}
	wsID, _ := c.field("workspaceId")
	name, _ := c.field("name")
	panelType, hasType := c.field("panelType")
	prompt, _ := c.field("prompt")
	model, hasModel := c.field("model")
	effort, hasEffort := c.field("effort")
	profileRaw, hasProfile := c.field("profile")
	profile, profileOK := profileRaw.(string)
	if hasProfile && (!profileOK || profile == "") {
		c.fail(400, "Invalid agent profile")
		return
	}
	if !jsvalue.Truthy(wsID) {
		c.fail(400, "workspaceId is required")
		return
	}
	id := stringOr(wsID)
	ws := a.d.Store.Workspace(id)
	if ws == nil {
		c.fail(404, "Workspace not found")
		return
	}
	l, err := a.d.Store.GetLayout(id, "")
	must(err)
	paneID := ""
	if ps := state.Panes(l); len(ps) > 0 {
		paneID = ps[0].String("id")
	}
	if paneID == "" {
		c.fail(500, "No pane available in workspace")
		return
	}
	resolved := "terminal"
	if hasType {
		s, _ := panelType.(string)
		valid := false
		for _, v := range validPanelTypes {
			valid = valid || s == v
		}
		if !valid {
			c.reply(400, jsvalue.NewObject("error", "Invalid panelType", "validPanelTypes", validPanelTypes))
			return
		}
		resolved = s
	}
	if u := a.availability(resolved); u != nil {
		c.unavailable(u)
		return
	}
	provider := agents.ProviderOfPanel(resolved)
	_, promptIsString := prompt.(string)
	if a.cliDelegate(c, provider, resolved, id, prompt, model, effort, name) {
		return
	}
	if (promptIsString || hasModel || hasEffort || hasProfile) && provider == "" {
		c.fail(400, "prompt, model and effort need a claude-code or codex-cli tab")
		return
	}
	// An agent tab always starts its agent, with or without a first message, as the page's «New conversation» does.
	if provider != "" {
		if a.d.Agents == nil {
			c.fail(503, "Agent start is not available")
			return
		}
		var launch *agents.Launch
		var refusal string
		if hasProfile {
			launch, refusal = a.d.Agents.ValidateProfileLaunch(provider, profile, model, effort)
		} else {
			launch, refusal = a.d.Agents.ValidateLaunch(provider, model, effort)
		}
		if refusal != "" {
			c.fail(400, refusal)
			return
		}
		var promptArg any
		if promptIsString && prompt != "" {
			promptArg = prompt
		}
		var tabName any
		if name != nil {
			tabName = name
		}
		started := a.d.Agents.Start(StartRequest{Provider: provider, WorkspaceID: id, Prompt: promptArg, Launch: launch, TabName: tabName})
		if started.ConversationID == "" {
			c.raw(started.Status, started.Body)
			return
		}
		launched := a.findTab(id, started.ConversationID)
		out := jsvalue.NewObject("tabId", started.ConversationID, "workspaceId", id, "paneId", nil, "sessionName", nil, "name", nil)
		if launched != nil {
			out.Set("paneId", launched.paneID)
			out.Set("sessionName", launched.tab.String("sessionName"))
			if n, _ := launched.tab.Get("name"); n != nil {
				out.Set("name", n)
			} else if name != nil {
				out.Set("name", name)
			}
		} else if name != nil {
			out.Set("name", name)
		}
		out.Set("panelType", resolved)
		out.Set("agentProviderId", provider)
		out.Set("agentSessionId", nil)
		out.Set("launched", true)
		if c.noParent != "" {
			out.Set("delegateNote", c.noParent)
		}
		c.reply(201, out)
		return
	}
	tab, err := a.d.Store.AddTab(id, paneID, state.TabOptions{Name: stringOr(name), Cwd: firstDir(ws), PanelType: resolved})
	var e *state.Error
	if errors.As(err, &e) && e.Status == 404 {
		c.fail(500, "Failed to create tab")
		return
	}
	if err != nil {
		agent.Log("error", "create tab failed", agent.F{K: "error", V: err.Error()})
		c.fail(500, err.Error())
		return
	}
	// The previous runtime left a CLI tab to the next poll; it is registered at once here.
	a.register(id, tab)
	pt, _ := tab.Get("panelType")
	c.reply(201, jsvalue.NewObject("tabId", tab.String("id"), "workspaceId", id, "paneId", paneID, "sessionName", tab.String("sessionName"),
		"name", tab.String("name"), "panelType", pt, "agentProviderId", nil, "agentSessionId", nil))
}

// GET, DELETE /api/cli/tabs/<tabId>
func (a *api) cliTab(c *call) {
	if !c.cliToken() {
		return
	}
	tabID := c.param("tabId")
	ws, ok := c.workspaceParam()
	if !ok {
		return
	}
	switch c.r.Method {
	case "GET":
		found := a.findTab(ws, tabID)
		if found == nil {
			c.fail(404, "Tab not found")
			return
		}
		c.reply(200, tabJSON(ws, found.tab, found.paneID))
	case "DELETE":
		found := a.findTab(ws, tabID)
		if found == nil {
			c.fail(404, "Tab not found")
			return
		}
		err := a.d.Store.RemoveTab(ws, found.paneID, tabID)
		var e *state.Error
		if err != nil && !errors.As(err, &e) {
			panic(err)
		}
		// The previous runtime relied on the reconciler; the status keeper hears it at once here.
		if err == nil && a.d.Status != nil {
			a.d.Status.RemoveTab(tabID)
		}
		c.reply(200, jsvalue.NewObject("ok", err == nil))
	default:
		c.methodNotAllowed("GET, DELETE")
	}
}

// cliTabPrelude is what result, send and status check first; nil when it already answered.
func (c *call) cliTabPrelude(method string) *tabLocation {
	if c.r.Method != method {
		c.methodNotAllowed(method)
		return nil
	}
	if !c.cliToken() {
		return nil
	}
	ws, ok := c.workspaceParam()
	if !ok {
		return nil
	}
	if method == "POST" {
		if c.body == nil {
			panic("body is null")
		}
		content, _ := c.field("content")
		keys, _ := c.field("keys")
		if !jsvalue.Truthy(content) && !jsvalue.Truthy(keys) {
			c.fail(400, "content is required")
			return nil
		}
	}
	found := c.a.findTab(ws, c.param("tabId"))
	if found == nil {
		c.fail(404, "Tab not found")
	}
	return found
}

// GET /api/cli/tabs/<tabId>/result: the visible screen of the tab.
func (a *api) cliTabResult(c *call) {
	found := c.cliTabPrelude("GET")
	if found == nil {
		return
	}
	session := found.tab.String("sessionName")
	if !a.d.Tmux.HasSession(session) {
		c.fail(409, "Tab session is not running")
		return
	}
	var content any
	if s, ok := a.d.Tmux.Capture(session); ok {
		content = s
	}
	c.reply(200, jsvalue.NewObject("content", content))
}

// keyName is one tmux key name in the send route's keys: Enter, Escape, Up, F5, C-c, M-x, S-Tab. It starts with a letter or
// a digit, so it can never read as an option of tmux's send-keys.
var keyName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)

const maxSendKeys = 64

// sendKeysField reads the keys of a send request: an array of tmux key names, nil when there is none.
func sendKeysField(v any) (keys []string, ok bool) {
	arr, isArr := v.([]any)
	if !isArr || len(arr) == 0 || len(arr) > maxSendKeys {
		return nil, false
	}
	for _, k := range arr {
		name, isStr := k.(string)
		if !isStr || !keyName.MatchString(name) {
			return nil, false
		}
		keys = append(keys, name)
	}
	return keys, true
}

// POST /api/cli/tabs/<tabId>/send: text pasted into the tab; a bare agent command into its idle shell starts the
// agent the platform's way. {"keys": ["C-c"]} presses keys instead, or after the text: control characters in the text
// are not typed (the text is a bracketed paste), so Ctrl-C, Escape or an arrow are keys.
func (a *api) cliTabSend(c *call) {
	found := c.cliTabPrelude("POST")
	if found == nil {
		return
	}
	ws, _ := c.qString("workspaceId")
	v, hasContent := c.field("content")
	keysField, hasKeys := c.field("keys")
	var keys []string
	if hasKeys && keysField != nil {
		var ok bool
		if keys, ok = sendKeysField(keysField); !ok {
			c.fail(400, `keys must be an array of 1 to 64 tmux key names, such as ["C-c"] or ["Escape", "Enter"]`)
			return
		}
	}
	content, isStr := v.(string)
	if !isStr && !(keys != nil && !hasContent) {
		panic("content is not a string")
	}
	session := found.tab.String("sessionName")
	if !a.d.Tmux.HasSession(session) {
		c.fail(409, "Tab session is not running")
		return
	}
	if !isStr {
		must(typist.Write(context.Background(), a.d.Tmux, session, func(context.Context) error { return a.d.Tmux.SendKeySequence(session, keys...) }))
		c.reply(200, jsvalue.NewObject("status", "sent"))
		return
	}
	panelType, _ := found.tab.Get("panelType")
	args, bare := agents.BareAgentArgs(content, stringOr(panelType))
	provider := agents.ProviderOfPanel(stringOr(panelType))
	if bare && provider != "" && a.d.Agents != nil {
		if safe, _ := a.d.Tmux.CheckTerminalProcess(session); safe {
			line, err := a.d.Agents.LaunchLine(provider, ws, launchOf(a.d.Store.TabLaunch(found.tab)))
			must(err)
			must(typist.Write(context.Background(), a.d.Tmux, session, func(context.Context) error {
				return a.d.Tmux.SendBracketedPaste(session, agents.AppendArgs(line, args))
			}))
			a.markLaunch(found.tab.String("id"), true)
			agent.Log("info", "tab send of a bare agent command started it the platform way", agent.F{K: "tabId", V: found.tab.String("id")})
			c.reply(200, jsvalue.NewObject("status", "sent", "launched", "platform"))
			return
		}
	}
	must(typist.Write(context.Background(), a.d.Tmux, session, func(context.Context) error {
		if err := a.d.Tmux.SendBracketedPaste(session, content); err != nil || keys == nil {
			return err
		}
		return a.d.Tmux.SendKeySequence(session, keys...)
	}))
	c.reply(200, jsvalue.NewObject("status", "sent"))
}

// GET /api/cli/tabs/<tabId>/status
func (a *api) cliTabStatus(c *call) {
	found := c.cliTabPrelude("GET")
	if found == nil {
		return
	}
	ws, _ := c.qString("workspaceId")
	tabID := c.param("tabId")
	panelType, _ := found.tab.Get("panelType")
	p := providerOf(panelType)
	sid := agentSessionID(p, found.tab)
	session := found.tab.String("sessionName")
	if !a.d.Tmux.HasSession(session) {
		c.reply(200, jsvalue.NewObject("tabId", tabID, "workspaceId", ws, "alive", false, "agentProviderId", providerID(p),
			"agentSessionId", sid, "claudeSessionId", sid))
		return
	}
	var command any
	if cmd := a.d.Tmux.PaneCurrentCommand(session); cmd != "" {
		command = cmd
	}
	cliState, _ := found.tab.Get("cliState")
	hooksMissing := a.d.Status != nil && a.d.Status.HooksMissing(tabID)
	c.reply(200, jsvalue.NewObject("tabId", tabID, "workspaceId", ws, "alive", true, "command", command, "cliState", cliState,
		"agentProviderId", providerID(p), "agentSessionId", sid, "claudeSessionId", sid, "hooksMissing", hooksMissing))
}

// agentGuard is what the CLI's pane and vault routes check first: the token, POST with JSON, a session name, and the
// agent tab owning that session. It answers and returns "" when the request goes no further.
func (c *call) agentGuard(parse func() bool, notOwned string) string {
	if !c.cliToken() {
		return ""
	}
	c.header.Set("Cache-Control", "no-store")
	if c.r.Method != "POST" {
		c.header.Set("Allow", "POST")
		c.end(405)
		return ""
	}
	if !c.contentTypeJSON() {
		c.fail(415, locale.Pick("application/json is required", "Нужен application/json"))
		return ""
	}
	session, ok := c.str("session")
	if !ok || !agentSessionRe.MatchString(session) {
		c.fail(400, locale.Pick("The session of the agent's tab (tmux) is required", "Нужна сессия вкладки агента (tmux)"))
		return ""
	}
	if !parse() {
		return ""
	}
	tabID := ""
	if c.a.d.Status != nil {
		tabID = c.a.d.Status.AgentTab(session)
	}
	if tabID == "" {
		c.fail(404, notOwned)
	}
	return tabID
}

func tooOften() string {
	return locale.Pick("Too often: at most 12 pane commands per minute", "Слишком часто: не больше 12 команд панели в минуту")
}

// fileThere: a path that cannot be looked at (no rights) counts as there; the pane says what is wrong with it.
func fileThere(path string) bool {
	_, err := os.Stat(path)
	return !errors.Is(err, os.ErrNotExist)
}

func noSuchFile(path, name string) string {
	if name == "" {
		return locale.Pick("there is no file "+path, "нет файла "+path)
	}
	return locale.Pick("there is no file "+path+", and no document \""+name+"\" was published from this machine. A document opens by the address `harnessly docs publish` printed",
		"нет файла "+path+", и документ «"+name+"» с этой машины не публиковали. Документ открывается по адресу, который напечатал `harnessly docs publish`")
}

// POST /api/cli/panel: the agent's command to the right pane of its own tab (the tab owning its tmux session).
func (a *api) cliPanel(c *call) {
	var command panel.Command
	tabID := c.agentGuard(func() bool {
		v, _ := c.field("command")
		targets := a.d.Targets
		targets.NativeBrowser = true
		// name is the word the agent opened, when it is no address: a file, or the slug of a document published from this
		// machine. What is neither is refused, or the pane would keep a tab of a file that is not there and the agent would
		// believe it was shown. The file is looked for here, where it is opened from: the command may run behind the apps'
		// wall or on another host, and see other files. mustExist asks the same of a file named as one (open files PATH).
		name, _ := c.str("name")
		mustExist, _ := c.field("mustExist")
		published := func() any {
			if name == "" || a.d.PublishedDoc == nil {
				return nil
			}
			if address := a.d.PublishedDoc(name); address != "" {
				return jsvalue.NewObject("kind", "open", "tab", "artifacts", "target", address)
			}
			return nil
		}
		if o, ok := v.(*jsvalue.Object); ok && o.String("kind") == "open" && o.String("tab") == "artifacts" {
			if doc := published(); doc != nil {
				v = doc
			}
		}
		var refusal string
		if command, refusal = targets.Parse(v); refusal == "" && command.Kind == "open" && command.Tab == "files" && command.Target != "" &&
			(name != "" || mustExist == true) && !fileThere(command.Target) {
			missing := command.Target
			if doc := published(); doc != nil {
				command, refusal = targets.Parse(doc)
			} else {
				c.fail(404, noSuchFile(missing, name))
				return false
			}
		}
		if refusal != "" {
			c.fail(400, refusal)
			return false
		}
		return true
	}, locale.Pick("This session does not belong to an agent tab: the pane is controlled by an agent from its own tab", "Эта сессия не принадлежит вкладке агента: панелью управляет агент из своей вкладки"))
	if tabID == "" {
		return
	}
	k := command.Kind
	opened := func(o *jsvalue.Object) {
		if want, _ := c.field("hint"); want == true && a.d.DocHint != nil && command.Tab == "files" {
			if hint := a.d.DocHint(command.Target); hint != "" {
				o.Set("hint", hint)
			}
		}
		c.reply(200, o)
	}
	switch k {
	case "open", "show":
		if !a.d.Panel.RateAllowed(tabID) {
			c.fail(429, tooOften())
			return
		}
		// Each address opens once: the same `open` within paneauto.RepeatWindow is answered, not asked again.
		if id := paneauto.Repeated(a.d.Intents, tabID, command, time.Now()); id != "" {
			what := locale.Pick("Tab \""+command.Tab+"\"", "Вкладка «"+command.Tab+"»")
			if command.Target != "" {
				what += " (" + command.Target + ")"
			}
			opened(jsvalue.NewObject("ok", true, "id", id, "applied", false, "repeat", true, "message",
				what+locale.Pick(": already asked for a moment ago, not opened again", ": уже открывалась только что, повторно не открываю")))
			return
		}
		intent := a.d.Intents.Add(tabID, command.JSON())
		a.d.Sync.Broadcast(jsvalue.NewObject("type", "pane-intents", "tabId", tabID))
		applied := a.d.Sync.ClientCount() > 0 && a.d.Intents.WaitForApplied(tabID, intent.String("id"), a.d.PanelWait)
		what := locale.Pick("The pane will show", "Панель покажется")
		if k == "open" {
			what = locale.Pick("Tab \""+command.Tab+"\"", "Вкладка «"+command.Tab+"»")
			if command.Target != "" {
				what += " (" + command.Target + ")"
			}
		}
		msg := what + locale.Pick(": recorded for the conversation, it will open when the person comes to the conversation", ": записано за разговором, откроется, когда человек придёт в разговор")
		if applied {
			msg = what + locale.Pick(": opened for the person", ": открыто у человека")
		} else if command.Tab == panel.NativeBrowserTab {
			msg = command.Target + locale.Pick(": recorded for the conversation in Harnessly for Mac", ": записано за разговором в Harnessly для Mac")
		}
		opened(jsvalue.NewObject("ok", true, "id", intent.String("id"), "applied", applied, "message", msg))
	case "status":
		intents := a.d.Intents.List(tabID)
		live := a.d.Panel.Dispatch(tabID, command, a.d.PanelWait)
		if live.Kind == "rate-limited" {
			c.fail(429, tooOften())
			return
		}
		out := jsvalue.NewObject("ok", true, "message", locale.Pick("The page with this conversation is not open now", "Страница с этим разговором сейчас не открыта"))
		if live.Kind == "answered" {
			out.Set("message", live.Result.Message)
			if live.Result.State != nil {
				out.Set("state", live.Result.State)
			}
		}
		lines := paneintents.Describe(intents)
		if len(lines) == 0 {
			lines = []string{locale.Pick("No pane commands in the last day", "Команд панели за сутки не было")}
		}
		out.Set("intents", lines)
		c.reply(200, out)
	default:
		outcome := a.d.Panel.Dispatch(tabID, command, a.d.PanelWait)
		switch outcome.Kind {
		case "no-ui", "timeout":
			c.reply(200, jsvalue.NewObject("ok", true, "message", locale.Pick("The page with this conversation is not open now: nothing to hide", "Страница с этим разговором сейчас не открыта: скрывать нечего")))
		case "busy":
			c.fail(409, locale.Pick("The previous pane command is still running", "Предыдущая команда панели ещё выполняется"))
		case "rate-limited":
			c.fail(429, tooOften())
		default:
			r := outcome.Result
			out := jsvalue.NewObject("ok", r.OK)
			status := 200
			if r.OK {
				out.Set("message", r.Message)
			} else {
				out.Set("error", r.Message)
				status = 409
			}
			if r.State != nil {
				out.Set("state", r.State)
			}
			c.reply(status, out)
		}
	}
}

// POST /api/cli/deliver: the agent hands a file to the person. The answer carries the record the conversation's card is
// made of; the pane opens the file once, off the finished call.
func (a *api) cliDeliver(c *call) {
	path, title := "", ""
	tabID := c.agentGuard(func() bool {
		v, _ := c.field("path")
		path, _ = v.(string)
		t, _ := c.field("title")
		title, _ = t.(string)
		if path == "" || a.d.Deliver == nil {
			c.fail(400, locale.Pick("The path of the file is required", "Нужен путь файла"))
			return false
		}
		return true
	}, locale.Pick("This session does not belong to an agent tab: a file is handed over by an agent from its own tab", "Эта сессия не принадлежит вкладке агента: файл отдаёт агент из своей вкладки"))
	if tabID == "" {
		return
	}
	info, refusal := a.d.Deliver(path, title)
	if refusal != nil {
		c.fail(refusal.Status, refusal.Text)
		return
	}
	// The pane opens a file it can show, once, like anything the agent asks it to open.
	// A board of a design handed over opens on the design, not as its source.
	if design, ok := a.d.Targets.DesignOf(info.Path); ok && a.d.Intents != nil {
		if paneauto.Repeated(a.d.Intents, tabID, design, time.Now()) == "" {
			design.Auto = true
			a.d.Intents.Add(tabID, design.JSON())
			a.d.Sync.Broadcast(jsvalue.NewObject("type", "pane-intents", "tabId", tabID))
		}
	} else if info.Opens() && a.d.Intents != nil && paneauto.OpenOnce(a.d.Intents, tabID, "files", info.Path) {
		a.d.Sync.Broadcast(jsvalue.NewObject("type", "pane-intents", "tabId", tabID))
	}
	c.reply(200, jsvalue.NewObject("ok", true, "name", info.Name, "size", float64(info.Size), "mime", info.Mime, "sha256", info.SHA256,
		"message", delivery.Message(info)))
}

// POST /api/cli/vault: the agent asks the person's page to log in on a site with the safe.
func (a *api) cliVault(c *call) {
	origin := ""
	tabID := c.agentGuard(func() bool {
		v, _ := c.field("origin")
		if origin = vault.Origin(v); origin == "" {
			c.fail(400, locale.Pick("Site address: only https://host[:port], without a path or a login", "Адрес сайта: только https://хост[:порт], без пути и логина"))
			return false
		}
		return true
	}, locale.Pick("This session does not belong to an agent tab: signing in is requested by an agent from its own tab", "Эта сессия не принадлежит вкладке агента: входить просит агент из своей вкладки"))
	if tabID == "" {
		return
	}
	outcome := a.d.Vault.Dispatch(tabID, origin)
	status, body := vault.CLIReply(outcome)
	agent.Log("info", "vault login request", agent.F{K: "tabId", V: tabID}, agent.F{K: "origin", V: origin}, agent.F{K: "outcome", V: outcome.Kind})
	c.reply(status, body)
}
