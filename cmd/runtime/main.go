// Command runtime is the per-person runtime on a machine, being moved here a slice at a time. It holds the runtime's
// port: what a slice switched on for this machine covers it answers itself, the rest goes to the previous runtime on
// an inner port.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/agentbrowser"
	"github.com/ly-solutions/harnessly/internal/agentbrowser/provision"
	browsertools "github.com/ly-solutions/harnessly/internal/agentbrowser/tools"
	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/agents/codex"
	"github.com/ly-solutions/harnessly/internal/apps"
	"github.com/ly-solutions/harnessly/internal/basepkg"
	"github.com/ly-solutions/harnessly/internal/delegation"
	"github.com/ly-solutions/harnessly/internal/design"
	"github.com/ly-solutions/harnessly/internal/designrec"
	"github.com/ly-solutions/harnessly/internal/docsreader"
	"github.com/ly-solutions/harnessly/internal/envsetup"
	"github.com/ly-solutions/harnessly/internal/extproviders"
	"github.com/ly-solutions/harnessly/internal/filestore"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/integrations"
	"github.com/ly-solutions/harnessly/internal/journal"
	"github.com/ly-solutions/harnessly/internal/limits"
	"github.com/ly-solutions/harnessly/internal/memlimit"
	"github.com/ly-solutions/harnessly/internal/preflight"
	"github.com/ly-solutions/harnessly/internal/providers"
	"github.com/ly-solutions/harnessly/internal/selfupdate"
	"github.com/ly-solutions/harnessly/internal/storelink"
	"github.com/ly-solutions/harnessly/internal/telemetry"
	"github.com/ly-solutions/harnessly/internal/terminal"
	"github.com/ly-solutions/harnessly/internal/tmux"
	"github.com/ly-solutions/harnessly/internal/updatecheck"
	"github.com/ly-solutions/harnessly/internal/wire"
)

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func fail(err error) {
	agent.Log("error", "runtime failed to start", agent.F{K: "error", V: err.Error()})
	os.Exit(1)
}

// inheritedEnv is the environment a tmux client of a terminal gets: the person's own variables, a known terminal type.
func inheritedEnv() []string {
	keep := map[string]bool{"HOME": true, "USER": true, "LOGNAME": true, "SHELL": true, "PATH": true, "LANG": true, "TMPDIR": true,
		"TMUX_TMPDIR": true, "SSH_AUTH_SOCK": true, "DISPLAY": true, "WAYLAND_DISPLAY": true, "XDG_RUNTIME_DIR": true, "TZ": true}
	out := []string{"TERM=xterm-256color", "COLORTERM=truecolor"}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if keep[k] || strings.HasPrefix(k, "LC_") {
			out = append(out, kv)
		}
	}
	return out
}

type terminalBridge struct {
	core *coreRef // the Enter clock and the layouts are the running core's
}

// coreRef is set once the core exists (it needs the terminal, which needs this bridge).
type coreRef struct{ c *core }

func (r *coreRef) running() *core {
	if r == nil || r.c == nil || r.c.manager() == nil {
		return nil
	}
	return r.c
}

func (b terminalBridge) ClaimPrompt(id, session, text string) bool {
	if c := b.core.running(); c != nil {
		if svc := c.promptService(); svc != nil {
			return svc.ClaimPrompt(id, session, text)
		}
	}
	// No core yet keeps nothing to compare with: the text is typed, as before there was a check.
	return true
}

func (b terminalBridge) PromptEnter(session string) {
	if c := b.core.running(); c != nil {
		if svc := c.promptService(); svc != nil {
			svc.PromptEnter(session)
		}
	}
}

func (b terminalBridge) ReconcileCwd(session string) {
	if c := b.core.running(); c != nil {
		_ = c.store.ReconcileTabCwd(session)
	}
}

func (b terminalBridge) TerminalOutput(session string, data []byte) {
	if c := b.core.running(); c != nil {
		if v := c.v2.Load(); v != nil {
			v.rt.TerminalOutput(session, data)
		}
	}
}

func isUpgrade(r *http.Request) bool { return strings.EqualFold(r.Header.Get("Upgrade"), "websocket") }

func pathIs(r *http.Request, p string) bool {
	return r.URL.Path == p || r.URL.Path == "/agents"+p
}

// runtimeGate is the assembled gate and what main must stop with it.
type runtimeGate struct {
	// agentCLIs runs the background loop of the agent CLIs and the model lists (agent_clis.go).
	agentCLIs func(ctx context.Context)
	// accounts keeps the API accounts in step with the person's other machines (profile_providers.go); nil where the
	// safe is not the hub's.
	accounts func(ctx context.Context)
	// connections, mcp and memory do the same for the connections (connections_sync.go), the MCP services (mcp_sync.go)
	// and the notes of the agents (memory_follow.go); nil where there is nothing to follow.
	connections func(ctx context.Context)
	mcp         func(ctx context.Context)
	memory      func(ctx context.Context)
	// settings does it for the settings of harnessly itself (settings_follow.go).
	settings func(ctx context.Context)
	// safeOwner notices that a machine whose safe was moved is another person's now.
	safeOwner func(ctx context.Context)
	*gate.Gate
	terms        *terminal.Server
	agentBrowser *agentbrowser.Manager
	core         *coreRef
	tmux         *tmux.Tmux
	home         string
	// update looks for a newer release; nil when this runtime does not.
	update *updatecheck.Checker
	// self keeps the programs of a machine a hub carries the hub's; nil for any other runtime.
	self *selfupdate.Updater
	// envSetup does the machine setup of the hub's environment list, one runner per link folder; none when it is off.
	envSetup []*envsetup.Runner
	// library is the folder of the Sinopia library, store the store it syncs with (nil: none, docs/hub/store.md).
	library func() string
	// kits is the folder of the UI kits (published versions), synced with the store's kits collection.
	kits func() string
	// revisions makes the store's revisions the Sinopia library's history.
	revisions func(design.Revisions)
	// pusher gives the library the way to put a project into the store at once.
	pusher func(design.StorePusher)
	// records is what the library says of its entities, watch calls fn on each change of it.
	records func() []filestore.Record
	watch   func(func()) func()
	covers  func(context.Context, *designrec.Syncer)
	// shareBlocked runs the apps' checks of the share trigger on a project; nil checks nothing.
	shareBlocked func(context.Context, string) bool
	store        *storelink.Link
}

// configFileOf is the runtime's config (the pair's secret, the person's settings).
func configFileOf(cfg gate.Config) string { return env("AGENT_CONFIG", cfg.DataDir+"/config.json") }

// build assembles the gate with every slice's routes; the environment names the product's values.
func build(cfg gate.Config) (*runtimeGate, error) {
	configFile := configFileOf(cfg)
	secret, err := agent.Config{SecretFile: os.Getenv("AGENT_SECRET_FILE"), ConfigFile: configFile}.LoadSecret()
	if err != nil {
		return nil, err
	}
	cookieName := env("RUNTIME_SESSION_COOKIE", "session-token")
	cli := &gate.CLIToken{DataDir: cfg.DataDir, Headers: gate.CLIHeaders(os.Getenv("RUNTIME_CLI_TOKEN_HEADERS"))}
	home, _ := os.UserHomeDir()
	nice, niceSet := os.LookupEnv("RUNTIME_AGENT_NICE")
	integ := integrations.FromEnv(os.Getenv)
	// Every pane learns where the runtime keeps its files (the harnessly command finds the runtime there); the services'
	// addresses and tokens come with them when boards or artifacts are configured.
	paneEnv := func(conversation string) []string {
		env := []string{"HARNESSLY_DATA_DIR=" + cfg.DataDir}
		// The machine's own documentation folders, so `harnessly docs add` writes where the /help page reads.
		if dirs := os.Getenv("HARNESSLY_DOCS_DIR"); dirs != "" {
			env = append(env, "HARNESSLY_DOCS_DIR="+dirs)
		}
		// The name (not the value) of the machine agent's loopback header: `harnessly docs publish` and `harnessly chat`
		// call the agent with the token of agent.json under it, and a deployment may rename it.
		if header := os.Getenv("RUNTIME_AGENT_TOKEN_HEADER"); header != "" {
			env = append(env, "RUNTIME_AGENT_TOKEN_HEADER="+header)
		}
		// The documents host, so `harnessly docs publish` prints the document's address (a card in the chat, a tab).
		if host := os.Getenv("RUNTIME_DOCS_HOST"); host != "" {
			env = append(env, "RUNTIME_DOCS_HOST="+host)
		}
		// Where the hub's documents are read, for a hub too old to answer a publish with the address.
		if reader := os.Getenv(docsreader.EnvReader); reader != "" {
			env = append(env, docsreader.EnvReader+"="+reader)
		}
		if linked := os.Getenv(docsreader.EnvLinked); linked != "" {
			env = append(env, docsreader.EnvLinked+"="+linked)
		}
		if integ.Enabled() {
			env = append(env, integ.AgentEnv(conversation)...)
		}
		return env
	}
	tm := tmux.NewConfig(tmux.Config{
		Names: tmux.Names{
			Socket:       env("RUNTIME_TMUX_SOCKET", "harnessly"),
			LegacySocket: os.Getenv("RUNTIME_TMUX_LEGACY_SOCKET"),
			Prefix:       env("RUNTIME_SESSION_PREFIX", "hs-"),
			LegacyPrefix: os.Getenv("RUNTIME_LEGACY_SESSION_PREFIX"),
		},
		ConfigFile:  tmuxConfigFile(cfg),
		PaneBinDir:  paneBinDir(home),
		PaneBinLast: basepkg.OwnBin(cfg.DataDir),
		Nice:        tmux.ParseNiceness(nice, niceSet),
		Home:        home,
		PaneEnv:     paneEnv,
	})
	// Without a previous runtime to write the Codex launcher, this one does, and needs a folder and a variable for it:
	// the environment's, else the defaults, so Codex works with no configuration.
	scriptDirs, tokenEnv := splitList(os.Getenv("RUNTIME_SCRIPT_DATA_DIRS")), os.Getenv("RUNTIME_MCP_TOKEN_ENV")
	if cfg.Standalone() {
		scriptDirs, tokenEnv = scriptDataDirs(cfg.DataDir, home), mcpTokenEnv()
	}
	ref := &coreRef{}
	terms := terminal.New(terminal.Config{
		Tmux: tm, Bridge: terminalBridge{core: ref}, Home: home, Env: inheritedEnv(),
	})
	tmuxNames = tm
	hooks := hookConfigFromEnv(configFile)
	// off the seal's list (internal/apps/seal.go), so no wall shows it.
	agents.SetLineDir(filepath.Join(cfg.DataDir, "launch-lines"))
	pusher := newSharedPusher(cfg.DataDir, hooks)
	ref.c = newCore(coreConfig{DataDir: cfg.DataDir, Home: home, Tmux: tm, Term: terms,
		MetaKey: os.Getenv("RUNTIME_TAB_META_KEY"), AgentHeader: os.Getenv("RUNTIME_AGENT_TOKEN_HEADER"),
		CodexbarBin: os.Getenv("RUNTIME_CODEXBAR_BIN"), CodexHome: limits.CodexHome(os.Getenv("CODEX_HOME"), home),
		Prompts: promptConfigFromEnv(cfg.DataDir),
		Hooks:   hooks,
		Push:    pusher,
		Agents: newCoreAgents(coreAgentsConfig{DataDir: cfg.DataDir, Home: home, ConfigFile: configFile,
			EnvDir:    agentEnvDir(cfg.DataDir),
			ClaudeDir: env("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude")), CodexDir: env("CODEX_HOME", filepath.Join(home, ".codex")),
			DefaultsKey: env("RUNTIME_LAUNCH_DEFAULTS_KEY", "launchDefaults"), Launcher: os.Getenv("RUNTIME_CLAUDE_LAUNCHER"),
			EditorScript: promptEditorScript(cfg.DataDir), HumanEditorVar: promptHumanEditorVar(),

			Port: listenPort(cfg.Listen), MCP: codex.MCP{Server: env("RUNTIME_MCP_SERVER", "harnessly"), TokenEnv: tokenEnv},
			MCPPath: env("RUNTIME_MCP_PATH", "/api/cli/preview/mcp"), ScriptDataDirs: scriptDirs,
			TokenHeaders: cli.Headers, SkillsPluginDir: skillsPluginDir(cfg.DataDir), PassServiceEnv: integ.Enabled(),
			SafePrompt:            true,
			CodexContainerSandbox: env("RUNTIME_CODEX_SANDBOX", "codex") == "container",
			CodexAppServer:        os.Getenv("RUNTIME_CODEX_APPSERVER")}),
		Launch:     launchConfigFromEnv(home, cfg.DataDir),
		Timeline:   timelineConfigFromEnv(cfg.DataDir),
		Standalone: cfg.Standalone()})
	if cfg.Standalone() {
		ref.c.cfg.WorkspacePrompts = workspacePrompts()
		ref.c.cfg.Telemetry = mismatchTelemetry(configFile)
		exportJournal(journal.Default(), ref.c.cfg.Telemetry)
	}

	// A page session: the cookie the cluster gateway (or the machine agent) signs with the pair's secret.
	session := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			c, err := r.Cookie(cookieName)
			if err != nil || agent.VerifySession(secret, c.Value, time.Now()) != nil {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			next(w, r)
		}
	}
	// The old runtime's own calls to what the Go runtime holds.
	internal := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !cli.OK(r) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			next(w, r)
		}
	}
	reply := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	var body struct {
		Session string `json:"session"`
		Cols    int    `json:"cols"`
		Rows    int    `json:"rows"`
	}
	decode := func(r *http.Request) (string, int, int) {
		b := body
		_ = json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096)).Decode(&b)
		return b.Session, b.Cols, b.Rows
	}

	routes := []gate.Route{
		{
			Slice: "terminal",
			Match: func(r *http.Request) bool {
				return pathIs(r, "/api/terminal") && isUpgrade(r)
			},
			Handler: session(terms.Handle),
		},
		{
			Match: func(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, "/internal/terminal/") },
			Handler: internal(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/internal/terminal/size":
					if cols, rows, ok := terms.Size(r.URL.Query().Get("session")); ok {
						reply(w, 200, map[string]int{"cols": cols, "rows": rows})
						return
					}
					reply(w, 404, map[string]string{"error": "no terminal of this session"})
				case "/internal/terminal/pause":
					s, _, _ := decode(r)
					if cols, rows, ok := terms.Pause(s); ok {
						reply(w, 200, map[string]int{"cols": cols, "rows": rows})
						return
					}
					reply(w, 409, map[string]string{"error": "no terminal of this session, or it is paused"})
				case "/internal/terminal/resume":
					s, _, _ := decode(r)
					terms.Resume(s)
					reply(w, 200, map[string]bool{"ok": true})
				case "/internal/terminal/resize":
					s, cols, rows := decode(r)
					terms.Resize(s, cols, rows)
					reply(w, 200, map[string]bool{"ok": true})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}),
		},
	}
	if ref.c.agents != nil && ref.c.agents.gpt != nil {
		// The relay the GPT proxy talks to: only that proxy, which holds this runtime's secret of it.
		ref.c.agents.gpt.FastPane = ref.c.gptFastPane(&paneSessions{})
		gptRelay := ref.c.agents.gpt.AccountRelay()
		routes = append(routes, gate.Route{
			Match:   func(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, providers.GPTRelayPath+"/") },
			Handler: gptRelay,
		})
		// The relay the same proxy reaches the OpenAI-compatible providers through, with their keys from the safe.
		routes = append(routes, gate.Route{
			Match:   func(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, providers.ExtRelayPath+"/") },
			Handler: extRelay(cfg.DataDir, ref.c.agents.gpt),
		})
	}
	if ref.c.agents != nil && ref.c.agents.router != nil {
		// The router a Claude Code chat on the auto profile talks to: only that chat, which holds the router's key.
		router := ref.c.agents.router
		routes = append(routes, gate.Route{
			Match:   func(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, providers.RouterPath+"/") },
			Handler: router,
		})
	}
	if ref.c.agents != nil && ref.c.agents.profiles != nil {
		// The relay a Codex chat on a vendor profile talks to (xAI): only the runtime's own CLIs, which hold its token.
		relays := providers.Relays(ref.c.agents.profiles, providers.RelayPrefix)
		routes = append(routes, gate.Route{
			Match:   func(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, providers.RelayPrefix+"/") },
			Handler: internal(relays.ServeHTTP),
		})
	}

	f, err := gate.New(cfg, routes...)
	if err != nil {
		return nil, err
	}
	f.Protect(watcherGuard(secret, cookieName))
	f.Protect(sessionWriteGuard(secret, cookieName, cli.OK))
	// With the launch slice on the core starts and resumes agents itself; off, the old runtime still does.
	ref.c.agents.launchOn = func() bool { return f.SliceOn("launch") }
	ref.c.sliceOn = f.SliceOn
	// Like the previous runtime's API, every request a Go route answers re-signs a session past half its age.
	f.RefreshSessions(gate.SessionRefresh{Secret: secret, Cookie: cookieName, MaxAge: sessionMaxAge,
		Skip: func(r *http.Request, p string) bool {
			// The old router answered a path it had no route for before asking for a session; v2 asks for one.
			return openOrToken(cliTokenFirst(cfg.DataDir, cli.Headers))(r, p) || !oldRouteMatches(r) && !wire.Matches(r)
		}})
	sessionOK := func(r *http.Request) bool {
		c, err := r.Cookie(cookieName)
		return err == nil && agent.VerifySession(secret, c.Value, time.Now()) == nil
	}
	// The old runtime's API lets in a page session or the runtime's cli-token, and refuses anyone else like this.
	apiRefusal := func(r *http.Request) (int, any, http.Header, bool) {
		if sessionOK(r) || cli.OK(r) {
			return 0, nil, nil, false
		}
		return http.StatusUnauthorized, map[string]string{"error": "Unauthorized"}, http.Header{"Content-Type": {"application/json"}}, true
	}
	d := deps{
		Home:          home,
		DataDir:       cfg.DataDir,
		ConfigFile:    configFile,
		Secret:        secret,
		WorkspaceRoot: env("RUNTIME_WORKSPACE_DIR", home),
		Tmux:          tm,
		TokenHeaders:  cli.Headers,
		CLI:           cli,
		SessionOK:     sessionOK,
		APIRefusal:    apiRefusal,
		MachineAgent:  machineAgent(secret, cookieName),
		Cookie:        cookieName,
		SignSession:   func() string { return agent.SignHS256(secret, "user", "", sessionMaxAge) },
		Tools:         preflight.Shared(home),
		UsageRefresh:  usageRefresh(),
		Upstream:      cfg.Upstream,
		Standalone:    cfg.Standalone(),
		SliceOn:       f.SliceOn,
		RuntimePort:   runtimePort(cfg),
		CoreRunning:   func() bool { return ref.running() != nil },
		Busy: func() int {
			if c := ref.running(); c != nil {
				if v := c.v2.Load(); v != nil && v.rt != nil {
					return v.rt.Busy()
				}
			}
			return 0
		},
		Answered: func(provider wire.Provider, since time.Time) bool {
			if c := ref.running(); c != nil {
				if v := c.v2.Load(); v != nil && v.rt != nil {
					return v.rt.Answered(provider, since)
				}
			}
			return false
		},
		MediaChat: func(ctx context.Context, chat, upload string) (string, bool) {
			if c := ref.running(); c != nil {
				if v := c.v2.Load(); v != nil && v.rt != nil {
					if rec, ok := v.rt.Record(chat); ok {
						return rec.Cwd, upload != "" && v.rt.HasAttachment(ctx, chat, upload)
					}
				}
			}
			return "", false
		},
		ReadChat: func(ctx context.Context, chat string) (string, error) {
			if c := ref.running(); c != nil {
				if v := c.v2.Load(); v != nil && v.rt != nil {
					rec, ok := v.rt.Record(chat)
					if !ok {
						return "", errors.New("no such chat")
					}
					snap, err := v.rt.Conversation(ctx, chat)
					if err != nil {
						return "", err
					}
					return delegation.Transcript(rec, snap, voiceReadTurns), nil
				}
			}
			return "", errors.New("the core is not running")
		},
		ChatWork: func() chatWork {
			if c := ref.running(); c != nil {
				if v := c.v2.Load(); v != nil && v.work != nil {
					return v
				}
			}
			return nil
		},
		GPTModelsChanged: func() {
			if st := codexLoginStore.Load(); st != nil {
				syncCodexLoginProfiles(st)
			}
			if ref.c.agents != nil && ref.c.agents.gpt != nil {
				ref.c.agents.gpt.RefreshModels()
			}
		},
		MachineKit: &machineKitRef{},
		FirstWorkspace: func() error {
			c := ref.running()
			if c == nil {
				return errors.New("the core is not running")
			}
			_, err := c.store.CreateWorkspace(env("RUNTIME_WORKSPACE_DIR", home), env("RUNTIME_FIRST_WORKSPACE_NAME", "Workspace"), "")
			return err
		},
		Claims: func(r *http.Request) map[string]any {
			c, err := r.Cookie(cookieName)
			if err != nil {
				return nil
			}
			claims, _ := agent.VerifiedPayload(secret, c.Value, time.Now())
			return claims
		},
	}
	browserConfig := agentbrowser.ConfigFromEnv(cfg.DataDir)
	browserProfiles := agentbrowser.OpenProfiles(cfg.DataDir, browserConfig.CDP)
	browserAccess := agentbrowser.NewProfileAccess(browserProfiles, func(id string) (agentbrowser.ConversationIdentity, bool) {
		v := ref.c.v2.Load()
		if v == nil {
			return agentbrowser.ConversationIdentity{}, false
		}
		rec, ok := v.rt.Record(id)
		if !ok {
			return agentbrowser.ConversationIdentity{}, false
		}
		identity := agentbrowser.ConversationIdentity{Title: rec.Title}
		if rec.ProjectID != nil {
			identity.Project = *rec.ProjectID
			if project, found := v.rt.Project(*rec.ProjectID); found {
				identity.ProjectName = project.Name
			}
		}
		return identity, true
	})
	browserConfig.ProfileOf = browserAccess.ProfileOf
	browserConfig.LookupProfile = browserProfiles.Lookup
	// The person's Settings toggle, or a deployment that already runs Chrome without its sandbox (the container image
	// sets RUNTIME_BROWSER_CHROME_ARGS=--no-sandbox, as docs/deploy.md promises for the agent browser too).
	envNoSandbox := provision.EnvNoSandbox()
	browserConfig.NoSandbox = func() bool { return envNoSandbox || browserProfiles.NoSandbox() }
	agentBrowser := agentbrowser.New(browserConfig)
	// Hosts left by the previous runtime: of another build they are replaced on the next use, with RUNTIME_BROWSER=off
	// they are closed now.
	go agentBrowser.Sweep(context.Background())
	browserAccess.Manager = agentBrowser
	d.BrowserTools = &browsertools.Service{Manager: agentBrowser, Access: browserAccess, Desktop: desktopDevice(d.DataDir, false)}
	configureBrowserSecrets(d, ref.c)
	f.Add(agentBrowserLoginRoutes(d, browserAccess)...)
	f.Add(retiredAgentBrowserDesktopRoute())
	if ref.c.agents != nil {
		d.ClaudeLive = ref.c.agents.options.ClaudeLive
	}
	ref.c.v2d = &d
	d.RefreshMachine = func() {
		if v := ref.c.v2.Load(); v != nil && v.machine != nil {
			go v.machine.refresh()
		}
	}
	f.Add(agentBrowserProfileRoutes(d, browserAccess, func(id string) bool {
		v := ref.c.v2.Load()
		if v == nil {
			return false
		}
		_, ok := v.rt.Project(id)
		return ok
	})...)
	f.Add(agentBrowserRoutes(d, agentBrowser, func(id string) bool {
		v := ref.c.v2.Load()
		if v == nil {
			return false
		}
		_, ok := v.rt.Record(id)
		return ok
	})...)
	f.Add(ref.c.routes(func(r *http.Request) bool { return sessionOK(r) || cli.OK(r) }, cli.OK)...)
	f.Add(ref.c.promptRoutes(sessionOK, apiRefusal)...)
	f.Add(ref.c.launchRoutes(f, d, d.MachineAgent)...)
	f.Add(ref.c.layoutRoutes(f, d)...)
	f.Add(ref.c.checkpointRoutes(f, d)...)
	f.Add(ref.c.hookRoutes(cliTokenFirst(cfg.DataDir, cli.Headers), apiRefusal)...)
	f.Add(ref.c.budgetRoutes(cliTokenFirst(cfg.DataDir, cli.Headers))...)
	f.Add(ref.c.timelineSocketRoutes(sessionOK)...)
	f.Add(ref.c.timelineRoutes(f, d)...)
	f.Add(ref.c.transcriptRoutes(f, d)...)
	f.Add(ref.c.designRoutes(f, d, pusher)...)
	startDesign(f, d)
	// The core runs when its slice is on.
	ref.c.resumeAtStart.Store(f.SliceOn("core"))
	if f.SliceOn("core") {
		go ref.c.start()
	}
	f.Add(hubRoutes(d)...)
	f.Add(f.AsRoutes(machineSliceRoutes(d, cfg.Listen, cfg.Upstream, pusher, hooks, func() string {
		if !f.SliceOn("core") {
			return ""
		}
		return ref.c.chatsState()
	})...)...)
	f.Add(voiceRoutes(d)...)
	// Before the JSON routes: the GET stream of the apps' MCP server shares the MCP route's path.
	f.Add(appToolStreamRoutes(d)...)
	for _, group := range routeGroups {
		f.Add(f.AsRoutes(group(d)...)...)
	}
	for _, group := range bodyRouteGroups {
		f.Add(f.AsBodyRoutes(group(d)...)...)
	}
	f.Add(designHomeRoutes(f)...)
	f.Add(indexSearchRoutes(d, f)...)
	f.Add(designRecordsRoutes()...)
	settingsStore := stateSettings(d) // the one writer of the settings files in this process
	f.Add(f.AsRoutes(stateRoutes(d, settingsStore, ref.c.agents.ValidateLaunch)...)...)
	f.Add(f.AsRoutes(ref.c.stateCoreRoutes(d)...)...)
	f.Add(unshadowed(f, append(automationRoutes(d, settingsStore), ref.c.browserTabRoutes(d)...))...)
	f.Add(integrationRoutes(d, integ)...)
	f.Add(docsRoutes(d, integ)...)
	f.Add(docShareRoutes(d, ref.c)...)
	f.Add(docsPublishRoutes(d, func(session string) string { id, _ := convOf(ref.c, session); return id })...)
	f.Add(githubRoutes(d, githubFromEnv())...)
	f.Add(peerRoutes(d, ref.c)...)
	f.Add(builderRoutes(d)...)
	f.Add(memoryRoutes(d)...)
	f.Add(personSyncRoutes(d)...)
	f.Add(safeMoveRoutes(d)...)
	f.Add(routinesRoutes(d)...)
	f.Add(devicesRoutes(d)...)
	f.Add(ref.c.desktopModeRoute(d))
	f.Add(ref.c.desktopSleepMoveRoute(d))
	checker, checkOn := newUpdateChecker(cfg.Standalone())
	self := newSelfUpdater(cfg.DataDir)
	f.Add(updateRoutes(d, checker, checkOn, self)...)
	f.Add(limitsRefreshRoute(d), codexResetsRoute(d, newResetNews()))
	f.Add(machineCheckRoutes(d, self)...)
	f.Add(agentCLIRoutes(d)...)
	f.Add(connectRoutes(d, func(session string) string {
		for _, t := range ref.c.store.WorkspaceTabs() {
			if t.Tab.String("sessionName") == session {
				return t.Tab.String("cwd")
			}
		}
		return ""
	}, connectChats{
		record: func(conv string) (wire.Conversation, bool) {
			if v := ref.c.v2.Load(); v != nil {
				return v.rt.Record(conv)
			}
			return wire.Conversation{}, false
		},
		convOf: func(session string) string {
			if v := ref.c.v2.Load(); v != nil {
				return v.rt.ConvOfSession(session)
			}
			return ""
		},
		relaunch: func(ctx context.Context, conv string) error {
			v := ref.c.v2.Load()
			if v == nil {
				return errors.New("чаты ещё не готовы")
			}
			return v.rt.Relaunch(ctx, conv)
		},
	})...)
	if launchEnvUndeclared(os.Getenv, os.LookupEnv) {
		agent.Log("warn", "the reserved launch variables of this deployment are not set: a provider's launch is checked against harnessly's own only",
			agent.F{K: "variable", V: extproviders.ReservedPrefixesEnv})
	}
	f.Add(moveRoutes(d)...)
	f.Add(selftestRoutes(d)...)
	startKeeper(d)
	f.Add(notifyBotRoutes(d)...)
	f.Add(hubEnvRoutes(d)...)
	f.Add(askRoutes(d, ref.c)...)
	f.Add(secretRoutes(d, ref.c)...)
	f.Add(extProviderRoutes(d)...)
	f.Add(codexLoginRoutes(d)...)
	f.Add(chatgptRoutes(d)...)
	f.Add(assistantRoutes(d)...)
	f.Add(voiceLiveRoutes(d)...)
	f.Add(voiceEditRoutes(d)...)
	f.Add(voiceRouteRoutes(d)...)
	f.Add(spaceDirRoutes(d)...)
	f.Add(inboxTriageRoutes(d, ref.c.agents.gpt)...)
	f.Add(dotFilterRoutes(d)...)
	f.Add(inboxNoticeRoutes(d, inboxPusher(d))...)
	f.Add(localRoutes(d, cfg.Listen)...)
	f.Add(backgroundRoutes(d)...)
	f.Add(searchRoutes(d)...)
	f.Add(uiAgentRoutes(d)...)
	f.Add(sideWidgetRoutes(d)...)
	f.Add(mcpUICardRoutes(d)...)
	f.Add(folderSuggestRoutes(d)...)
	f.Add(sideWidgetCLIRoutes(d)...)
	f.Add(settingsCtlRoutes(d, ref.c)...)
	setupRunners := envSetupRunners(d, os.Getenv("AGENT_HUB_OBSERVE_FILE"), cfg.Version)
	// The organization's rule for apps comes with the hub's list (apps_consent_policy.go).
	appsPolicy := newAppsConsentPolicy(hubLinkDirs(d.DataDir, os.Getenv("AGENT_HUB_OBSERVE_FILE")))
	apps.Open(d.DataDir).SetConsentPolicy(appsPolicy.On)
	apps.Open(d.DataDir).SetOrgOff(appsPolicy.AppOff)
	f.Add(envSetupRoutes(d, setupRunners)...)
	f.Add(basepkgRoutes(d)...)
	f.Add(connectionRoutes(d)...)
	f.Add(cliConnectionRoutes(d)...)
	f.Add(connectorRoutes(d, ref.c)...)
	f.Add(mcpRoutes(d, ref.c)...)
	f.Add(journalRoutes(d)...)
	f.Add(uiEventRoutes(d, func() *telemetry.Queue { return ref.c.cfg.Telemetry })...)
	f.Add(appRoutes(d, ref.c)...)
	f.Add(v2Routes(d, ref.c)...)
	if w := webConfigFromEnv(cfg.Standalone()); w != nil {
		conns := connectionsFor(d)
		w.connHosts = func() []string { return connectionHosts(conns) }
		f.Add(gate.Route{Match: w.matches, Handler: w.handler()})
	}
	if cfg.Standalone() {
		f.SetFallback(standaloneFallback(func(r *http.Request) bool { return sessionOK(r) || cli.OK(r) }))
	} else {
		// The old runtime behind the gate does not get an install socket, or a socket of anyone without a session.
		f.Add(upstreamGuard(func(r *http.Request) bool { return sessionOK(r) || cli.OK(r) }, previewOf(d).proxy.Matches))
	}
	rg := &runtimeGate{Gate: f, terms: terms, agentBrowser: agentBrowser, core: ref, tmux: tm, home: home, self: self,
		envSetup: setupRunners, library: func() string { return designAPI(d).L.Root() },
		kits:      func() string { return designAPI(d).L.KitsDir() },
		revisions: func(r design.Revisions) { designAPI(d).L.UseRevisions(r) },
		pusher:    func(p design.StorePusher) { designAPI(d).L.UseStorePusher(p) },
		records:   func() []filestore.Record { return libraryRecords(d) }, watch: watchLibrary(d), covers: pushCovers(d),
		shareBlocked: func(ctx context.Context, project string) bool {
			g := designAPI(d).ShareGate
			return g != nil && g(ctx, project) != nil
		}}
	rg.agentCLIs = func(ctx context.Context) { runAgentCLIs(ctx, d) }
	// Both wait while the safe is not the hub's: the installation may turn it on while the runtime works (hub_defaults.go).
	rg.accounts = accountSyncFor(d).shared.Run
	rg.connections = connectionsFor(d).Run
	rg.mcp = mcpFor(d).Run
	rg.safeOwner = safeMoverFor(d).watchOwner
	if m := memoryFor(d); m != nil {
		rg.memory = m.run
	}
	rg.settings = settingsFollowFor(d).sync.Run
	if checkOn {
		rg.update = checker
	}
	return rg, nil
}

// runtimePort is the port the previous runtime reported as its own: its inner one in front of it, the gate's alone.
func runtimePort(cfg gate.Config) int {
	if cfg.Standalone() {
		return portOf(cfg.Listen)
	}
	return portOf(cfg.Upstream)
}

// runtimeMemory is the runtime's soft memory limit: what it keeps is a fraction of what reading transcripts and
// screens throws away, and a machine full of agents has no memory to lend to garbage. A forty-eighth of the machine
// (half a gigabyte of 24), never under 384 MiB nor over 2 GiB, and under a unit's cap when the unit has one.
var runtimeMemory = memlimit.Policy{CapShare: 0.7, MachineDiv: 48, Min: 384 << 20, Max: 2 << 30}

func main() {
	if ran, err := subcommand(os.Args[1:]); ran {
		if err != nil {
			fail(err)
		}
		return
	}
	memlimit.Apply(runtimeMemory)
	cfg, err := gate.LoadConfig()
	if err != nil {
		fail(err)
	}
	ownToolsOnPath(cfg.DataDir)
	// The apps' permissions, off unless RUNTIME_APPS_PERMISSIONS=on (internal/apps permissions.go).
	apps.PermissionsFromEnv()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	profileOnSignal(filepath.Join(cfg.DataDir, "debug"), cpuProfileFor)
	if err := run(ctx, cfg); err != nil {
		fail(err)
	}
}

// run serves the gate until ctx ends. Standalone, it first does what the old runtime did on start (the lock, the config
// and the agents' files) and undoes it on the way out.
func run(ctx context.Context, cfg gate.Config) error {
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	var machineListener net.Listener
	if path := os.Getenv("RUNTIME_DESKTOP_SOCKET"); path != "" {
		if !cfg.Standalone() || !listensOnLoopback(cfg.Listen) {
			return errors.New("desktop runtime requires standalone mode and a loopback listener for CLI hooks")
		}
		machineListener, err = desktopRuntimeListener(path)
		if err != nil {
			return err
		}
		defer machineListener.Close()
	}
	// The hub's word goes over the environment first (hub_links.go): the agents' skills, written next, and the routes read it.
	links := newHubLinks(hubLinkDirs(cfg.DataDir, os.Getenv("AGENT_HUB_OBSERVE_FILE")))
	links.apply()
	var alone *standalone
	standaloneSlots = nil
	if cfg.Standalone() {
		standaloneSlots = listenPreviewSlots(cfg.Listen, portOf(cfg.Listen), cfg.DataDir)
		if portOf(cfg.Listen) == 0 {
			cfg.Listen = ln.Addr().String()
		}
		if alone, err = standaloneStart(cfg, configFileOf(cfg), port); err != nil {
			_ = ln.Close()
			standaloneSlots.close()
			return err
		}
		defer alone.stop()
		alone.files(port, nil)
	}
	// The journal first: the routes built next write to it.
	if jl := openJournal(cfg.DataDir); jl != nil {
		defer jl.Close()
	}
	telemetryMode := "cluster"
	if cfg.Standalone() {
		telemetryMode = "standalone"
	}
	startProductTelemetry(ctx, cfg.DataDir, journal.Default(), telemetryMode)
	startObservability(ctx, journal.Default())
	// What the installation declared for its machines (hub_defaults.go), also before the routes are built.
	startHubDefaults(ctx, cfg.DataDir)
	webHubOn := webFromHubOn()
	webHubDir := useWebFromHub(cfg.DataDir) // before build: the page is set up there
	f, err := build(cfg)
	if err != nil {
		_ = ln.Close()
		standaloneSlots.close()
		return err
	}
	// A word of the hub that comes later reaches the agents too: the next chat reads the prompts and skills written anew.
	if cfg.Standalone() {
		links.changed = func() {
			provisionAgentSkills(cfg.DataDir)
			f.core.c.renewWorkspacePrompts()
		}
	}
	go links.watch(ctx, hubLinksEvery)
	defer watchTmux(ctx, f.tmux).Stop()
	defer f.agentBrowser.Close()
	defer f.core.c.v2d.BrowserTools.Close()
	if alone != nil {
		f.tmux.ApplyConfig("")
		go alone.cleanUp(f.home, env("RUNTIME_UPLOADS_DIR", filepath.Join(cfg.DataDir, "uploads")))
	}
	f.startUpdateCheck(ctx)
	startWebFromHub(ctx, cfg.DataDir, webHubDir, webHubOn)
	defer f.startEnvSetup(ctx)()
	go watchAppsConsent(ctx, apps.Open(cfg.DataDir), appsPolicyEvery)
	defer f.startStore(ctx, cfg)()
	go watchBasepkg(ctx, cfg.DataDir)
	// The agent CLIs and the model lists keep themselves up to date.
	if f.agentCLIs != nil {
		go f.agentCLIs(ctx)
	}
	for _, follow := range []func(context.Context){f.accounts, f.connections, f.mcp, f.memory, f.settings, f.safeOwner} {
		if follow != nil {
			go follow(ctx)
		}
	}
	// The proxy of a GPT switch left on, and of the providers whose chats still run, comes up again.
	if a := f.core.c.agents; a != nil && a.gpt != nil {
		a.gpt.Resume()
		a.gpt.ResumeAccounts()
		defer a.gpt.Close()
	}
	terms := f.terms
	var confined http.Handler = confineAgentToken(&gate.CLIToken{DataDir: cfg.DataDir, Headers: gate.CLIHeaders(os.Getenv("RUNTIME_CLI_TOKEN_HEADERS"))}, f)
	confined = platformAlias(platformAPI, confined)
	// Every request of the runtime passes the journal: a failure, a change or a slow read is a line of it.
	confined = journal.HTTP(confined, journal.HTTPOptions{Quiet: journalQuiet})
	handler := confined
	if cfg.Standalone() {
		handler = standaloneSlots.mount(apiAlias(appBase(), confined))
		standaloneSlots.serve(ctx)
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		t := time.NewTicker(cfg.CountEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				f.LogCounts()
			}
		}
	}()
	agent.Log("info", "runtime gate listening", agent.F{K: "listen", V: ln.Addr().String()}, agent.F{K: "upstream", V: cfg.Upstream},
		agent.F{K: "standalone", V: cfg.Standalone()}, agent.F{K: "version", V: cfg.Version})
	errc := make(chan error, 2)
	go func() { errc <- srv.Serve(ln) }()
	var machineServer *http.Server
	if machineListener != nil {
		machineServer = &http.Server{Handler: desktopRuntimeHandler(handler, port), ReadHeaderTimeout: 10 * time.Second}
		defer machineServer.Close()
		go func() { errc <- machineServer.Serve(machineListener) }()
	}

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		agent.Log("info", "shutting down")
		f.LogCounts()
		selfKeeper.stop()
		terms.Shutdown()
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
		f.core.c.stop()
		closeVoiceEngines()
	}
	return nil
}

// usageRefresh is RUNTIME_USAGE_REFRESH: a duration, 2 minutes when unset, 0 when "off" or not a duration.
func usageRefresh() time.Duration {
	v := env("RUNTIME_USAGE_REFRESH", "2m")
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return 0
	}
	return d
}
