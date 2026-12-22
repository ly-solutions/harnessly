package layoutapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/agents/codex"
	"github.com/ly-solutions/harnessly/internal/apptask"
	"github.com/ly-solutions/harnessly/internal/automationdef"
	"github.com/ly-solutions/harnessly/internal/dotexec"
	"github.com/ly-solutions/harnessly/internal/jscompat"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/launch"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/oomguard"
	"github.com/ly-solutions/harnessly/internal/sidechat"
	"github.com/ly-solutions/harnessly/internal/status"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// Launch is what the launch slice's routes use besides Deps: the starter and document inbox, the Codex launch lines,
// eval runs and side chats.
type Launch struct {
	Starter   *launch.Starter
	Inbox     *launch.Inbox
	Headlines *launch.Headlines
	// MachineAgent: the request is the machine agent's own (loopback, its session).
	MachineAgent func(*http.Request) bool
	ProviderStop func(string) (bool, int64)
	// SessionCreated is a tmux session's start, epoch seconds (0 when unknown).
	SessionCreated func(session string) int64
	// CodexArgs are the arguments the Codex launcher gets for codex itself.
	CodexArgs func(workspaceID, resumeID string, launch *agents.Launch) (codex.Start, error)
	// CodexInput: new Codex chats may start beside an app-server (the structured input channel), so the launcher's
	// conversation is passed on to the arguments of a fresh launch without apps.
	CodexInput bool
	// CodexForkArgs are the arguments that start codex on a fork of a session; nil when the runtime cannot fork.
	CodexForkArgs func(workspaceID, sessionID string, launch *agents.Launch) (codex.Start, error)
	// EvalRuns holds eval runs (<runId>/request.json, state.json, stop); EvalRunner is the runner script, run by Node
	// detached ("" or missing: this release has none).
	EvalRuns, EvalRunner, Node string
	// SideChat* find a tab's Claude session and run the fork.
	SideChatRuntime string
	Sources         func() []status.AgentSource
	ProjectDir      func(cwd string) string
	Log             func(level, msg string, kv ...any)
	// FromApp says whether the app that starts a chat for the person (from.app) is turned on in that chat: installed by
	// the person and working in a chat. Its tools then reach the agent, so the task it handed over can report back to it
	// nil: no app is turned on this way.
	FromApp func(id string) bool
	// Continue puts a routine's run into the chat it continues (convo.DeliverRoutine); RunEnvDir keeps the
	// runs' environment files. nil or "": this runtime continues no chat.
	Continue  func(ctx context.Context, conv, runID, text string) wire.CmdResult
	RunEnvDir string
	// DotExec runs a read-only Dot prompt on Codex or Antigravity. nil: the machine agent runs it itself.
	DotExec func(ctx context.Context, req dotexec.Request) (dotexec.Result, error)
}

// LaunchRoutes are the launch slice's routes: starting conversations, documents, evals, side chats and Codex lines.
func LaunchRoutes(d *Deps, l *Launch) (main, shadow Route) {
	if d.ShellReady == 0 {
		d.ShellReady = 500 * time.Millisecond
	}
	a := &api{d: d, l: l}
	return a.routesFor(a.launchTable())
}

func (a *api) launchTable() []entry {
	p := a.d.PlatformAPI
	if p == "" {
		p = "/api/platform"
	}
	var t []entry
	add := func(pattern string, shadow bool, h handler) {
		t = append(t, entry{segments: segs(pattern), shadow: shadow, handle: h})
	}
	add(p+"/conversations", true, func(c *call) { a.conversations(c, false) })
	add(p+"/conversations/opus-first", false, func(c *call) { a.conversations(c, true) })
	add(p+"/automations/start", false, func(c *call) { a.automationStart(c, false) })
	add(p+"/automations/start-v1", false, func(c *call) { a.automationStart(c, true) })
	add(p+"/automations/catalog-v1", false, func(c *call) {
		if !a.l.MachineAgent(c.r) {
			c.fail(403, "Forbidden")
			return
		}
		if c.r.Method != http.MethodGet {
			c.methodNotAllowed("GET")
			return
		}
		impl, ok := a.d.Agents.(interface {
			AutomationModels() []automationdef.ModelChoice
		})
		if !ok {
			c.fail(501, "Catalog unavailable")
			return
		}
		b, err := json.Marshal(impl.AutomationModels())
		if err != nil {
			c.fail(500, "Catalog unavailable")
			return
		}
		c.raw(200, b)
	})
	add(p+"/automations/background-route-v1", false, func(c *call) {
		if !a.l.MachineAgent(c.r) {
			c.fail(403, "Forbidden")
			return
		}
		if c.r.Method != "GET" {
			c.methodNotAllowed("GET")
			return
		}
		_, _, g := a.d.Agents.SelectTier("balanced", true, "gpt")
		_, _, q := a.d.Agents.SelectTier("balanced", true, "qwen")
		c.reply(200, jsvalue.NewObject("backgroundRouteV1", true, "backgroundGPT", g == "", "backgroundQwen", q == ""))
	})
	add(p+"/automations/provider-stop", false, func(c *call) {
		if !a.machineAgentPost(c) {
			return
		}
		id, _ := c.str("conversationId")
		if !wire.ValidConvID(id) || a.l.ProviderStop == nil {
			c.fail(400, "unknown automation conversation")
			return
		}
		limited, reset := a.l.ProviderStop(id)
		c.reply(200, jsvalue.NewObject("limited", limited, "resetAt", reset))
	})
	add(p+"/automations/send", false, a.automationSend)
	add(p+dotexec.Route, false, a.dotExec)
	add(p+"/docs/deliver", false, a.docsDeliver)
	add(p+"/docs/resolve-pane", false, a.docsResolvePane)
	add(p+"/eval/start", false, a.evalStart)
	add(p+"/side-chat", false, a.sideChat)
	add("/api/codex/launch-args", false, a.codexLaunchArgs)
	add("/api/codex/launch-command", false, a.codexLaunchCommand)
	return t
}

func optionalString(v any) *string {
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}

// start answers a refusal itself and gives the conversation; a start that fails is a 500 that says why.
func (a *api) start(c *call, o launch.Options) *jsvalue.Object {
	r, err := a.l.Starter.Start(o)
	if err != nil {
		agent.Log("error", "the conversation did not start", agent.F{K: "provider", V: o.Provider}, agent.F{K: "error", V: err.Error()})
		c.fail(500, "Could not start the agent: "+err.Error())
		return nil
	}
	if !r.OK {
		c.reply(r.Status, r.Body)
		return nil
	}
	return r.Conversation
}

// GET, POST <platform>/conversations; POST <platform>/conversations/opus-first for a machine-selected model.
func (a *api) conversations(c *call, opusFirst bool) {
	if !a.d.Session(c.r) {
		c.fail(403, "Forbidden")
		return
	}
	if opusFirst && c.r.Method != "POST" {
		c.methodNotAllowed("POST")
		return
	}
	switch c.r.Method {
	case "GET":
		c.reply(200, a.l.Starter.Conversations(a.l.Headlines, a.l.SessionCreated))
	case "POST":
		pv, _ := c.field("provider")
		provider, _ := pv.(string)
		if provider != agents.Claude && provider != agents.Codex && provider != agents.Antigravity {
			c.fail(400, msgUnknownAgent.String())
			return
		}
		ws, _ := c.field("workspaceId")
		wsID, isStr := ws.(string)
		if jsvalue.Truthy(ws) && !isStr {
			c.fail(400, msgBadWorkspace.String())
			return
		}
		model, _ := c.field("model")
		effort, _ := c.field("effort")
		fb, _ := c.field("providerFallback")
		providerFallback, _ := fb.(bool)
		var choice *agents.Launch
		var refusal string
		if opusFirst {
			if provider != agents.Claude {
				c.fail(400, msgUnknownAgent.String())
				return
			}
			choice, refusal = a.d.Agents.SelectOpusFirst()
			if refusal != "" {
				c.fail(http.StatusServiceUnavailable, refusal)
				return
			}
		} else if providerFallback {
			provider, choice, refusal = a.d.Agents.SelectPromptProvider()
			if refusal != "" {
				c.fail(http.StatusServiceUnavailable, refusal)
				return
			}
		} else {
			choice, refusal = a.d.Agents.ValidateLaunch(provider, model, effort)
			if refusal != "" {
				c.fail(400, refusal)
				return
			}
		}
		prompt, _ := c.field("prompt")
		o := launch.Options{Provider: provider, WorkspaceID: wsID, Prompt: optionalString(prompt), Launch: choice}
		// An app that starts the chat for the person (the hub's launch): its mark goes into the tab's metadata,
		// for the chat's folder in the sidebar, and its task goes to the agent in the app's envelope.
		if f := appFrom(c); f != nil {
			o.Meta = jsvalue.NewObject("from", jsvalue.NewObject("app", f.App, "label", f.Label, "title", f.Title))
			if o.Prompt != nil {
				wrapped := apptask.Wrap(f, *o.Prompt)
				o.Prompt = &wrapped
			}
			o.Launch = withFromApp(o.Launch, f.App, a.l.FromApp)
		}
		// Folder, environment, instruction files and other metadata are not taken here: their callers have routes of their own.
		if conv := a.start(c, o); conv != nil {
			c.reply(201, conv)
		}
	default:
		c.header.Set("Allow", "GET, POST")
		c.end(405)
	}
}

// withFromApp is the launch with the app that started the chat turned on in it, when the machine lets it (FromApp).
func withFromApp(l *agents.Launch, app string, ok func(string) bool) *agents.Launch {
	if ok == nil || !ok(app) {
		return l
	}
	out := agents.Launch{}
	if l != nil {
		out = *l
	}
	for _, id := range out.Apps {
		if id == app {
			return l
		}
	}
	out.Apps = append(append([]string(nil), out.Apps...), app)
	return &out
}

// appFrom is the request's from {app, label, title}, cleaned; nil without one or without an app.
func appFrom(c *call) *wire.ChatFrom {
	v, _ := c.field("from")
	o, ok := v.(*jsvalue.Object)
	if !ok {
		return nil
	}
	s := func(k string) string { x, _ := o.Get(k); str, _ := x.(string); return str }
	return (&wire.ChatFrom{App: s("app"), Label: s("label"), Title: s("title")}).Clean()
}

// machineAgentPost: the machine agent's own POST, else the refusal is answered.
func (a *api) machineAgentPost(c *call) bool {
	if !a.l.MachineAgent(c.r) {
		c.fail(403, "Forbidden")
		return false
	}
	if c.r.Method != "POST" {
		c.header.Set("Allow", "POST")
		c.end(405)
		return false
	}
	return true
}

// SafetyReadOnlyDraft is the hub's safetyMode of a run that may only read and draft (internal/hub/dot SafetyReadOnlyDraft).
const SafetyReadOnlyDraft = "read_only_draft"

// POST <platform>/automations/start: the automation's Claude conversation, tagged as one.
func (a *api) automationStart(c *call, versioned bool) {
	if !a.machineAgentPost(c) {
		return
	}
	route, _ := c.str("backgroundRoute")
	_, specified := c.field("backgroundRoute")
	ordinary, _ := c.field("ordinaryThread")
	from := appFrom(c)
	tier, _ := c.str("tier")
	if versioned || specified {
		if !versioned || from == nil || from.App != "dot" || !fromHidden(c) || ordinary == true || tier == "" || (route != "auto" && route != "fallback" && route != "claude" && route != "gpt" && route != "qwen") {
			c.fail(400, "invalid background route")
			return
		}
	}
	if ordinary == true {
		if key, _ := c.str("threadKey"); key != "" {
			a.startMetisThread(c, key)
			return
		}
	}
	pv, _ := c.field("prompt")
	prompt, isStr := pv.(string)
	if !isStr || jscompat.Trim(prompt) == "" {
		c.fail(400, msgEmptyAutomation.String())
		return
	}
	mode, _ := c.str("safetyMode")
	readOnly := mode == SafetyReadOnlyDraft
	provider := agents.Claude
	var choice *agents.Launch
	var refusal string
	if tier, ok := c.str("tier"); ok && tier != "" {
		if route == "" && from != nil && from.App == "dot" && fromHidden(c) {
			route = "auto"
		}
		provider, choice, refusal = a.d.Agents.SelectTier(tier, readOnly, route)
	} else {
		model := any("sonnet")
		if m, ok := c.str("model"); ok {
			model = m
		}
		choice, refusal = a.d.Agents.ValidateLaunch(agents.Claude, model, nil)
	}
	if refusal != "" {
		c.fail(400, refusal)
		return
	}
	// A run fed by someone else's words (the hub's Dot on an outside letter or chat) starts able only to read:
	// the CLI's restricted mode, not words of the prompt.
	if readOnly {
		if choice == nil {
			choice = &agents.Launch{}
		}
		choice.ReadOnly = true
		light, _ := c.field("light")
		choice.Light = light == true
	}
	cwd, _ := c.str("cwd")
	var env []launch.EnvEntry
	if v, _ := c.field("env"); jsvalue.Truthy(v) {
		switch e := v.(type) {
		case *jsvalue.Object:
			for _, k := range e.Keys() {
				val, _ := e.Get(k)
				env = append(env, launch.EnvEntry{Key: k, Value: val})
			}
		case []any:
			for i, val := range e {
				env = append(env, launch.EnvEntry{Key: jscompat.Number(float64(i)), Value: val})
			}
		}
	}
	ws, _ := c.str("workspaceId")
	from, hidden := appFrom(c), fromHidden(c)
	meta := automationMeta(from, hidden)
	if ordinary, _ := c.field("ordinaryThread"); ordinary == true && !hidden && from != nil && from.App == "dot" {
		meta = jsvalue.NewObject("from", jsvalue.NewObject("app", from.App, "label", from.Label, "title", from.Title))
	}
	conv := a.start(c, launch.Options{Provider: provider, WorkspaceID: ws, Prompt: &prompt, Launch: choice, Cwd: cwd, Env: env,
		Meta: meta})
	if conv != nil {
		if hidden && from != nil && from.App == "dot" {
			if v, _ := c.field("timeoutSec"); v != nil {
				if seconds, ok := v.(float64); ok && seconds >= 1 && seconds <= 2700 {
					for _, entry := range a.d.Store.WorkspaceTabs() {
						if entry.Tab.String("id") == conv.String("id") {
							a.stopHiddenRunAfter(entry.Tab.String("sessionName"), time.Duration(seconds)*time.Second)
							break
						}
					}
				}
			}
		}
		c.reply(201, jsvalue.NewObject("conversationId", conv.String("id")))
	}
}

// startMetisThread creates the same idle Claude conversation as a new chat. The
// runtime delivers its source context with the next user prompt, after model selection.
func (a *api) startMetisThread(c *call, key string) {
	from := appFrom(c)
	contextText, _ := c.str("threadContext")
	lookup, _ := c.field("threadLookup")
	if from == nil || from.App != "dot" || fromHidden(c) || len(key) > 64 || !wire.ValidConvID("tab-"+key) ||
		(lookup != true && len(contextText) == 0) || len(contextText) > 16000 {
		c.fail(http.StatusBadRequest, "Invalid Metis thread")
		return
	}
	for _, entry := range a.d.Store.WorkspaceTabs() {
		if entry.Tab.Object(a.d.Store.MetaKey()).String("metisThreadKey") == key {
			c.reply(http.StatusOK, jsvalue.NewObject("conversationId", entry.Tab.String("id")))
			return
		}
	}
	if lookup == true {
		c.fail(http.StatusNotFound, "Metis thread not found")
		return
	}
	provider, choice, refusal := a.d.Agents.SelectTier("balanced", false, "")
	if refusal != "" {
		c.fail(http.StatusBadRequest, refusal)
		return
	}
	meta := jsvalue.NewObject(
		"from", jsvalue.NewObject("app", from.App, "label", from.Label, "title", from.Title),
		"metisThreadKey", key, "metisThreadContext", contextText,
	)
	if conv := a.start(c, launch.Options{Provider: provider, Launch: choice, Meta: meta}); conv != nil {
		c.reply(http.StatusCreated, jsvalue.NewObject("conversationId", conv.String("id")))
	}
}

// stopHiddenRunAfter only stops the original tmux session, never a later session reusing the name.
func (a *api) stopHiddenRunAfter(session string, timeout time.Duration) {
	if session == "" || a.l.SessionCreated == nil {
		return
	}
	created := a.l.SessionCreated(session)
	if created == 0 {
		return
	}
	time.AfterFunc(timeout, func() {
		if a.l.SessionCreated(session) == created {
			a.d.Tmux.KillSession(session)
		}
	})
}

// automationMeta is an automation chat's metadata: its mode, and the hub's mark of the run when it sent one,
// so the chat stands in the routines' folder of the sidebar under its rule's name. The prompt is the hub's own and is
// not wrapped, and no app is turned on: the folder is not an app's.
//
// A hidden run (the hub's Dot worker) is kept off the sidebar: its chat is marked a background one and opens
// only by its link.
func automationMeta(from *wire.ChatFrom, hidden bool) *jsvalue.Object {
	meta := jsvalue.NewObject("mode", "automation")
	if from != nil {
		f := jsvalue.NewObject("app", from.App, "label", from.Label, "title", from.Title)
		if hidden {
			f.Set("hidden", true)
		}
		meta.Set("from", f)
	}
	return meta
}

// fromHidden is the start's from.hidden: the run asks to stay off the sidebar.
func fromHidden(c *call) bool {
	v, _ := c.field("from")
	o, ok := v.(*jsvalue.Object)
	if !ok {
		return false
	}
	h, _ := o.Get("hidden")
	b, _ := h.(bool)
	return b
}

// POST <platform>/docs/deliver: a person's comment for the conversation its document is bound to.
func (a *api) docsDeliver(c *call) {
	if !a.machineAgentPost(c) {
		return
	}
	mv, _ := c.field("message")
	message, isStr := mv.(string)
	if !isStr || jscompat.Trim(message) == "" {
		c.fail(400, msgEmptyMessage.String())
		return
	}
	opt := func(k string) string { s, _ := c.str(k); return s }
	out, err := a.l.Inbox.Deliver(launch.Delivery{TabID: opt("tabId"), SessionName: opt("sessionName"), AgentSessionID: opt("agentSessionId"),
		Cwd: opt("cwd"), Message: message})
	must(err)
	c.reply(200, out)
}

// POST <platform>/docs/resolve-pane: which tab published a document, from the publishing shell's pane id.
func (a *api) docsResolvePane(c *call) {
	if !a.machineAgentPost(c) {
		return
	}
	pane, isStr := c.str("tmuxPane")
	if !isStr {
		c.fail(400, msgNeedTmuxPane.String())
		return
	}
	socket, _ := c.str("tmuxSocket")
	c.reply(200, a.l.Inbox.ResolvePane(pane, socket))
}

var evalRunID = regexp.MustCompile(`^[0-9a-f-]{36}$`)

func isEvalRequest(body any) (string, bool) {
	b, ok := body.(*jsvalue.Object)
	if !ok {
		return "", false
	}
	str := func(o *jsvalue.Object, k string) (string, bool) {
		if o == nil {
			return "", false
		}
		v, _ := o.Get(k)
		s, ok := v.(string)
		return s, ok
	}
	runID, ok := str(b, "runId")
	if !ok || !evalRunID.MatchString(runID) {
		return "", false
	}
	task, arm := b.Object("task"), b.Object("arm")
	_, hasPrompt := str(task, "prompt")
	_, hasBase := str(task, "base")
	_, hasModel := str(arm, "model")
	if task == nil || !hasPrompt || !hasBase || arm == nil || !hasModel {
		return "", false
	}
	checks, _ := task.Get("checks")
	harness, _ := arm.Get("harness")
	_, isArr := checks.([]any)
	return runID, isArr && (harness == "personal" || harness == "repo")
}

// POST <platform>/eval/start[?stop=<runId>]: writes the run request and starts the eval runner detached, so a runtime
// restart does not kill a run in flight; ?stop asks a run to stop.
func (a *api) evalStart(c *call) {
	if !a.machineAgentPost(c) {
		return
	}
	if stop, ok := c.qString("stop"); ok {
		if !evalRunID.MatchString(stop) {
			c.fail(400, msgBadRun.String())
			return
		}
		dir := filepath.Join(a.l.EvalRuns, stop)
		must(os.MkdirAll(dir, 0o777))
		must(os.WriteFile(filepath.Join(dir, "stop"), []byte(time.Now().UTC().Format("2006-01-02T15:04:05.000Z")), 0o666))
		_ = os.Chmod(filepath.Join(dir, "stop"), 0o600)
		c.reply(202, jsvalue.NewObject("ok", true))
		return
	}
	runID, ok := isEvalRequest(c.body)
	if !ok {
		c.fail(400, msgIncompleteRun.String())
		return
	}
	dir := filepath.Join(a.l.EvalRuns, runID)
	var previous any
	if raw, err := os.ReadFile(filepath.Join(dir, "state.json")); err == nil {
		previous, _ = jsvalue.Parse(raw)
	}
	// A run put off as skipped comes back with the same id: it starts afresh.
	if p, isObj := previous.(*jsvalue.Object); isObj && p.String("state") == "skipped" {
		_ = os.RemoveAll(dir)
	} else if jsvalue.Truthy(previous) {
		c.reply(200, jsvalue.NewObject("accepted", true, "already", true))
		return
	}
	if a.l.EvalRunner == "" {
		c.fail(501, msgNoRunner.String())
		return
	}
	if _, err := os.Stat(a.l.EvalRunner); err != nil {
		c.fail(501, msgNoRunner.String())
		return
	}
	must(os.MkdirAll(dir, 0o777))
	must(os.WriteFile(filepath.Join(dir, "request.json"), jsvalue.Stringify(c.body, ""), 0o666))
	node := a.l.Node
	if node == "" {
		node = "node"
	}
	program, args := oomguard.Unprotected(node, a.l.EvalRunner, runID)
	cmd := exec.Command(program, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		agent.Log("warn", "eval runner did not start", agent.F{K: "err", V: err.Error()})
	} else {
		_ = cmd.Process.Release()
	}
	c.reply(202, jsvalue.NewObject("accepted", true))
}

var sideChatRefusals = map[string]struct {
	status int
	text   locale.Text
}{
	"unknown":     {404, locale.T("Tab not found", "Вкладка не найдена")},
	"unsupported": {422, locale.T("Side chat is only available for Claude for now", "Side chat пока только для Claude")},
	"no-session":  {409, locale.T("The agent has not started a session yet: send it something and try again", "Агент ещё не начал сессию: напишите ему что-нибудь и попробуйте снова")},
}

var errNoAgents = errors.New("agent lines are not available")

// sideChatTab is the tab's Claude session and folder, from the tab's own agent, never from the caller.
func (a *api) sideChatTab(tabID string) (sessionID, cwd, refusal string) {
	var src *status.AgentSource
	for _, s := range a.l.Sources() {
		if s.TabID == tabID {
			src = &s
			break
		}
	}
	if src == nil {
		return "", "", "unknown"
	}
	if src.Provider != agents.Claude {
		return "", "", "unsupported"
	}
	cwd = a.d.Tmux.SessionCwd(src.TmuxSession)
	if cwd == "" || !agents.IsUUID(src.AgentSessionID) {
		return "", "", "no-session"
	}
	if st, err := os.Stat(filepath.Join(a.l.ProjectDir(cwd), src.AgentSessionID+".jsonl")); err != nil || !st.Mode().IsRegular() {
		return "", "", "no-session"
	}
	return src.AgentSessionID, cwd, ""
}

const sideChatHeartbeat = 15 * time.Second

// POST <platform>/side-chat {tabId, question, excerpts?, history?, model?}: a server-sent stream of deltas, then done or
// error, answered by a fork of the tab's session that is never saved. One question runs per tab; closing the stream
// stops it.
func (a *api) sideChat(c *call) {
	if !a.d.Session(c.r) {
		c.fail(403, "Forbidden")
		return
	}
	c.header.Set("Cache-Control", "no-store")
	if c.r.Method != "POST" {
		c.methodNotAllowed("POST")
		return
	}
	if !strings.HasPrefix(c.r.Header.Get("Content-Type"), "application/json") {
		c.fail(415, msgNeedJSON.String())
		return
	}
	req, msg := sidechat.ParseRequest(c.body)
	if msg != "" {
		c.fail(400, msg)
		return
	}
	sessionID, cwd, refusal := a.sideChatTab(req.TabID)
	if refusal != "" {
		r := sideChatRefusals[refusal]
		c.reply(r.status, jsvalue.NewObject("error", r.text.String(), "code", refusal))
		return
	}
	release := sidechat.Claim(req.TabID)
	if release == nil {
		c.reply(409, jsvalue.NewObject("error", msgSideChatBusy.String(), "code", "busy"))
		return
	}
	r := c.r
	c.stream = func(w http.ResponseWriter) {
		defer release()
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store, no-transform")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(200)
		flusher, _ := w.(http.Flusher)
		flush := func() {
			if flusher != nil {
				flusher.Flush()
			}
		}
		flush()
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		events := make(chan string, 64)
		go func() {
			defer close(events)
			sidechat.Ask(ctx, sidechat.Run{SessionID: sessionID, Cwd: cwd, Prompt: sidechat.BuildPrompt(req), Model: req.Model,
				Runtime: sidechat.ReadRuntime(a.l.SideChatRuntime), BaseEnv: os.Environ(), ProjectDir: a.l.ProjectDir(cwd), Log: a.l.Log},
				func(e sidechat.Event) { events <- sidechat.Format(e) })
		}()
		tick := time.NewTicker(sideChatHeartbeat)
		defer tick.Stop()
		for {
			select {
			case frame, ok := <-events:
				if !ok {
					return
				}
				_, _ = w.Write([]byte(frame))
				flush()
			case <-tick.C:
				_, _ = w.Write([]byte(": ping\n\n"))
				flush()
			}
		}
	}
}

// launchShape is a model and effort read by shape only (the catalog check happened when the line was built).
func (c *call) launchShape() (*agents.Launch, bool) {
	model, _ := c.field("model")
	effort, _ := c.field("effort")
	// The Codex launcher script tells a chat on a backend profile as «profile/model» (agents.LauncherModel).
	var profile string
	if s, ok := model.(string); ok {
		profile, s = agents.SplitLauncherModel(s)
		if profile != "" {
			model = s
		}
	}
	l, ok := agents.ReadProfileLaunchShape(profile, model, effort)
	if ok && l != nil {
		l.Profile = profile
	}
	if raw, present := c.field("permission"); present {
		mode, valid := raw.(string)
		if !valid || !wire.PermissionMode(mode).Known() {
			return nil, false
		}
		if l == nil {
			l = &agents.Launch{}
		}
		l.Permission = wire.PermissionMode(mode)
	}
	if raw, present := c.field("fast"); present {
		fast, valid := raw.(bool)
		if !valid {
			return nil, false
		}
		if l == nil {
			l = &agents.Launch{}
		}
		l.Fast = fast
	}
	// The apps on in the chat (the launcher script tells them as it was typed); each is checked by shape.
	if raw, present := c.field("apps"); present && raw != nil {
		list, isList := raw.([]any)
		if !isList {
			return nil, false
		}
		var ids []string
		for _, v := range list {
			id, isStr := v.(string)
			if !isStr || !agents.AppIDRe.MatchString(id) {
				return nil, false
			}
			ids = append(ids, id)
		}
		if len(ids) > 0 {
			if l == nil {
				l = &agents.Launch{}
			}
			l.Apps = ids
			// The chat the launch is for, which the apps' grant names (the launcher script tells it with the apps).
			if conv, _ := c.str("conversation"); conv != "" {
				if !wire.ValidConvID(conv) {
					return nil, false
				}
				l.Conversation = conv
			}
		}
	}
	return l, ok
}

func (c *call) trimmedField(k string) string {
	s, _ := c.str(k)
	return jscompat.Trim(s)
}

// POST /api/codex/launch-args: codex's own arguments, for the launcher script in the pane.
func (a *api) codexLaunchArgs(c *call) {
	if c.r.Method != "POST" {
		c.methodNotAllowed("POST")
		return
	}
	ws := c.trimmedField("workspaceId")
	if ws == "" {
		ws = a.d.Store.ActiveWorkspaceID()
	}
	resume := c.trimmedField("resumeSessionId")
	fork := c.trimmedField("forkSessionId")
	l, ok := c.launchShape()
	if !ok {
		c.fail(400, "Invalid model or effort")
		return
	}
	if conv := c.trimmedField("conversation"); a.l.CodexInput && resume == "" && fork == "" && wire.ValidConvID(conv) &&
		(l == nil || len(l.Apps) == 0) {
		if l == nil {
			l = &agents.Launch{}
		}
		l.Input = conv
	}
	var start codex.Start
	var err error
	switch {
	case fork != "" && a.l.CodexForkArgs == nil:
		err = errors.New("the runtime cannot fork a Codex session")
	case fork != "":
		start, err = a.l.CodexForkArgs(ws, fork, l)
	default:
		start, err = a.l.CodexArgs(ws, resume, l)
	}
	if err != nil {
		agent.Log("error", "codex launch args build failed", agent.F{K: "err", V: err.Error()})
		c.fail(500, "Failed to build Codex launch args")
		return
	}
	reply := jsvalue.NewObject("args", jsvalue.StringArray(start.Args))
	if start.Prefix != "" {
		// The words the launcher runs codex behind: the apps' token and wall.
		reply.Set("prefix", start.Prefix)
	}
	c.reply(200, reply)
}

// POST /api/codex/launch-command: the line that starts or resumes Codex in a tab.
func (a *api) codexLaunchCommand(c *call) {
	if c.r.Method != "POST" {
		c.methodNotAllowed("POST")
		return
	}
	ws := c.trimmedField("workspaceId")
	resume := c.trimmedField("resumeSessionId")
	if ws == "" {
		ws = a.d.Store.ActiveWorkspaceID()
	}
	// A restart repeats the conversation's stored choice, so only its shape is checked here.
	l, ok := c.launchShape()
	if !ok {
		c.fail(400, msgBadLaunchShape.String())
		return
	}
	if u := a.availability(agents.CodexPanel); u != nil {
		c.unavailable(u)
		return
	}
	var line string
	var err error
	if a.d.Agents == nil {
		err = errNoAgents
	} else if resume != "" {
		line, err = a.d.Agents.ResumeLine(agents.Codex, resume, ws, l)
	} else {
		line, err = a.d.Agents.LaunchLine(agents.Codex, ws, l)
	}
	if err != nil {
		agent.Log("error", "codex launch command build failed", agent.F{K: "err", V: err.Error()})
		c.fail(500, "Failed to build Codex launch command")
		return
	}
	c.reply(200, jsvalue.NewObject("command", line))
}
