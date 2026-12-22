package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/ly-solutions/harnessly/internal/agentlogin"
	"github.com/ly-solutions/harnessly/internal/agentnet"
	"github.com/ly-solutions/harnessly/internal/agents/antigravity"
	"github.com/ly-solutions/harnessly/internal/agents/claude"
	"github.com/ly-solutions/harnessly/internal/agents/codex"
	"github.com/ly-solutions/harnessly/internal/agents/install"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/preflight"
)

// The agent as a hub's machine: it dials the hub with its Ed25519 key, and the hub asks it protocol 2's operations. The
// closed cluster's operations (transcripts, state, automations…) are not served on such a link and nothing of them runs.

const (
	agentsEvery    = 5 * time.Minute
	preflightEvery = 30 * time.Minute
	switchPoll     = time.Second
	// The hub waits 15 s for most answers; these two say they may take longer.
	preflightTimeout = 20 * time.Second
	checkTimeout     = 25 * time.Second
	statusTimeout    = 40 * time.Second
	// apiKeyLimit bounds a key: real ones are ~100 characters.
	apiKeyLimit = 4096
	// The runtime is told what the policy says of the terminal this often, and this soon again after a try that failed
	// (it has not written its secret yet, or is restarting). A change of the policy tells it at once.
	runtimePolicyEvery = 15 * time.Second
	runtimePolicyRetry = 2 * time.Second
)

// hub is the state of a hub-mode agent.
type hub struct {
	// projects is the registry of the machine's projects as its runtime last told it (projects.go).
	projects projectsCache
	a        *Agent
	machine  *MachineFile
	policy   *PolicyStore
	audit    *Audit
	env      *agentnet.EnvDir
	proxies  *agentnet.Proxies
	budget   *budgetKeeper
	// environment is the hub's list of skills, MCP servers, repositories and documents (env.set).
	environment *envKeeper
	check       *agentnet.Checker
	shell       *preflight.Checker
	filter      *routeFilter
	// guests is an observe link's filter when it keeps the access to the machine's designs (AGENT_HUB_DESIGN=on): its
	// tunnels reach the guest read of a shared design only; guestPort is where they go.
	guests    *guestFilter
	guestPort int
	// observe: the hub only sees the machine. The agent runs its closed cluster's link as before, and the hub
	// link answers what can be read (hello, preflight, agents, spend) under a policy that allows nothing: no tunnel to the
	// runtime, no keys, env, logins or installs, no limits, and nothing of the cluster's tunnels is touched. The one
	// thing it takes is the hub's environment list (env.set), applied only into the link's own folder.
	observe bool
	// dir is the folder of the hub link's own files: the data folder, or the observe link's own folder.
	dir string
	// policyChanged wakes keepRuntimePolicy when the policy file changes.
	policyChanged chan struct{}
	// relink asks the live hub link to close and call again, so that a new `hello` tells the hub what changed (whether
	// this machine is set up by the list).
	relink chan struct{}
	// setupSaid is what the last `hello` offered of the setup (setupOffered at that time).
	setupSaid bool
	// relinkWait is the settle timer of a relink asked for (relinkSoon); nil when none is waiting.
	relinkWait *time.Timer

	// eval is the runner of the hub's evaluation runs (hubeval.go), made when first asked.
	eval evalState
	// jobs are the heavy jobs this machine runs for the hub as a builder (hubjobs.go).
	jobs jobsState

	// Set by start.
	ctx      context.Context
	installs *install.Manager
	logins   *agentlogin.Manager
	// usage is nil when the outbox could not be opened.
	usage *usage
	// metrics samples the machine's load for the hub; restarts serves runtime.restart.
	metrics  *sampler
	restarts *restarter

	// runsSent is the time of each run file as it was last sent to the hub (env.run).
	runsMu sync.Mutex
	// allowWritten is what environment-allow.json was last written with, its time aside (allowKnown: there is one).
	allowMu      sync.Mutex
	allowWritten hubproto.EnvAllow
	allowKnown   bool
	runsSent     map[string]time.Time

	mu        sync.Mutex
	checks    map[string]hubproto.ProviderCheck // the last provider check of each agent, for its status
	emitted   []hubproto.AgentStatus            // the statuses the hub was last told
	cliWarned bool                              // what is wrong in cli-logins.json was recorded
	revoked   bool

	// state is agent-link.json, for `harnessly-agent status`.
	stateMu sync.Mutex
	state   LinkState

	// bg counts the goroutines the link starts (loops, probes, refreshes): stop waits for them, so nothing writes into
	// the data folder after Run has returned.
	bg sync.WaitGroup

	// work is the chats' work the runtime said, for the hub (chatwork.go).
	work workCache
	// slot is the smart notice's open questions the runtime said, for the hub (noticeslot.go).
	slot slotCache
}

// hasSecret says whether a variable is in the environment the machine's chats start with: the agent's env files, or
// the agent's own environment, which the runtime's launches inherit.
func (h *hub) hasSecret(name string) bool {
	if v, ok := h.env.Get(agentnet.ScopeAll, name); ok && v != "" {
		return true
	}
	return os.Getenv(name) != ""
}

// goBG runs f on its own goroutine, counted in bg.
func (h *hub) goBG(f func()) {
	h.bg.Add(1)
	go func() {
		defer h.bg.Done()
		f()
	}()
}

func newHub(a *Agent, m *MachineFile, dir string, observe bool) *hub {
	cfg := a.cfg
	h := &hub{
		a:             a,
		machine:       m,
		observe:       observe,
		dir:           dir,
		policy:        NewPolicyStore(cfg.PolicyFile, cfg.Home, dir),
		audit:         NewAudit(filepath.Join(dir, "agent-audit.log")),
		env:           agentnet.NewEnvDir(cfg.EnvDir),
		budget:        newBudgetKeeper(dir),
		environment:   newEnvKeeper(dir),
		check:         &agentnet.Checker{},
		shell:         &preflight.Checker{Home: cfg.Home, Env: os.Environ()},
		checks:        map[string]hubproto.ProviderCheck{},
		policyChanged: make(chan struct{}, 1),
		relink:        make(chan struct{}, 1),
		state:         LinkState{PID: os.Getpid(), MachineID: m.MachineID, HubURL: m.HubURL, Version: cfg.Version, Docs: linkKeepsDocs(observe)},
	}
	h.environment.hasSecret = h.hasSecret
	h.environment.setupAllowed = h.setupAllowed
	h.environment.runnerAlive = h.runnerAlive
	h.proxies = agentnet.NewProxies(h.env)
	h.metrics = &sampler{sys: newSysReader(), path: diskPath(cfg), chats: h.chatsNow, now: time.Now}
	h.restarts = h.newRestarter()
	h.policy.OnPolicy = h.onPolicy
	h.policy.OnSwitch = h.onSwitch
	return h
}

// start brings up everything a hub link relies on. It returns when that is ready; the dial loop is separate.
func (h *hub) start(ctx context.Context) error {
	h.ctx = ctx
	cfg := h.a.cfg
	h.policy.Reload(true)
	h.writeSetupAllow()
	// An observe link changes nothing of the machine: the proxies stay as the cluster's runtime set them.
	if !h.observe {
		if err := h.proxies.Start(); err != nil {
			Log("warn", "proxy settings not restored", F{"error", err.Error()})
		}
	}
	// Tunnels to the runtime end at the filter, which asks the policy before anything reaches the runtime. An observe
	// link opens no tunnel, and the cluster's tunnels keep their own ports.
	if cfg.RuntimePort != 0 && !h.observe {
		h.filter = newRouteFilter(cfg.RuntimePort, h.machine.RuntimeBasePath, h.policy.Current, h.audit)
		if cfg.RuntimeSocket != "" {
			h.filter.proxy.Transport = runtimeSocketTransport(cfg.RuntimeSocket)
		}

		h.filter.protected = h.policy.ProtectedPaths
		h.filter.protectedTrees = func() []string {
			return append(h.policy.ProtectedPaths(), cfg.MachineFile, cfg.EnvDir,
				filepath.Join(h.dir, linkStateFile), h.audit.path, h.audit.path+".1")
		}
		h.filter.roots = []string{cfg.Home, cfg.WorkDir}
		h.filter.draining = h.restarts.Draining
		port, err := h.filter.Start()
		if err != nil {
			return fmt.Errorf("route filter: %w", err)
		}
		h.a.tunnels.runtimePort, h.a.tunnels.filesPort = port, 0
	}
	// An observe link that keeps the designs' access gets tunnels of its own, to the guest read only; the cluster's
	// tunnels are not touched.
	if cfg.RuntimePort != 0 && h.observe && os.Getenv(designOptIn) == "on" {
		h.guests = newGuestFilter(cfg.RuntimePort, h.machine.RuntimeBasePath, cfg.RuntimePlatformAPI, h.audit)
		port, err := h.guests.Start()
		if err != nil {
			return fmt.Errorf("guest filter: %w", err)
		}
		h.guestPort = port
	}
	h.installs = install.NewManager(ctx, install.Deps{
		Shell: h.shell, EnvDir: cfg.EnvDir, Home: cfg.Home, JobsDir: filepath.Join(h.dir, "agent-install"),
		Preflight: h.report,
		Check: func(ctx context.Context, provider string) hubproto.ProviderCheck {
			return h.checkProvider(ctx, provider, nil, true)
		},
		Emit: func(j hubproto.Job) { h.emit(hubproto.EventJob, "job", j) },
		Done: func(string, bool) { h.goBG(func() { h.refreshAgents(true) }) },
	})
	h.logins = agentlogin.New(ctx, agentlogin.Config{
		Shell: h.shell, EnvDir: cfg.EnvDir, Dir: filepath.Join(h.dir, "agent-login"), Version: cfg.Version,
		Status:      h.oneStatus,
		Console:     h.openConsole,
		ConsoleNote: h.noteConsole,
		Emit:        func(l hubproto.Login) { h.emit(hubproto.EventLogin, "login", l) },
		Finished:    func(string) { h.goBG(func() { h.refreshAgents(true) }) },
		CLI:         func(id string) (agentlogin.CLI, bool) { return agentlogin.FindCLI(h.clisFile(), id) },
	})
	h.goBG(func() {
		t := time.NewTicker(switchPoll)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				h.policy.Reload(false)
			}
		}
	})
	h.setLink(false, "dialling the hub")
	if cfg.RuntimePort != 0 && !h.observe {
		h.goBG(func() { h.keepRuntimePolicy(ctx) })
	}
	h.goBG(func() { every(ctx, linkStateEvery, false, h.heartbeat) })
	h.goBG(func() { every(ctx, agentsEvery, false, func() { h.refreshAgents(false) }) })
	h.goBG(func() { every(ctx, preflightEvery, false, h.sendPreflight) })
	h.goBG(func() { h.watchEnvSetup(ctx) })
	h.startUsage()
	h.startMetrics()
	h.startLimits()
	return nil
}

// stop runs after the link's context is done: the loops have returned or are about to.
func (h *hub) stop() {
	h.bg.Wait()
	h.restarts.Wait()
	h.stopUsage()
	_ = os.Remove(LinkStatePath(h.dir))
	if h.filter != nil {
		h.filter.Close()
	}
	if h.guests != nil {
		h.guests.Close()
	}
	if h.proxies != nil {
		h.proxies.Close()
	}
	if h.logins != nil {
		h.logins.Wait()
	}
	if h.installs != nil {
		h.installs.Wait()
	}
}

// observeSource is the policy's source an observe link reports: the hub shows it next to what it cannot do.
const observeSource = "observe-only: this machine is run by its own cluster, the hub sees it and changes nothing"

// current is the policy the hub link is under: the policy file's, and nothing at all on an observe link.
func (h *hub) current() hubproto.Policy {
	if h.observe {
		return closedPolicy(observeSource)
	}
	return h.policy.Current()
}

// hubLinks are the links of hubs.
func (h *hub) hubLinks() []*link {
	h.a.mu.Lock()
	defer h.a.mu.Unlock()
	var out []*link
	for l := range h.a.clients {
		if l.hub {
			out = append(out, l)
		}
	}
	return out
}

// emit sends an event of protocol 2 to the links that asked for it.
func (h *hub) emit(event, key string, value any) {
	frame, err := marshal(map[string]any{"event": event, key: value})
	if err != nil {
		Log("error", "event not encoded", F{"event", event}, F{"error", err.Error()})
		return
	}
	for _, l := range h.hubLinks() {
		if l.wants(event) {
			l.sendEvent(event, frame)
		}
	}
}

// emitHistory sends a frame of the chat replica (replica.go) to the hub links that asked for the chats, under the
// names of protocol 2 (hubproto.EventHistoryEvents, EventHistoryBackfill).
func (h *hub) emitHistory(ev any) {
	var name string
	var frame any
	// wait is how long a batch may wait for room in its window: live events never wait under the replica's lock
	// (their channel sends again from its ack), a page of the backfill waits on its own goroutine.
	var wait time.Duration
	switch e := ev.(type) {
	case evV2Events:
		name = hubproto.EventHistoryEvents
		frame = hubproto.HistoryEvents{Ch: e.Ch, Epoch: e.Epoch, FromSeq: e.FromSeq, Reset: e.Reset, Events: e.Events}
	case evV2Backfill:
		name = hubproto.EventHistoryBackfill
		frame = hubproto.HistoryBackfill{Ch: e.Ch, Events: e.Events}
		wait = replBackfillWait
	default:
		return
	}
	var links []*link
	for _, l := range h.hubLinks() {
		if l.wants(name) {
			links = append(links, l)
		}
	}
	if len(links) == 0 {
		return
	}
	raw, err := json.Marshal(frame)
	if err != nil {
		return
	}
	// A link the hub started batches on gets the frame as the batch of its kind; the others as the old event.
	old := links[:0:0]
	for _, l := range links {
		if o := l.repl.Load(); o.has(name) {
			o.push(name, raw, wait)
			continue
		}
		old = append(old, l)
	}
	links = old
	if len(links) == 0 {
		return
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil {
		return
	}
	body["event"], _ = json.Marshal(name)
	out, err := marshal(body)
	if err != nil {
		Log("error", "event not encoded", F{"event", name}, F{"error", err.Error()})
		return
	}
	for _, l := range links {
		l.sendText(out)
	}
}

// setLink records whether the link is up, and why not when it is not.
func (h *hub) setLink(linked bool, note string) {
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	now := time.Now()
	switch {
	case linked && !h.state.Linked:
		h.state.Since = now.UnixMilli()
	case !linked:
		h.state.Since = 0
	}
	h.state.Linked, h.state.Note = linked, note
	h.writeStateLocked(now)
}

// heartbeat tells `status` the agent is still there.
func (h *hub) heartbeat() {
	h.stateMu.Lock()
	defer h.stateMu.Unlock()
	h.writeStateLocked(time.Now())
}

func (h *hub) writeStateLocked(now time.Time) {
	h.state.UpdatedAt = now.UnixMilli()
	if err := WriteLinkState(LinkStatePath(h.dir), h.state); err != nil {
		Log("warn", "agent-link.json not written; `harnessly-agent status` cannot say if the machine is linked", F{"error", err.Error()})
	}
}

func (h *hub) linkUp(l *link) {
	h.setLink(true, "")
	h.audit.Record("link.up", true, nil)
	Log("info", "linked to the hub", F{"machine", h.machine.MachineID})
	h.goBG(h.sendPreflight)
	h.goBG(func() { h.refreshAgents(true) })
	h.usageAnnounce()
	if rev, _ := h.environment.Held(); rev > 0 {
		h.emit(hubproto.EventEnvState, "state", h.environment.State()) // how the held list went, for a hub that lost it
	}
	h.goBG(func() { h.shipRuns(true) }) // the runs of the last day, for a hub that lost them
	go h.tbotJoinLoop(l)                // ends with the link
}

func (h *hub) linkDown(l *link) {
	note := "the link to the hub closed"
	if h.policy.Disabled() {
		note = "switched off on this machine"
	}
	h.setLink(false, note)
	h.audit.Record("link.down", true, nil)
}

// onPolicy: the policy file changed. The hub is told, and what was open under a wider policy is closed.
func (h *hub) onPolicy(old, now hubproto.Policy) {
	if h.writeSetupAllow() { // a narrowing reaches the runtime at once, not at the watcher's next look
		h.setupChanged(false)
	}
	h.audit.Record("policy.changed", true, map[string]any{"policy": now})
	Log("info", "policy changed", F{"source", now.Source})
	if Narrowed(old, now) && !h.observe {
		if n := h.a.tunnels.DropAll(); n > 0 {
			Log("info", "tunnels closed by the narrower policy", F{"tunnels", n})
		}
	}
	h.emit(hubproto.EventPolicy, "policy", h.current())
	select {
	case h.policyChanged <- struct{}{}:
	default:
	}
}

// pushRuntimePolicy tells the runtime next door what the policy says of the terminal. The route filter in front of it
// refuses the routes of a terminal, but cannot see what a pane holds: a chat message typed into a pane whose agent has
// gone is read by a shell, and "!" starts the agent's own shell mode. With the terminal off the runtime refuses both
// (internal/chatguard), and it knows only because it is told here.
func (h *hub) pushRuntimePolicy() error {
	_, err := h.a.callRuntime(h.a.cfg.ConsoleAPI()+"/policy", map[string]bool{"terminal": h.policy.Current().Terminal})
	return err
}

// keepRuntimePolicy tells the runtime at start, when the policy changes and every runtimePolicyEvery, so that a runtime
// which restarted (and starts with the terminal off) hears it again within that time.
func (h *hub) keepRuntimePolicy(ctx context.Context) {
	failing := false
	for {
		wait := runtimePolicyEvery
		if err := h.pushRuntimePolicy(); err != nil {
			wait = runtimePolicyRetry
			if !failing {
				Log("warn", "the runtime was not told the terminal policy; it keeps the terminal off for chat until it is", F{"error", err.Error()})
			}
			failing = true
		} else if failing {
			Log("info", "the runtime was told the terminal policy")
			failing = false
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		case <-h.policyChanged:
		}
	}
}

// onSwitch: the kill switch moved. Switched off, the hub is told and the link goes; the dial loop waits for it to be on.
func (h *hub) onSwitch(off bool) {
	h.writeSetupAllow()
	h.audit.Record("killswitch", true, map[string]any{"off": off})
	if !off {
		Log("info", "the agent is switched on again")
		h.setLink(false, "dialling the hub")
		return
	}
	h.setLink(false, "switched off on this machine")
	Log("warn", "the agent is switched off on this machine, closing the hub link")
	if !h.observe {
		h.a.tunnels.DropAll()
	}
	h.emit(hubproto.EventPolicy, "policy", h.current())
	for _, l := range h.hubLinks() {
		go l.closeAfterFlush(websocket.StatusNormalClosure, "switched off on the machine")
	}
}

// hello is the answer to `hello`.
func (h *hub) hello() hubproto.Hello {
	a := h.a
	features := []string{}
	if a.cfg.RuntimePort != 0 && !h.observe {
		// Of the closed cluster's features only the tunnel is served to a hub.
		features = append(features, "tunnel")
	}
	features = append(features, hubproto.FeaturesV2...)
	if h.usage != nil {
		features = append(features, hubproto.FeatureUsage)
	}
	// The organization's rule for apps rides on env.set; the runtime reads it from the list's file.
	features = append(features, hubproto.FeatureEnvironment, hubproto.FeatureEnvAppsConsent, hubproto.FeatureEnvLinks, hubproto.FeatureEnvMark, hubproto.FeatureEnvInstallation, hubproto.FeatureEnvInstallPresets)
	// The runtime ships in the same release and does the setup; an own link takes it only under the policy's `setup`.
	offered := h.setupOffered()
	if offered {
		features = append(features, hubproto.OpGitAuthor)
		features = append(features, hubproto.FeatureEnvSetup, hubproto.FeatureEnvClaude, hubproto.FeatureEnvApps, hubproto.FeatureEnvPacks, hubproto.FeatureEnvProviders, hubproto.FeatureEnvProvidersV2,
			hubproto.FeatureEnvInstallChecks)
	}
	h.mu.Lock()
	h.setupSaid = offered
	h.mu.Unlock()
	if !h.observe {
		features = append(features, hubproto.FeatureBudget)
	}
	if h.metrics != nil {
		features = append(features, hubproto.FeatureMetrics)
	}
	if a.cfg.RuntimePort != 0 && !h.observe {
		features = append(features, hubproto.FeatureDrain)
	}
	if h.limitsServed() {
		features = append(features, hubproto.FeatureLimits)
	}
	if h.designServed() {
		features = append(features, hubproto.FeatureDesignAccess)
	}
	if h.historyServed() {
		features = append(features, hubproto.FeatureHistory)
	}
	features = append(features, hubproto.FeatureRepl)
	if h.sourcesServed(h.current()) {
		// The runtime of the same release runs the hub's managed connections.
		features = append(features, hubproto.FeatureSources)
	}
	if h.projectsServed() {
		features = append(features, hubproto.FeatureProjects)
	}
	if h.docsServed() {
		features = append(features, hubproto.FeatureDocs)
	}
	if h.evalServed() {
		features = append(features, hubproto.FeatureEvalRun)
	}
	if h.jobsServed() {
		features = append(features, hubproto.FeatureJobRun)
	}
	var hw *hubproto.Hardware
	if h.metrics != nil {
		hw = h.metrics.hardware(runtime.GOOS, runtime.GOARCH)
	}
	envRev, envHash := h.environment.Held()
	return hubproto.Hello{
		Protocol: hubproto.Version, AgentVersion: a.hello.AgentVersion, User: a.hello.User, Home: a.hello.Home,
		Hostname: a.hello.Hostname, Features: features, MachineID: h.machine.MachineID, OS: runtime.GOOS, Arch: runtime.GOARCH,
		Profile: h.machine.Profile, Policy: h.current(), BudgetVersion: h.budget.Version(), Hardware: hw,
		EnvRev: envRev, EnvHash: envHash,
	}
}

func (h *hub) report(ctx context.Context) hubproto.PreflightReport {
	return h.shell.Report(ctx, preflight.ReportOptions{WorkDir: h.a.cfg.WorkDir, HubURL: h.machine.HubURL})
}

func (h *hub) sendPreflight() {
	ctx, cancel := context.WithTimeout(h.ctx, preflightTimeout)
	defer cancel()
	h.emit(hubproto.EventPreflight, "report", h.report(ctx))
}

// checkProvider checks the network to a provider, through override if given, else the proxy the agent has. A check made
// with the machine's own settings is kept for the agent's status.
func (h *hub) checkProvider(ctx context.Context, provider string, override *agentnet.ProxyURL, save bool) hubproto.ProviderCheck {
	proxy := override
	if proxy == nil {
		if eff, ok := h.proxies.Effective(provider); ok {
			proxy = &eff
		}
	}
	res := h.check.Check(ctx, provider, proxy)
	if save {
		h.mu.Lock()
		h.checks[provider] = res
		h.mu.Unlock()
	}
	return res
}

// oneStatus is the status of an agent, with its last provider check.
func (h *hub) oneStatus(ctx context.Context, provider string) hubproto.AgentStatus {
	var st hubproto.AgentStatus
	switch provider {
	case hubproto.ProviderClaude:
		st = claude.Status(ctx, h.shell, h.a.cfg.EnvDir)
	case hubproto.ProviderCodex:
		st = codex.Status(ctx, h.shell, h.a.cfg.EnvDir)
	case hubproto.ProviderAntigravity:
		st = antigravity.Status(ctx, h.shell, h.a.cfg.EnvDir)
	default:
		if c, ok := agentlogin.FindCLI(h.clisFile(), provider); ok && !agentlogin.Reserved(provider) {
			return agentlogin.CLIStatus(ctx, h.shell, h.a.cfg.EnvDir, c)
		}
		return hubproto.AgentStatus{Provider: provider, Login: hubproto.LoginUnknown}
	}
	h.mu.Lock()
	if c, ok := h.checks[provider]; ok {
		cp := c
		st.Access = &cp
	}
	h.mu.Unlock()
	return st
}

// statuses are the agents' statuses, the providers looked at in parallel.
func (h *hub) statuses(ctx context.Context, providers []string) []hubproto.AgentStatus {
	if len(providers) == 0 {
		providers = append([]string{hubproto.ProviderClaude, hubproto.ProviderCodex}, h.cliIDs()...)
	}
	out := make([]hubproto.AgentStatus, len(providers))
	var wg sync.WaitGroup
	for i, p := range providers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = h.oneStatus(ctx, p)
		}()
	}
	wg.Wait()
	return out
}

// clisFile is the machine's description of its other CLIs to sign in (#58): AGENT_CLI_LOGINS_FILE, or cli-logins.json
// in the agent's data folder.
func (h *hub) clisFile() string {
	if p := os.Getenv("AGENT_CLI_LOGINS_FILE"); p != "" {
		return p
	}
	return filepath.Join(h.a.cfg.DataDir, agentlogin.CLIsFile)
}

// cliIDs are the CLIs the file describes now. What is wrong in it goes to the audit log once, by entry, without its
// commands.
func (h *hub) cliIDs() []string {
	list, bad := agentlogin.LoadCLIs(h.clisFile())
	if len(bad) > 0 {
		h.mu.Lock()
		warn := !h.cliWarned
		h.cliWarned = true
		h.mu.Unlock()
		if warn {
			why := make([]string, len(bad))
			for i, err := range bad {
				why[i] = err.Error()
			}
			h.audit.Record("cli-logins.load", false, map[string]any{"skipped": why})
		}
	}
	ids := make([]string, len(list))
	for i, c := range list {
		ids[i] = c.ID
	}
	return ids
}

// refreshAgents tells the hub the agents' statuses when they differ from what it was last told (always, with force).
func (h *hub) refreshAgents(force bool) {
	if len(h.hubLinks()) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(h.ctx, statusTimeout)
	defer cancel()
	now := h.statuses(ctx, nil)
	h.mu.Lock()
	same := reflect.DeepEqual(now, h.emitted)
	h.emitted = now
	h.mu.Unlock()
	if force || !same {
		h.emit(hubproto.EventAgents, "agents", now)
	}
}

// openConsole asks the runtime for a terminal tab running command, and says where the page shows it.
func (h *hub) openConsole(_ context.Context, _, command string) (string, error) {
	raw, err := h.a.callRuntime(h.a.cfg.ConsoleAPI()+"/terminal-tab", map[string]string{"command": command})
	if err != nil {
		return "", err
	}
	var tab struct {
		TabID string `json:"tabId"`
		URL   string `json:"url"`
	}
	if err := json.Unmarshal(raw, &tab); err != nil || tab.TabID == "" {
		return "", errors.New("the runtime did not open a terminal")
	}
	url := tab.URL
	if url == "" {
		url = "/?tab=" + tab.TabID
	}
	return h.machine.RuntimeBasePath + url, nil
}

// noteConsole tells the console page of an attempt where it stands, and whether the person cancelled it there. Only the
// state goes: the page learns nothing the CLI printed, and a failed note changes nothing about the login.
func (h *hub) noteConsole(_ context.Context, consoleURL, provider, state string, expiresAt int64) bool {
	i := strings.LastIndex(consoleURL, "/console/")
	if i < 0 {
		return false
	}
	label := provider
	switch provider {
	case hubproto.ProviderClaude:
		label = "Claude"
	case hubproto.ProviderCodex:
		label = "Codex"
	case hubproto.ProviderAntigravity:
		label = "Antigravity"
	default:
		if c, ok := agentlogin.FindCLI(h.clisFile(), provider); ok {
			label = c.Label
		}
	}
	raw, err := h.a.callRuntime(h.a.cfg.ConsoleAPI()+"/console-state", map[string]any{
		"tabId": strings.Trim(consoleURL[i+len("/console/"):], "/"), "state": state, "provider": provider, "label": label, "expiresAt": expiresAt})
	if err != nil {
		return false
	}
	var out struct {
		Cancelled bool `json:"cancelled"`
	}
	_ = json.Unmarshal(raw, &out)
	return out.Cancelled
}
