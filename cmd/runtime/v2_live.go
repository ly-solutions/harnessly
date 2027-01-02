package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ly-solutions/harnessly/internal/apps"
	"github.com/ly-solutions/harnessly/internal/fileplace"
	"github.com/ly-solutions/harnessly/internal/history"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/agentbrowser"
	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/agents/codex"
	"github.com/ly-solutions/harnessly/internal/catalog"
	"github.com/ly-solutions/harnessly/internal/chatmove"
	"github.com/ly-solutions/harnessly/internal/chatwork"
	"github.com/ly-solutions/harnessly/internal/codexaccounts"
	"github.com/ly-solutions/harnessly/internal/convo"
	"github.com/ly-solutions/harnessly/internal/delegation"
	"github.com/ly-solutions/harnessly/internal/design"
	"github.com/ly-solutions/harnessly/internal/handoff"
	"github.com/ly-solutions/harnessly/internal/launch"
	"github.com/ly-solutions/harnessly/internal/limits"
	"github.com/ly-solutions/harnessly/internal/livesession"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/machine"
	"github.com/ly-solutions/harnessly/internal/msgindex"
	"github.com/ly-solutions/harnessly/internal/notebooks"
	"github.com/ly-solutions/harnessly/internal/outbox"
	"github.com/ly-solutions/harnessly/internal/paneauto"
	"github.com/ly-solutions/harnessly/internal/preflight"
	"github.com/ly-solutions/harnessly/internal/prompts"
	"github.com/ly-solutions/harnessly/internal/providers"
	"github.com/ly-solutions/harnessly/internal/safego"
	"github.com/ly-solutions/harnessly/internal/sessionmeta"
	"github.com/ly-solutions/harnessly/internal/shots"
	"github.com/ly-solutions/harnessly/internal/sources"
	"github.com/ly-solutions/harnessly/internal/state"
	"github.com/ly-solutions/harnessly/internal/tmux"
	"github.com/ly-solutions/harnessly/internal/voice"
	"github.com/ly-solutions/harnessly/internal/wire"
	"github.com/ly-solutions/harnessly/internal/workflows"
)

// v2Features are what a live runtime announces: what its conversations do.
var v2Features = []wire.Feature{wire.FeatureQueue, wire.FeatureSteer, wire.FeatureQuestions, wire.FeaturePermissions, wire.FeatureBackground, wire.FeatureModel}

// v2Live is the v2 of a running core: the conversations' actors (internal/convo) on the machine's tmux and processes,
// served over the socket, the commands and the pages of internal/wire. It lives and dies with the core, beside the
// keeper: the keeper still reports the tabs to the Legacy pages, the actors serve v2, and one pane is typed into by
// one of them at a time (typist's lock).
//
// Nothing of what the pages wait for goes through the keeper's lock or through a tmux call: the socket, the commands
// and the pages answer from the actors and the hub; the sync below runs on a goroutine of its own.
type v2Live struct {
	selections *fileplace.Store
	c          *core
	d          deps
	hub        *wire.Hub
	rt         *convo.Runtime
	srv        *wire.Server
	machine    *liveMachine
	tm         *v2Tmux
	starter    *v2Launcher
	terms      *v2Terminals // nil when the core has no terminal server
	notebooks  *notebooks.Manager
	designly   *v2Designly // nil when the core cannot start agents
	// delegation is the agents' delegation of chats to other agents (v2_delegate.go).
	delegation *delegation.Service
	// resume is the move service when the chats' resume snapshots are on (chat_resume.go), else nil.
	resume *chatmove.Service
	// profiles keeps the keys of the backend profiles (Kimi, GLM, Grok) in <DataDir>/providers.
	profiles *providers.Store
	// work registers the chats' work in git (chat_work.go).
	work *chatwork.Observer
	// live are the chats' live sessions (v2_live_session.go); nil when the runtime cannot run them.
	live *livesession.Manager

	ready    atomic.Bool
	settled  atomic.Bool // the first take-over of the tabs and projects is done (chats_ready.go)
	kick     chan struct{}
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	attached map[string]attachedAs // only the sync loop touches it
	// ses finds an agent's session by its id; finding are the conversations whose session is being looked up now
	// (v2_transcript.go).
	ses     *v2Sessions
	finding sync.Map // conversation → *transcriptLookup
	findCtx context.Context
	heads   launch.Headlines // the transcripts' titles, as Legacy reads them

	// Hooks and transcript hints that arrive while a launch is still writing layout.json (before rt.Attach binds the
	// tmux session to its conversation) are held here and replayed right after Attach.
	earlyMu    sync.Mutex
	earlyHooks map[string][]earlyHook
	earlyMeta  map[string]earlyMetaEntry
}

type attachedAs struct{ transcript, agentSession string }

type earlyHook struct {
	ev agents.Event
	at time.Time
}

type earlyMetaEntry struct {
	attachedAs
	at time.Time
}

const (
	earlyHookTTL    = 2 * time.Minute
	earlyHookMaxLen = 16
)

func newV2Live(d deps, c *core) *v2Live {
	v := &v2Live{c: c, d: d, kick: make(chan struct{}, 1), attached: map[string]attachedAs{}}
	handoffs, err := handoff.NewArtifactStore(d.DataDir)
	if err != nil {
		agent.Log("warn", "v2: handoff artifacts are unavailable", agent.F{K: "error", V: err.Error()})
	} else {
		handoffs.Written = wakeMove
	}
	version := env("AGENT_VERSION", agent.BuildVersion)
	features := slices.Clone(v2Features)
	if !agentbrowser.ConfigFromEnv(d.DataDir).Off {
		features = append(features, wire.FeatureAgentBrowser)
	}
	if c.cfg.Term != nil && c.cfg.Tmux != nil {
		features = append(features, wire.FeatureTerminal)
	}
	if c.launcher != nil && c.agents != nil {
		features = append(features, wire.FeatureDesignly)
	}
	// The Machine tool reads what the machine slice looks at the machine with; it is up a moment after the start.
	features = append(features, wire.FeatureMachine)
	// The Apps screen says for each app whether this machine reads it, so it is always offered.
	features = append(features, wire.FeatureApps, wire.FeatureAppsHub)
	// A chat keeps how the person left its window (conversation.view), so another device opens it the same way.
	features = append(features, wire.FeatureChatView)
	// The Settings screen reads the agent CLIs' files of this machine, which are there to read or to make.
	features = append(features, wire.FeatureSettings)
	// The composers' drafts are kept here for every device of the person (draft.set, drafts.json).
	features = append(features, wire.FeatureDrafts)
	// The queue's messages can be put in another order (queue.move).
	features = append(features, wire.FeatureQueueMove)
	// A prompt from Harnessly Desktop names its device aside (send.desktop), and the chat's hooks tell the agent.
	features = append(features, wire.FeatureDesktopOrigin)
	// A chat's terminal can be stopped (terminal.stop), and idle ones stop by themselves (runtime-settings): tmux's.
	if c.cfg.Tmux != nil {
		features = append(features, wire.FeatureTerminalStop)
		// A rewind stops the terminal before it forks the transcript, and the next message resumes the new session.
		features = append(features, wire.FeatureRewind)
	}
	// A conversation can be forked, merged back and handed to another agent: the agents are started here.
	if c.launcher != nil && c.agents != nil {
		features = append(features, wire.FeatureFork, wire.FeatureHandoff)
		if c.cfg.Tmux != nil {
			features = append(features, wire.FeatureModelSwitch, wire.FeatureModelTransfer)
		}
	}
	// A chat held on its usage limit goes on at the reset, and one a restart cut short goes on (runtime-settings).
	features = append(features, wire.FeatureAutoContinue)
	// What a chat made (docs, boards, designs) is read off its transcript: GET .../made.
	features = append(features, wire.FeatureMade)
	// A snapshot after an entry carries the turns from that entry's on: the page may open a chat from the cluster's copy.
	features = append(features, wire.FeatureSnapshotAfter)
	// Dictation is announced when this machine is set up for it at start: ffmpeg and the recognition service's socket.
	// a socket set for the machine (RUNTIME_VOICE_SOCKET) counts before it is there; the service starts with
	// the machine beside the runtime, and a runtime that looked first went the whole day without a microphone.
	var dictation *voice.Server
	voiceOff := ""
	if dv := newVoice(d.DataDir); dv.Available() || (os.Getenv("RUNTIME_VOICE_SOCKET") != "" && dv.Decodes()) {
		dictation = dv
		features = append(features, wire.FeatureVoice)
	} else {
		voiceOff = voiceOffReason(dv)
	}
	v.profiles = &providers.Store{Dir: filepath.Join(d.DataDir, "providers"), Logins: profileLogins(d.Home)}
	if c.agents != nil && c.agents.profiles != nil {
		// One store for the launch lines and the pages: a key saved on a page is the one the next launch reads.
		v.profiles = c.agents.profiles
	}
	shareProviders(d.DataDir, v.profiles)
	// The providers the person added by API start Claude Code chats too: their keys and secret variables come from the
	// machine's safe, and the profiles follow the registry.
	extSvc := extProvidersFor(d)
	v.profiles.Safe = profileSecrets(extSvc)
	moveVendorKeys(extSvc, v.profiles)
	syncExtProfiles(extSvc, v.profiles)
	sweepKeyCopies(extSvc, v.profiles)
	// The other sign-ins of the Codex CLI start Codex chats in their own homes.
	codexLogins := &codexaccounts.Store{Dir: d.DataDir, Main: providers.CodexHome(d.Home)}
	codexLoginStore.Store(codexLogins)
	syncCodexLoginProfiles(codexLogins)
	codexHub := &codexLoginFlows{store: codexLogins}
	if c.agents != nil {
		codexHub.proxy = c.agents.gpt
		// Extra Codex account presets are registered only now (syncCodexLoginProfiles above), so ResumeAccounts in
		// main.go ran before they existed. Resume any previously used account proxy on its saved port now.
		if c.agents.gpt != nil {
			c.agents.gpt.ResumeAccounts()
		}
	}
	codexLoginHub.Store(codexHub)
	v.machine = newLiveMachine(v2Machine, version, features, d.DataDir, func() int { return v.rt.Busy() }, c.preflight, c.v2Models)
	v.machine.machine.Runtime.VoiceOff = voiceOff
	v.machine.catalog = c.v2Catalog
	v.machine.offers = profileOffers(v.profiles)
	apps.Open(d.DataDir).OnChange(v.machine.appsChanged)
	followExtProviders(d.DataDir, extSvc, v.profiles, v.machine.republishProfiles)
	if c.agents != nil {
		v.machine.skip = c.agents.claude.SkipPermissions
		v.machine.codexConfig = filepath.Join(d.Home, ".codex", "config.toml")
		v.machine.claudeSettings = filepath.Join(env("CLAUDE_CONFIG_DIR", filepath.Join(d.Home, ".claude")), "settings.json")
	}
	v.hub = wire.NewHub(v.machine)
	v.tm = &v2Tmux{tm: c.cfg.Tmux, term: c.cfg.Term, guard: chatGuard, nativeOwns: c.nativePaneOwner}
	v.starter = &v2Launcher{v: v}
	uploads := &wire.Uploads{Dir: filepath.Join(d.DataDir, "v2", "uploads"), Limits: wire.DefaultLimits}
	ses := newV2Sessions(d.Home, func() map[string]string { return v.rt.AttachedSessions() })
	v.ses = ses
	publisher := autoOpenPublisher{hub: v.hub, watch: v.newPaneWatcher()}
	v.liftIntents()
	if d.BrowserTools != nil {
		publisher.browser = d.BrowserTools.Access
	}
	// The terminals are stopped by tmux and /proc; without tmux there is nothing to stop.
	runtimeSettings := runtimeSettingsFor(d.DataDir)
	idleFloor, pressureFloor := sleepFloors(c.cfg.Hooks.Sleep)
	var terminals convo.Terminals
	if c.cfg.Tmux != nil {
		terminals = newV2Stopper(v, c.cfg.Tmux)
	}
	// The search index is a cache of the transcripts: one that cannot be opened leaves the runtime without message search.
	// It is read behind the start (it holds every transcript's text, hundreds of megabytes on a busy machine).
	index := msgindex.OpenLater(filepath.Join(d.DataDir, "v2", "search"), func(err error) {
		agent.Log("warn", "v2: message search is off", agent.F{K: "error", V: err.Error()})
	})
	var digest func(ctx context.Context, conv string, budget int) (wire.ChatDigest, error)
	if index != nil {
		digest = func(ctx context.Context, conv string, budget int) (wire.ChatDigest, error) {
			return v.rt.ChatDigest(ctx, conv, budget)
		}
	}
	moveStore := openMoveStore(d)
	titler := newV2Titler(os.Getenv("RUNTIME_SIDE_CHAT_CONFIG"), agentEnvDir(d.DataDir))
	plan := &v2ComputerPlan{dataDir: d.DataDir, home: d.Home, runtimeFile: os.Getenv("RUNTIME_SIDE_CHAT_CONFIG"), envDir: agentEnvDir(d.DataDir)}
	if c.agents != nil && c.agents.codexArgs.Profiles != nil {
		plan.profiles = c.agents.codexArgs.Profiles
	}
	summarizer := newV2Summarizer(titler, filepath.Join(d.DataDir, "v2", "turn-summaries"))
	summarizer.models = v.machine.modelsOf
	summarizer.plan = plan
	small := newV2Small(plan, v.machine.modelsOf)
	small.hintsRunner = bgRunnerFor(d)
	small.spare = planSpare(c.limits.Read, profileCacheFor(d.DataDir).Read)
	var noticesRT atomic.Pointer[convo.Runtime]
	notices := newChatNotices(c, &noticesRT)
	var projects atomic.Pointer[projectsFeed]
	v.rt = convo.New(convo.Deps{DesktopMark: desktopMarker(d.DataDir), PersonOf: design.PersonIn, ProjectsChanged: func(list []wire.Project) { projects.Load().changed(); memoryProjects(list) }, Notify: notices.notice, Moves: moveStore, Index: index, Digest: digest, ExportDir: filepath.Join(d.DataDir, "v2", "chat-exports"), AgentSession: ses.Find, AgentSessionForPoll: ses.findForPoll, SessionAccount: noteSessionAccount(d.DataDir, v.profiles), MachineID: v2Machine, Publisher: publisher, Machine: v.tm, Launcher: v.starter, Input: inputsOf(c), Handoffs: handoffs,
		Uploads: v2Uploads{up: uploads, hub: hubUploads}, Refs: v2Refs{v}, Store: convo.NewStore(filepath.Join(d.DataDir, "v2")), Log: v2Log{}, Limits: wire.DefaultLimits, Models: v.machine.modelsOf, Background: v2Background{reader: c.bg, flows: &workflows.Reader{}}, Meta: &sessionmeta.Reader{Index: c.transcripts}, Transcripts: c.transcripts, Shots: &shots.Reader{Index: c.transcripts}, PictureRoots: []string{shots.ScratchRoot(), uploadsDir(d), uploads.Dir, imagesDir(d), mediaDir(d), codexImagesDir(d), antigravityBrainDir(d)}, Titler: small.Title, AutoTitles: func() bool { return runtimeSettings.RuntimeSettings().AutoTitles != wire.Off }, SessionName: codexSessionName(d.Home), Spare: small.spare, NextPrompt: func() wire.NextPromptMode { return runtimeSettings.RuntimeSettings().NextPrompt }, Suggester: small.Suggest, Secret: looksSecret, Summarizer: turnSummarizer(d.DataDir, summarizer.Summarize), SummaryModel: func() *wire.NoticeSummaryModel { return runtimeSettings.RuntimeSettings().NoticeSummary }, Closer: v2Closer{v}, DefaultCwd: d.WorkspaceRoot, FolderGone: folderGone,
		Terminals: terminals, IdleStop: func() time.Duration { return runtimeSettings.RuntimeSettings().IdleStop.After() },
		IdleFloor: idleFloor, MemoryShort: memoryShort, PressureStop: pressureFloor, LegacyLife: !sessionOwnerOn(os.Getenv),
		TerminalOff: chatGuard.Off,
		PaneLinks:   paneLinks(os.Getenv),
		AppsOK:      appsOK(apps.Open(d.DataDir)),
		AppsLive:    liveAppsOf.changeIsLive,
		AlwaysApps:  alwaysApps(apps.Open(d.DataDir)),
		Rewinder:    v2Rewinder{c},
		Window: v2Window(&history.Stats{Dir: filepath.Join(d.DataDir, "session-stats")}, func(sid string) (int64, int64) {
			if c.agents != nil && c.agents.agyInput != nil {
				return c.agents.agyInput.Window(sid)
			}
			return 0, 0
		}),
		Cost:    v2Cost(&history.Stats{Dir: filepath.Join(d.DataDir, "session-stats")}),
		Compact: v2Compact(agentFiles(d.Home), filepath.Join(env("CODEX_HOME", filepath.Join(d.Home, ".codex")), "config.toml")),
		AutoContinue: func() (bool, bool) {
			s := runtimeSettings.RuntimeSettings()
			return s.LimitContinue != wire.Off, s.RestartContinue != wire.Off
		},
		Profiles: providers.Launcher{Store: v.profiles},
		LimitReset: func(p wire.Provider, profile string, now time.Time) wire.Ms {
			return wire.Ms(limits.ExhaustedReset(c.planLimits(p, profile), float64(now.Unix())) * 1000)
		}})
	noticesRT.Store(v.rt)
	feed := newProjectsFeed(v.rt.ProjectList, d.DataDir, os.Getenv("RUNTIME_AGENT_TOKEN_HEADER"))
	projects.Store(feed)
	go feed.run()
	memoryProjects(v.rt.ProjectList())
	if c.agents != nil && c.agents.codexInput != nil {
		c.agents.codexInput.rt.Store(v.rt)
	}
	if c.agents != nil && c.agents.agyInput != nil {
		v.wireAgyInput(c.agents.agyInput)
	}
	v.delegation = newDelegation(v, runtimeSettings)
	if v.starter != nil && os.Getenv("RUNTIME_DELEGATE_FULL_CONTEXT") != "1" {
		v.starter.lean = v.delegation.Lean
	}
	v.srv = v2Server(d, v.hub, v.rt, v.machine, features, false)
	v.srv.Uploads = uploads
	v.work = newChatWork(v)
	v.srv.Work = v.work.Reg
	// The smart notice's open questions go to the hub too.
	v.srv.Slot = newSlotFeed(noticeSlot)
	if terminals != nil {
		// What the page saves goes into the journal of the settings' changes.
		v.srv.RuntimeSettings = journaledRuntimeSettings{inner: runtimeSettings, dataDir: d.DataDir}
	}
	v.srv.Sessions = ses.List
	if dictation != nil {
		v.srv.Voice = v2Voice(dictation)
	}
	sc := &v2SideChat{record: v.rt.Record, home: d.Home, runtimeFile: os.Getenv("RUNTIME_SIDE_CHAT_CONFIG"), envDir: agentEnvDir(d.DataDir)}
	if c.cfg.Tmux != nil {
		sc.cwdOf = func(session string) string { return machine.SessionDir(c.cfg.Tmux, session) }
	}
	v.srv.SideChat = sc.Serve
	plan.record = v.rt.Record
	v.srv.ComputerPlan = plan.Serve
	if c.agents != nil {
		checker := c.agents.checker
		v.live = newLiveSessions(v, plan, c.agents.codexArgs.MCP.URL, func(p wire.Provider) bool {
			if checker == nil {
				return false
			}
			res := checker.Runtime()
			switch p {
			case wire.ProviderClaude:
				return res.Claude.LoggedIn
			case wire.ProviderCodex:
				return res.Codex.LoggedIn
			}
			return false
		})
		v.srv.ComputerLive = v.serveComputerLive
	}
	if c.launcher != nil && c.agents != nil {
		if svc := newV2Move(d, v.rt, v.machine, moveStore); svc != nil {
			if svc.Resume = newChatResume(d); svc.Resume != nil {
				v.resume = svc
			}
			v.srv.Move = svc.Handler()
		}
	}
	v.srv.HandoffDraft = (&v2Handoff{rt: v.rt, runtimeFile: os.Getenv("RUNTIME_SIDE_CHAT_CONFIG")}).Draft
	// The start page's pane browses the machine's own place without a chat (wire.HomeConv).
	place := homeRecord(homePlace(d), v.rt.Record)
	v2f := &v2Files{record: place, touched: v.rt.Touched, delivered: v.rt.Delivered, access: workspaceAccess(d),
		own: []string{d.Home, d.WorkspaceRoot}}
	if c.cfg.Tmux != nil && c.intents != nil {
		v2f.asked = func(conv, path string) bool {
			tab, err := legacyTabOf(v.rt.Record, c.cfg.Tmux.ParseSessionName, conv)
			return err == nil && tab.TabID != "" && paneauto.AskedFile(c.intents, tab.TabID, path)
		}
	}
	v.srv.Files = v2f
	v.notebooks = notebooks.New()
	v.srv.Notebook = (&v2Notebooks{files: v2f, kernels: v.notebooks}).Serve
	v.srv.Download = v2f.ServeDownload
	v.srv.GitSide = v2f.ServeGitSide
	v.srv.FindText = v2f.ServeSearch
	v.srv.EntryOp = v2f.ServeEntryOp
	v.srv.Tasks = v.planTasks
	if terminals != nil {
		v.srv.Rewind = v.rt
	}
	if index != nil {
		v.srv.Search = v.rt.SearchMessages
		v.srv.Digest = v.rt.ChatDigest
		v.srv.Glance = v.rt.ChatGlance
	}
	v.srv.MachineTool = v2MachineTool{ref: d.MachineKit}
	v.srv.Apps = v2Apps{d: d}
	handlers, _ := handlersFor(d)
	// One index of each transcript serves the merge request links of a message and what the chat made.
	chatSources := &sources.Route{Links: sourceLinks(), Home: d.Home}
	v.srv.Made = v2Made{record: v.rt.Record, transcripts: v.rt.TranscriptsOf, read: chatSources.ReadBudget, designs: func(ctx context.Context) madeDesigns {
		if v.designly == nil {
			return nil
		}
		return madeLibrary{d: v.designly, person: v.designly.personOf(ctx)}
	}, task: madeTaskOf(handlers.S), chats: func(ctx context.Context) []wire.Conversation {
		snap, err := v.rt.Conversations(ctx)
		if err != nil {
			return nil
		}
		return snap.Conversations
	}}.Made
	checker := newMRChecker(handlers.S)
	targets := panelTargets()
	targets.Resolve = linkResolver(connectionsFor(d), docsProviderOf(), targets)
	targets.DesignBoard = designAPI(d).L.BoardOfPath
	open := v2Open{record: v.rt.Record, transcripts: v.rt.TranscriptsOf, targets: targets, mrLinks: transcriptMRs(chatSources), mr: checker.lookup, projects: checker.projects, state: &mrState{}}
	v.srv.Open = open.Open
	v.srv.OpenAll = open.OpenAll
	v.srv.AgentSettings = newV2AgentSettings(d)
	v.srv.Profiles = &providers.Source{Store: v.profiles, OnChange: v.machine.republishProfiles}
	if c.agents != nil && c.agents.gpt != nil {
		// The proxy that comes up or goes down by itself changes whether the gpt profile is offered.
		c.agents.gpt.Notify(v.machine.republishProfiles)
	}
	if c.agents != nil && c.agents.router != nil {
		// A subscription that rests after its limit, or comes back, changes what the auto profile can take.
		c.agents.router.Notify(v.machine.republishProfiles)
	}
	// A key an agent printed (a `cat` of its file, an environment dump) leaves the machine masked.
	wire.SetRedactor(v.profiles.Redact)
	if c.agents != nil && c.agents.checker != nil {
		shellPath := cachedPath(c.agents.checker.ShellPath)
		v.srv.Logins = v2Logins(d.Home, shellPath, func(provider wire.Provider) {
			c.agents.checker.Invalidate()
			limitsAskers.signedIn(provider)
			if provider == wire.ProviderClaude && d.ClaudeLive != nil {
				d.ClaudeLive.Clear()
				safego.Go("Claude model refresh", func() { refreshClaudeModels(context.Background(), d, true) })
			}
			if provider == wire.ProviderCodex {
				safego.Go("Codex model refresh", func() { refreshCodexModels(context.Background(), d, true) })
			}
			// The account changed: the next look at the CLIs is a fresh one, and the page hears it.
			safego.Go("machine refresh", func() { v.machine.refresh() })
		})
		// One more sign-in of Codex signs in and out in its own home; the profiles of the sign-ins follow.
		codexHub.make = func(codexHome string, changed func(wire.Provider)) wire.LoginSource {
			return v2LoginsIn(d.Home, codexHome, shellPath, func(p wire.Provider) {
				changed(p)
				safego.Go("Codex model refresh", func() { refreshCodexModels(context.Background(), d, true) })
			})
		}
		codexHub.changed = v.machine.republishProfiles
		codexHub.signedIn = limitsAskers.accountSignedIn
		codexHub.inUse = func(profile string) bool {
			snap, err := v.rt.Conversations(context.Background())
			// A list that could not be read does not say the sign-in is free.
			return err != nil || liveOn(profile, snap.Conversations)
		}
		v.srv.AccountLogins = codexHub.of
	}
	v.srv.Context = v.rt.Context
	v.srv.MessageStatus = v.rt.MessageStatus
	v.srv.FileBytes = http.HandlerFunc(workspaceAccess(v.d).ServeFileBytes)
	v.selections = fileplace.NewStore()
	v.srv.PaneSelection = v.selections
	v.srv.Shot = func(ctx context.Context, conv, id string) (wire.ShotFile, error) {
		var f shots.File
		path, err := v.rt.ShotPath(ctx, conv, id)
		switch {
		case err == nil:
			f, err = shots.Open(path)
		case errors.Is(err, wire.ErrNoShot):
			// A picture a message names: checked against the conversation's folders again, as it is opened.
			var roots []string
			if path, roots, err = v.rt.PicturePath(ctx, conv, id); err != nil {
				return wire.ShotFile{}, err
			}
			f, err = shots.OpenIn(path, roots)
		default:
			return wire.ShotFile{}, err
		}
		if err != nil {
			return wire.ShotFile{}, wire.ErrNoShot
		}
		return wire.ShotFile{Body: f.Body, Mime: f.Mime, ModTime: f.ModTime}, nil
	}
	if c.cfg.Tmux != nil {
		tmux := c.cfg.Tmux
		v.srv.Legacy = func(_ context.Context, conv string) (wire.LegacyTab, error) {
			return legacyTabOf(v.rt.Record, tmux.ParseSessionName, conv)
		}
	}
	if c.launcher != nil && c.agents != nil {
		api := designAPI(d)
		v.designly = &v2Designly{v: v, api: api, transcripts: v.rt.TranscriptsOf, file: filepath.Join(d.DataDir, "v2", "designly.json"), apps: apps.Open(d.DataDir),
			links: design.NewChatLinks(api.L, filepath.Join(d.DataDir, "v2", "designly-chats.json")),
			namer: func(req wire.DesignlyCreate, brief string) string {
				if runtimeSettings.RuntimeSettings().AutoTitles == wire.Off {
					return ""
				}
				var m *wire.Model
				if req.Model != nil || req.Profile != "" {
					m = &wire.Model{Profile: req.Profile}
					if req.Model != nil {
						m.ID = *req.Model
					}
				}
				if title, err := small.DesignTitle(convo.TitleAsk{Provider: req.Provider, Model: m, First: brief}, req.Kind); err == nil {
					return title
				}
				return ""
			}}
		v.srv.Designly = v.designly
	}
	if slices.Contains(features, wire.FeatureTerminal) {
		v.terms = &v2Terminals{rt: v.rt, record: homeRecord(homePlace(d), v.rt.Record), tmux: c.cfg.Tmux, term: c.cfg.Term}
		v.srv.Terminals = v.terms
	}
	return v
}

// preflight is the core's check of the agent CLIs (kept for half a minute); nothing found when the core has no agents.
func (c *core) preflight() preflight.Result {
	if c.agents == nil {
		return preflight.Result{}
	}
	return c.agents.runtime()
}

// v2Models are the models the machine can start an agent CLI with, in the wire's words: Claude's aliases, Codex's
// models cache. Only the efforts the wire has are listed; the first model is the one a new conversation offers.
func (c *core) v2Models(p wire.Provider) []wire.AgentModel {
	out := []wire.AgentModel{}
	if c.agents == nil {
		return out
	}
	opts := c.agents.options.Launch(string(p))
	for _, m := range opts.Models {
		am := wire.AgentModel{ID: m.ID, Label: m.Label, Hint: v2ModelHint(p, m), Efforts: []wire.Effort{}}
		for _, e := range m.Efforts {
			if we := wire.Effort(e); slices.Contains(wire.Efforts, we) {
				am.Efforts = append(am.Efforts, we)
			}
		}
		// Claude's catalog lists ultracode among the levels --effort takes; on the wire it is a mode of its own.
		am.Ultracode = p == wire.ProviderClaude && slices.Contains(m.Efforts, string(wire.EffortUltracode))
		// Claude Code's /fast runs on Opus only, and only on an API key: a claude.ai subscription has none.
		// Codex says which of its models have the fast tier.
		am.Fast = m.Fast || p == wire.ProviderClaude && strings.Contains(m.ID, "opus") && c.agents.claudeOnKey()
		if def := v2DefaultEffort(p, m, opts); def != nil && slices.Contains(am.Efforts, *def) {
			am.DefaultEffort = def
		}
		out = append(out, am)
	}
	return out
}

// v2Catalog is where the model list of a provider came from on this machine: the CLI's cache or the built-in list, with
// the reasons for a fallback (GitHub #124).
func (c *core) v2Catalog(p wire.Provider) *wire.ModelCatalog {
	if c.agents == nil {
		return nil
	}
	return catalogOf(c.agents.options.Launch(string(p)))
}

func catalogOf(o catalog.LaunchOptions) *wire.ModelCatalog {
	return &wire.ModelCatalog{Source: o.Source, FetchedAt: o.FetchedAt, Warnings: append([]string{}, o.Warnings...)}
}

// v2ModelHint is the one line the page shows under a model: Codex's own description from its model cache; Claude Code
// lists no descriptions for its aliases, so these say what the families are for.
func v2ModelHint(p wire.Provider, m catalog.Model) string {
	if p == wire.ProviderCodex {
		return m.Description
	}
	switch m.ID {
	case "opus":
		return locale.Pick("The strongest", "Самая сильная")
	case "sonnet":
		return locale.Pick("For everyday work", "Для повседневной работы")
	case "haiku":
		return locale.Pick("For simple edits", "Для простых правок")
	case "fable":
		return locale.Pick("New, for long tasks", "Новая, для длинных задач")
	}
	return ""
}

// claudeDefaultEffort is the effort each Claude alias runs on when neither the person nor the environment chose one:
// the default_effort of the model the alias names in the model catalog bundled in Claude Code 2.1.308 and 2.1.309
// (opus claude-opus-5-5, sonnet claude-sonnet-5-5, fable claude-fable-5-1). Haiku has no choice of depth, so no default.
var claudeDefaultEffort = map[string]wire.Effort{"opus": wire.EffortMedium, "sonnet": wire.EffortMedium, "fable": wire.EffortHigh}

// v2DefaultEffort is the effort a model runs on when none is asked for. Codex's cache names it per model. Claude Code
// takes, in this order, CLAUDE_CODE_EFFORT_LEVEL of the environment it runs in, the effortLevel the person saved in its
// user settings, then the model's own default. A project's settings can still override it for one conversation.
func v2DefaultEffort(p wire.Provider, m catalog.Model, opts catalog.LaunchOptions) *wire.Effort {
	var level string
	switch {
	case p == wire.ProviderCodex:
		if m.DefaultEffort != nil {
			level = *m.DefaultEffort
		}
	case os.Getenv("CLAUDE_CODE_EFFORT_LEVEL") != "":
		level = os.Getenv("CLAUDE_CODE_EFFORT_LEVEL")
	case opts.CliDefault.Effort != nil:
		level = *opts.CliDefault.Effort
	default:
		level = string(claudeDefaultEffort[m.ID])
	}
	we := wire.Effort(level)
	if level == "" || !slices.Contains(wire.Efforts, we) {
		return nil
	}
	return &we
}

// start loads what the actors wrote and begins the sync, which first takes over the Legacy tabs and their queues. It
// returns once the sockets can be served: the saved conversations are the list at once, and the take-over (which
// reads every tab's transcript for its title, minutes on a cold disk after a reboot) goes on behind it.
func (v *v2Live) start(ctx context.Context) {
	ctx, v.cancel = context.WithCancel(ctx)
	v.findCtx = ctx
	if err := v.rt.Start(ctx); err != nil {
		agent.Log("warn", "v2: some of the saved state is unreadable", agent.F{K: "error", V: err.Error()})
	}
	v.ready.Store(true)
	if os.Getenv("RUNTIME_EXPIRE_TEST_CHATS") == "on" {
		v.wg.Add(1)
		safego.Go("expire test chats", func() {
			defer v.wg.Done()
			tick := time.NewTicker(time.Hour)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case now := <-tick.C:
					v.rt.ExpireTests(ctx, now.Add(-30*24*time.Hour).UnixMilli())
				}
			}
		})
	}
	v.wg.Add(2)
	safego.Go("machine run", func() { defer v.wg.Done(); v.machine.run(ctx) })
	safego.Go("v2 sync loop", func() {
		defer v.wg.Done()
		if n := v.importTabs(); n > 0 {
			agent.Log("info", "v2: Legacy tabs became conversations", agent.F{K: "count", V: n})
		}
		v.importProjects()
		v.settled.Store(true)
		v.syncLoop(ctx)
	})
	if v.designly != nil {
		v.wg.Add(1)
		safego.Go("designly backfill", func() { defer v.wg.Done(); v.designly.backfill(ctx) })
	}
	if v.resume != nil {
		v.wg.Add(1)
		safego.Go("chat resume", func() { defer v.wg.Done(); runChatResume(ctx, v.resume, v.rt.MoveIDs, v.d.DataDir) })
	}
	v.wg.Add(3)
	safego.Go("chat work", func() { defer v.wg.Done(); v.serveWork(ctx.Done()) })
	safego.Go("delegation", func() { defer v.wg.Done(); v.serveDelegation(ctx.Done()) })
	safego.Go("app tools", func() { defer v.wg.Done(); v.serveAppTools(ctx.Done()) })
	if !sessionOwnerOn(os.Getenv) {
		agent.Log("info", "v2: the chats' sessions are left to the agent tabs' keepers ("+sessionOwnerEnv+"=0)")
	}
	agent.Log("info", "v2 started")
}

func (v *v2Live) stop() {
	v.ready.Store(false)
	if v.notebooks != nil {
		v.notebooks.Close()
	}
	if v.live != nil {
		v.live.Close()
	}
	if v.cancel != nil {
		v.cancel()
	}
	v.wg.Wait()
	v.hub.Close()
	v.rt.Stop()
}

// --- Legacy tabs ---

// layoutTabs are the agent tabs of every layout, as conversations to import.
func (v *v2Live) layoutTabs() []convo.ImportTab {
	var out []convo.ImportTab
	layouts := coreLayouts{store: v.c.store}
	for _, ws := range layouts.Workspaces() {
		layout := v.c.store.Layout(ws.ID)
		if layout == nil {
			continue
		}
		for _, t := range state.AllTabs(layout) {
			cwd := t.String("cwd")
			if cwd == "" && len(ws.Directories) > 0 {
				cwd = ws.Directories[0]
			}
			if it, ok := convo.TabFromLayout(t, cwd, v.c.cfg.MetaKey); ok {
				it.LaunchUltracode = v.c.tabLaunchedUltracode(t)
				out = append(out, it)
			}
		}
	}
	// The titles are read off the transcripts' tails, a few at a time: a hundred cold transcripts one by one took
	// minutes after a reboot.
	var titled sync.WaitGroup
	slots := make(chan struct{}, headlineWorkers)
	for i := range out {
		it := &out[i]
		if it.Provider != wire.ProviderClaude || it.TranscriptPath == "" {
			continue
		}
		titled.Add(1)
		slots <- struct{}{}
		safego.Go("session titles", func() {
			defer func() { <-slots; titled.Done() }()
			if h := v.heads.Read(it.TranscriptPath); h.Title != nil && *h.Title != "" {
				it.Title = *h.Title
			}
		})
	}
	titled.Wait()
	return out
}

// headlineWorkers is how many transcripts the take-over reads at once for their titles.
const headlineWorkers = 8

// importTabs makes conversations of the agent tabs v2 does not hold yet. The messages waiting in the Legacy queue of
// such a tab move with it: they are v2's now, and leave the Legacy queue so that only one of them types them.
func (v *v2Live) importTabs() int {
	var fresh []convo.ImportTab
	for _, t := range v.layoutTabs() {
		if v.rt.Has(t.ID) {
			v.rt.RetitleImported(t)
		} else if t.Session == "" || v.rt.ConvOfSession(t.Session) == "" {
			fresh = append(fresh, t)
		}
	}
	if len(fresh) == 0 {
		return 0
	}
	queues := map[string][]outbox.LegacyItem{}
	svc := v.c.promptService()
	if svc != nil {
		all := svc.Queue().All()
		for _, t := range fresh {
			for _, it := range all[t.ID] {
				// A message delivery gave up on stays failed, and a retried one lives from its retry.
				queues[t.ID] = append(queues[t.ID], outbox.LegacyItem{ID: it.ID, Text: it.Text, Images: it.Images,
					CreatedAt: max(it.CreatedAt, it.RetriedAt), Failed: it.Status == prompts.StatusFailed})
			}
		}
	}
	fresh = slices.DeleteFunc(fresh, func(t convo.ImportTab) bool { return v.nothingToTakeOver(t, queues) })
	if len(fresh) == 0 {
		return 0
	}
	n := v.rt.Import(fresh, queues)
	v.importProjects()
	if svc != nil {
		for id := range queues {
			if v.rt.Has(id) {
				svc.Queue().Drop(id)
			}
		}
	}
	return n
}

// nothingToTakeOver: the tab is an agent tab left behind with nothing in it, no agent session, no transcript, no
// queued message and no tmux session either. A chat made of it would be empty, and its launch would make a new tab,
// which the next start of the runtime found left behind in its turn: each update of the machine added a score of empty
// «Claude Code» chats (13.11).
func (v *v2Live) nothingToTakeOver(t convo.ImportTab, queues map[string][]outbox.LegacyItem) bool {
	if t.AgentSessionID != "" || t.TranscriptPath != "" || len(queues[t.ID]) > 0 {
		return false
	}
	tm := v.c.cfg.Tmux
	return t.Session == "" || tm != nil && !tm.HasSession(t.Session)
}

// importProjects puts the conversations Legacy's organizer has in a project into that project, once each.
func (v *v2Live) importProjects() {
	file := os.Getenv("RUNTIME_ORGANIZER_FILE")
	if file == "" {
		if !v.d.Standalone {
			return
		}
		file = "organizer.json"
	}
	if !filepath.IsAbs(file) {
		file = filepath.Join(v.d.DataDir, file)
	}
	projects, assign, err := convo.LegacyOrganizer(file)
	if err != nil {
		agent.Log("warn", "v2: Legacy projects unreadable", agent.F{K: "error", V: err.Error()})
		return
	}
	if n := v.rt.ImportProjects(projects, assign); n > 0 {
		agent.Log("info", "v2: Legacy projects taken over", agent.F{K: "conversations", V: n})
	}
}

// legacyTabOf is the Legacy tab a conversation runs in: the tab its tmux session names (one v2 started) or the
// conversation itself (one taken over from Legacy), with its transcript.
func legacyTabOf(record func(string) (wire.Conversation, bool), parse func(string) (string, string, string, bool),
	conv string) (wire.LegacyTab, error) {
	rec, ok := record(conv)
	if !ok {
		return wire.LegacyTab{}, convo.ErrNotFound
	}
	if rec.Session == "" {
		return wire.LegacyTab{}, wire.ErrNoTab
	}
	// A tab taken over from Legacy is the conversation itself, whatever the prefix its session was named with.
	ws, _, tab, ok := parse(rec.Session)
	if !ok {
		ws, tab = "", rec.ID
	}
	out := wire.LegacyTab{TabID: tab, WorkspaceID: ws, SessionName: rec.Session, Cwd: rec.Cwd}
	if rec.TranscriptPath != "" {
		out.JsonlPath = &rec.TranscriptPath
	}
	if rec.AgentSessionID != "" {
		out.AgentSessionID = &rec.AgentSessionID
	}
	return out, nil
}

// --- the keeper's view, kept in step ---

// syncEvery is how often the keeper's view is gone through with nothing that asked for it. A chat learns its
// transcript from its own hooks (follow), and a hook of a session no chat holds asks for a pass at once (asked); the
// pass by the clock only catches what the keeper found by itself (its own poll is 30–60 s apart).
const syncEvery = 30 * time.Second

// syncSettle lets a burst of hooks that asked for a pass settle into one.
const syncSettle = 300 * time.Millisecond

// syncLoop attaches each conversation whose session is still the tabs' keeper's (LegacyLife) to the transcript and
// agent session the keeper found for its tab, and takes over tabs that appeared in the Legacy pages. Its own goroutine: the keeper's lock is held by the Legacy side for as
// long as that side wants.
func (v *v2Live) syncLoop(ctx context.Context) {
	syncPasses(ctx, v.kick, syncEvery, syncSettle, v.syncOnce)
}

// syncPasses runs pass when kick asks for it (after settle) and every `every` otherwise, until ctx ends.
func syncPasses(ctx context.Context, kick <-chan struct{}, every, settle time.Duration, pass func()) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-kick:
			select {
			case <-time.After(settle):
			case <-ctx.Done():
				return
			}
		}
		pass()
	}
}

func (v *v2Live) syncOnce() {
	m := v.c.manager()
	if m == nil {
		return
	}
	unknown := false
	for _, s := range m.AgentSources() {
		if s.TmuxSession == "" {
			continue
		}
		id := v.rt.ConvOfSession(s.TmuxSession)
		if id == "" {
			unknown = true
			continue
		}
		if v.rt.OwnsSession(s.TmuxSession) {
			// A chat that owns its session normally follows its transcript off its own hooks, but if hooks arrived
			// before Attach or findRetries timed out before the JSONL appeared, catch up from the keeper.
			if s.AgentSessionID != "" || s.Transcript != "" {
				if rec, ok := v.rt.Record(id); ok && rec.TranscriptPath == "" {
					v.follow(id, s.TmuxSession, s.AgentSessionID, s.Transcript)
				}
			}
			continue
		}
		now := attachedAs{s.Transcript, s.AgentSessionID}
		if prev := v.attached[id]; prev != now && (now.transcript != "" || now.agentSession != "") {
			if v.rt.Attach(id, s.TmuxSession, now.transcript, now.agentSession) == nil {
				v.attached[id] = now // a mailbox that stayed full is tried again at the next turn of the loop
			}
		}
	}
	// A tab seen before its launch came back is not a stranger: the launch names it in a moment.
	if unknown && v.starter.starting.Load() == 0 {
		v.importTabs()
	}
}

// asked tells the sync that something is not known yet.
func (v *v2Live) asked() {
	select {
	case v.kick <- struct{}{}:
	default:
	}
}

// hook feeds the conversation of a tmux session a hook the agent fired. Called from the hook route after the keeper
// took it: a conversation not known yet is imported by the sync, and the first look at its pane catches up.
func (v *v2Live) hook(session string, ev agents.Event) {
	if !v.ready.Load() {
		return
	}
	switch ev.Kind {
	case agents.SessionStart, agents.PromptSubmit, agents.Notification, agents.Stop, agents.StopFailure, agents.PreCompact, agents.PostCompact:
	default:
		return
	}
	id := v.resolveHookConv(session)
	if id == "" {
		// While a launch is in flight, AddTab starts the agent before layout writes finish and rt.Attach binds the
		// session to its conversation. Hold the hook under earlyMu and re-check ConvOfSession so the handoff with
		// replayEarly is linearizable and no session-start / prompt-submit is lost.
		if session != "" && v.starter != nil && v.starter.starting.Load() > 0 {
			v.earlyMu.Lock()
			id = v.resolveHookConv(session)
			if id == "" {
				v.holdEarlyHookLocked(session, ev, time.Now())
				v.earlyMu.Unlock()
				v.asked()
				return
			}
			v.earlyMu.Unlock()
		} else {
			v.asked()
			return
		}
	}
	v.deliverHook(id, session, ev)
}

func (v *v2Live) resolveHookConv(session string) string {
	id := v.rt.ConvOfSession(session)
	if id == "" && v.c != nil && v.c.cfg.Tmux != nil {
		if _, _, tab, ok := v.c.cfg.Tmux.ParseSessionName(session); ok && v.rt.Has(tab) {
			id = tab
		}
	}
	return id
}

func (v *v2Live) deliverHook(id, session string, ev agents.Event) {
	v.follow(id, session, ev.AgentSession, "")
	_ = v.rt.Hook(id, convo.Hook{Kind: string(ev.Kind), Notification: ev.NotificationType, PromptHash: ev.PromptHash,
		Failure: convo.StopFailureCode(ev.StopError, ev.StopDetail), Detail: ev.StopDetail})
}

func (v *v2Live) holdEarlyHookLocked(session string, ev agents.Event, now time.Time) {
	v.pruneEarlyLocked(now)
	if v.earlyHooks == nil {
		v.earlyHooks = map[string][]earlyHook{}
	}
	q := v.earlyHooks[session]
	if len(q) >= earlyHookMaxLen {
		q = q[1:]
	}
	v.earlyHooks[session] = append(q, earlyHook{ev: ev, at: now})
}

func (v *v2Live) holdEarlyMetaLocked(session, agentSession, transcript string, now time.Time) {
	v.pruneEarlyLocked(now)
	if v.earlyMeta == nil {
		v.earlyMeta = map[string]earlyMetaEntry{}
	}
	cur := v.earlyMeta[session]
	if agentSession != "" {
		cur.agentSession = agentSession
	}
	if transcript != "" {
		cur.transcript = transcript
	}
	cur.at = now
	v.earlyMeta[session] = cur
}

func (v *v2Live) pruneEarlyLocked(now time.Time) {
	cutoff := now.Add(-earlyHookTTL)
	for s, q := range v.earlyHooks {
		if len(q) == 0 || q[len(q)-1].at.Before(cutoff) {
			delete(v.earlyHooks, s)
		}
	}
	for s, m := range v.earlyMeta {
		if m.at.Before(cutoff) {
			delete(v.earlyMeta, s)
		}
	}
}

// replayEarly applies any hooks or transcript metadata that arrived for session before rt.Attach bound it to conv,
// and falls back to the keeper's entry when the keeper already recorded an agent session or transcript.
func (v *v2Live) replayEarly(convID, session string) {
	if convID == "" || session == "" {
		return
	}
	v.earlyMu.Lock()
	hooks := v.earlyHooks[session]
	delete(v.earlyHooks, session)
	meta, hasMeta := v.earlyMeta[session]
	delete(v.earlyMeta, session)
	v.earlyMu.Unlock()

	cutoff := time.Now().Add(-earlyHookTTL)
	if hasMeta && !meta.at.Before(cutoff) && (meta.agentSession != "" || meta.transcript != "") {
		v.follow(convID, session, meta.agentSession, meta.transcript)
	}
	for _, h := range hooks {
		if h.at.Before(cutoff) {
			continue
		}
		v.deliverHook(convID, session, h.ev)
	}
	if v.c != nil {
		if m := v.c.manager(); m != nil {
			if _, e, ok := m.EntryOfSession(session); ok {
				if sid, tr := e.AgentSessionID.Value(), e.JSONLPath; sid != "" || tr != "" {
					v.follow(convID, session, sid, tr)
				}
			}
		}
	}
}

// permissionRequest holds a Claude PermissionRequest for the conversation of a tmux session, and answers with the hook's
// output once the person decided; false leaves it to Claude's own dialog.
func (v *v2Live) permissionRequest(ctx context.Context, session string, f map[string]any) (any, bool) {
	if !v.ready.Load() {
		return nil, false
	}
	id := v.rt.ConvOfSession(session)
	if id == "" {
		if _, _, tab, ok := v.c.cfg.Tmux.ParseSessionName(session); ok && v.rt.Has(tab) {
			id = tab
		}
	}
	if id == "" {
		return nil, false
	}
	tool, _ := f["tool_name"].(string)
	cwd, _ := f["cwd"].(string)
	input, err := json.Marshal(permissionInput(&tool, f["tool_input"]))
	if err != nil {
		return nil, false
	}
	var suggestions json.RawMessage
	if list, ok := f["permission_suggestions"].([]any); ok && len(list) > 0 {
		if suggestions, err = json.Marshal(list); err != nil {
			return nil, false
		}
	}
	reply, ok := v.rt.PermissionRequest(ctx, id, convo.PermissionAsk{Tool: tool, Input: input, Suggestions: suggestions, Cwd: cwd})
	if !ok {
		return nil, false
	}
	// The route writes plain JSON values.
	raw, err := json.Marshal(reply)
	if err != nil {
		return nil, false
	}
	var decision map[string]any
	if json.Unmarshal(raw, &decision) != nil {
		return nil, false
	}
	return map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PermissionRequest", "decision": decision}}, true
}

// permissionInput is the call the card shows. Codex asks about a patch with its whole body (tool apply_patch): the card
// names the files it edits, as Claude's Edit does.
func permissionInput(tool *string, input any) any {
	if *tool != "apply_patch" {
		return input
	}
	body, _ := input.(map[string]any)
	command, _ := body["command"].(string)
	paths := codex.PatchPaths(command)
	if len(paths) == 0 {
		return input
	}
	*tool = "Edit"
	return map[string]any{"file_path": strings.Join(paths, ", ")}
}

// --- starting agents ---

// v2Launcher starts and resumes the agents of v2 conversations through the core's starter.
type v2Launcher struct {
	v        *v2Live
	starting atomic.Int32
	// promptFiles are the instruction files a launch in a folder takes, set by the one who creates the conversation
	// (the design library's) for the folder it is made in; Launch takes them.
	promptFiles sync.Map // cwd → []string
	// lean tells a chat that starts with less context (agents.Launch.Lean): a delegated one.
	lean func(conversation string) bool
}

var _ convo.Launcher = (*v2Launcher)(nil)

// Launch returns at once; the start, which sends the agent's command line to a new tab, runs beside the actor.
func (l *v2Launcher) Launch(req convo.LaunchRequest) error {
	c := l.v.c
	if c.launcher == nil || c.agents == nil {
		return errors.New("the core cannot start agents")
	}
	chosen, err := l.chosen(req)
	if err != nil {
		return err
	}
	if l.v.rt != nil {
		if rec, ok := l.v.rt.Record(req.ID); ok && rec.Session != "" {
			// A chat that starts its agent anew in another tab runs it as the tab it leaves did, as a resume there would.
			chosen.Permission = c.tabLaunch(rec.Session).Permission
		}
	}
	l.v.applyLaunchModes(chosen, req.Provider, req.Model)
	if err := agents.CheckLaunch(chosen); err != nil {
		return err
	}
	if c.agents.codexInput != nil && req.Provider == wire.ProviderCodex && req.ResumeSessionID == "" && !req.Fork {
		// A new Codex chat may start beside its app-server; whether it does is the launch line's to decide.
		chosen.Input = req.ID
	}
	if req.Provider == wire.ProviderClaude && l.lean != nil && l.lean(req.ID) {
		chosen.Lean = true
	}
	if len(req.Apps) > 0 {
		chosen.Apps = append([]string(nil), req.Apps...)
		chosen.Conversation = req.ID
	}
	var files []string
	if f, ok := l.promptFiles.Load(req.Cwd); ok {
		files = f.([]string)
	}
	// A limit of the hub: the error is what the person is shown (the starter's own refusal comes after the tab).
	if reason := c.budgetAdmit(string(req.Provider), chosen); reason != "" {
		return errors.New(reason)
	}
	l.starting.Add(1)
	safego.Go("agent launch", func() {
		defer l.starting.Add(-1)
		l.start(req, chosen, files)
	})
	return nil
}

// chosen is the launch of what the request asks for: the model with its effort, on its account.
func (l *v2Launcher) chosen(req convo.LaunchRequest) (*agents.Launch, error) {
	c := l.v.c
	switch {
	case req.Model != nil && req.Model.Profile != "":
		// A vendor's model is no model of this machine's catalog, so the conversation checked the choice against the
		// profile when it was asked for. The launch keeps the model and the effort the vendor accepts.
		model := req.Model.ID
		chosen := &agents.Launch{Model: &model, Profile: req.Model.Profile}
		chosen.Effort = launchEffort(providers.Launcher{Store: l.v.profiles}, req.Model)
		if req.Model.Effort != nil && chosen.Effort == nil {
			agent.Log("info", "v2: the profile's model takes no such effort; launched without one",
				agent.F{K: "conversation", V: req.ID}, agent.F{K: "profile", V: req.Model.Profile},
				agent.F{K: "model", V: model}, agent.F{K: "effort", V: string(*req.Model.Effort)})
		}
		return chosen, agents.CheckLaunch(chosen)
	case req.Model != nil:
		var effort any
		if req.Model.Effort != nil {
			effort = string(*req.Model.Effort)
		}
		chosen, msg := c.agents.ValidateLaunch(string(req.Provider), req.Model.ID, effort)
		if msg != "" {
			if !req.KeptModel {
				return nil, errors.New(msg)
			}
			if chosen = c.agents.keptLaunch(string(req.Provider), req.Model.ID, effort); chosen == nil {
				return nil, errors.New(msg)
			}
			agent.Log("info", "v2: the conversation's model or effort is not listed any more; launched on it as it is",
				agent.F{K: "conversation", V: req.ID}, agent.F{K: "model", V: req.Model.ID}, agent.F{K: "why", V: msg})
		}
		if chosen == nil {
			chosen = &agents.Launch{}
		}
		chosen.Ultracode = chosen.Ultracode || req.Model.Ultracode && req.Provider == wire.ProviderClaude
		return chosen, nil
	}
	return &agents.Launch{}, nil
}

var _ convo.SeatChecker = (*v2Launcher)(nil)

// CheckSeat says whether a chat may be given another agent, before the one it has is stopped for it. A check's own chat
// (read-only, limited to a plan) keeps the agent it was started with.
func (l *v2Launcher) CheckSeat(conv wire.Conversation, provider wire.Provider, model wire.Model) wire.RefuseCode {
	c := l.v.c
	if c.launcher == nil || c.agents == nil || !c.agents.launching() {
		return wire.RefuseUnsupported
	}
	if conv.Session != "" {
		if tab := c.tabLaunch(conv.Session); tab.ReadOnly || tab.SubscriptionOnly {
			return wire.RefuseUnsupported
		}
	}
	if u := c.agents.Availability(agents.PanelOf(string(provider))); u != nil {
		if u.Code == "agent-login-required" {
			return wire.RefuseForbidden
		}
		return wire.RefuseUnsupported
	}
	if model.Profile != "" && l.v.profiles != nil && !l.v.profiles.Ready(model.Profile) {
		return wire.RefuseForbidden
	}
	chosen, err := l.chosen(convo.LaunchRequest{ID: conv.ID, Provider: provider, Model: &model})
	if err != nil {
		return wire.RefuseOptionUnknown
	}
	l.v.applyLaunchModes(chosen, provider, &model)
	if agents.CheckLaunch(chosen) != nil {
		return wire.RefuseOptionUnknown
	}
	if c.budgetAdmit(string(provider), chosen) != "" {
		return wire.RefuseRateLimited
	}
	return ""
}

// launchEffort is the effort a launch on a backend profile passes: the conversation's, when the profile's model lists
// it. The record takes the effort its transcript reports (Claude Code's own default among them), and a model of the
// person's provider that declares no levels takes none: such a chat goes without one rather than failing as «Invalid
// launch effort», which left its forks and relaunches with no agent at all. A model the profile does not know keeps the
// effort, for the launch to refuse as before.
func launchEffort(profiles interface {
	Model(profile, model string) (wire.AgentModel, bool)
}, m *wire.Model) *string {
	if m == nil || m.Effort == nil {
		return nil
	}
	if m.Profile != "" {
		if caps, known := profiles.Model(m.Profile, m.ID); known && !slices.Contains(caps.Efforts, *m.Effort) {
			return nil
		}
	}
	effort := string(*m.Effort)
	return &effort
}

// launchRefusal is why the launcher did not start an agent: its CLI is not there, or is there and signed out. An agent
// that is switched off in the machine's settings is neither, and the page must not offer to install it.
func launchRefusal(res launch.Result) wire.LaunchFailure {
	if res.Status != http.StatusConflict || res.Body == nil {
		return wire.LaunchFailedNoSession
	}
	switch res.Body.String("error") {
	case "agent-login-required":
		return wire.LaunchFailedLoginRequired
	case "agent-setup-required":
		return wire.LaunchFailedNoSession
	}
	return wire.LaunchFailedCliMissing
}

func (l *v2Launcher) start(req convo.LaunchRequest, chosen *agents.Launch, promptFiles []string) {
	v, rt := l.v, l.v.rt
	rt.LaunchStep(req.ID, wire.StepCli)
	opts := launch.Options{Provider: string(req.Provider), Cwd: req.Cwd, CwdRoots: []string{req.Cwd}, Launch: chosen,
		ResumeSessionID: req.ResumeSessionID, ForkSession: req.Fork, PromptFiles: promptFiles}
	if req.First != "" {
		opts.Prompt = &req.First
	}
	res, err := v.c.launcher.Start(opts)
	if err != nil || !res.OK {
		reason := launchRefusal(res)
		var slow *tmux.SlowError
		if errors.As(err, &slow) {
			reason = wire.LaunchFailedMachineBusy
			agent.Log("warn", "v2: tmux too slow to start the agent", agent.F{K: "conversation", V: req.ID},
				agent.F{K: "command", V: slow.Command}, agent.F{K: "ms", V: slow.After.Milliseconds()})
		}
		msg := ""
		if err != nil {
			msg = err.Error()
		} else if res.Body != nil {
			msg = res.Body.String("error")
		}
		agent.Log("warn", "v2: the agent did not start", agent.F{K: "conversation", V: req.ID}, agent.F{K: "error", V: msg})
		rt.LaunchFailed(req.ID, reason)
		return
	}
	tabID := res.ConversationID()
	found, ok := v.c.FindTab(tabID)
	if !ok || found.Tab.SessionName == "" {
		rt.LaunchFailed(req.ID, wire.LaunchFailedNoSession)
		return
	}
	rt.LaunchMode(req.ID, chosen.Permission)
	rt.LaunchStep(req.ID, wire.StepPrompt)
	prev, _ := rt.Record(req.ID)
	if err := rt.Attach(req.ID, found.Tab.SessionName, "", ""); err == nil {
		if req.Provider == wire.ProviderAntigravity && v.c.agents.agyInput != nil {
			v.c.agents.agyInput.attached(tabID)
		}
		v.replayEarly(req.ID, found.Tab.SessionName)
	}
	if prev.Session != "" && prev.Session != found.Tab.SessionName {
		l.dropLeftTab(req.ID, prev.Session)
	}
}

var _ convo.SessionEnder = (*v2Launcher)(nil)

// EndSession ends the tmux session of a launch that failed, beside the actor: its shell and whatever it started go
// with it. The tab stays for the chat's next launch to take out of the layout (dropLeftTab).
func (l *v2Launcher) EndSession(session string) {
	tm := l.v.c.cfg.Tmux
	if tm == nil || session == "" {
		return
	}
	safego.Go("end failed launch", func() {
		tm.KillSession(session)
		agent.Log("info", "v2: the session of a failed launch is ended", agent.F{K: "session", V: session})
	})
}

// dropLeftTab takes out of the layout the tab a chat left for the new one its relaunch made, once its tmux session is
// gone: no chat holds it any more, and the next start of the runtime took it for a chat of its own (13.11). A tab whose
// session still runs is left alone: its agent may be at work.
func (l *v2Launcher) dropLeftTab(conv, session string) {
	c := l.v.c
	if c.cfg.Tmux == nil || c.cfg.Tmux.HasSession(session) {
		return
	}
	if owner := l.v.rt.ConvOfSession(session); owner != "" && owner != conv {
		return
	}
	ws, pane, tab, ok := c.cfg.Tmux.ParseSessionName(session)
	if !ok {
		return
	}
	if err := c.store.RemoveTab(ws, pane, tab); err != nil {
		return
	}
	if m := c.manager(); m != nil {
		m.RemoveTab(tab)
	}
	agent.Log("info", "v2: the tab a relaunched chat left is taken out of the layout", agent.F{K: "session", V: session})
}

// machineMode is the permission mode an agent of p starts in when its chat names none: the machine's default now.
func (v *v2Live) machineMode(p wire.Provider) wire.PermissionMode {
	m := v.machine
	if m == nil || m.skip == nil {
		return wire.PermissionBypass
	}
	return defaultPermissionOf(p, m.skip(), m.codexConfig, m.claudeSettings)
}

// Use the same mode for the command, the saved tab and RunsIn. On resume the last
// explicit choice wins, then the tab's mode, then the default shown by the picker.
func (v *v2Live) applyLaunchModes(l *agents.Launch, provider wire.Provider, model *wire.Model) {
	if l.ReadOnly {
		return
	}
	if model != nil {
		l.Fast = model.Fast
		if model.Permission != "" {
			l.Permission = model.Permission
		}
	}
	if l.Permission == "" {
		l.Permission = v.machineMode(provider)
	}
}

// KeepModes writes the fast and permission modes the chat now runs in into its tab's launch.
func (l *v2Launcher) KeepModes(session string, fast bool, permission wire.PermissionMode) {
	if permission == "" {
		permission = l.v.c.tabLaunch(session).Permission
	}
	if err := l.v.c.store.SetTabLaunchModes(session, fast, string(permission)); err != nil {
		agent.Log("warn", "v2: the chat's modes were not kept", agent.F{K: "session", V: session}, agent.F{K: "err", V: err.Error()})
	}
}

func launchText(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// A live switch can update the conversation without changing the tab's original
// model. Resume the confirmed choice, never a pending selection.
func (l *v2Launcher) resumeLaunch(saved agents.Launch, conv wire.Conversation) agents.Launch {
	if saved.Permission == "" && conv.RunsIn.Known() && !saved.ReadOnly {
		saved.Permission = conv.RunsIn
	}
	l.v.applyLaunchModes(&saved, conv.Provider, conv.Model)
	if m := conv.Model; m != nil && m.ID != "" {
		saved.Model = &m.ID
		saved.Effort = launchEffort(providers.Launcher{Store: l.v.profiles}, m)
	}
	return saved
}

// Resume brings a stopped agent back on its session.
func (l *v2Launcher) Resume(conv wire.Conversation) (retErr error) {
	c := l.v.c
	_, _, tab, ok := c.cfg.Tmux.ParseSessionName(conv.Session)
	if !ok {
		return errors.New("the conversation has no tab to resume")
	}
	// A conversation on a backend profile resumes on it or not at all: started on Anthropic's account, an agent would
	// get the vendor's history with signatures that are not Anthropic's.
	if conv.Model != nil && conv.Model.Profile != "" && c.tabLaunch(conv.Session).Profile != conv.Model.Profile {
		return errors.New("the tab does not remember the conversation's profile " + conv.Model.Profile)
	}
	if err := profileKeyGone(l.v.profiles, conv); err != nil {
		return err
	}
	// A tab that forgot its agent's session takes it from the chat's record: the resume line is built from the tab, and
	// without the id the chat could not be resumed at all.
	if adopted, err := c.store.AdoptAgentSession(conv.Session, state.Provider(conv.Provider), conv.AgentSessionID, conv.TranscriptPath); err != nil {
		return err
	} else if adopted {
		agent.Log("warn", "v2: the tab had lost its agent's session; taken from the chat's record", agent.F{K: "session", V: conv.Session})
		if m := c.manager(); m != nil {
			m.AdoptSession(tab, conv.AgentSessionID)
		}
	}
	// The apps on in the chat come back with it: the tab's launch is what the resume reads (internal/apps).
	if err := c.store.SetTabLaunchApps(conv.Session, conv.Apps); err != nil {
		return err
	}
	before := c.tabLaunch(conv.Session)
	next := l.resumeLaunch(before, conv)
	if next.Fast != before.Fast || next.Permission != before.Permission {
		if err := c.store.SetTabLaunchModes(conv.Session, next.Fast, string(next.Permission)); err != nil {
			return err
		}
		defer func() {
			if retErr != nil {
				retErr = errors.Join(retErr, c.store.SetTabLaunchModes(conv.Session, before.Fast, string(before.Permission)))
			}
		}()
	}
	if launchText(next.Model) != launchText(before.Model) || launchText(next.Effort) != launchText(before.Effort) {
		if err := c.store.SetTabLaunchModel(conv.Session, launchText(next.Model), launchText(next.Effort)); err != nil {
			return err
		}
		defer func() {
			if retErr != nil {
				retErr = errors.Join(retErr, c.store.SetTabLaunchModel(conv.Session, launchText(before.Model), launchText(before.Effort)))
			}
		}()
	}
	switch got := c.resumeForQueue(tab); got {
	case prompts.ResumeResumed:
		// Resume runs in the conversation's own turn: the record learns the mode after it.
		safego.Go("agent mode", func() { l.v.rt.LaunchMode(conv.ID, next.Permission) })
		return nil
	case prompts.ResumeRunning:
		return nil
	case prompts.ResumeBusyShell:
		return fmt.Errorf("not resumed: %w", convo.ErrResumeBlocked)
	default:
		return errors.New("not resumed: " + got)
	}
}

// v2Closer ends the agent of a deleted conversation the way closing its tab in the Legacy pages does: the tmux session
// and the layout tab go, and the keeper forgets the tab.
type v2Closer struct{ v *v2Live }

var _ convo.Closer = v2Closer{}

func (cl v2Closer) Close(conv wire.Conversation) error {
	if cl.v.notebooks != nil {
		cl.v.notebooks.CloseConversation(conv.ID)
	}
	core := cl.v.c
	ws, pane, tab, ok := core.cfg.Tmux.ParseSessionName(conv.Session)
	if !ok {
		return errors.New("not a session of this runtime: " + conv.Session)
	}
	if cl.v.terms != nil {
		cl.v.terms.closeAll(conv.ID)
	}
	err := core.store.RemoveTab(ws, pane, tab)
	if err != nil {
		// A tab already gone from the layout still leaves its session to end.
		core.cfg.Tmux.KillSession(conv.Session)
	}
	if m := core.manager(); m != nil {
		m.RemoveTab(tab)
	}
	return nil
}

// profileOffers lists, per agent CLI, the vendor presets that run through it, each with whether it is ready: a key is
// saved, or the vendor CLI is signed in.
func profileOffers(store *providers.Store) func(wire.Provider) []wire.ProfileOffer {
	return func(p wire.Provider) []wire.ProfileOffer {
		var out []wire.ProfileOffer
		for _, pr := range providers.Presets() {
			if pr.Via == p && !pr.Unlisted {
				out = append(out, wire.ProfileOffer{ID: pr.ID, Label: pr.Label, Vendor: pr.Vendor,
					Configured: store.Ready(pr.ID), Models: store.AgentModels(pr)})
			}
		}
		return out
	}
}

// errProfileKeyGone: the key of the conversation's profile was removed; the page shows it from the profile's offer
// (configured: false) beside the conversation's model.profile.
var errProfileKeyGone = errors.New("the key of the conversation's profile was removed: save it again to go on")

// profileKeyGone is the reason a conversation on a backend profile can not be resumed: its key is not there. Resumed,
// the agent would start and fail on every request.
func profileKeyGone(store *providers.Store, conv wire.Conversation) error {
	if conv.Model == nil || conv.Model.Profile == "" || store == nil || store.Ready(conv.Model.Profile) {
		return nil
	}
	return errProfileKeyGone
}

// folderAnswerWithin is how long a new chat waits for its folder to answer. A project on a network disk (NFS) that hangs
// keeps stat in the kernel for as long as the disk is away; the chat then waited out the command's whole budget and the
// page showed «Запускаем агента…» for ten seconds a try.
const folderAnswerWithin = 3 * time.Second

// folderGone: not-found when the folder is not there or is no folder (GitHub #108), timeout when it does not answer.
func folderGone(dir string) wire.RefuseCode {
	return folderCheck(dir, folderAnswerWithin, os.Stat)
}

func folderCheck(dir string, within time.Duration, stat func(string) (os.FileInfo, error)) wire.RefuseCode {
	got := make(chan wire.RefuseCode, 1)
	// The stat stuck on a hung disk is left behind: it ends when the disk answers, and nobody waits for it.
	go func() {
		st, err := stat(dir)
		if err != nil || !st.IsDir() {
			got <- wire.RefuseNotFound
			return
		}
		got <- ""
	}()
	timer := time.NewTimer(within)
	defer timer.Stop()
	select {
	case code := <-got:
		return code
	case <-timer.C:
		v2Log{}.Warn("folder does not answer: a new chat is refused", "dir", dir, "within", within.String())
		return wire.RefuseTimeout
	}
}
