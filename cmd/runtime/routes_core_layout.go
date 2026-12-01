package main

import (
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/apps"
	"github.com/ly-solutions/harnessly/internal/coreapi/layoutapi"
	"github.com/ly-solutions/harnessly/internal/delivery"
	"github.com/ly-solutions/harnessly/internal/design"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/integrations"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/paneauto"
	"github.com/ly-solutions/harnessly/internal/panel"
	"github.com/ly-solutions/harnessly/internal/status"
)

// The core's routes over layouts, workspaces, the CLIs' tabs and the pane's bridges (slice "core"; the GETs without
// side effects also under "core-shadow"). They use the core's one store, sync socket and pane intents.

// cliTokenFirst checks the cli-token the way the previous runtime's handlers did: the first token header present
// decides, whatever the others carry. An agent token of a chat with apps holds here as the cli-token does: these are
// the tabs and panes the agent's CLI opens.
func cliTokenFirst(dataDir string, headers []string) func(*http.Request) bool {
	tokens := &gate.CLIToken{DataDir: dataDir}
	return func(r *http.Request) bool {
		for _, h := range headers {
			vs, present := r.Header[http.CanonicalHeaderKey(strings.TrimSpace(h))]
			if !present {
				continue
			}
			if len(vs) == 0 {
				return false
			}
			_, ok := tokens.Accepts(vs[0])
			return ok
		}
		return false
	}
}

func panelTargets() panel.Targets {
	t := panel.Targets{
		StandDomain:       os.Getenv("RUNTIME_STAND_DOMAIN"),
		PortalHost:        os.Getenv("RUNTIME_DOCS_HOST"),
		ReaderHost:        os.Getenv("RUNTIME_PLATFORM_HOST"),
		ReaderPath:        env("RUNTIME_DOCS_READER_PATH", appBase()+"/docs/"),
		GitLabHosts:       splitList(os.Getenv("RUNTIME_GITLAB_HOSTS")),
		GitHubHost:        strings.TrimSpace(os.Getenv("RUNTIME_GITHUB_HOST")),
		TaskExamples:      os.Getenv("RUNTIME_TASK_EXAMPLES"),
		TrackerHosts:      splitList(os.Getenv("RUNTIME_TRACKER_HOSTS")),
		NativeConnections: pageFeatures(os.Getenv("RUNTIME_WEB_FEATURES"))["unified-connections"],
	}
	// The servers of an open install: documents and boards each on their own address.
	integ := integrations.FromEnv(os.Getenv)
	t.ArtifactsHost = hostOf(integ.ArtifactsURL)
	t.BoardsHost = hostOf(integ.BoardsURL)
	if re := os.Getenv("RUNTIME_TASK_KEY_RE"); re != "" {
		if compiled, err := regexp.Compile(re); err == nil {
			t.TaskKey = compiled
		} else {
			agent.Log("warn", "RUNTIME_TASK_KEY_RE does not compile", agent.F{K: "error", V: err.Error()})
		}
	}
	return t
}

// hostOf is the host[:port] of an origin, lower-cased; "" for none.
func hostOf(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Host)
}

// coreSyncHook is the sync socket as the routes use it.
type coreSyncHook struct{ c *core }

func (s coreSyncHook) Broadcast(e *jsvalue.Object) { s.c.sync.Broadcast(e) }
func (s coreSyncHook) ClientCount() int            { return s.c.sync.Hub.Count() }

// coreStatusHook is the tab keeper as the routes use it; nothing happens while the core is off.
type coreStatusHook struct{ c *core }

func optString(v any) status.Opt[string] {
	switch x := v.(type) {
	case nil:
		return status.Null[string]()
	case string:
		return status.Some(x)
	}
	return status.Null[string]()
}

func (s coreStatusHook) RegisterTab(tabID string, e layoutapi.TabEntry) {
	m := s.c.manager()
	if m == nil {
		return
	}
	entry := status.Entry{CliState: e.CliState, WorkspaceID: e.WorkspaceID, TabName: e.TabName, TmuxSession: e.TmuxSession,
		AgentSessionID: optString(e.AgentSessionID), LastEvent: status.Null[status.LastEvent]()}
	if e.PanelType != nil {
		entry.PanelType = optString(e.PanelType)
	}
	if e.AgentProviderID != "" {
		entry.AgentProviderID = status.Some(e.AgentProviderID)
	}
	m.RegisterTab(tabID, entry)
}

func (s coreStatusHook) RemoveTab(tabID string) {
	if m := s.c.manager(); m != nil {
		m.RemoveTab(tabID)
	}
}

func (s coreStatusHook) MarkAgentLaunch(tabID string, reset bool) {
	if m := s.c.manager(); m != nil {
		m.MarkAgentLaunch(tabID, reset)
	}
}

func (s coreStatusHook) HooksMissing(tabID string) bool {
	m := s.c.manager()
	return m != nil && m.HooksMissing(tabID)
}

func (s coreStatusHook) AgentTab(session string) string {
	if m := s.c.manager(); m != nil {
		return m.TabOfSession(session)
	}
	return ""
}

func (s coreStatusHook) Rescan() {
	if m := s.c.manager(); m != nil {
		m.Rescan()
	}
}

// layoutRoutes are the core's routes over layouts, workspaces and the CLIs' tabs.
func (c *core) layoutRoutes(f *gate.Gate, d deps) []gate.Route {
	deps := &layoutapi.Deps{
		Store:       c.store,
		Tmux:        layoutapi.FromTmux(c.cfg.Tmux),
		Status:      coreStatusHook{c},
		Agents:      c.agents,
		Sync:        coreSyncHook{c},
		Intents:     c.intents,
		Panel:       c.panel,
		Vault:       c.vault,
		Targets:     panelTargets(),
		Session:     d.SessionOK,
		CLIToken:    cliTokenFirst(d.DataDir, d.TokenHeaders),
		PlatformAPI: platformAPI,
		Home:        d.Home,
	}
	if c.agents == nil {
		deps.Agents = nil
	}
	deps.Delegate, deps.ChatTab = c.cliDelegate, c.chatTab
	access := workspaceAccess(d)
	deps.Browser = c.browserTool(d)
	deps.Deliver = func(path, title string) (delivery.Info, *delivery.Refusal) {
		info, refusal := delivery.Describe(access, path, title)
		if refusal == nil {
			keepDelivered(info)
		}
		return info, refusal
	}
	// "open design <id|path|title>" names a design of this machine's library.
	lib := designAPI(d).L
	deps.Targets.DesignRef = lib.RefOf
	// …and a file of a design opens the design on its board, whatever tab the agent named: the board goes
	// with the request (place); a design without pages of its own is also told by its live control.
	deps.Targets.DesignBoard = func(path string) (string, string) {
		ref, board := lib.BoardOfPath(path)
		if ref != "" && board != "" && !lib.HasPages(ref) {
			lib.QueueControl(ref, design.Control{Board: board})
		}
		return ref, boardPlace(lib, ref, board)
	}
	// `design panel … show` and `design claim` open the design in the chat's pane (and above it, by the intents' lift).
	designAPI(d).OpenPane = c.designOpenPane(lib)
	// A site comment that calls @harnessly goes into the chat the board is open beside.
	designAPI(d).TellChat = tellChat(peerLocal{c}.rt)
	// An address a connection or the documents provider reads opens in its tab, as the person's click does.
	deps.Targets.Resolve = linkResolver(connectionsFor(d), docsProviderOf(), deps.Targets)
	// "open app <id>[/<view>]" names a pane view of an installed app.
	appReg := apps.Open(d.DataDir)
	deps.Targets.AppRef = appReg.PaneRef
	// …and an app that waits for consent or is turned off says so instead of «no such app».
	deps.Targets.AppWhyNot = appReg.PaneWhyNot
	main, shadow := layoutapi.Routes(deps)
	routes := []gate.Route{{Slice: "core", Match: main.Match, Handler: main.Handler}}
	return append(routes, f.AsBodyRoutes(gate.BodyRoute{Slice: "core", Match: shadow.Match, Serve: shadow.Handler.ServeHTTP})...)
}

// sessionMaxAge is the page session's lifetime, the previous runtime's MAX_AGE.
const sessionMaxAge = 7 * 24 * time.Hour

// openOrToken: the API paths the previous runtime let in without a session (its proxy's open paths), and a request
// carrying the cli-token, are never asked for a session, so theirs is not refreshed either.
func openOrToken(cliToken func(*http.Request) bool) func(*http.Request, string) bool {
	open := []string{"/api/auth", "/api/install", "/api/cli/", "/api/status/hook", platformAPI + "/share-read/",
		platformAPI + "/design-public/", platformAPI + "/design/library/import", "/api/health", "/api/manifest"}
	return func(r *http.Request, p string) bool {
		for _, o := range open {
			if strings.HasPrefix(p, o) {
				return true
			}
		}
		return cliToken(r)
	}
}

// designOpenPane asks the pane of the chat a tmux session belongs to to show a design, as `open design` does: once
// within the repeat window, then the board is told to the page that opens. The intents' lift carries it to
// the chats above a delegated one.
func (c *core) designOpenPane(lib *design.Library) func(session, ref, board string) bool {
	return func(session, ref, board string) bool {
		if c.intents == nil {
			return false
		}
		tabID := coreStatusHook{c}.AgentTab(session)
		if tabID == "" {
			return false
		}
		// The board goes with the request (place): the pane's design viewer turns to it, pages of its own or not.
		// Auto: the agent works on the design, it did not ask to show it, so its tab goes behind with a dot and the
		// pane stays as the person left it; only `open` brings the pane out.
		cmd := panel.Command{Kind: "open", Tab: "design", Target: ref, Place: boardPlace(lib, ref, board), Auto: true}
		if paneauto.Repeated(c.intents, tabID, cmd, time.Now()) == "" {
			c.intents.Add(tabID, cmd.JSON())
			if c.sync != nil {
				c.sync.Broadcast(jsvalue.NewObject("type", "pane-intents", "tabId", tabID))
			}
		}
		if board != "" && !lib.HasPages(ref) {
			lib.QueueControl(ref, design.Control{Board: board})
		}
		return true
	}
}

// boardPlace is the board as the pane's design viewer opens it: its file (`Pay.dc.html`). An agent names a board by
// its title or key, and the viewer asked for a title shows «Такого макета нет».
func boardPlace(lib *design.Library, ref, board string) string {
	if board == "" {
		return ""
	}
	if file := lib.BoardFileOf(ref, board); file != "" {
		return file
	}
	return board
}
