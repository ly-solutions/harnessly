// Package launch starts and resumes agent conversations the platform's way: a tab in a workspace's first pane, the
// agent CLI's launch line with its environment and initial prompt typed into it, the tab's metadata, and the keeper told
// that a launch is under way. It also resumes, after a restart or a tmux reset, the agents that were working, and
// delivers a person's document comments to the conversation a document is bound to.
package launch

import (
	"github.com/ly-solutions/harnessly/internal/connect/remote"

	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/fsguard"
	"github.com/ly-solutions/harnessly/internal/jscompat"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/state"
	"github.com/ly-solutions/harnessly/internal/status"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// Lines are the agent CLIs' launch lines.
type Lines interface {
	// Launch starts a new conversation; promptFiles go into Claude's system prompt after the workspace's.
	Launch(provider, workspaceID string, launch *agents.Launch, promptFiles []string) (string, error)
	Resume(provider, sessionID, workspaceID string, launch *agents.Launch) (string, error)
	// Fork starts the agent on a fork of a session its CLI makes: a session of its own with the other's history.
	Fork(provider, sessionID, workspaceID string, launch *agents.Launch) (string, error)
}

// Keeper is the running tab keeper.
type Keeper interface {
	RegisterTab(tabID string, e status.Entry)
	MarkAgentLaunch(tabID string, reset bool)
	AgentSources() []status.AgentSource
}

// Config is what the starter works with.
type Config struct {
	Store *state.Store
	Lines Lines
	// Availability is nil when the agent of a panel type can run.
	Availability func(panelType string) *agents.Unavailable
	// Keeper is the running keeper; nil while there is none.
	Keeper func() Keeper
	// WorkspaceRoot is the machine's project root ("" when the deployment names none): new conversations start there,
	// and an explicit launch folder must lie inside it.
	WorkspaceRoot string
	// Home is where a first workspace is made without a project root.
	Home string
	// DataDir holds the instruction files a launch may add; DataDirLabel names it in messages (`~/.<name>`).
	DataDir, DataDirLabel string
	// EnvPrefix starts every variable a launch may set (`<prefix>NAME='value' ` before the line).
	EnvPrefix string
	// EnvSource gives what goes before a provider's whole command so the CLI starts with the keys, secrets and proxy a
	// hub left in the machine's env files (agents.EnvSourcePrefix); nil, or "", adds nothing.
	EnvSource func(provider string) string
	// PromptDir takes a prompt too long to type, read back and removed by the launch line.
	PromptDir string
	// FirstWorkspaceName names the workspace made for a machine that has none.
	FirstWorkspaceName string
	// Now is the clock in epoch milliseconds.
	Now func() float64
	// ShellReady is how long new tmux sessions get before a resume line is typed (500 ms).
	ShellReady time.Duration
	// Admit is the reason a new conversation of the provider may not start (a limit of the hub, see internal/budget);
	// nil, or "", lets it start.
	Admit func(provider string, launch *agents.Launch) string
	// BeforeAgent runs just before the agent of a conversation starts in cwd (the person's memory synced from the hub,
	// docs/hub/memory-sync.md); nil does nothing. It must return quickly and never fails the start.
	BeforeAgent func(provider, cwd string)
}

// Starter starts conversations.
type Starter struct {
	cfg Config
	// startStates are the agent tabs' states as the last run left them (RememberStartStates), read by the next
	// ResumeTargets once.
	mu          sync.Mutex
	startStates map[string]string
}

// New is a starter over cfg.
func New(cfg Config) *Starter {
	if cfg.Now == nil {
		cfg.Now = func() float64 { return float64(time.Now().UnixMilli()) }
	}
	if cfg.ShellReady == 0 {
		cfg.ShellReady = 500 * time.Millisecond
	}
	if cfg.FirstWorkspaceName == "" {
		cfg.FirstWorkspaceName = "Workspace"
	}
	return &Starter{cfg: cfg}
}

// EnvEntry is one entry of a requested environment, as the request held it (a value that is not a string is refused).
type EnvEntry struct {
	Key   string
	Value any
}

// Options say what to start.
type Options struct {
	Provider    string
	WorkspaceID string
	// Prompt is the first message; nil for none.
	Prompt *string
	// Launch is the checked model and effort; nil or both nil is "Auto".
	Launch *agents.Launch
	// Cwd is an explicit launch folder: it must exist and lie inside the project root or one of CwdRoots.
	Cwd      string
	CwdRoots []string
	Env      []EnvEntry
	// ResumeSessionID reopens a saved session instead (no initial prompt then).
	ResumeSessionID string
	// ForkSession starts the agent on a fork of ResumeSessionID instead, a session of its own the agent names.
	ForkSession bool
	// PromptFiles are instruction files under DataDir (Claude only).
	PromptFiles []string
	// Meta goes into the tab's metadata next to the launch (the conversation's mode).
	Meta *jsvalue.Object
	// TabName names the tab; nil or blank names it after the agent.
	TabName *string
}

// Result is what a start answered: the conversation, or the status and body of a refusal.
type Result struct {
	OK           bool
	Status       int
	Body         *jsvalue.Object
	Conversation *jsvalue.Object
}

// JSON is the result as the platform's routes exchange it: {ok, conversation} or {ok, status, body}.
func (r Result) JSON() *jsvalue.Object {
	if r.OK {
		return jsvalue.NewObject("ok", true, "conversation", r.Conversation)
	}
	return jsvalue.NewObject("ok", false, "status", float64(r.Status), "body", r.Body)
}

// ConversationID is the started conversation's id, "" for a refusal.
func (r Result) ConversationID() string {
	if !r.OK {
		return ""
	}
	return r.Conversation.String("id")
}

func fail(status int, msg string) Result {
	return Result{Status: status, Body: jsvalue.NewObject("error", msg)}
}

// UnavailableBody is the 409 body of an agent CLI that cannot run.
func UnavailableBody(u *agents.Unavailable) *jsvalue.Object {
	return jsvalue.NewObject("error", u.Code, "providerId", u.ProviderID, "providerDisplayName", u.ProviderDisplayName,
		"panelType", u.PanelType, "suggestedCommand", u.SuggestedCommand)
}

func isInside(child, root string) bool {
	if child == root {
		return true
	}
	if !strings.HasSuffix(root, "/") {
		root += "/"
	}
	return strings.HasPrefix(child, root)
}

func realpath(p string) string {
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return ""
	}
	r, _ = filepath.Abs(r)
	return r
}

// ResolveCwd checks an explicit launch folder: absolute, existing, a folder, and inside workspaceRoot or one of
// extraRoots once symlinks are resolved. The error is the message for the caller.
func ResolveCwd(requested, workspaceRoot string, extraRoots []string) (string, error) {
	if workspaceRoot == "" && len(extraRoots) == 0 {
		return "", errors.New(msgNoWorkspaceRoot.String())
	}
	if !filepath.IsAbs(requested) {
		return "", errors.New(msgCwdNotAbsolute.String())
	}
	// A folder of a Connect device is not on this machine: the launcher (connect-chat) checks it on the device.
	if remote.Is(requested) {
		return filepath.Clean(requested), nil
	}
	var roots []string
	for _, r := range append([]string{workspaceRoot}, extraRoots...) {
		if r == "" {
			continue
		}
		if real := realpath(r); real != "" {
			roots = append(roots, real)
		}
	}
	if len(roots) == 0 {
		return "", errors.New(msgRootUnavailable.String())
	}
	resolved := realpath(requested)
	if resolved == "" {
		// A folder that is gone is said as such, not as one outside the roots (GitHub #108).
		return "", errors.New(msgCwdNotFound.String())
	}
	inside := false
	for _, r := range roots {
		inside = inside || isInside(resolved, r)
	}
	if !inside {
		return "", errors.New(msgCwdOutsideRoot.String())
	}
	st, err := fsguard.Stat(resolved)
	if errors.Is(err, fsguard.ErrDirUnavailable) {
		return "", errors.New(locale.Pick("Project folder is unavailable (filesystem timed out)", "Папка проекта недоступна (таймаут файловой системы)"))
	}
	if err != nil || !st.IsDir() {
		return "", errors.New(msgCwdNotFound.String())
	}
	return resolved, nil
}

func (s *Starter) keeper() Keeper {
	if s.cfg.Keeper == nil {
		return nil
	}
	return s.cfg.Keeper()
}

func firstDir(ws *jsvalue.Object) string {
	if dirs := ws.Array("directories"); len(dirs) > 0 {
		d, _ := dirs[0].(string)
		return d
	}
	return ""
}

// workspaceFor is the requested workspace, else the first one, else a new one at the project root.
func (s *Starter) workspaceFor(id string) (*jsvalue.Object, *Result, error) {
	if id != "" {
		ws := s.cfg.Store.Workspace(id)
		if ws == nil {
			r := fail(404, msgNoWorkspace.String())
			return nil, &r, nil
		}
		return ws, nil, nil
	}
	for _, v := range s.cfg.Store.Workspaces().Array("workspaces") {
		if ws, ok := v.(*jsvalue.Object); ok {
			return ws, nil, nil
		}
	}
	dir := s.cfg.WorkspaceRoot
	if dir == "" {
		dir = s.cfg.Home
	}
	if dir == "" {
		dir = "/"
	}
	ws, err := s.cfg.Store.CreateWorkspace(dir, s.cfg.FirstWorkspaceName, "")
	return ws, nil, err
}

func envList(entries []EnvEntry) []agents.EnvVar {
	out := make([]agents.EnvVar, len(entries))
	for i, e := range entries {
		v, _ := e.Value.(string) // not a string: "" fails the value check, as the old runtime refused it
		out[i] = agents.EnvVar{Key: e.Key, Value: v}
	}
	return out
}

// Start starts a Claude or Codex conversation in a new tab of the workspace's first pane. Everything typed into the
// shell is checked before a tab or workspace is made: the environment, then the launch line, then the prompt. An error
// is a failure the old runtime answered with a bare 500.
func (s *Starter) Start(o Options) (Result, error) {
	if o.Provider != agents.Claude && o.Provider != agents.Codex && o.Provider != agents.Antigravity {
		return fail(400, msgUnknownAgent.String()), nil
	}
	if s.cfg.Admit != nil {
		if reason := s.cfg.Admit(o.Provider, o.Launch); reason != "" {
			return fail(403, reason), nil
		}
	}
	env, err := agents.FormatStartEnv(envList(o.Env), s.cfg.EnvPrefix)
	if err != nil {
		return fail(400, err.Error()), nil
	}
	files, err := agents.ResolvePromptFiles(o.Provider, o.PromptFiles, s.cfg.DataDir, s.cfg.DataDirLabel)
	if err != nil {
		return fail(400, err.Error()), nil
	}
	explicit := ""
	if o.Cwd != "" {
		if explicit, err = ResolveCwd(o.Cwd, s.cfg.WorkspaceRoot, o.CwdRoots); err != nil {
			return fail(400, err.Error()), nil
		}
	}
	panelType := agents.PanelOf(o.Provider)
	if s.cfg.Availability != nil {
		if u := s.cfg.Availability(panelType); u != nil {
			return Result{Status: 409, Body: UnavailableBody(u)}, nil
		}
	}
	ws, refusal, err := s.workspaceFor(o.WorkspaceID)
	if refusal != nil || err != nil {
		if refusal != nil {
			return *refusal, nil
		}
		return Result{}, err
	}
	wsID := ws.String("id")
	// Tabs kept from before report their old folder into the workspace's directories; a configured project root still
	// takes new conversations.
	cwd := explicit
	if cwd == "" {
		cwd = s.cfg.WorkspaceRoot
	}
	if cwd == "" {
		cwd = firstDir(ws)
	}
	layout, err := s.cfg.Store.GetLayout(wsID, cwd)
	if err != nil {
		return Result{}, err
	}
	panes := state.Panes(layout)
	if len(panes) == 0 {
		return fail(500, msgNoPane.String()), nil
	}
	// A choice of the CLI's default model may still carry permission, tier or input settings.
	launch := o.Launch
	if launch != nil && launch.Model == nil && launch.Effort == nil && len(launch.Apps) == 0 &&
		!launch.Lean && !launch.ReadOnly && !launch.SubscriptionOnly && !launch.Fast && !launch.Ultracode &&
		launch.Permission == "" && launch.Input == "" && launch.Profile == "" {
		launch = nil
	}
	// A launch with apps names its chat (the tab's id) in the apps' grant, so the tab's id is chosen before the line.
	tabID := ""
	if o.Provider == agents.Antigravity || (launch != nil && len(launch.Apps) > 0) {
		tabID = s.cfg.Store.NewTabID()
		l := agents.Launch{}
		if launch != nil {
			l = *launch
		}
		l.Conversation = tabID
		launch = &l
	}
	if s.cfg.BeforeAgent != nil {
		s.cfg.BeforeAgent(o.Provider, cwd)
	}
	var line string
	switch {
	case o.ResumeSessionID != "" && o.ForkSession:
		line, err = s.cfg.Lines.Fork(o.Provider, o.ResumeSessionID, wsID, launch)
	case o.ResumeSessionID != "":
		line, err = s.cfg.Lines.Resume(o.Provider, o.ResumeSessionID, wsID, launch)
	default:
		line, err = s.cfg.Lines.Launch(o.Provider, wsID, launch, files)
	}
	if err != nil {
		return Result{}, err
	}
	prompt := ""
	if o.Prompt != nil {
		prompt = *o.Prompt
	}
	promptFile, err := agents.WriteLongPrompt(s.cfg.PromptDir, agents.InitialPromptText(prompt))
	if err != nil {
		return Result{}, err
	}
	// Written for sh, typed into whatever shell the pane runs (fish too).
	command := agents.ForAnyShell(s.envSource(o.Provider) + env + agents.WithInitialPrompt(o.Provider, line, prompt, promptFile))
	name := ""
	if o.TabName != nil {
		name = jscompat.Trim(*o.TabName)
	}
	if name == "" {
		name = agents.DisplayName(o.Provider)
	}
	// An app's mark is on the tab from its first write, so the sidebar never shows the chat outside its folder; the rest of
	// the metadata (the mode) is merged with the launch below, in the order the layout has always had.
	var first *jsvalue.Object
	if f := o.Meta.Object("from"); f != nil {
		first = jsvalue.NewObject("from", f)
	}
	tab, err := s.cfg.Store.AddTab(wsID, panes[0].String("id"), state.TabOptions{Name: name, Cwd: cwd, PanelType: panelType, Command: command, ID: tabID, Meta: first,
		MetisThreadKey: o.Meta.String("metisThreadKey"), MetisThreadContext: o.Meta.String("metisThreadContext")})
	var se *state.Error
	if errors.As(err, &se) || err == nil && tab == nil {
		return fail(500, msgStartFailed.String()), nil
	}
	if err != nil {
		return Result{}, err
	}
	tabID = tab.String("id")
	session := tab.String("sessionName")
	if k := s.keeper(); k != nil {
		agentSession := status.Null[string]()
		if o.ResumeSessionID != "" && !o.ForkSession {
			agentSession = status.Some(o.ResumeSessionID)
		}
		pt, _ := tab.Get("panelType")
		ptOpt := status.Null[string]()
		if p, ok := pt.(string); ok {
			ptOpt = status.Some(p)
		}
		k.RegisterTab(tabID, status.Entry{CliState: status.Busy, WorkspaceID: wsID, TabName: tab.String("name"), TmuxSession: session,
			PanelType: ptOpt, AgentProviderID: status.Some(o.Provider), AgentSessionID: agentSession, LastEvent: status.Null[status.LastEvent]()})
		k.MarkAgentLaunch(tabID, false)
	}
	meta := jsvalue.NewObject()
	if o.Meta != nil {
		meta.Assign(o.Meta)
	}
	if launch != nil {
		meta.Set("launch", launchJSON(launch))
	}
	stored := jsvalue.NewObject()
	if meta.Len() > 0 {
		if stored, err = s.cfg.Store.UpdateTabMeta(session, meta); err != nil {
			return Result{}, err
		}
	}
	// The tab vanished between the two layout writes: the session runs, but without its mode it must not look ordinary.
	if stored == nil {
		return fail(500, msgMetaNotSaved.String()), nil
	}
	trimmed := jscompat.Trim(prompt)
	// The list names a tab by its last prompt until Claude titles it.
	if trimmed != "" {
		if err := s.cfg.Store.UpdateTabLastUserMessage(session, jscompat.Slice(trimmed, 200)); err != nil {
			return Result{}, err
		}
	}
	title, _ := tab.Get("name")
	if trimmed != "" {
		title = jscompat.Slice(trimmed, 120)
	}
	conv := jsvalue.NewObject("id", tabID, "title", title, "provider", o.Provider, "workspaceId", wsID)
	wsName, _ := ws.Get("name")
	conv.Set("workspaceName", wsName)
	conv.Set("updatedAt", s.cfg.Now())
	conv.Assign(stored)
	return Result{OK: true, Conversation: conv}, nil
}

// ReplacementLaunch is the persisted launch of an agent replacing one in the same tab.
func ReplacementLaunch(l *agents.Launch) *jsvalue.Object { return launchJSON(l) }

func launchJSON(l *agents.Launch) *jsvalue.Object {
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
	if len(l.Apps) > 0 {
		o.Set("apps", AppsJSON(l.Apps))
	}
	setLaunchModes(o, l)
	return o
}

// setLaunchModes writes the fast and permission modes of a launch into the tab's launch: a resume starts the
// agent in them again. Absent ones are not written, so a launch without them is stored as it always was.
func setLaunchModes(o *jsvalue.Object, l *agents.Launch) {
	if l.Fast {
		o.Set("fast", true)
	} else {
		o.Delete("fast")
	}
	if l.Permission != "" {
		o.Set("permission", string(l.Permission))
	} else {
		o.Delete("permission")
	}
	// A read-only chat stays one: the mark is only ever written, never taken off by another launch.
	if l.SubscriptionOnly {
		o.Set("subscriptionOnly", true)
	}
	if l.ReadOnly {
		o.Set("readOnly", true)
		if l.Light {
			o.Set("light", true)
		}
	}
}

// ReadOnlyOf reads whether a tab's launch is a read-only one (agents.Launch.ReadOnly).
func ReadOnlyOf(o *jsvalue.Object) bool {
	if o == nil {
		return false
	}
	v, _ := o.Get("readOnly")
	ro, _ := v.(bool)
	return ro
}

// LightOf reads whether a tab's read-only launch is a light one (agents.Launch.Light).
func LightOf(o *jsvalue.Object) bool {
	if !ReadOnlyOf(o) {
		return false
	}
	v, _ := o.Get("light")
	return v == true
}

// ModesOf reads the fast and permission modes a tab's launch keeps; an unknown permission reads as none.
func ModesOf(o *jsvalue.Object) (fast bool, permission wire.PermissionMode) {
	if o == nil {
		return false, ""
	}
	if v, ok := o.Get("fast"); ok {
		fast, _ = v.(bool)
	}
	if v, ok := o.Get("permission"); ok {
		if s, isStr := v.(string); isStr && wire.PermissionMode(s).Known() {
			permission = wire.PermissionMode(s)
		}
	}
	return fast, permission
}

// AppsJSON is a launch's apps as the tab meta keeps them.
func AppsJSON(ids []string) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}

// AppsOf reads the apps a tab's launch keeps.
func AppsOf(o *jsvalue.Object) []string {
	if o == nil {
		return nil
	}
	v, _ := o.Get("apps")
	list, _ := v.([]any)
	var out []string
	for _, x := range list {
		if s, ok := x.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

// The texts Start answers people with, picked by RUNTIME_LOCALE when the answer is built; the Russian ones are the
// previous runtime's texts, byte for byte.
var (
	msgNoWorkspaceRoot = locale.T("No projects root folder is set on this machine", "На этой машине не задан корневой каталог проектов")
	msgCwdNotAbsolute  = locale.T("The launch folder must be an absolute path", "Каталог запуска должен быть абсолютным путём")
	msgRootUnavailable = locale.T("The projects root folder is unavailable", "Корневой каталог проектов недоступен")
	msgCwdOutsideRoot  = locale.T("The launch folder is outside the projects root folder", "Каталог запуска вне корневого каталога проектов")
	msgCwdNotFound     = locale.T("Launch folder not found", "Каталог запуска не найден")
	msgNoWorkspace     = locale.T("Project not found", "Проект не найден")
	msgUnknownAgent    = locale.T("Unknown agent", "Неизвестный агент")
	msgNoPane          = locale.T("The project has no pane for a conversation", "В проекте нет панели для диалога")
	msgStartFailed     = locale.T("Could not start the session", "Не удалось запустить сессию")
	msgMetaNotSaved    = locale.T("The conversation started, but its settings were not saved", "Диалог запущен, но его параметры не сохранились")
)

// envSource is the env files' prefix for a provider's launch; read at each launch, since keys arrive while it runs.
func (s *Starter) envSource(provider string) string {
	if s.cfg.EnvSource == nil {
		return ""
	}
	return s.cfg.EnvSource(provider)
}
