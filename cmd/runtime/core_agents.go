package main

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/apps"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hooksetup"
	"github.com/ly-solutions/harnessly/internal/hubproto"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/agentnet"
	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/agents/antigravity"
	"github.com/ly-solutions/harnessly/internal/agents/claude"
	"github.com/ly-solutions/harnessly/internal/agents/codex"
	"github.com/ly-solutions/harnessly/internal/catalog"
	"github.com/ly-solutions/harnessly/internal/convo"
	"github.com/ly-solutions/harnessly/internal/coreapi/layoutapi"
	"github.com/ly-solutions/harnessly/internal/desktoprelay"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/launch"
	"github.com/ly-solutions/harnessly/internal/limits"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/notifybots"
	"github.com/ly-solutions/harnessly/internal/preflight"
	"github.com/ly-solutions/harnessly/internal/providers"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// coreAgents is what the core's routes need of the agent CLIs: whether they can run, the lines that start and resume
// them, and starting a conversation the platform's way: here with the launch slice on, else by the old runtime.
type coreAgents struct {
	desktop                        *desktopLaunches
	checker                        *preflight.Checker
	options                        catalog.LaunchConfig
	claude                         claude.LaunchConfig
	antigravity                    antigravity.LaunchConfig
	antigravityExtraMCP            func() []antigravityMCP
	antigravityPrompt              func(workspaceID string) string
	nativeStarts                   nativeAntigravityStarts
	nativeConversation             func(sessionID string) string
	nativeDataDir, nativeCLIHeader string
	// codexLauncher is the Codex launcher script; the old runtime writes it, the line only names it.
	codexLauncher string
	// launcherScript writes the launcher when it is missing; nil leaves it to the old runtime.
	launcherScript *codex.LauncherScriptConfig
	codexArgs      codex.LaunchConfig
	// codexInput is the structured input channel of new Codex chats; nil when it is off.
	codexInput *codexInput
	// agyInput is the structured channel of native Antigravity chats, each run by an ACP bridge; nil when native
	// chats are off or no harnessly CLI is known to run the bridge.
	agyInput *agyInput
	// profiles keeps the keys of the backend profiles and gives a launch on one what it needs (providers).
	profiles *providers.Store
	// gpt is the switch of the gpt profile and the proxy it keeps; nil while the runtime's port is unknown.
	gpt *providers.GPTProxy
	// router is the switch of the auto profile and the endpoint its chats talk to; nil while the runtime's port is unknown.
	router *providers.Router
	// launchOn: the launch slice is on, so conversations start and resume here (set by main); starter and resume are
	// the core's, set once it exists.
	launchOn func() bool
	starter  *launch.Starter
	resume   func() int
	// preflight answers which CLIs run; the checker's by default.
	preflight func() preflight.Result
	// alwaysApps are the installed apps on in every new chat (apps.go); a tab started here gets them as a chat started
	// from the page does. nil: none.
	alwaysApps func() []string
	// claudeAuth is how Claude Code signs in now (usagefeed.Identity's AuthMode: subscription, api_key or ""); nil: unknown.
	claudeAuth func() string
	// claudeLimitReset is when the machine's Claude plan comes back after a window ran out (unix seconds), 0 while it
	// has room: rate-limits.json, as the chats' limit wait reads it. nil: never out.
	claudeLimitReset func(now time.Time) float64
	// envDir holds the env files a machine agent keeps (keys, secrets, proxy): the CLIs' launch lines source them first
	// (agents.EnvSourcePrefix); "" or no files, nothing is added.
	envDir string
}

type coreAgentsConfig struct {
	DataDir, Home, ConfigFile string
	ClaudeDir, CodexDir       string
	DefaultsKey               string
	// EnvDir is AGENT_ENV_DIR: the machine agent's env files for the CLIs.
	EnvDir string
	// Launcher is the managed Claude launcher ("" runs `claude`).
	Launcher string
	// EditorScript is the prompt editor script Claude gets as its editor (the prompt service's RUNTIME_PROMPT_EDITOR),
	// HumanEditorVar the variable it finds the person's editor in.
	EditorScript, HumanEditorVar string
	// Port is the runtime's port (the gate's), for the MCP address Codex is given.
	Port int
	// MCP names the runtime's MCP server for Codex; ScriptDataDirs are the home-relative data folders the Codex launcher
	// looks for (the launcher is written here only with both).
	MCP            codex.MCP
	MCPPath        string
	ScriptDataDirs []string
	TokenHeaders   []string
	// SkillsPluginDir is the Claude plugin folder holding the workspace's skills ("" when they are off): Claude loads it
	// once it exists. PassServiceEnv is set when boards or artifacts are configured: Codex then keeps their tokens in the
	// environment of its commands.
	SkillsPluginDir string
	PassServiceEnv  bool
	// CodexContainerSandbox: RUNTIME_CODEX_SANDBOX=container, Codex runs without its own sandbox (the container is one).
	CodexContainerSandbox bool
	// CodexAppServer is RUNTIME_CODEX_APPSERVER: "1" starts new Codex chats beside an app-server and sends their
	// messages over it.
	CodexAppServer string
	// SafePrompt: every agent's prompt gets the safe's block (internal/secrets). The runtime turns it on; the launches
	// the previous runtime's goldens recorded had no such block.
	SafePrompt bool
}

// skipPermissions: the runtime config's dangerouslySkipPermissions, read at every launch as the old runtime did.
func skipPermissions(configFile string) func() bool {
	return func() bool {
		raw, err := os.ReadFile(configFile)
		if err != nil {
			return false
		}
		v, err := jsvalue.Parse(raw)
		o, _ := v.(*jsvalue.Object)
		if err != nil || o == nil {
			return false
		}
		skip, _ := o.Get("dangerouslySkipPermissions")
		return jsvalue.Truthy(skip)
	}
}

func newCoreAgents(c coreAgentsConfig) *coreAgents {
	desktopSandbox := ""
	var desktopRoots []string
	if runtime.GOOS == "darwin" && os.Getenv("RUNTIME_DESKTOP_SOCKET") != "" {
		desktopSandbox = "on"
		if os.Getenv("RUNTIME_DESKTOP_SANDBOX") == "off" {
			desktopSandbox = "off"
		}
		for _, path := range filepath.SplitList(os.Getenv("RUNTIME_DESKTOP_WRITABLE_ROOTS")) {
			if filepath.IsAbs(path) {
				desktopRoots = append(desktopRoots, filepath.Clean(path))
			}
		}
	}
	profiles := &providers.Store{Dir: filepath.Join(c.DataDir, "providers"), Logins: profileLogins(c.Home)}
	loadExtraProfiles(profiles)
	options := catalog.LaunchConfig{ClaudeLive: &catalog.ClaudeCatalog{}, ClaudeDir: c.ClaudeDir, CodexDir: c.CodexDir, RuntimeConfig: c.ConfigFile, DefaultsKey: c.DefaultsKey}
	gpt := gptProxy(c, profiles)
	if gpt != nil {
		gpt.FastTier = codexFastTier(options)
	}
	profiles.Switches = map[string]providers.Switch{}
	if gpt != nil {
		profiles.Switches["gpt"] = gpt
		// The same proxy takes Claude Code to the OpenAI-compatible providers the person added.
		profiles.Proxy = gpt
	}
	router := modelRouter(c, profiles)
	if router != nil {
		profiles.Switches["auto"] = router
	}
	launcher := providers.Launcher{Store: profiles, Relay: codexRelay(c), SyncHome: syncCodexLoginHome}
	editor := func() (string, error) {
		script := c.EditorScript
		if script == "" {
			return "", errors.New("no prompt editor configured")
		}
		if _, err := os.Stat(script); err != nil {
			return "", err
		}
		return script, nil
	}
	// The Telegram bots and the safe go into the prompt of every agent that starts (internal/notifybots, internal/secrets).
	bots, promptDir := notifybots.Open(c.DataDir), filepath.Join(c.DataDir, "launch-prompts")
	shared := notifySharedFor(c.DataDir)
	// The person's MCP servers (Settings → Connections) go to every agent that starts, through the runtime's proxy.
	mcpEnabled := mcpEnabledOf(c.DataDir)
	// One launcher gives the apps to both agents: the same registry, wall and rules.
	appLauncher := &apps.Launcher{Registry: apps.Open(c.DataDir), CLIHeader: firstOf(c.TokenHeaders), GuardCommand: appGuardCommand(), CLIBin: appMCPBin(os.Getenv), GuardProbe: probeAppGuard, MCPConfigPath: filepath.Join(c.DataDir, "preview-mcp.json"),
		Boundary: appBoundary(), RequireWall: os.Getenv("RUNTIME_APPS_REQUIRE_WALL") == "1", AgentToken: (&gate.CLIToken{DataDir: c.DataDir}).IssueAgent,
		Secrets: storeFor(c.DataDir, c.Home), Connections: appConnections{ms: mcpconn.New(c.DataDir, nil, nil)}}
	input := newCodexInput(c.DataDir, c.CodexAppServer)
	var inputSocket func(conversation string) string
	if input != nil {
		inputSocket = input.socket
	}
	a := &coreAgents{
		desktop:             &desktopLaunches{dataDir: c.DataDir, relays: make(map[string]*desktoprelay.Relay)},
		antigravity:         antigravity.LaunchConfig{Launcher: nativeAntigravityBinary(c.Home), Settings: `{"toolPermission":"request-review"}`},
		antigravityExtraMCP: mcpAntigravityServers(mcpEnabled),
		antigravityPrompt: withNotifyBots(bots, shared, promptDir,
			withSafe(c.SafePrompt, promptDir, func(ws string) string { return filepath.Join(c.DataDir, "workspaces", ws, "antigravity-prompt.md") }, mcpConnectedOf(c.DataDir))),
		nativeDataDir:   c.DataDir,
		nativeCLIHeader: firstOf(c.TokenHeaders),
		codexInput:      input,
		agyInput:        agyInputOf(c.DataDir),
		profiles:        profiles,
		alwaysApps:      alwaysApps(apps.Open(c.DataDir)),
		gpt:             gpt,
		router:          router,
		checker:         preflight.Shared(c.Home),
		envDir:          c.EnvDir,
		claudeAuth:      claudeAuthOf(c.Home, c.EnvDir),
		claudeLimitReset: func(now time.Time) float64 {
			return limits.ExhaustedReset((&limits.Cache{File: filepath.Join(c.DataDir, "rate-limits.json")}).Read()["claude"], float64(now.Unix()))
		},
		options: options,
		claude: claude.LaunchConfig{
			HooksPath:     filepath.Join(c.DataDir, "hooks.json"),
			MCPConfigPath: filepath.Join(c.DataDir, "preview-mcp.json"),
			WorkspacePrompt: withNotifyBots(bots, shared, promptDir,
				withSafe(c.SafePrompt, promptDir, func(ws string) string { return filepath.Join(c.DataDir, "workspaces", ws, "claude-prompt.md") }, mcpConnectedOf(c.DataDir))),
			PluginDir:       pluginDirOnce(c.SkillsPluginDir),
			EnvPluginDirs:   hubEnvPluginDirs(c.DataDir, os.Getenv("AGENT_HUB_OBSERVE_FILE")),
			JoinDir:         filepath.Join(c.DataDir, "launch-prompts"),
			Launcher:        c.Launcher,
			SkipPermissions: skipPermissions(c.ConfigFile),
			EditorScript:    editor,
			HumanEditorVar:  c.HumanEditorVar,
			Profiles:        launcher,
			Apps:            appLauncher,
			ExtraMCP:        withNeedsAuthForgotten(mcpClaudeConfig(mcpEnabled, filepath.Join(c.DataDir, "preview-mcp.json"), filepath.Join(c.DataDir, "mcp"))),
			ReadOnlyMCP:     mcpClaudeReadOnlyConfig(filepath.Join(c.DataDir, "preview-mcp.json"), filepath.Join(c.DataDir, "mcp")),
			ReadGuardHook:   readGuardCommand(),
			ClaudeDir:       env("CLAUDE_CONFIG_DIR", filepath.Join(c.Home, ".claude")),
			DesktopSandbox:  desktopSandbox, DesktopWritableRoots: desktopRoots,
		},
		codexLauncher:  filepath.Join(c.DataDir, "codex-launcher.js"),
		launcherScript: launcherScriptConfig(c),
		codexArgs: codex.LaunchConfig{
			Hooks: &codex.HookConfig{Script: filepath.Join(c.DataDir, "codex-hook.sh"), UserConfig: filepath.Join(c.Home, ".codex", "config.toml"),
				BudgetScript: budgetScript(c.DataDir), RoleGuard: roleGuardCommand(c.DataDir), DesktopHook: desktopHookCommand(),
				PermissionScript: filepath.Join(c.DataDir, hooksetup.PermissionHookFile)},
			MCP:      codexMCP(c),
			ExtraMCP: mcpCodexServers(mcpEnabled, codexMCP(c), c.Port),
			WorkspacePrompt: withNotifyBots(bots, shared, promptDir,
				withSafe(c.SafePrompt, promptDir, func(ws string) string { return filepath.Join(c.DataDir, "workspaces", ws, "codex-prompt.md") }, mcpConnectedOf(c.DataDir))),
			SkipPermissions:  skipPermissions(c.ConfigFile),
			PassServiceEnv:   c.PassServiceEnv,
			ContainerSandbox: c.CodexContainerSandbox,
			DesktopSandbox:   desktopSandbox, DesktopWritableRoots: desktopRoots,
			ShellEnvExclude: []string{c.MCP.TokenEnv},
			Profiles:        launcher,
			Apps:            appLauncher,
			InputSocket:     inputSocket,
		},
	}
	a.checker.SetAntigravityBinary(a.antigravity.Launcher)
	a.options.AntigravityOptions = a.antigravityOptions
	return a
}

// pluginDirOnce is the skills plugin's folder while it exists (it is written after the runtime starts, and by then the
// first launch may already be asking); "" for no plugin.
func pluginDirOnce(dir string) func() string {
	if dir == "" {
		return nil
	}
	return func() string {
		if _, err := os.Stat(filepath.Join(dir, ".claude-plugin", "plugin.json")); err != nil {
			return ""
		}
		return dir
	}
}

// hubEnvPluginDirs are the hub's environment plugins the machine agent applied (docs/hub/environment.md): the one of a
// hub's machine, in the data folder, and the one of an observe link, in that link's folder (<data>/hub by default).
// Only folders the agent has written a plugin into count, looked at on every launch: a list that came after the
// runtime started reaches the next chat.
func hubEnvPluginDirs(dataDir, observeFile string) func() []string {
	var dirs, links []string
	for _, l := range hubLinkDirs(dataDir, observeFile) {
		dirs = append(dirs, filepath.Join(l, hubproto.EnvPluginDir))
		links = append(links, l)
	}
	return func() []string {
		var out []string
		for _, d := range dirs {
			if _, err := os.Stat(filepath.Join(d, ".claude-plugin", "plugin.json")); err == nil {
				out = append(out, d)
			}
		}
		// The environment packs (docs/hub/packs.md): each is a plugin of its own under <link>/environment/packs.
		for _, l := range links {
			packs, _ := filepath.Glob(filepath.Join(l, filepath.FromSlash(hubproto.PacksDir), "*", ".claude-plugin", "plugin.json"))
			for _, f := range packs {
				out = append(out, filepath.Dir(filepath.Dir(f)))
			}
		}
		return out
	}
}

// hubLinkDirs are the folders of the hub links the machine agent keeps its files in: the data folder, <data>/hub and the
// folder of the observe link's file; each once.
func hubLinkDirs(dataDir, observeFile string) []string {
	links := []string{dataDir, filepath.Join(dataDir, "hub")}
	if observeFile != "" {
		links = append(links, filepath.Dir(observeFile))
	}
	var dirs []string
	for _, l := range links {
		if !slices.Contains(dirs, l) {
			dirs = append(dirs, l)
		}
	}
	return dirs
}

func codexMCP(c coreAgentsConfig) codex.MCP {
	m := c.MCP
	m.URL = codex.MCPURL(c.Port, c.MCPPath)
	if m.TokenHeader == "" && len(c.TokenHeaders) > 0 {
		m.TokenHeader = c.TokenHeaders[0]
	}
	return m
}

// profileLogins are the vendor CLIs' sign-ins of the person a profile can run on: the Grok CLI's for xai, the Codex
// CLI's (by a ChatGPT subscription) for gpt.
func profileLogins(home string) map[string]providers.Login {
	if home == "" {
		return nil
	}
	return map[string]providers.Login{
		"xai": &providers.GrokLogin{Path: filepath.Join(providers.GrokHome(home), "auth.json")},
		"gpt": &providers.CodexLogin{Path: filepath.Join(providers.CodexHome(home), "auth.json")},
	}
}

// gptProxy is the switch of the gpt profile over the store's Codex sign-in, its proxy reaching the runtime's GPT relay
// on the runtime's port; nil while the port or the home is unknown.
func gptProxy(c coreAgentsConfig, store *providers.Store) *providers.GPTProxy {
	login, _ := store.Logins["gpt"].(*providers.CodexLogin)
	relay := codex.MCPURL(c.Port, providers.GPTRelayPath)
	if login == nil || relay == "" {
		return nil
	}
	return &providers.GPTProxy{Dir: filepath.Join(store.Dir, "gpt-proxy"), OnFile: filepath.Join(store.Dir, "gpt.on"),
		OffFile: filepath.Join(store.Dir, "gpt.off"),
		Login:   login, RelayBase: relay, ExtRelayBase: codex.MCPURL(c.Port, providers.ExtRelayPath)}
}

// modelRouter is the switch of the auto profile over the store's GLM and Kimi Code keys, mounted on the runtime's port;
// nil while the port is unknown.
func modelRouter(c coreAgentsConfig, store *providers.Store) *providers.Router {
	base := codex.MCPURL(c.Port, providers.RouterPath)
	if base == "" {
		return nil
	}
	return &providers.Router{Dir: filepath.Join(store.Dir, "auto-router"), OnFile: filepath.Join(store.Dir, "auto.on"),
		OffFile: filepath.Join(store.Dir, "auto.off"),
		Base:    base, Store: store}
}

// codexRelay is the runtime's relay as Codex is told about it: on the runtime's port, behind the CLI token Codex
// already has for the MCP server. nil (straight to the vendor with the key) while the port or the token is unknown.
func codexRelay(c coreAgentsConfig) *providers.RelayEndpoint {
	base := codex.MCPURL(c.Port, providers.RelayPrefix)
	if base == "" || c.MCP.TokenEnv == "" || len(c.TokenHeaders) == 0 {
		return nil
	}
	return &providers.RelayEndpoint{Base: base, Header: c.TokenHeaders[0], TokenEnv: c.MCP.TokenEnv}
}

func launcherScriptConfig(c coreAgentsConfig) *codex.LauncherScriptConfig {
	if len(c.ScriptDataDirs) == 0 || c.MCP.TokenEnv == "" {
		return nil
	}
	return &codex.LauncherScriptConfig{DataDirs: c.ScriptDataDirs, PortFile: "port", TokenFile: "cli-token",
		LaunchArgsPath: "/api/codex/launch-args", TokenHeaders: c.TokenHeaders, TokenEnv: c.MCP.TokenEnv}
}

// CodexArgs are codex's own arguments, for the launcher script in a pane.
func (a *coreAgents) CodexArgs(workspaceID, resumeID string, launch *agents.Launch) (codex.Start, error) {
	start, _, err := a.codexArgs.RuntimeStart(workspaceID, resumeID, launch)
	return start, err
}

// CodexForkArgs are the arguments of codex on a fork of the session.
func (a *coreAgents) CodexForkArgs(workspaceID, sessionID string, launch *agents.Launch) (codex.Start, error) {
	start, _, err := a.codexArgs.ForkStart(workspaceID, sessionID, launch)
	return start, err
}

// Availability is the previous runtime's agent-availability over the preflight's answer.
func (a *coreAgents) Availability(panelType string) *layoutapi.Unavailable {
	if agents.ProviderOfPanel(panelType) == "" {
		return nil
	}
	return availability(a.runtime(), panelType)
}

func (a *coreAgents) runtime() preflight.Result {
	if a.preflight != nil {
		return a.preflight()
	}
	return a.checker.Runtime()
}

func availability(r preflight.Result, panelType string) *layoutapi.Unavailable {
	switch agents.ProviderOfPanel(panelType) {
	case agents.Claude:
		if r.Claude.Installed {
			return nil
		}
		if r.Claude.BinaryPath != nil {
			return &layoutapi.Unavailable{Code: "agent-path-missing", ProviderID: agents.Claude, ProviderDisplayName: "Claude Code",
				PanelType: agents.ClaudePanel, SuggestedCommand: "claude-path"}
		}
		return &layoutapi.Unavailable{Code: "agent-not-installed", ProviderID: agents.Claude, ProviderDisplayName: "Claude Code",
			PanelType: agents.ClaudePanel, SuggestedCommand: "claude"}
	case agents.Antigravity:
		if !nativeAntigravityEnabled() {
			return &layoutapi.Unavailable{Code: "agent-setup-required", ProviderID: agents.Antigravity, ProviderDisplayName: "Antigravity (experimental)", PanelType: agents.AntigravityPanel}
		}
		if r.Antigravity.Installed && r.Antigravity.LoggedIn {
			return nil
		}
		code := "agent-not-installed"
		if r.Antigravity.Installed {
			code = "agent-login-required"
		}
		return &layoutapi.Unavailable{Code: code, ProviderID: agents.Antigravity, ProviderDisplayName: "Antigravity", PanelType: agents.AntigravityPanel}
	case agents.Codex:
		if r.Codex.Installed {
			return nil
		}
		return &layoutapi.Unavailable{Code: "agent-not-installed", ProviderID: agents.Codex, ProviderDisplayName: "Codex",
			PanelType: agents.CodexPanel}
	}
	return nil
}

var (
	claudeEfforts = []string{"low", "medium", "high", "xhigh", "max", "ultracode"}
	effortLabels  = map[string]string{"minimal": "Minimal", "low": "Low", "medium": "Medium", "high": "High",
		"xhigh": "Extra high", "max": "Max", "ultra": "Ultra", "ultracode": "Ultracode"}
	providerTitles = map[string]string{agents.Claude: "Claude", agents.Codex: "Codex", agents.Antigravity: "Antigravity"}
)

// effortNone is the label of "none", the one effort whose label is not the same in every language.
var effortNone = locale.T("No reasoning", "Без рассуждения")

func effortLabel(e string) string {
	if e == "none" {
		return effortNone.String()
	}
	if l, ok := effortLabels[e]; ok {
		return l
	}
	return e
}

func findModel(models []catalog.Model, id string) *catalog.Model {
	for i := range models {
		if models[i].ID == id {
			return &models[i]
		}
	}
	return nil
}

// effortsFor: the levels offered for a model; for "Auto", those of the CLI's default model, else Claude's own list.
func effortsFor(provider string, o catalog.LaunchOptions, model *string) []string {
	if model != nil {
		if m := findModel(o.Models, *model); m != nil {
			return m.Efforts
		}
		return nil
	}
	if o.CliDefault.Model != nil {
		if m := findModel(o.Models, *o.CliDefault.Model); m != nil {
			return m.Efforts
		}
	}
	if provider == agents.Claude {
		return claudeEfforts
	}
	return nil
}

// ValidateProfileLaunch selects the requested backend account and its own model catalog.
func (a *coreAgents) ValidateProfileLaunch(provider, profile string, model, effort any) (*agents.Launch, string) {
	l, ok := agents.ReadProfileLaunchShape(profile, model, effort)
	if !ok || a.profiles == nil {
		return nil, "Invalid profile launch"
	}
	if l == nil {
		l = &agents.Launch{}
	}
	m := wire.Model{}
	if l.Model != nil {
		m.ID = *l.Model
	}
	if l.Effort != nil {
		v := wire.Effort(*l.Effort)
		m.Effort = &v
	}
	selected, refusal := convo.ResolveProfileModel(providers.Launcher{Store: a.profiles}, wire.Provider(provider), profile, m, l.Model == nil)
	if refusal != "" {
		return nil, string(refusal)
	}
	l.Profile = profile
	l.Model = &selected.ID
	return l, ""
}

// ValidateLaunch is validateLaunchChoice: the shape first, then this machine's catalog.
func (a *coreAgents) ValidateLaunch(provider string, model, effort any) (*agents.Launch, string) {
	if model == nil && effort == nil {
		return nil, ""
	}
	l := &agents.Launch{}
	if model != nil {
		s, ok := model.(string)
		if !ok || !agents.ModelIDRe.MatchString(s) {
			return nil, locale.Pick("Invalid model name", "Недопустимое имя модели")
		}
		l.Model = &s
	}
	if effort != nil {
		s, ok := effort.(string)
		known := ok && agents.IsKnownEffort(s)
		if provider == agents.Claude {
			known = ok && slices.Contains(claudeEfforts, s)
		}
		if !known {
			return nil, locale.Pick("Invalid reasoning effort", "Недопустимая глубина рассуждения")
		}
		l.Effort = &s
	}
	o := a.options.Launch(provider)
	if l.Model != nil && findModel(o.Models, *l.Model) == nil {
		return nil, locale.Pick(`Model "`+*l.Model+`" is not available for `+providerTitles[provider]+" on this machine",
			"Модель «"+*l.Model+"» недоступна для "+providerTitles[provider]+" на этой машине")
	}
	if l.Effort != nil && !slices.Contains(effortsFor(provider, o, l.Model), *l.Effort) {
		label := effortLabel(*l.Effort)
		var who *string
		if l.Model != nil {
			who = l.Model
		} else if o.CliDefault.Model != nil {
			who = o.CliDefault.Model
		}
		if who == nil {
			return nil, locale.Pick(`The default model does not support reasoning effort "`+label+`"`, "Модель по умолчанию не поддерживает глубину «"+label+"»")
		}
		return nil, locale.Pick("Model "+*who+` does not support reasoning effort "`+label+`"`, "Модель "+*who+" не поддерживает глубину «"+label+"»")
	}
	return l, ""
}

// keptLaunch is the launch on a model a conversation already runs on that ValidateLaunch refused: a listed model goes
// without the effort it does not take, one the CLI does not list goes as it is, by the id the CLI itself wrote, with an
// effort the CLI knows. nil when the id is none a command line may carry.
func (a *coreAgents) keptLaunch(provider, model string, effort any) *agents.Launch {
	if l, msg := a.ValidateLaunch(provider, model, nil); msg == "" {
		return l
	}
	if !agents.ModelIDRe.MatchString(model) {
		return nil
	}
	l := &agents.Launch{Model: &model}
	if e, ok := effort.(string); ok && (provider == agents.Claude && slices.Contains(claudeEfforts, e) ||
		provider != agents.Claude && agents.IsKnownEffort(e)) {
		l.Effort = &e
	}
	return l
}

// SelectOpusFirst chooses once on the target machine. Only availability can select the reserve: Claude Code not
// signed in, or the plan's 5-hour or weekly window at its limit (a signed-in machine out of Opus must not
// start a chat that only waits for the reset). A launch error or a budget refusal after the choice must not start a
// second chat or change the model.
func (a *coreAgents) SelectOpusFirst() (*agents.Launch, string) {
	cli := a.runtime().Claude
	if !cli.Installed {
		return nil, locale.Pick("Claude Code is required for both models", "Для обеих моделей нужен Claude Code")
	}
	if cli.LoggedIn && (a.claudeLimitReset == nil || a.claudeLimitReset(time.Now()) == 0) {
		if l, refusal := a.ValidateLaunch(agents.Claude, "opus", nil); refusal == "" {
			return l, ""
		}
	}
	const profile = "gpt"
	model := "gpt-6.2-sol"
	profiles := providers.Launcher{Store: a.profiles}
	via, ready, _, found := profiles.Lookup(profile)
	if found && ready && via == wire.ProviderClaude {
		if _, ok := profiles.Model(profile, model); ok {
			return &agents.Launch{Profile: profile, Model: &model}, ""
		}
	}
	return nil, locale.Pick("Neither Claude Opus nor GPT‑6.2 Sol is available on this machine",
		"На этой машине недоступны и Claude Opus, и GPT‑6.2 Sol")
}

// SelectPromptProvider chooses the first available provider for external prompt launches (/prompt) in strict order:
// Claude -> Antigravity (Neon) -> Codex. A provider is skipped if it is not installed, not signed in, or currently
// rate-limited in rate-limits.json.
func (a *coreAgents) SelectPromptProvider() (string, *agents.Launch, string) {
	rt := a.runtime()
	now := time.Now()
	nowUnix := float64(now.Unix())
	var claudeLimited, antigravityLimited, codexLimited bool
	if a.nativeDataDir != "" {
		windows := (&limits.Cache{File: filepath.Join(a.nativeDataDir, "rate-limits.json")}).Read()
		claudeLimited = limits.ExhaustedReset(windows["claude"], nowUnix) > 0
		antigravityLimited = limits.ExhaustedReset(windows["antigravity"], nowUnix) > 0
		codexLimited = limits.ExhaustedReset(windows["codex"], nowUnix) > 0
	}
	if a.claudeLimitReset != nil {
		claudeLimited = a.claudeLimitReset(now) > 0
	}

	if rt.Claude.Installed && rt.Claude.LoggedIn && !claudeLimited {
		return agents.Claude, nil, ""
	}
	if rt.Antigravity.Installed && rt.Antigravity.LoggedIn && !antigravityLimited {
		for _, m := range []string{"gemini-4-neon-medium", "gemini-4-neon-high", "gemini-4-neon"} {
			if l, refusal := a.ValidateLaunch(agents.Antigravity, m, nil); refusal == "" {
				return agents.Antigravity, l, ""
			}
		}
		return agents.Antigravity, nil, ""
	}
	if rt.Codex.Installed && rt.Codex.LoggedIn && !codexLimited {
		return agents.Codex, nil, ""
	}
	return "", nil, locale.Pick("Claude, Neon, and Codex are unavailable or at their limits on this machine",
		"На этой машине недоступны или исчерпаны лимиты Claude, Neon и Codex")
}

// SelectTier picks the first healthy provider/profile/model for a capability tier (fast, balanced, smart) using
// optional live overrides in model-tiers.json and automatic failover across Claude, GPT, GLM, Kimi, Gemini, and custom
// profiles.
func (a *coreAgents) SelectTier(rawTier string, readOnly bool, route string) (string, *agents.Launch, string) {
	tier, ok := providers.ParseModelTier(rawTier)
	if !ok {
		return "", nil, locale.Pick("Unknown model tier: "+rawTier, "Неизвестный класс модели: "+rawTier)
	}
	rt := a.runtime()
	profiles := providers.Launcher{Store: a.profiles}
	var cfgDirs []string
	if a.profiles != nil && a.profiles.Dir != "" {
		cfgDirs = append(cfgDirs, a.profiles.Dir, filepath.Join(filepath.Dir(a.profiles.Dir), "v2"))
	}
	cfg := providers.LoadModelTierConfig(cfgDirs...)
	now := float64(time.Now().Unix())
	var claudeLimited, codexLimited, antigravityLimited bool
	if a.nativeDataDir != "" {
		windows := (&limits.Cache{File: filepath.Join(a.nativeDataDir, "rate-limits.json")}).Read()
		claudeLimited = limits.ExhaustedReset(windows["claude"], now) > 0
		codexLimited = limits.ExhaustedReset(windows["codex"], now) > 0
		antigravityLimited = limits.ExhaustedReset(windows["antigravity"], now) > 0
		if route != "" {
			claudeLimited = limits.BackgroundReserved(windows["claude"], now)
		}
	}
	avail := providers.ModelTierAvailability{
		BackgroundRoute:        route,
		QwenPlanKey:            (route == "auto" || route == "fallback" || route == "qwen") && cfg.AllowBackgroundQwen && a.profiles.QwenPlanReady(),
		CodexRateLimited:       codexLimited,
		AntigravityRateLimited: antigravityLimited,
		ClaudeInstalled:        rt.Claude.Installed,
		ClaudeLoggedIn:         rt.Claude.LoggedIn && (route == "" || (rt.Claude.Subscription && !a.claudeOnKey())),
		ClaudeRateLimited:      claudeLimited,
		CodexInstalled:         rt.Codex.Installed,
		CodexLoggedIn:          rt.Codex.LoggedIn,
		AntigravityInstalled:   rt.Antigravity.Installed,
		AntigravityLoggedIn:    rt.Antigravity.LoggedIn,
		Presets:                providers.Presets(),
		ProfileReady: func(id string) bool {
			if a.profiles == nil {
				return false
			}
			_, ready, _, found := profiles.Lookup(id)
			return found && ready
		},
		ProfileModelOK: func(id, model string) bool {
			_, ok := profiles.Model(id, model)
			return ok
		},
	}
	entry, found := providers.ResolveModelTier(tier, cfg, avail, readOnly)
	if !found {
		return "", nil, "no_login: " + locale.Pick("No healthy model available for tier "+string(tier),
			"На этой машине нет доступной модели для класса "+string(tier))
	}
	provider := string(entry.Provider)
	if entry.Profile != "" {
		m := entry.Model
		l := &agents.Launch{Profile: entry.Profile, Model: &m, SubscriptionOnly: route != ""}
		if entry.Profile == providers.QwenPlanProfile {
			effort := "xhigh"
			l.Effort = &effort
		}
		return provider, l, ""
	}
	l, refusal := a.ValidateLaunch(provider, entry.Model, nil)
	if refusal != "" {
		return "", nil, refusal
	}
	return provider, l, ""
}

func (a *coreAgents) codexLine(workspaceID, resumeID string, launch *agents.Launch) (string, error) {
	if line, handled, err := a.codexDesktopLine(workspaceID, resumeID, false, launch); handled {
		return line, err
	}
	cfg, err := a.codexLauncherConfig(launch)
	if err != nil {
		return "", err
	}
	return cfg.LauncherLine(workspaceID, resumeID, launch)
}

// codexLauncherConfig is what a Codex launch line is built from: the launcher script as the pane runs it, and the
// profiles a launch may name.
func (a *coreAgents) codexLauncherConfig(launch *agents.Launch) (codex.LaunchConfig, error) {
	// Older platform launchers only forward model and effort. Keep their file
	// intact and use the matching runtime script for chats with modes.
	cfg := codex.LaunchConfig{LauncherScript: a.codexLauncher, Profiles: a.codexArgs.Profiles, InputSocket: a.codexArgs.InputSocket}
	if launch != nil && (launch.Permission != "" || launch.Fast) && a.launcherScript != nil {
		cfg.LauncherScript = filepath.Join(filepath.Dir(a.codexLauncher), "codex-launcher-modes.js")
		cfg.LauncherContent = codex.LauncherScript(*a.launcherScript)
		return cfg, nil
	}
	var err error
	cfg.LauncherContent, err = a.codexLauncherContent()
	return cfg, err
}

// codexLauncherContent is the Codex launcher script as the pane runs it.
func (a *coreAgents) codexLauncherContent() ([]byte, error) {
	content, err := os.ReadFile(a.codexLauncher)
	if err != nil && a.launcherScript != nil {
		content, err = codex.LauncherScript(*a.launcherScript), nil
	}
	if err != nil {
		return nil, errors.New("the Codex launcher " + a.codexLauncher + " is not written yet (a runtime in front of a previous one leaves it to that one, " +
			"or needs RUNTIME_SCRIPT_DATA_DIRS and RUNTIME_MCP_TOKEN_ENV to write it)")
	}
	return content, nil
}

// envSource is what goes before a whole command so the CLI starts with the keys, secrets and proxy a machine agent keeps
// in its env files; read at each launch, since they change while the runtime runs.
func (a *coreAgents) envSource(provider string) string {
	prefix := agents.EnvSourcePrefix(a.envDir, provider)
	// A running tmux server need not inherit the runtime's environment.
	// Keep an explicit setting from the pane or the agent's env files.
	if dir := os.Getenv(claudeTempEnv); provider == agents.Claude && dir != "" {
		prefix = strings.TrimSuffix(prefix, " set +a; ")
		if prefix == "" {
			prefix = "set -a;"
		}
		prefix += ` if [ -z "$CLAUDE_CODE_TMPDIR" ]; then CLAUDE_CODE_TMPDIR=` + agents.ShellQuote(dir) + "; fi; set +a; "
	}
	return prefix
}

// LaunchLine is the line that starts a new conversation, ready to be typed into a shell.
func (a *coreAgents) LaunchLine(provider, workspaceID string, launch *agents.Launch) (string, error) {
	var line string
	var err error
	switch provider {
	case agents.Codex:
		line, err = a.codexLine(workspaceID, "", launch)
	case agents.Antigravity:
		line, err = a.antigravityLine(workspaceID, "", launch, nil)
	case agents.Claude:
		line, err = a.claudeDesktopLine(workspaceID, "", launch, nil)
	default:
		return "", errors.New("unknown agent provider")
	}
	if err != nil {
		return "", err
	}
	return agents.ForAnyShell(a.envSource(provider) + line), nil
}

// resumeLine is the line that resumes a conversation, bare: the starter puts the variables of a start and the env files
// in front of it itself.
func (a *coreAgents) resumeLine(provider, sessionID, workspaceID string, launch *agents.Launch) (string, error) {
	switch provider {
	case agents.Codex:
		return a.codexLine(workspaceID, sessionID, launch)
	case agents.Antigravity:
		return a.antigravityLine(workspaceID, sessionID, launch, nil)
	case agents.Claude:
		return a.claudeDesktopLine(workspaceID, sessionID, launch, nil)
	default:
		return "", errors.New("unknown agent provider")
	}
}

// ForkLine is the line that starts the agent on a fork of a session: Codex's `fork`, Claude's `--fork-session`.
func (a *coreAgents) ForkLine(provider, sessionID, workspaceID string, launch *agents.Launch) (string, error) {
	if provider != agents.Claude && provider != agents.Codex {
		return "", errors.New("fork is not supported by this agent provider")
	}
	if provider == agents.Codex {
		if line, handled, err := a.codexDesktopLine(workspaceID, sessionID, true, launch); handled {
			return line, err
		}
		cfg, err := a.codexLauncherConfig(launch)
		if err != nil {
			return "", err
		}
		return cfg.ForkLauncherLine(workspaceID, sessionID, launch)
	}
	line, err := a.claudeDesktopLine(workspaceID, sessionID, launch, nil)
	if err != nil {
		return "", err
	}
	return line + " --fork-session", nil
}

// ResumeLine is the line that resumes a conversation, ready to be typed into a shell.
func (a *coreAgents) ResumeLine(provider, sessionID, workspaceID string, launch *agents.Launch) (string, error) {
	line, err := a.resumeLine(provider, sessionID, workspaceID, launch)
	if err != nil {
		return "", err
	}
	return agents.ForAnyShell(a.envSource(provider) + line), nil
}

func (a *coreAgents) launching() bool { return a.launchOn != nil && a.launchOn() && a.starter != nil }

// lines are the launch lines as the starter asks for them.
type lines struct{ a *coreAgents }

func (l lines) Launch(provider, workspaceID string, launch *agents.Launch, promptFiles []string) (string, error) {
	switch provider {
	case agents.Codex:
		return l.a.codexLine(workspaceID, "", launch)
	case agents.Antigravity:
		return l.a.antigravityLine(workspaceID, "", launch, promptFiles)
	case agents.Claude:
		return l.a.claudeDesktopLine(workspaceID, "", launch, promptFiles)
	default:
		return "", errors.New("unknown agent provider")
	}
}

func (l lines) Resume(provider, sessionID, workspaceID string, launch *agents.Launch) (string, error) {
	return l.a.resumeLine(provider, sessionID, workspaceID, launch)
}

func (l lines) Fork(provider, sessionID, workspaceID string, launch *agents.Launch) (string, error) {
	return l.a.ForkLine(provider, sessionID, workspaceID, launch)
}

func optionalText(v any) *string {
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}

// Start starts a conversation while the launch slice is on. A start that fails (the Codex launcher cannot be written,
// say) is a 500 whose body says why.
func (a *coreAgents) Start(r layoutapi.StartRequest) layoutapi.StartResult {
	if !a.launching() {
		return layoutapi.StartResult{Status: http.StatusServiceUnavailable, Body: errorJSON(locale.Pick("Could not start the agent: the runtime is starting", "Не удалось запустить агента: рантайм запускается"))}
	}
	res, err := a.starter.Start(launch.Options{Provider: r.Provider, WorkspaceID: r.WorkspaceID, Prompt: optionalText(r.Prompt),
		Launch: withAlwaysApps(r.Provider, r.Launch, a.alwaysApps), TabName: optionalText(r.TabName)})
	if err != nil {
		agent.Log("error", "core: the conversation did not start", agent.F{K: "provider", V: r.Provider}, agent.F{K: "error", V: err.Error()})
		return layoutapi.StartResult{Status: http.StatusInternalServerError,
			Body: errorJSON(locale.Pick("Could not start the agent: "+err.Error(), "Не удалось запустить агента: "+err.Error()))}
	}
	if res.OK {
		return layoutapi.StartResult{ConversationID: res.ConversationID()}
	}
	return layoutapi.StartResult{Status: res.Status, Body: jsvalue.Stringify(res.Body, "")}
}

// withAlwaysApps is the launch of a new tab with the apps on in every chat added: for the agents that take apps (Claude
// Code and Codex), and only when the request names none of its own (an explicit list is the caller's word).
func withAlwaysApps(provider string, l *agents.Launch, always func() []string) *agents.Launch {
	if (provider != "claude" && provider != "codex") || always == nil || (l != nil && len(l.Apps) > 0) {
		return l
	}
	ids := always()
	if len(ids) == 0 {
		return l
	}
	out := agents.Launch{}
	if l != nil {
		out = *l
	}
	out.Apps = append([]string(nil), ids...)
	return &out
}

// AutoResume resumes the agents that ran before a restart, while the launch slice is on.
func (a *coreAgents) AutoResume() {
	if a.launching() && a.resume != nil {
		a.resume()
	}
}

// errorJSON is {"error": text} as a body.
func errorJSON(text string) []byte {
	raw, _ := json.Marshal(errorBody(text))
	return raw
}

// agentEnvDir is where a machine agent keeps the env files its launches source (keys, secrets, the proxy).
func agentEnvDir(dataDir string) string {
	return env("AGENT_ENV_DIR", filepath.Join(dataDir, agents.EnvDirName))
}

// withAgentEnv is a process environment with the variables the machine agent's env files give a provider's CLI: the
// shared file's, then the provider's. The CLIs the runtime starts itself (a side chat, a title) have no shell line to
// source them in. Without env files it is the base as it was.
func withAgentEnv(base []string, dir, provider string) []string {
	if dir == "" {
		return base
	}
	merged := agentnet.NewEnvDir(dir).Merged(provider)
	if len(merged) == 0 {
		return base
	}
	names := slices.Sorted(maps.Keys(merged))
	out := slices.Clone(base)
	for _, name := range names {
		out = append(out, name+"="+merged[name])
	}
	return out
}

// budgetScript is the hub's limit hook for Codex: the script's path under a hub, "" otherwise (hooksetup.Config.Budget).
func budgetScript(dataDir string) string {
	if !hubMode() {
		return ""
	}
	return filepath.Join(dataDir, hooksetup.BudgetHookFile)
}

// firstOf is the first of the names, "" for none.
func firstOf(names []string) string {
	for _, n := range names {
		if n != "" {
			return n
		}
	}
	return ""
}
