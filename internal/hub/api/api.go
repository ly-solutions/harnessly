// Package api assembles the hub: it builds every service from one configuration and one database, routes the requests
// among them, and runs the background work (the local machine's code, the sweeping of what expired).
package api

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ly-solutions/harnessly/internal/apptoken"
	"github.com/ly-solutions/harnessly/internal/filestore"
	"github.com/ly-solutions/harnessly/internal/hub/analytics"
	"github.com/ly-solutions/harnessly/internal/hub/searchsync"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ly-solutions/harnessly/internal/extproviders"
	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/automations"
	"github.com/ly-solutions/harnessly/internal/hub/buildinfo"
	"github.com/ly-solutions/harnessly/internal/hub/config"
	"github.com/ly-solutions/harnessly/internal/hub/dbblobs"
	"github.com/ly-solutions/harnessly/internal/hub/designaccess"
	"github.com/ly-solutions/harnessly/internal/hub/designrender"
	"github.com/ly-solutions/harnessly/internal/hub/devices"
	"github.com/ly-solutions/harnessly/internal/hub/dist"
	"github.com/ly-solutions/harnessly/internal/hub/docs"
	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/efficiency"
	"github.com/ly-solutions/harnessly/internal/hub/env"
	"github.com/ly-solutions/harnessly/internal/hub/eval"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
	"github.com/ly-solutions/harnessly/internal/hub/events"
	"github.com/ly-solutions/harnessly/internal/hub/ext"
	"github.com/ly-solutions/harnessly/internal/hub/features"
	"github.com/ly-solutions/harnessly/internal/hub/history"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/hubsafe"
	"github.com/ly-solutions/harnessly/internal/hub/ingest"
	"github.com/ly-solutions/harnessly/internal/hub/jobs"
	"github.com/ly-solutions/harnessly/internal/hub/leader"
	"github.com/ly-solutions/harnessly/internal/hub/limits"
	"github.com/ly-solutions/harnessly/internal/hub/link"
	"github.com/ly-solutions/harnessly/internal/hub/machaccess"
	"github.com/ly-solutions/harnessly/internal/hub/machines"
	"github.com/ly-solutions/harnessly/internal/hub/mail"
	"github.com/ly-solutions/harnessly/internal/hub/metrics"
	"github.com/ly-solutions/harnessly/internal/hub/migration"
	"github.com/ly-solutions/harnessly/internal/hub/mrsource"
	"github.com/ly-solutions/harnessly/internal/hub/noticehub"
	"github.com/ly-solutions/harnessly/internal/hub/orgs"
	"github.com/ly-solutions/harnessly/internal/hub/orgtriggers"
	"github.com/ly-solutions/harnessly/internal/hub/projreg"
	"github.com/ly-solutions/harnessly/internal/hub/provider"
	"github.com/ly-solutions/harnessly/internal/hub/proxy"
	"github.com/ly-solutions/harnessly/internal/hub/pushapns"
	"github.com/ly-solutions/harnessly/internal/hub/ratelimit"
	"github.com/ly-solutions/harnessly/internal/hub/rates"
	"github.com/ly-solutions/harnessly/internal/hub/relay"
	"github.com/ly-solutions/harnessly/internal/hub/repl"
	"github.com/ly-solutions/harnessly/internal/hub/rollout"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hub/spaces"
	"github.com/ly-solutions/harnessly/internal/hub/sshinstall"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hub/storehub"
	"github.com/ly-solutions/harnessly/internal/hub/switches"
	"github.com/ly-solutions/harnessly/internal/hub/tbotjoin"
	"github.com/ly-solutions/harnessly/internal/hub/tenant"
	"github.com/ly-solutions/harnessly/internal/hub/ticket"
	"github.com/ly-solutions/harnessly/internal/hub/usage"
	"github.com/ly-solutions/harnessly/internal/hub/vaultsvc"
	"github.com/ly-solutions/harnessly/internal/hub/webpkg"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/resetnews"
	"github.com/ly-solutions/harnessly/internal/safego"
	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/secrets/vaultkv"
	"github.com/ly-solutions/harnessly/internal/sites"
)

// Options are what the hub is built from. Only Config, DB and Mailer are required.
type Options struct {
	Config *config.Config
	DB     *store.DB
	Mailer mail.Mailer
	Log    *slog.Logger
	// Now is the clock; nil means time.Now.
	Now     func() time.Time
	Limiter *ratelimit.Limiter
	// HTTPClient and Endpoints are for the calls to sign-in providers; tests move them.
	HTTPClient *http.Client
	Endpoints  auth.Endpoints
	// UI is the built hub page (index.html and assets/); nil serves a note instead. Config.WebDir, when set, wins.
	UI fs.FS
	// Workspace is the runtime's built page (web/dist): the fleet's workspace at /agents/ (internal/hub/proxy/workspace.go).
	// nil leaves /agents/ to the hub's page.
	Workspace fs.FS
	// SourcesManual keeps the rebinder of managed connections from running by itself: a test ticks it.
	SourcesManual bool
	// OAuthRootCAs are the authorities the hub's own requests to OAuth providers trust (nil: the system's); a test sets
	// its provider's.
	OAuthRootCAs *x509.CertPool
	// SSHDial opens the connections of the SSH install way; nil uses the network. Tests move it.
	SSHDial sshinstall.Dialer
	// SSHOnlineWait shortens the last step of an SSH install (tests).
	SSHOnlineWait time.Duration
	// SiteBlobs replaces the store of the sites' files (tests); nil: the configured folder or bucket.
	SiteBlobs sites.Blobs
	// DBBucket stands for the hub's bucket with HUB_DB_BLOBS=s3 (tests); nil: what the settings say.
	DBBucket sites.Blobs
	// AgentTimeout shortens every wait for an agent's answer in the owner endpoints (tests).
	AgentTimeout time.Duration
	// EnvFeatures says which parts of the environment section are on for an organization; nil: the ones HUB_ENV_FEATURES
	// names, for every organization.
	EnvFeatures env.FeatureGate
	// Provider replaces the machines' provider that the settings (HUB_PROVIDER*) name (tests).
	Provider provider.Provider
	// Features says whether an organization has a feature on; nil: the resources, load and operations of machines are
	// on for every organization when HUB_MACHINE_RESOURCES=on, else dark (docs/hub/machines-resources.md).
	Features machines.FeatureGate
	// Ext replaces the registry the settings (HUB_EXTENSIONS*) name (tests).
	Ext *ext.Registry
	// Publisher carries the machines' live events to the organization's channel; nil: the space's own stream.
	Publisher machines.Publisher
	// SafeKV replaces the server of the machines' safes that HUB_SECRETS_VAULT_* name (tests).
	SafeKV secrets.KV
	// StoreMeta and StoreBlobs replace the store's configured drivers (tests); the hub does not close them.
	StoreMeta  filestore.MetaStore
	StoreBlobs filestore.BlobStore
}

// Hub is the assembled hub.
type Hub struct {
	// now is Options.Now; nil means time.Now (clock).
	now func() time.Time
	// rolesChanged wakes a space's machines and pages on this replica and the others (Sinopia's OnAccessChanged); nil
	// without a store.
	rolesChanged func(spaceID string)
	// search keeps the hub's search index up to date from the store's writes; nil without a store.
	search  *searchsync.Sync
	Handler http.Handler
	// Internal serves what the hub's replicas say to one another (HUB_REPLICAS); nil without them. It gets a listener
	// of its own (HUB_REPLICA_LISTEN) and is never mounted on Handler.
	Internal http.Handler
	// Metrics serves the hub's numbers at /metrics in the Prometheus text format, unauthenticated. It gets a listener
	// of its own (HUB_METRICS_LISTEN) and is never mounted on Handler.
	Metrics http.Handler

	// Rollout says whether a rollout is under way and takes the pipeline's word about it.
	Rollout   *rollout.Service
	Auth      *auth.Service
	Spaces    *spaces.Service
	Orgs      *orgs.Service
	Analytics *analytics.Service
	// Env is the environment and the catalog of the organizations; its endpoints answer 404 while the features are off.
	Env *env.Service
	// Features are the organizations' flags.
	Features *features.Store
	// Switches are the rollout switches by person and machine.
	Switches *switches.Store
	Machines *machines.Service
	// Ingest pulls the machines' spend facts; nil unless HUB_USAGE_INGEST=on.
	Ingest *ingest.Service
	// History keeps the people's chats (HUB_HISTORY); nil when it is off.
	History *history.Service
	// historySweep removes the copies of chats deleted on their machines after their term; nil: nothing is removed.
	historySweep *history.Sweeper
	// blobs is the part of the database kept in the hub's bucket (HUB_DB_BLOBS); nil without a bucket.
	blobs *dbblobs.Blobs
	// Limits sends the machines their limit lists; nil while HUB_LIMITS_ENFORCE=off.
	Limits *limits.Pusher
	// EnvPush sends the machines their environment lists; nil without a feature on.
	EnvPush *env.Pusher
	Relay   *relay.Service
	Proxy   *proxy.Service
	// Docs is the documents and boards of the installation (HUB_DOCS).
	Docs *docs.Service
	// Efficiency serves the figures of the «Эффективность» screen behind the organization flag.
	Efficiency *efficiency.Service
	// Automations is the rules and runs of the installation (HUB_AUTOMATIONS).
	Automations *automations.Service
	// Bus is the journal of events and its subscriptions (HUB_EVENT_BUS, docs/hub/event-bus.md); nil when off.
	Bus *eventbus.Bus
	// Sources keeps the managed connections and binds them to machines; nil without the event bus.
	Sources *sources.Service
	// OrgTriggers keeps the trigger templates of organizations and teams and rolls them out; nil without the
	// event bus.
	OrgTriggers   *orgtriggers.Service
	sourcesManual bool
	// Design is who may see and change a machine's designs, and the guest links to them.
	Design *designaccess.Service
	// Render is the queue of the design pictures the hub's render worker draws; nil without HUB_RENDER_TOKEN.
	Render *designrender.Service
	// Notices keeps the person's notices in the hub's database, behind the switch hub-notices.
	Notices *noticehub.Service
	// TbotJoin gives the machines the join tokens of their Teleport identities once the person approved.
	TbotJoin *tbotjoin.Service
	Dist     *dist.Handler
	SSH      *sshinstall.Service
	Dialer   *link.Dialer
	// DeviceRegistry is the links of the people's desktop shells, apart from the machines'.
	DeviceRegistry *link.Registry
	Devices        *devices.Service
	// Dot is the proactive agent in the hub, gated by rollout switch hub-dot.
	Dot      *dot.Service
	Registry *link.Registry
	// Jobs is the pool of builders and the queue of heavy jobs; nil with HUB_BUILDERS=off.
	Jobs   *jobs.Service
	Events *events.Broker
	// OrgEvents is the bus of the organizations' live stream (GET /api/orgs/{org}/events).
	OrgEvents *events.MemoryBus
	// Fleet is the bus of the workspace page's live channel (GET /api/v2/machines/events).
	Fleet   *events.FleetBus
	Tickets *ticket.Store
	// Sites is the published-sites module; nil when HARNESSLY_SITES is off.
	Sites *sites.Service
	// Ext is the registry of the extension adapters (docs/hub/extensions.md); nil unless HUB_EXTENSIONS=on.
	Ext *ext.Registry
	// Safe keeps the machines' safes on the hub's server; nil when HUB_SECRETS_VAULT_ADDR is not set.
	Safe *hubsafe.Broker
	// appTokens signs the platform's token for apps' backends (apptoken.go); nil when HUB_APP_TOKEN=off.
	appTokens *appTokens
	// Store keeps the spaces' collections the machines sync with (docs/hub/store.md); nil only in tests that build the API without one.
	Store *storehub.Store
	// Migration is the journal of the move of the machines' data into the store (docs/migrations); nil with
	// the store off.
	Migration *migration.Service

	cfg     *config.Config
	db      *store.DB
	log     *slog.Logger
	limiter *ratelimit.Limiter

	// relay passes this replica's events to the other replicas' streams; nil for a single process.
	relay *events.Relay
	// lead picks the replica that does the jobs that must run once; nil for a hub of one process (it leads always).
	lead *leader.Leader
	// draining is set once the hub is being stopped: it answers that it is not ready while it still serves.
	draining atomic.Bool
}

// AppsView serves the apps from the store (appsview.Hub): guest links, and a space's apps to its members with every
// machine off; the hub's main sets it, as DesignView. Nil: an app opens only on a machine.
var AppsView func(st *storehub.Store, dataDir string, log *slog.Logger) storehub.AppsViewer

// DesignView makes the store's view of design projects (designview.Hub): guest links and the team's reads and edits
// through the hub with no machine. The hub's main sets it; this package does not import the view, whose design code
// imports the agent, whose tests import this package. Nil: projects are read from the machines only.
var DesignView func(st *storehub.Store, db *store.DB, derived bool, dataDir string, app fs.FS, log *slog.Logger) designaccess.Viewer

// New builds the hub.
func New(o Options) (*Hub, error) {
	cfg, db := o.Config, o.DB
	log := o.Log
	if log == nil {
		log = slog.Default()
	}
	if o.Limiter == nil {
		o.Limiter = ratelimit.New()
		if o.Now != nil {
			o.Limiter = o.Limiter.WithClock(o.Now)
		}
	}
	host, err := hubproto.DialHost(cfg.AgentURL)
	if err != nil {
		return nil, err
	}

	if cfg.TunnelMemory > 0 {
		link.SetTunnelMemory(cfg.TunnelMemory)
	}
	h := &Hub{now: o.Now, cfg: cfg, db: db, log: log, limiter: o.Limiter, Registry: link.NewRegistry(), DeviceRegistry: link.NewRegistry(), Events: events.NewBroker(), Tickets: ticket.NewShared(db, o.Now)}
	if cfg.Replicas {
		id := cfg.ReplicaID
		if id == "" {
			id = link.NewID()
		}
		c := &link.Cluster{DB: db, ID: id, Addr: cfg.ReplicaAddr, Secret: cfg.ReplicaSecret, Log: log}
		h.Registry.SetCluster(c)
		// The desktop shells' links have a directory and a path of the hop of their own.
		dc := &link.Cluster{DB: db, ID: id, Addr: cfg.ReplicaAddr, Secret: cfg.ReplicaSecret, Log: log, Kind: link.DeviceKind}
		h.DeviceRegistry.SetCluster(dc)
		hop := http.NewServeMux()
		hop.Handle("/internal/replica/v1/"+link.DeviceKind+"/", dc.Handler())
		hop.Handle("/", c.Handler())
		h.Internal = recoverer(log, hop)
		h.lead = leader.New(db, id, log, o.Now)
	}
	h.Rollout = &rollout.Service{DB: db, Replica: cfg.ReplicaID, Token: cfg.RolloutToken, Log: log, Now: o.Now}
	if c := h.Registry.Cluster(); c != nil {
		h.Rollout.Replica = c.ID
	}
	h.Auth, err = auth.New(auth.Deps{Config: cfg, DB: db, Mailer: o.Mailer, Limiter: o.Limiter, Log: log, Now: o.Now, HTTPClient: o.HTTPClient, Endpoints: o.Endpoints})
	if err != nil {
		return nil, err
	}
	var px *proxy.Service
	orgBus := events.NewMemoryBus(o.Now)
	h.OrgEvents = orgBus
	h.Fleet = events.NewFleetBus()
	if c := h.Registry.Cluster(); c != nil {
		// What one replica tells its event streams reaches the streams open on the others.
		if db.CanListen() {
			h.relay = events.NewRelay(c.ID, db, h.Events, h.Fleet, orgBus, log)
		} else {
			log.Warn("HUB_REPLICAS=on without a database connection that can LISTEN (a pooler in transaction mode needs HUB_DB_MIGRATE_URL): a person's event stream hears only the replica it is open on")
		}
	}
	// The workspace page follows the machines of the spaces its person may see: every event of a machine in a space
	// tells the pages that watch the space to read their list again.
	h.Events.SetTap(func(spaceID string, e events.Event) {
		if e.Name == "machine" || e.Name == "machineRemoved" {
			h.Fleet.TouchSpace(spaceID)
		}
	})
	h.Spaces = spaces.New(spaces.Deps{
		Config: cfg, DB: db, Auth: h.Auth, Mailer: o.Mailer, Events: h.Events, Limiter: o.Limiter, Log: log, Now: o.Now,
		OnMemberGone: func(spaceID, userID string) { px.Kick(spaceID, userID) },
		OnAccess:     h.accessChanged,
		OnMachineGone: func(m store.Machine) {
			if h.Machines != nil {
				h.Machines.Revoked(m)
			}
		},
		OrgEvents: h.OrgEvents,
		OnPeople:  h.Fleet.TouchUser,
	})
	var budgetSink machines.BudgetSink
	limitsChanged := func() {}
	if cfg.LimitsEnforce != hubproto.EnforceOff {
		h.Limits = limits.NewPusher(limits.PushDeps{DB: db, Reg: h.Registry, Mode: cfg.LimitsEnforce, Log: log, Now: o.Now})
		budgetSink, limitsChanged = h.Limits, h.Limits.Kick
	}
	rb := &rates.Book{DB: db, URL: cfg.RatesURL, Client: o.HTTPClient, Log: log, Now: o.Now}
	h.Features = features.New(db, cfg.Features, o.Now)
	h.Switches = switches.New(db, o.Now).WithDefaults(cfg.SwitchDefaults())
	h.Auth.SetSwitches(h.Switches)
	if kv := o.SafeKV; kv != nil || cfg.SafeVault != nil {
		if kv == nil {
			c, err := vaultkv.New(*cfg.SafeVault)
			if err != nil {
				return nil, fmt.Errorf("HUB_SECRETS_VAULT_*: %w", err)
			}
			kv = c
		}
		prefix := cfg.SafePrefix
		if prefix == "" {
			prefix = "harnessly"
		}
		h.Safe = hubsafe.New(kv, prefix, cfg.SafeRefPrefixes)
	}
	var shared *sharedKey
	if cfg.Replicas {
		shared = &sharedKey{secret: cfg.SecretKey}
		if err := replicaKeyCheck(cfg); err != nil {
			return nil, err
		}
	}
	if h.appTokens, err = newAppTokens(cfg.AppToken, cfg.PublicURL, o.HTTPClient, shared); err != nil {
		return nil, err
	}
	if h.appTokens != nil && o.Now != nil {
		h.appTokens.signer.SetClock(o.Now)
	}
	h.Orgs = orgs.New(orgs.Deps{Config: cfg, DB: db, Auth: h.Auth, Limiter: o.Limiter, Log: log, Now: o.Now, LimitsChanged: limitsChanged, Rates: rb, Features: h.Features, Rollout: h.Switches, Events: h.OrgEvents, PeopleChanged: h.Fleet.TouchUser, AccessChanged: h.accessChanged,
		MemberGone: func(spaceID, userID string) { px.Kick(spaceID, userID) },
		MachineGone: func(m store.Machine) {
			if h.Machines != nil {
				h.Machines.Revoked(m)
			}
		},
		EnvChanged: func() {
			if h.EnvPush != nil {
				h.EnvPush.Kick()
			}
		}})
	h.Analytics = analytics.New(analytics.Deps{DB: db, Gate: h.Orgs.Gate, Log: log, Now: o.Now, Rates: rb, Cache: cfg.AnalyticsCache})
	// A part is on for an organization when the instance switches it on for all (HUB_ENV_FEATURES, HUB_MACHINE_RESOURCES)
	// or the organization's flags say so (features.Store: HUB_FEATURES_FORCE, the org's choice, HUB_FEATURES_DEFAULT).
	envFeatures := o.EnvFeatures
	if envFeatures == nil {
		envFeatures = anyGate{env.StaticFeatures(cfg.EnvFeatures), h.Features}
	}
	installValues := env.InstallValues(cfg.BoardsPublicURL, cfg.ArtifactsPublicURL)
	var builtInApps []env.BuiltInApp
	if cfg.EnvApps {
		builtInApps = env.WithFlags(env.BuiltInApps(env.BuiltInAppSource{RepoURL: cfg.BoardsAppRepo, Branch: cfg.BoardsAppBranch},
			env.BuiltInAppSource{RepoURL: cfg.ArtifactsAppRepo, Branch: cfg.ArtifactsAppBranch}), cfg.Features.Force, cfg.Features.Default)
	}
	// The templates the document adds are known to this hub from here on: an organization's provider may name one.
	if err := extproviders.SetConfigured(cfg.Installation.Presets()); err != nil {
		return nil, fmt.Errorf("installation document: providerPresets: %w", err)
	}
	providers := installationProviders(cfg.Installation)
	h.Env = env.New(env.Deps{DB: db, Providers: providers, Gate: h.Orgs.Gate, Features: envFeatures, Recommended: cfg.EnvRecommended, Install: installValues, Apps: builtInApps, Installation: h.installationBlock, Publisher: orgEvents{db: db, broker: h.Events}, Reg: h.Registry, Log: log, Now: o.Now,
		Changed: func() {
			if h.EnvPush != nil {
				h.EnvPush.Kick()
			}
		}})
	var usageSink machines.UsageSink
	if cfg.UsageIngest {
		// The price list starts from the runtime's own numbers; a row an administrator corrected is never overwritten.
		sctx, scancel := context.WithTimeout(context.Background(), 30*time.Second)
		n, err := usage.Seed(sctx, db.S())
		scancel()
		if err != nil {
			return nil, fmt.Errorf("price list: %w", err)
		}
		if n > 0 {
			log.Info("price list seeded", "rows", n)
		}
		// Calls that came before their model had a price get it now; in the background, so a long backlog does not hold
		// the start.
		safego.Go("price stored calls", func() {
			pctx, pcancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer pcancel()
			if n, err := usage.PriceUnpriced(pctx, db.S()); err != nil {
				log.Warn("pricing stored calls", "err", err)
			} else if n > 0 {
				log.Info("stored calls priced", "calls", n)
			}
		})
		h.Ingest = ingest.New(ingest.Deps{DB: db, Reg: h.Registry, Log: log, Now: o.Now})
		usageSink = h.Ingest
	}
	var envSink machines.EnvSink
	// An organization may switch the environment on at any time, so the pusher is always there; it pushes nothing to the
	// machines of an organization whose feature is off.
	h.EnvPush = env.NewPusher(env.PushDeps{DB: db, Providers: providers, Reg: h.Registry, Features: envFeatures, Recommended: cfg.EnvRecommended, Install: installValues, Apps: builtInApps, Installation: h.installationBlock, Publisher: orgEvents{db: db, broker: h.Events}, Log: log, Now: o.Now})
	h.Env.UsePusher(h.EnvPush)
	envSink = h.EnvPush
	machineFeatures := o.Features
	if machineFeatures == nil {
		var static []string
		if cfg.Machines.Resources {
			static = []string{machines.FeatureResources}
		}
		machineFeatures = anyGate{env.StaticFeatures(static), h.Features}
	}
	h.Ext = o.Ext
	if h.Ext == nil && cfg.Extensions.On {
		specs, err := ext.LoadSpecs(cfg.Extensions.File)
		if err != nil {
			return nil, err
		}
		if h.Ext, err = ext.NewRegistry(specs, ext.Config{}); err != nil {
			return nil, err
		}
	}
	prov := o.Provider
	if prov == nil {
		if prov, err = newProvider(cfg); err != nil {
			return nil, err
		}
	}
	linkKey, err := sshinstall.MasterKey(cfg.DataDir, cfg.SecretKey)
	if err != nil {
		log.Warn("design access: no hub key, guest link addresses are not kept", "error", err)
		linkKey = nil
	}
	// The key the preview slot hosts sign their cookies with; none without the hub key, and then they stay shut.
	var slotKey []byte
	if linkKey != nil {
		sum := sha256.Sum256(append([]byte("harnessly-hub/preview-slot/v1\x00"), linkKey...))
		slotKey = sum[:]
	}
	var notice designaccess.Notice
	if n, ok := o.Mailer.(mail.Noticer); ok {
		notice = func(ctx context.Context, to, subject, body, link string) error {
			_, err := n.SendNotice(ctx, to, subject, body, link)
			return err
		}
	}
	closedUnrecorded := cfg.DesignAccess.ClosedUnrecorded
	if !cfg.DesignAccess.UnrecordedSet {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if closedUnrecorded, err = db.S().DesignUnrecordedClosed(ctx); err != nil {
			return nil, fmt.Errorf("design access defaults: %w", err)
		}
	}
	designPolicy := store.DesignPolicy{Placement: cfg.DesignAccess.Placement, Copies: cfg.DesignAccess.Copies}
	if designPolicy.Placement == "" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if designPolicy, err = db.S().DesignPolicyDefault(ctx); err != nil {
			return nil, fmt.Errorf("design policy default: %w", err)
		}
	}
	h.Design = designaccess.New(designaccess.Deps{
		DB: db, Reg: h.Registry, Log: log, Now: o.Now, HubURL: cfg.PublicURL, ShareURL: cfg.DesignShareURL, StaticGuests: cfg.DesignSnapshotLinks,
		ShareAliases: cfg.DesignShareAliases, PlatformAPI: cfg.DesignPlatformAPI, Transport: func(id string) http.RoundTripper { return px.Transport(id) },
		LinkKey: linkKey, Notice: notice,
		Bell: func(ctx context.Context, machineID, to, key, title, text, link string) {
			machineNotice(ctx, db, px, cfg.PublicURL, cfg.DesignPlatformAPI, h.Notices, machineID, to, key, title, text, link)
		}, Shared: true, Kits: kitAccess(cfg, db, o),
		TeamLevel: cfg.DesignAccess.TeamLevel, ClosedUnrecorded: closedUnrecorded, TrustedProxies: cfg.TrustedProxies, DesignPolicy: designPolicy,
		Opens: (&machaccess.Checker{Config: cfg, DB: db, Authz: h.Spaces.Authz, IsAdmin: h.Auth.IsInstanceAdmin, Log: log,
			Switches: h.Switches, Now: o.Now}).Opens,
		HomeOn: func(ctx context.Context, email, machineID string) bool {
			return h.Switches != nil && h.Switches.On(ctx, designaccess.HomeSwitch, email, machineID)
		},
		Who: func(r *http.Request) (store.User, bool) {
			p, err := h.Auth.Authenticate(r)
			if err != nil || p == nil || p.User.DisabledAt != nil {
				return store.User{}, false
			}
			return p.User, true
		},
	})
	func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		h.Design.ReconcileLinks(ctx)
	}()
	h.Efficiency = &efficiency.Service{DB: db, OrgGate: h.Orgs.OrgGate, Features: h.Features, Switches: h.Switches, Now: o.Now}
	h.Docs = docs.New(docs.Deps{Config: cfg, LinkKey: linkKey, DB: db, Auth: h.Auth, Log: log, Now: o.Now, Links: h.Registry, Gate: h.Switches, AppToken: h.appTokenSubject, Bell: func(ctx context.Context, userID, email, key, title, text, link string) bool {
		return h.Notices.RingMention(ctx, userID, email, key, title, text, link)
	}, Notice: func(ctx context.Context, to, subject, body, link string) error {
		if n, ok := o.Mailer.(mail.Noticer); ok {
			_, err := n.SendNotice(ctx, to, subject, body, link)
			return err
		}
		return nil
	}})
	if cfg.EventBus {
		h.Bus = eventbus.New(db, log, o.Now)
		h.Bus.SetContentKey(linkKey) // the sealed text of chat events (HRN-2044)
		// Sinopia says its changes of access on the bus; the pages' polls of a space wake on them on every replica.
		h.Design.UseBus(h.Bus)
		h.Bus.Retention = cfg.EventBusRetention
		h.Bus.SetEmitLimits(eventbus.EmitLimit{Rate: cfg.EventsEmitRate, Burst: cfg.EventsEmitBurst},
			eventbus.EmitLimit{Rate: cfg.EventsEmitMaxRate, Burst: cfg.EventsEmitMaxBurst})
	}
	// Who may give a machine tasks, as the proxy decides it: a member of its space the access list lets that far.
	operates := &machaccess.Checker{Config: cfg, DB: db, Authz: h.Spaces.Authz, IsAdmin: h.Auth.IsInstanceAdmin, Log: log, Switches: h.Switches, Now: o.Now}
	h.Automations = automations.New(automations.Deps{Config: cfg, DB: db, Auth: h.Auth, Log: log, Now: o.Now, Links: h.Registry, Gate: h.Switches, Bus: h.Bus,
		Operates: func(ctx context.Context, userID string, m store.Machine) bool {
			if m.SpaceID == "" {
				return false
			}
			if _, err := h.Spaces.Access(ctx, userID, m.SpaceID); err != nil {
				return false
			}
			return operates.Check(ctx, userID, m) == nil
		},
		Bell: func(ctx context.Context, userID, email, icon, key, title, text, link string) bool {
			return h.Notices.RingAs(ctx, userID, email, icon, key, title, text, link)
		}})
	var sourcesSink machines.SourcesSink
	if h.Bus != nil {
		h.Sources = sources.New(sources.Deps{DB: db, Bus: h.Bus, Link: registryLink{h.Registry}, MasterKey: linkKey, Log: log, Now: o.Now,
			Secret: h.hookSecret, NoSpool: func(ctx context.Context, org string) bool { return h.Features.On(ctx, org, features.HooksNoSpool) },
			OAuth:       sources.OAuthNet{AllowPrivate: cfg.OAuthAllowPrivate, RootCAs: o.OAuthRootCAs, Route: cfg.OAuthRoute},
			CallbackURL: strings.TrimRight(cfg.PublicURL, "/") + sources.CallbackPath,
			Transport:   func(id string) http.RoundTripper { return h.Proxy.Transport(id) },
			LocalTools:  h.localToolsOn,
			ScoutLocal: func(ctx context.Context, by sources.Caller) bool {
				user, err := db.S().UserByID(ctx, by.User)
				return err == nil && h.Switches.On(ctx, switches.HubDot, user.Email, "")
			},
		})
		h.Automations.UseHooks(h.Sources)
		sourcesSink = h.Sources
		h.sourcesManual = o.SourcesManual
		h.OrgTriggers = orgtriggers.New(orgtriggers.Deps{DB: db, Sources: h.Sources, Log: log, Now: o.Now,
			Bell: func(ctx context.Context, userID, key, title, text, link string) bool {
				u, err := db.S().UserByID(ctx, userID)
				if err != nil {
					return false
				}
				return h.Notices.RingAs(ctx, userID, u.Email, "bell", key, title, text, link)
			}})
		h.Sources.UseRouter(h.OrgTriggers)
	}
	if o.DBBucket != nil {
		h.blobs = dbblobs.New(db, o.DBBucket, true, log, o.Now)
	} else if h.blobs, err = dbblobs.FromConfig(cfg, db, log, o.Now); err != nil {
		return nil, fmt.Errorf("HUB_DB_BLOBS: %w", err)
	}
	var historySink machines.HistorySink
	if cfg.History {
		h.History = history.New(history.Deps{DB: db, Blobs: h.blobs, Reg: h.Registry, Log: log, Now: o.Now,
			OnChatChange: func(userID string) {
				if h.Devices != nil {
					h.Devices.ChatsChanged(userID)
				}
			}})
		historySink = h.History
		if cfg.HistoryDeletedKeep > 0 {
			h.historySweep = history.NewSweeper(history.SweepDeps{DB: db, Log: log, Now: o.Now, Keep: cfg.HistoryDeletedKeep})
		}
	}
	h.TbotJoin = tbotjoin.New(tbotjoin.Deps{
		DB: db, On: cfg.TbotJoin.On, Gate: tbotjoin.GateFunc(func(ctx context.Context, feature, person, machine string) bool {
			return h.Switches != nil && h.Switches.On(ctx, feature, person, machine)
		}),
		Reg: h.Registry, Require: h.Auth.Require, Log: log, Now: o.Now,
		Cluster: &tbotjoin.Kube{URL: cfg.TbotJoin.KubeURL, Namespace: cfg.TbotJoin.Namespace, TokenFile: cfg.TbotJoin.TokenFile, CAFile: cfg.TbotJoin.CAFile},
		MayOpen: func(ctx context.Context, userID, machineID string) error {
			m, err := h.Machines.Authorize(ctx, userID, machineID, false)
			if err != nil {
				return err
			}
			if !h.Machines.Visible(ctx, userID, m) {
				return httpx.ErrNotFound
			}
			return nil
		},
		Bell: func(ctx context.Context, machineID, email, key, title, text, link string) {
			h.Notices.Ring(ctx, machineID, email, key, title, text, link)
		},
		Link: strings.TrimRight(cfg.PublicURL, "/") + "/",
	})
	apnsSvc, err := pushapns.New(cfg.APNs)
	if err != nil {
		log.Error("apns key not read: the iOS app's notifications are refused", "error", err)
	}
	var apnsSink machines.APNsSink = apnsSvc
	h.Machines = machines.New(machines.Deps{
		FleetFeatures: h.Features, EnvFeatures: envFeatures,
		Config: cfg, DB: db, Auth: h.Auth, Spaces: h.Spaces, Reg: h.Registry, Tickets: h.Tickets, Limiter: o.Limiter, Log: log, Now: o.Now,
		OnRevoked: func(machineID string) { px.Forget(machineID) }, OnClaimed: func() { h.EnvPush.Kick() }, Usage: usageSink, Budget: budgetSink, Env: envSink,
		Provider: prov, Features: machineFeatures, Publisher: o.Publisher, Design: h.Design, Projects: &projreg.Service{DB: db, Log: log, Now: o.Now}, NoticeSlot: hubNoticeSlot{h}, Docs: h.Docs, HubDocs: h.Docs.Told, Proposals: h.Env, TbotJoin: h.TbotJoin, APNs: apnsSink, Automations: hubAutomationsSink{h},
		History: historySink, Sources: sourcesSink, Switches: h.Switches, Notice: noticeOf(o.Mailer),
	})
	if cfg.Builders {
		h.Jobs = jobs.New(jobs.Deps{DB: db, Link: registryLink{h.Registry}, Offers: h.Machines.Offers, Dir: filepath.Join(cfg.DataDir, "jobs"), Log: log, Now: o.Now})
	}
	h.Analytics.UseMachines(h.Machines)
	h.Analytics.UseEvents(h.OrgEvents)
	if h.lead != nil {
		h.Analytics.UseLeader(h.lead.Held)
	}
	h.Analytics.UseFeatures(h.Features)
	h.Analytics.UseSwitches(h.Switches)
	h.Relay = relay.New(relay.Deps{Auth: h.Auth, DB: db, Machines: h.Machines, Reg: h.Registry, Log: log, Now: o.Now, Timeout: o.AgentTimeout})
	// The person's notices from the hub's database, before the design access: behind the switch hub-notices.
	h.Notices = noticehub.New(db, func(r *http.Request, email, machineID string) bool {
		return h.Switches != nil && h.Switches.On(r.Context(), noticehub.Switch, email, machineID)
	})
	h.Notices.Notices.Now = o.Now
	h.Notices.OnFor = func(ctx context.Context, email, machineID string) bool {
		return h.Switches != nil && h.Switches.On(ctx, noticehub.Switch, email, machineID)
	}
	h.Notices.UserID = func(ctx context.Context, email string) (string, bool) {
		u, err := db.S().UserByEmail(ctx, email)
		return u.ID, err == nil && u.DisabledAt == nil && u.ID != ""
	}
	if h.relay != nil {
		// A notice read on a device whose stream is on one replica goes from the person's devices on the others.
		var deliver func(string, json.RawMessage)
		send := h.relay.Notices(func(person string, data json.RawMessage) { deliver(person, data) })
		deliver = h.Notices.Relay(send)
	}
	webAssets := newWebAssetsFallback(cfg, log)
	px = proxy.New(proxy.Deps{Config: cfg, DB: db, Auth: h.Auth, Spaces: h.Spaces, Reg: h.Registry, Tickets: h.Tickets, Log: log, Now: o.Now, Design: noticehub.Chain{h.Notices, h.Design}, Features: h.Features, Workspace: o.Workspace, WebAssets: webAssets, History: cfg.History, VoiceTakes: cfg.VoiceTakes, Blobs: h.blobs, Pictures: h.History.FillPictures, Fleet: h.Fleet, Switches: h.Switches, SlotKey: slotKey, Rollout: h.Rollout.ServeState,
		CodexResets: &resetnews.Checker{URLs: cfg.CodexResetsURLs, Client: o.HTTPClient, Now: o.Now, Log: func(msg string, err error) { log.Info(msg, "err", err) }}})
	// a comment to the agent kept while the machine was off goes on as its author once the machine is back.
	h.Design.UseForward(px.ForwardAs)
	// A person whose sessions were all ended at once holds nothing open: neither the live streams of their spaces nor
	// what they had open on the machines.
	h.Auth.OnSessionsEnded(func(userID string) {
		spaces, err := db.S().SpacesByUser(context.Background(), userID)
		if err != nil {
			log.Warn("open streams not ended", "user", userID, "error", err)
			return
		}
		for _, sp := range spaces {
			h.Events.Kick(sp.ID, userID)
			px.Kick(sp.ID, userID)
		}
	})
	// The workspace's documents are the hub's own: no machine has to be up to open one.
	px.UseDocs(h.Docs.Handler(), h.Docs.Prefix(), h.Docs.ReaderAddress())
	// Inbox's urgent items ring the person's bell (behind hub-notices, as every hub news).
	px.UseBell(func(ctx context.Context, userID, email, key, title, text, link string) bool {
		return h.Notices.RingAs(ctx, userID, email, "bell", key, title, text, link)
	})
	h.Proxy = px
	h.Dist = dist.New(cfg.DistDir, cfg.AgentURL, buildinfo.Version, cfg.ContainerImage)
	h.Dist.PlatformAPI = cfg.DesignPlatformAPI
	if cfg.WebPackageURL != "" {
		// each replica keeps its own verified copy of the machines' page in its data folder.
		h.Dist.WebDir = filepath.Join(cfg.DataDir, "web-package")
	}
	if cfg.SSH {
		// The way is optional: a hub whose data folder cannot hold the key runs without it, and the page hides it.
		h.SSH, err = sshinstall.New(sshinstall.Deps{
			Config: cfg, DB: db, Auth: h.Auth, Spaces: h.Spaces, Machines: h.Machines, Reg: h.Registry, Events: h.Events,
			Limiter: o.Limiter, Log: log, Now: o.Now, Dial: o.SSHDial, OnlineWait: o.SSHOnlineWait,
		})
		if err != nil {
			log.Warn("SSH install is off: the key that protects the spaces' SSH keys is not available (HUB_SECRET_KEY, or a writable data folder)", "error", err)
			h.SSH = nil
		}
	}
	h.Dialer = &link.Dialer{
		DB: db, Reg: h.Registry, Limiter: o.Limiter, Log: log, Now: o.Now, Hooks: h.Machines.Hooks(), Host: host,
		MinAgentVersion: cfg.MinAgentVersion, ClientIP: h.Auth.ClientIP,
	}
	var desktopFeed func(context.Context, string) (hubproto.DeviceChatFeed, error)
	if h.History != nil {
		desktopFeed = func(ctx context.Context, owner string) (hubproto.DeviceChatFeed, error) {
			feed, err := px.DesktopChatFeed(ctx, owner)
			if err == nil && h.Notices != nil {
				feed.Inbox = desktopInbox(ctx, h.Notices, owner)
			}
			return feed, err
		}
	}
	h.Devices = devices.New(devices.Deps{DB: db, Dialer: h.Dialer, Reg: h.DeviceRegistry, Limiter: o.Limiter,
		ChatFeed: desktopFeed, SleepMove: px.MoveBeforeSleep, SwitchChanged: h.Switches.Invalidate,
		Require: h.Auth.Require, Log: log, Now: o.Now, Gate: h.Switches})
	h.Dot = dot.New(dot.Deps{
		ExplicitAutomations: h.Automations.ExplicitEnabled,
		DB:                  db, Sources: h.Sources, Bus: h.Bus, Jobs: h.Jobs, Gate: h.Switches, Links: h.Registry, Limiter: o.Limiter,
		Require: h.Auth.Require, Log: log, Now: o.Now, ChatDebounce: 25 * time.Second,
		// The worker reports through the machine agent's /automations/report, like a routine.
		PortEnv: cfg.AutomationsPortEnv, EnvPrefix: dot.EnvPrefixOf(cfg.AutomationsTokenEnv),
		RoutineResult: h.Automations.FinishDotRoutine,
		RecentWork:    h.recentOwnerWork,
		FilterKey:     cfg.DotFilterKey,
		EventContent:  h.Bus.ContentByID,
		Bell: func(ctx context.Context, userID, email, icon, key, title, text, link string) bool {
			return h.Notices.RingAs(ctx, userID, email, icon, key, title, text, link)
		},
		Telegram: func(ctx context.Context, userID, text string) bool {
			if h.Sources == nil {
				return false
			}
			via, err := h.Sources.PushSelf(ctx, userID, text)
			if err != nil && !errors.Is(err, sources.ErrNoSelfPush) {
				log.Warn("dot telegram push", "user", userID, "connection", via, "err", err)
			}
			return err == nil
		},
		SendTelegram: func(ctx context.Context, userID, chatID, text string) error {
			if h.Sources == nil {
				return sources.ErrNoSelfPush
			}
			via, err := h.Sources.SendTelegramChat(ctx, userID, chatID, text)
			if err != nil {
				log.Warn("dot telegram send", "user", userID, "connection", via, "err", err)
			}
			return err
		},
	})

	h.Automations.UseDot(h.Dot)
	if err := h.newSites(o); err != nil {
		return nil, err
	}
	var appsView storehub.AppsViewer
	if err := h.newStore(o); err != nil {
		return nil, err
	}
	if cfg.VaultKeys != "" {
		// The hub's central password safe (docs/hub/vault.md); without HUB_VAULT_KEYS the page's /vault calls go to a machine as before.
		if kr, err := vaultsvc.ParseKeys(cfg.VaultKeys); err != nil {
			log.Warn("the password safe is off: HUB_VAULT_KEYS is not valid", "error", err)
		} else {
			px.UseVault(vaultsvc.New(db, vaultsvc.Config{Keyring: kr, SharedMembers: vaultsvc.Emails(cfg.VaultSharedMembers), SharedEditors: vaultsvc.Emails(cfg.VaultSharedEditors)}, log, o.Now))
		}
	}
	if h.Store != nil {
		px.UseUploads(h.Store)
		h.Migration = migration.NewService(migration.New(h.db, o.Now), h.Auth, h.Store.SessionMachine, h.mayOpenMachine,
			h.mayChangeMachine, h.Store)
		if h.History != nil {
			now := o.Now
			if now == nil {
				now = time.Now
			}
			h.Migration.UseSidebars(h.db, func() int64 { return now().UnixMilli() })
		}
		// guest links read their projects from the store, put into folders of the hub; no machine takes part.
		var designV designaccess.Viewer
		if DesignView != nil {
			if v := DesignView(h.Store, h.db, cfg.DesignDerived, cfg.DataDir, o.Workspace, log); v != nil {
				h.Design.UseView(v)
				designV = v
			}
		}
		// an app's guest link opens from the store, with the machine that made it off.
		if AppsView != nil && appsView == nil {
			appsView = AppsView(h.Store, cfg.DataDir, log)
		}
		h.newSearch(designV, appsView)
		// GitHub #193: a role given in a space reaches its machines at once, on every replica, not after the long poll
		// and the views' cache ran out.
		changed := func(spaceID string) { h.Store.AccessChanged(spaceID); h.Design.SpaceChanged(spaceID) }
		h.rolesChanged = changed
		if h.relay != nil {
			send := h.relay.Access(changed)
			h.rolesChanged = func(spaceID string) { changed(spaceID); send(spaceID) }
		}
		h.Design.OnAccessChanged(h.rolesChanged)
		if h.Bus != nil {
			// the store journals its writes (revision.committed) and wakes its machines on access.changed.
			h.Store.UseBus(h.Bus)
		}
		// the pictures of the boards of a machine that is off are drawn by the hub's render worker.
		if designV != nil {
			h.Render = designrender.New(h.db, func(ctx context.Context, spaceID string) (designrender.Room, error) {
				return h.Store.ThumbsRoom(ctx, spaceID)
			}, func(j designrender.Job) string {
				at := int64(0)
				if j.Kind == designrender.KindPage {
					at = j.Rev
				}
				return h.Design.RenderLocation(j.MachineID, j.OwnerID, j.Prefix, j.Project, j.Board, at)
			}, cfg.RenderToken, o.Now, log)
			h.Render.UseCovers(func(ctx context.Context, spaceID string) (designrender.Room, error) {
				return h.Store.CoversRoom(ctx, spaceID)
			})
			// The board check and the exports of a machine that is off run on a copy of the project from the store.
			if b, ok := designV.(interface {
				Bundle(ctx context.Context, spaceID, project string, rev int64, w io.Writer) error
			}); ok {
				h.Render.UseBundles(b.Bundle)
			}
			if h.Render != nil {
				h.Design.UseRenderQueue(renderQueue{h.Render})
			}
		}
		// a machine that is off answers for the apps' checks by the verdict it left in the project's record.
		h.Design.UseVerdicts(h.Store.Record)
		// with the machine off the hub answers the kits' reads and publishing a site, and keeps comments for the agent.
		if h.Sites != nil {
			h.Design.UseSites(designSites{h})
		}
	}

	var page http.Handler
	switch {
	case cfg.WebDir != "":
		page = newUI(os.DirFS(cfg.WebDir), true, cfg.BasePath)
	case o.UI != nil:
		page = newUI(o.UI, false, cfg.BasePath)
	default:
		page = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(noUI))
		})
	}

	if u, ok := page.(*ui); ok {
		u.fallback = webAssets
		if h.extUIOn() {
			u.frames = h.Ext.FrameOrigins()
		}
	}
	if webAssets != nil && cfg.WebDir == "" {
		publishWebAssets(webAssets, o.UI, o.Workspace, log)
	}

	mux := http.NewServeMux()
	h.mountManagement(mux, o.Now)
	mux.HandleFunc("GET /healthz", h.healthz)
	mux.HandleFunc("GET /readyz", h.readyz)
	mux.Handle("GET /api/config", httpx.Handler(h.config))
	mux.Handle("GET /api/capabilities", httpx.Handler(h.capabilities))
	mux.Handle("GET /api/ext/ui", httpx.Handler(h.extUI))
	mux.Handle("POST /api/rollout", httpx.Handler(h.Rollout.ServeMark))
	h.Auth.Mount(mux)
	h.Spaces.Mount(mux)
	h.Orgs.Mount(mux)
	h.Analytics.Mount(mux)
	h.Env.Mount(mux)
	h.Machines.Mount(mux)
	if h.Jobs != nil {
		(&jobs.Routes{S: h.Jobs, Guard: tenant.Guard{Auth: h.Auth, Spaces: h.Spaces, Machines: h.Machines}, Admit: h.Dialer.AdmitJobs}).Mount(mux, h.Spaces.Sub())
	}
	h.TbotJoin.Mount(mux)
	h.Docs.Mount(mux)
	h.Efficiency.Mount(mux)
	h.Automations.Mount(mux)
	if h.Bus != nil {
		prefix := cfg.DesignPlatformAPI
		if prefix == "" {
			prefix = "/api/platform"
		}
		h.Bus.Mount(mux, prefix, h.Auth)
		h.OrgTriggers.Mount(mux, h.Orgs.Gate)
		// An event a person's own system sends by API (POST /events) reaches the person's rules.
		h.Bus.OnEmit(h.Automations.APIEvent)
	}
	if h.SSH != nil {
		h.SSH.Mount(h.Spaces.Sub())
	} else {
		// Off by setting or for want of a key: the route answers what the contract says rather than not existing.
		off := h.Auth.Require(func(http.ResponseWriter, *http.Request, *auth.Principal) error { return httpx.ErrProviderOff })
		h.Spaces.Sub().Handle("GET /api/spaces/{spaceId}/machines/ssh", off)
		h.Spaces.Sub().Handle("POST /api/spaces/{spaceId}/machines/ssh", off)
	}
	h.Relay.Mount(mux)
	h.Dist.Mount(mux)
	h.Dist.MountAdmin(mux, func(f func(http.ResponseWriter, *http.Request, bool) error) httpx.Handler {
		return h.Auth.Require(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error { return f(w, r, p.Admin) })
	})
	h.mountSwitches(mux)
	h.mountConnections(mux)
	h.Proxy.Mount(mux)
	if h.Sites != nil {
		h.Sites.Mount(mux)
		mux.Handle("GET /api/site-entry", httpx.Handler(h.siteEntry))
		mux.Handle("GET /api/site-check", httpx.Handler(h.siteCheck))
		mux.Handle("POST /agent/sites", httpx.Handler(h.siteSession))
		if h.cfg.FleetSitesSecret != "" {
			mux.Handle("POST /agent/fleet-sites", httpx.Handler(h.fleetSiteSession))
		}
		if !h.Sites.Subdomains() {
			mux.Handle("/sites/", h.Sites.PathEdge())
		}
	}
	if h.Store != nil {
		h.Store.Mount(mux)
		h.Migration.Mount(mux)
	}
	if h.Render != nil {
		mux.Handle("POST "+designrender.ClaimPath, httpx.Handler(h.Render.ServeClaim))
		mux.Handle("POST "+designrender.DonePath, httpx.Handler(h.Render.ServeDone))
		mux.Handle("GET "+designrender.BundlePath, httpx.Handler(h.Render.ServeBundle))
		mux.Handle("POST "+designrender.ProgressPath, httpx.Handler(h.Render.ServeProgress))
	}
	// Nothing under /internal/ is for the outside: the replicas' hop has a listener of its own (Internal).
	mux.Handle("/internal/", http.NotFoundHandler())
	mux.Handle("GET /agent/v1", h.Dialer)
	mux.Handle("POST "+hubproto.SecretsPath, httpx.Handler(h.agentSecrets))
	mux.Handle("POST "+hubproto.AppTokenPath, httpx.Handler(h.agentAppToken))
	if h.Sources != nil {
		mux.Handle("POST "+hubproto.SourcesPath, h.Sources.Handler(h.Dialer.AdmitSources))
		mux.Handle("POST "+hubproto.ConnPath, h.Sources.ConnHandler(h.Dialer.AdmitConn, h.connCaller))
		mux.Handle("GET "+sources.CallbackPath, h.Sources.CallbackHandler())
	}
	mux.HandleFunc("GET "+apptoken.JWKSPath, h.jwks)
	mux.HandleFunc("GET "+apptoken.DiscoveryPath, h.discovery)
	mux.Handle("GET /.well-known/harnessly", httpx.Handler(h.desktopDiscovery))
	mux.HandleFunc("DELETE /agent/v1", h.Dialer.ServeUnlink)
	// The people's desktop shells as devices (docs/hub/devices.md): each endpoint answers 404 to a person without the
	// rollout switch hub-devices.
	h.Devices.Mount(mux)
	// Proactive agent Dot: gated per-person by rollout switch hub-dot (404 when off).
	h.Dot.Mount(mux)
	// Messages between agents of different machines (docs/hub/peers.md): off unless HUB_PEERS=on, and then the paths
	// fall through to the 404 below, which the agent reads as "this hub does not carry them".
	if h.cfg.Peers {
		mux.Handle("POST /agent/peers/send", httpx.Handler(h.peersSend))
		mux.Handle("POST /agent/peers/directory", httpx.Handler(h.peersDirectory))
	}
	// The settings a person set on one machine, for all of their machines (docs/hub/settings-sync.md).
	mux.Handle("POST "+hubproto.SettingsPath, httpx.Handler(h.agentSettings))
	// A person's agent memory for all of the person's machines (docs/hub/memory-sync.md): off unless HUB_MEMORY_SYNC=on.
	if h.cfg.Memory {
		mux.Handle("POST "+hubproto.MemoryPullPath, httpx.Handler(h.memoryPull))
		mux.Handle("POST "+hubproto.MemoryPutPath, httpx.Handler(h.memoryPut))
		mux.Handle("POST "+hubproto.MemoryProjectsPath, httpx.Handler(h.memoryProjects))
	}
	if h.History != nil {
		mux.Handle("POST "+hubproto.HistoryReadPath, httpx.Handler(h.agentHistoryRead))
		mux.Handle("POST "+hubproto.HistorySearchPath, httpx.Handler(h.agentHistorySearch))
	}
	if h.Automations != nil && h.Automations.Enabled() {
		mux.Handle("POST "+hubproto.RoutinesPath, httpx.Handler(h.agentRoutines))
	}
	notFound := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { httpx.WriteError(w, r, httpx.ErrNotFound) })
	if appsView != nil {
		mux.Handle("/apps/guest/", appsView)                   // apps.GuestPrefix
		mux.HandleFunc("/apps/space/", h.appsMember(appsView)) // apps.MemberPrefix
		h.Spaces.Sub().Handle("GET /api/spaces/{spaceId}/apps", tenant.Guard{Auth: h.Auth, Spaces: h.Spaces}.Space(tenant.Member, h.spaceApps(appsView)))
	}
	mux.Handle("/api/", notFound)
	mux.Handle("/agent/", notFound)
	mux.Handle("/dl/", notFound)
	mux.Handle("/", page)

	csrf := h.Auth.CSRF(mux)
	// A separate origin for the guests of apps (HUB_APPS_GUEST_URL): it serves the guest links and nothing of the hub.
	guestHost := ""
	if u, err := url.Parse(cfg.AppsGuestURL); err == nil && cfg.AppsGuestURL != "" {
		guestHost = strings.ToLower(u.Host)
	}
	loopbackHub := isLoopbackHost(cfg.Host)
	isGuestHost := func(host string) bool { return guestHost != "" && strings.EqualFold(host, guestHost) }
	shares := h.Design.Public()
	legacyDocs := docs.LegacyRedirect(cfg.PublicURL)
	routed := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case isGuestHost(r.Host):
			if appsView == nil || !strings.HasPrefix(r.URL.Path, "/apps/guest/") {
				httpx.WriteError(w, r, httpx.ErrNotFound)
				return
			}
			appsView.ServeHTTP(w, r)
		case (guestHost != "" || !loopbackHub && strings.EqualFold(r.Host, cfg.Host)) && strings.HasPrefix(r.URL.Path, "/apps/guest/"):
			// With a host of their own the guest links are not served next to the hub's session. HRN-1755: and without
			// one they are not served there either, unless the hub is on this machine (local development).
			httpx.WriteError(w, r, httpx.ErrNotFound)
		case h.Design.IsShareAlias(r.Host) && !(cfg.DesignShareDocs && docGuestLink(mux, r)):
			// A former address of the guest links: /s/<token> goes on to the share host, nothing else is there.
			h.Design.ShareRedirect(w, r)
		case cfg.DesignShareDocs && (h.Design.IsShareHost(r.Host) || h.Design.IsShareAlias(r.Host)) && docGuestLink(mux, r):
			// HUB_DESIGN_SHARE_DOCS: a document's guest link (/d/<token>) opens under the address it was handed out at.
			// The page sets its own sandbox; the hub's session is not on this origin.
			mux.ServeHTTP(w, r)
		case cfg.ChatGuestLinks && h.Design.IsShareHost(r.Host) && strings.HasPrefix(r.URL.Path, "/chat/"):
			h.Proxy.ServeGuestChatSnapshot(w, r)
		case h.Design.IsShareHost(r.Host):
			// A guest link runs on its own origin: the page of one project and nothing of the hub.
			shares.ServeHTTP(w, r)
		case h.Sites != nil && h.Sites.IsSiteHost(r.Host):
			// A published site runs on its own origin and nothing of the hub: no API, no page, no sign-in.
			h.Sites.Edge().ServeHTTP(w, r)
		case proxy.ReloadAsked(r) && !strings.HasPrefix(r.URL.Path, "/m/"):
			// A machine's preview by path reloaded past its slot's prefix (its path is the target's, off /m/): the pane
			// opens it again. A frame of a machine's own page from elsewhere stays refused below.
			proxy.ServeReload(w, r)
		case h.Proxy.IsSlotHost(r.Host):
			// A preview slot runs on an origin of its own: its page and nothing of the hub, let in by its own cookie.
			h.Proxy.ServeSlotHost(w, r)
		case cfg.IsDocsLegacyHost(r.Host):
			// The old document addresses: a redirect to the document's page, which decides who may read it.
			legacyDocs.ServeHTTP(w, r)
		case cfg.MachineIDFromHost(r.Host) != "":
			// A machine's own origin runs the machine and nothing of the hub: no API, no page, no sign-in.
			h.Proxy.ServeHTTP(w, r)
		case cfg.ChatGuestLinks && cfg.DesignShareURL == "" && strings.EqualFold(r.Host, cfg.Host) && strings.HasPrefix(r.URL.Path, proxy.HubChatGuestPrefix):
			h.Proxy.ServeGuestChatSnapshot(w, r)
		case cfg.DesignSnapshotLinks && strings.EqualFold(r.Host, cfg.Host) && strings.HasPrefix(r.URL.Path, designaccess.StaticPrefix):
			h.Design.StaticGuest(w, r)
		case strings.HasPrefix(r.URL.Path, "/api/"):
			csrf.ServeHTTP(w, r)
		default:
			mux.ServeHTTP(w, r)
		}
	})
	secured := frameSafe(securityHeaders(cfg.Secure, routed))
	guarded := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (h.Sites != nil && h.Sites.IsSiteHost(r.Host)) || h.Design.IsShareHost(r.Host) || h.Design.IsShareAlias(r.Host) || isGuestHost(r.Host) || h.Proxy.IsSlotHost(r.Host) {
			// A published page sets its own headers; the hub's (frame ban, referrer policy) are for the hub's pages.
			routed.ServeHTTP(w, r)
			return
		}
		secured.ServeHTTP(w, r)
	})
	h.Handler = underBase(cfg.BasePath, recoverer(log, accessLog(log, h.Auth.ClientIP, guarded)))
	h.Metrics = recoverer(log, metrics.Handler(h.collectMetrics))
	return h, nil
}

// collectMetrics writes the gauges read from the hub's state at the moment of a scrape.
// metricLabel is a value fit for a label of a metric.
var metricLabel = regexp.MustCompile(`^[a-z_]{1,32}$`)

func (h *Hub) collectMetrics(w *metrics.Writer) {
	st := h.Registry.Stats()
	w.Gauge("links", "Agent links this hub process holds.", float64(st.Links))
	w.Gauge("tunnels_open", "Tunnels to machines open over the links.", float64(st.Tunnels))
	w.Gauge("machine_calls_pending", "Requests to agents waiting for an answer.", float64(st.Calls))
	tm := link.TunnelMemory()
	w.Gauge("tunnel_memory_bytes", "Bytes of machines' answers the tunnels hold or have promised to take, for readers that have not read them yet.", float64(tm.Used))
	w.Gauge("tunnel_memory_limit_bytes", "The most the tunnels may hold together (HUB_TUNNEL_MEMORY_MB).", float64(tm.Limit))
	w.Counter("tunnels_refused_total", "Tunnels not opened because the memory for tunnels was full.", float64(tm.Refused))
	w.Counter("tunnels_cut_total", "Tunnels ended because their reader fell too far behind or the machine sent past its window.", float64(tm.Cut))
	const queueHelp = "Events of machines read and not handled yet, by queue (bulk: frames of the chats' history)."
	w.Gauge("link_event_queue_length", queueHelp, float64(st.Events), "queue", "events")
	w.Gauge("link_event_queue_length", queueHelp, float64(st.Bulk), "queue", "bulk")
	const oldestHelp = "Age of the oldest event of machines read and not handled yet, by queue, in seconds."
	w.Gauge("link_event_queue_oldest_seconds", oldestHelp, st.OldestEvent.Seconds(), "queue", "events")
	w.Gauge("link_event_queue_oldest_seconds", oldestHelp, st.OldestBulk.Seconds(), "queue", "bulk")
	// The frames of the chats' history are the bulk queue: its oldest frame is how far the hub's copy is behind what
	// it was sent.
	w.Gauge("history_lag_seconds", "Age of the oldest history frame the hub has read and not stored yet, in seconds.", st.OldestBulk.Seconds())
	var usageLag time.Duration
	var usageWaiting int
	if h.Ingest != nil {
		usageLag, usageWaiting = h.Ingest.Lag()
	}
	w.Gauge("usage_lag_seconds", "Longest wait of a machine's spend the hub was told of and has not stored yet, in seconds.", usageLag.Seconds())
	if h.Sources != nil {
		h.Sources.Collect(w)
	}
	w.Gauge("usage_machines_waiting", "Machines whose spend the hub was told of and has not stored yet.", float64(usageWaiting))
	// One measure of how far the hub's copy of each kind of a machine's data is behind: the batches' own, the old
	// history frames' queue and the spend's pull.
	if h.Machines != nil {
		h.Machines.Repl().Write(w, time.Now(), repl.Measured(), map[string]time.Duration{
			"usage": usageLag, hubproto.ReplHistoryEvents: st.OldestBulk, hubproto.ReplHistoryBackfill: st.OldestBulk})
	}
	// how much of people's data is in the hub. The designs: recorded projects by whether the store has a
	// revision of them (counted now and then, designaccess.Coverage).
	if h.Design != nil {
		if c := h.Design.Coverage(); !c.At.IsZero() {
			const help = "Recorded design projects, by whether the hub's store has a revision of them (missing: they open only from a machine)."
			w.Gauge("design_projects", help, float64(c.Stored), "state", "stored")
			w.Gauge("design_projects", help, float64(c.Missing), "state", "missing")
		}
	}
	// The hub's own queues, read from the database at the scrape: how much waits and for how long.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// The machines' own data (chat attachments, handed-over files, handoff notes) by how far its move into the hub is.
	if rows, err := h.db.S().Q().Query(ctx, `SELECT state, COUNT(*) FROM migration_objects GROUP BY state ORDER BY state`); err == nil {
		for rows.Next() {
			var state string
			var n int64
			if rows.Scan(&state, &n) == nil && metricLabel.MatchString(state) {
				w.Gauge("migration_objects", "Objects of the machines' own data by the state of their move into the hub.", float64(n), "state", state)
			}
		}
		_ = rows.Close()
	}
	now := time.Now()
	queue := func(name, rowsHelp, ageHelp string, read func(context.Context) (store.QueueStat, error)) {
		st, err := read(ctx)
		if err != nil {
			return
		}
		var age float64
		if st.OldestMs > 0 {
			age = max(0, now.Sub(time.UnixMilli(st.OldestMs)).Seconds())
		}
		w.Gauge(name+"_rows", rowsHelp, float64(st.Rows))
		w.Gauge(name+"_oldest_seconds", ageHelp, age)
	}
	q := h.db.S()
	queue("usage_quarantine", "Records of machines' spend set aside because the hub could not read or store them.",
		"Age of the oldest record of spend set aside, in seconds.", q.UsageQuarantineStat)
	queue("offline_prompts_waiting", "Messages written to machines that were off and not handed over yet.",
		"Age of the oldest message that waits for its machine, in seconds.", q.OfflinePromptsStat)
	queue("automation_runs_queued", "Automation runs that wait to be started on a machine.",
		"Age of the oldest automation run that waits to be started, in seconds.", q.AutomationRunsStat)
	w.Counter("background_panics_total", "Panics of background work held since the hub started.", float64(safego.Panics()))
	services := h.Docs.Services()
	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		up := 0.0
		if services[name].Up {
			up = 1
		}
		w.Gauge("app_service_up", "Whether the documents or boards service answered its last /readyz (1) or not (0).", up, "service", name)
	}
}

func (h *Hub) healthz(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "version": buildinfo.Version})
}

func (h *Hub) readyz(w http.ResponseWriter, r *http.Request) {
	if h.draining.Load() {
		httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "draining": true})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := h.db.Ping(ctx); err != nil {
		httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// Run does the hub's background work until ctx ends: the local machine's registration code, and the sweeping of what
// expired (sessions, challenges, tickets, remembered nonces).
func (h *Hub) Run(ctx context.Context) {
	// With several replicas the jobs that hand something over to machines or to the outside world, or race over the
	// same rows, run on one of them (h.lead.Lead); the jobs of this replica's own links, streams and caches run on each.
	if h.lead != nil {
		safego.Go("leader", func() { h.lead.Run(ctx) })
	}
	safego.Go("local machine code", func() { h.Machines.RunLocalCode(ctx) })
	if h.Machines.Enabled() {
		safego.Go("machine operations", func() { h.lead.Lead(ctx, "machine operations", h.runMachineOps) })
	}
	if h.relay != nil {
		safego.Go("events relay", func() { h.relay.Run(ctx) })
	}
	safego.Go("live analytics", func() { h.Analytics.RunLive(ctx, h.OrgEvents.Active) })
	safego.Go("design", func() { h.Design.Run(ctx) })
	if h.Dist.WebDir != "" {
		src := webpkg.Source{API: h.cfg.WebPackageURL, Token: h.cfg.WebPackageToken}
		safego.Go("web package", func() { src.Run(ctx, h.Dist.WebDir, h.log) })
	}
	if h.search != nil {
		safego.Go("search index", func() { h.runSearch(ctx) })
	}
	// messages written to a machine that was off, handed over once it is back
	safego.Go("outbox", func() { h.lead.Lead(ctx, "outbox", h.Proxy.RunOutbox) })
	// new chats started while no machine answered, made once their machine is back
	safego.Go("outbox chats", func() { h.lead.Lead(ctx, "outbox chats", h.Proxy.RunOutboxChats) })
	// the documents and boards services' health, on every replica
	safego.Go("docs health", func() { h.Docs.RunHealth(ctx) })
	if h.Store != nil && h.cfg.Store.GCEvery > 0 {
		// the store's old revisions and the blobs nothing refers to, removed on a schedule (HUB_STORE_GC_HOURS)
		safego.Go("store gc", func() {
			h.lead.Lead(ctx, "store gc", func(ctx context.Context) { h.Store.RunGC(ctx, h.db, h.cfg.Store.GCEvery) })
		})
	}
	// comments not yet handed to their conversations
	safego.Go("docs", func() { h.lead.Lead(ctx, "docs sweep", h.Docs.RunSweep) })
	if h.historySweep != nil {
		// the copies of chats deleted on their machines, removed after their term (HUB_HISTORY_DELETED_DAYS)
		safego.Go("history sweep", func() { h.lead.Lead(ctx, "history sweep", h.historySweep.Run) })
	}
	if h.blobs != nil {
		// objects of removed chats and recordings, and the values that leave the database (HUB_DB_BLOBS)
		var movers []dbblobs.Mover
		if h.History != nil {
			movers = append(movers, h.History.MovePictures)
		}
		safego.Go("db blobs", func() { h.lead.Lead(ctx, "db blobs", func(ctx context.Context) { h.blobs.Run(ctx, movers...) }) })
	}
	if h.cfg.AuditKeep > 0 {
		// lines of the audit journal past their term (HUB_AUDIT_DAYS; without it they are kept for good)
		safego.Go("audit sweep", func() { h.lead.Lead(ctx, "audit sweep", h.sweepAudit) })
	}
	// queued automation runs, started on their owners' machines (HUB_AUTOMATIONS)
	safego.Go("automations", func() { h.lead.Lead(ctx, "automations", h.Automations.Run) })
	// proactive agent Dot alarms, TTL cleanup, timeout reaper, and hidden worker pool
	safego.Go("dot", func() { h.lead.Lead(ctx, "dot", h.Dot.Run) })
	if h.Sources != nil && !h.sourcesManual {
		safego.Go("sources", func() { h.lead.Lead(ctx, "sources", h.Sources.Run) })
		safego.Go("org-triggers", func() { h.lead.Lead(ctx, "org-triggers", h.OrgTriggers.Run) })
	}
	if h.Bus != nil {
		h.wireTriggerModes()
		if err := h.Automations.SubscribeWorkflows(ctx); err != nil {
			h.log.Warn("automation subscription unavailable", "error", err)
		}
		if _, err := h.Bus.Subscribe(ctx, eventbus.Subscription{Owner: "", Consumer: "modes", Name: "catalog"}, eventbus.FromEnd); err != nil {
			h.log.Warn("event bus: the subscription of trigger modes not made", "error", err)
		}
		// the leader's worker sends the new access snapshot to a space's machines whichever part of the hub
		// changed it; every replica follows the signals for its own held polls.
		h.Bus.Consume(designaccess.SignalConsumer, func(ctx context.Context, _ eventbus.Subscription, e eventbus.Event) error {
			return h.Design.HandleSignal(ctx, e)
		})
		if _, err := h.Bus.Subscribe(ctx, eventbus.Subscription{Owner: "", Consumer: designaccess.SignalConsumer, Name: "access",
			Filter: eventbus.Filter{Types: []string{eventbus.TypeAccessChanged}}}, eventbus.FromEnd); err != nil {
			h.log.Warn("event bus: the subscription of the access snapshots not made", "error", err)
		}
		if h.Dot != nil {
			h.Bus.Consume(dot.BusConsumer, func(ctx context.Context, _ eventbus.Subscription, e eventbus.Event) error {
				return h.Dot.HandleBusEvent(ctx, e)
			})
			if _, err := h.Bus.Subscribe(ctx, eventbus.Subscription{Owner: "", Consumer: dot.BusConsumer, Name: "delta"}, eventbus.FromEnd); err != nil {
				h.log.Warn("event bus: the Dot subscription not made", "error", err)
			}
		}
		safego.Go("event bus", func() { h.lead.Lead(ctx, "event bus", h.Bus.Run) })
		safego.Go("event bus tail", func() { h.Bus.Tail(ctx) })
	}
	if h.Ext != nil {
		safego.Go("extensions", func() { h.Ext.Run(ctx, ext.CheckEvery) })
	}
	if h.Sites != nil {
		safego.Go("sites", func() { h.lead.Lead(ctx, "sites sweep", h.Sites.Run) })
	}
	if raw := h.cfg.Switches; raw != "" {
		if rows, err := switches.ParseSeeds(raw); err != nil {
			h.log.Error("switches from HUB_SWITCHES", "err", err)
		} else if n, err := h.Switches.Apply(ctx, rows); err != nil {
			h.log.Error("switches from HUB_SWITCHES", "err", err)
		} else {
			h.log.Info("switches from HUB_SWITCHES", "stored", n)
		}
	}
	if raw := h.cfg.EfficiencyMarkers; raw != "" {
		if n, err := efficiency.ImportMarkers(ctx, h.db.S(), raw, time.Now()); err != nil {
			h.log.Error("efficiency markers", "err", err)
		} else {
			h.log.Info("efficiency markers", "stored", n)
		}
	}
	if raw := h.cfg.EfficiencyRegressions; raw != "" {
		if n, err := efficiency.ImportRegressions(ctx, h.db.S(), raw); err != nil {
			h.log.Error("efficiency regressions", "err", err)
		} else {
			h.log.Info("efficiency regressions", "read", n)
		}
	}
	if c := h.efficiencyCollector(); c != nil {
		safego.Go("efficiency collector", func() { h.lead.Lead(ctx, "efficiency collector", c.Run) })
	}
	// the evaluation's scheduler: under the hub-eval rollout switch; it runs a task only on a machine whose agent
	// offers eval.run (the operator opted in there with AGENT_HUB_EVAL=on)
	evalLink := &eval.HubLink{Links: h.Registry}
	if h.Machines != nil {
		evalLink.Offers = h.Machines.Offers
	}
	if h.Jobs != nil {
		safego.Go("jobs", func() { h.lead.Lead(ctx, "jobs", h.Jobs.Run) })
	}
	evalSched := eval.New(eval.Deps{DB: h.db, Gate: h.Switches, Link: evalLink, Log: h.log})
	safego.Go("eval", func() { h.lead.Lead(ctx, "eval", evalSched.Run) })
	if p := mrsource.New(h.cfg.MRSourceURL, h.cfg.MRSourceGroups, h.cfg.MRSourceToken, h.db.S(), h.log); p != nil {
		safego.Go("merge request source", func() { h.lead.Lead(ctx, "merge request source", p.Run) })
	}
	// every session's sums worked out anew from the calls: at start and hourly
	safego.Go("session sums", func() { h.lead.Lead(ctx, "session sums", h.resumSessions) })
	// warm the sums of the binaries before the first machine asks
	safego.Go("dist manifest", func() { _, _ = h.Dist.Manifest() })
	tick := time.NewTicker(10 * time.Minute)
	defer tick.Stop()
	for {
		if err := h.Auth.Housekeeping(ctx); err != nil && ctx.Err() == nil {
			h.log.Warn("housekeeping failed", "error", err)
		}
		h.Tickets.Sweep()
		h.Dialer.Sweep()
		// uploads in parts nobody finished (the store throttles this to once an hour)
		h.Store.SweepUploads(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// resumSessions sums every organization's sessions anew from their calls, at once and then every hour, so that
// usage_session_sums catches up with what it missed: the calls a previous release took while both ran, calls removed
// with a space or a machine.
func (h *Hub) resumSessions(ctx context.Context) {
	for {
		orgs, err := h.db.S().AllOrgs(ctx)
		if err != nil && ctx.Err() == nil {
			h.log.Warn("session sums", "error", err)
		}
		for _, o := range orgs {
			start := time.Now()
			if err := h.db.Tx(ctx, func(s store.Store) error { return s.ResumSessions(ctx, o.ID) }); err != nil {
				if ctx.Err() != nil {
					return
				}
				h.log.Warn("session sums", "org", o.ID, "error", err)
				continue
			}
			h.log.Debug("session sums", "org", o.ID, "ms", time.Since(start).Milliseconds())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}

// auditSweepRows is how many lines one pass of the audit sweep removes; the rest waits for the next pass.
const auditSweepRows = 20_000

// sweepAudit removes the lines of the audit journal older than HUB_AUDIT_DAYS, a pass every ten minutes while a pass
// finds a full share of them and one a day after that.
func (h *Hub) sweepAudit(ctx context.Context) {
	wait := 2 * time.Minute
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		n, err := h.db.S().DeleteAuditBefore(ctx, time.Now().Add(-h.cfg.AuditKeep), auditSweepRows)
		if err != nil && ctx.Err() == nil {
			h.log.Warn("audit journal: old lines not removed", "error", err)
		}
		if n > 0 {
			h.log.Info("audit journal: old lines removed", "lines", n, "keep", h.cfg.AuditKeep.String())
		}
		wait = 24 * time.Hour
		if err != nil || n >= auditSweepRows {
			wait = 10 * time.Minute
		}
	}
}

// runMachineOps picks up the machines' unfinished operations and keeps their upkeep (docs/hub/machines-resources.md).
func (h *Hub) runMachineOps(ctx context.Context) {
	h.Machines.ResumeOps(ctx)
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			h.Machines.Maintain(ctx)
		}
	}
}

// newProvider is the provider the settings name.
func newProvider(cfg *config.Config) (provider.Provider, error) {
	if cfg.Machines.Provider != "http" {
		return provider.None{}, nil
	}
	hc := provider.HTTPConfig{BaseURL: cfg.Machines.ProviderURL, TokenFile: cfg.Machines.ProviderTokenFile}
	if cfg.Machines.ProviderProtocol != config.ProviderProtocolV0 {
		p, err := provider.NewAuto(hc, cfg.Machines.ProviderProtocol)
		if err != nil {
			return nil, fmt.Errorf("provider: %w", err)
		}
		return p, nil
	}
	p, err := provider.NewHTTP(hc)
	if err != nil {
		return nil, fmt.Errorf("provider: %w", err)
	}
	return p, nil
}

// BeginDrain takes the hub out of rotation without stopping it: /readyz answers 503 (and /healthz stays 200, so the
// process is not restarted), and a machine that dials is turned away to dial again. Requests and the links already
// taken go on.
func (h *Hub) BeginDrain() {
	h.draining.Store(true)
	// First of all, so the pages hear «an update is under way» from every replica before a link moves.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	h.Rollout.Stopping(ctx, h.cfg.ShutdownGrace+rolloutTail)
	cancel()
	if h.Dialer != nil {
		h.Dialer.Refuse()
	}
}

// DrainLinks asks the machines linked to this process to dial again, one at a time over window, and returns how many
// it asked.
func (h *Hub) DrainLinks(ctx context.Context, window time.Duration) int {
	return h.Registry.Drain(ctx, window)
}

// Shutdown ends the open event streams, agent links and SSH installs, which would otherwise hold the server from stopping.
func (h *Hub) Shutdown() {
	defer h.Store.Close()
	h.Events.Close()
	h.OrgEvents.Close()
	h.Fleet.Close()
	// Before the services the links' routines call (usage, environment): the dialer ends the links and waits for them.
	if h.Dialer != nil {
		h.Dialer.Close()
	} else {
		h.Registry.CloseAll()
	}
	if h.Ingest != nil {
		h.Ingest.Close()
	}
	if h.Limits != nil {
		h.Limits.Close()
	}
	if h.EnvPush != nil {
		h.EnvPush.Close()
	}
	if h.SSH != nil {
		h.SSH.Close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	h.Rollout.Stopped(ctx, rolloutTail)
	cancel()
}

// rolloutTail is how long the pages keep hearing «an update is under way» after a replica has stopped: the next one
// is usually starting by then, and one rollout does not read as two.
const rolloutTail = 20 * time.Second

// anyGate is on for a feature when any of its gates is.
type anyGate []env.FeatureGate

func (g anyGate) On(ctx context.Context, orgID, name string) bool {
	for _, x := range g {
		if x != nil && x.On(ctx, orgID, name) {
			return true
		}
	}
	return false
}

// efficiencyCollector reads the sources of the «Эффективность» screen. It uses the merge request source of the hub
// (HUB_MR_SOURCE_GITLAB_*) and runs only when the instance turns the flag on for everyone or forces it (HUB_FEATURES_*);
// nothing is collected for a hub that does not show the screen. Nil when there is nothing to do.
func (h *Hub) efficiencyCollector() *efficiency.Collector {
	if !slices.Contains(h.Features.Instance(), features.Efficiency) {
		return nil
	}
	gl := efficiency.NewGitLab(h.cfg.MRSourceURL, h.cfg.MRSourceGroups, h.cfg.MRSourceToken)
	if gl == nil {
		return nil
	}
	gl.SkillsProject = h.cfg.MRSourceSkillsProject
	col := &efficiency.Collector{Store: h.db.S(), Code: gl, Log: h.log, Now: time.Now}
	if yt := efficiency.NewYouTrack(h.cfg.TrackerURL, h.cfg.TrackerToken, h.cfg.TrackerProject); yt != nil {
		col.Tracker = yt
	}
	if ar := efficiency.NewArtifacts(h.cfg.ArtifactsURL, h.cfg.ArtifactsToken); ar != nil {
		col.Documents = ar
	}
	return col
}

// noticeOf is the mailer's short notices as a function; nil when the mailer sends none.
func noticeOf(m any) func(ctx context.Context, to, subject, body, link string) error {
	n, ok := m.(mail.Noticer)
	if !ok {
		return nil
	}
	return func(ctx context.Context, to, subject, body, link string) error {
		_, err := n.SendNotice(ctx, to, subject, body, link)
		return err
	}
}

// docGuestLink is a request the documents' guest page answers (GET /d/<token>, and the fonts the page names): the route is looked up in the mux,
// so with documents or their access off nothing is served and the request is not the hub's page by accident.
func docGuestLink(mux *http.ServeMux, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	_, pattern := mux.Handler(r)
	return pattern == "GET /d/{token}" || pattern == "GET /static/fonts/{name}"
}

// The proxy gets the design service inside a noticehub.Chain: the chain must keep what the proxy asks of the service
// beyond ServeMachine, or each of these silently does nothing on a hub.
var (
	_ proxy.HomeServer = noticehub.Chain{}
	_ proxy.Anchor     = noticehub.Chain{}
	_ proxy.KeyedFiles = noticehub.Chain{}
)

// registryLink lets the jobs service reach the machines over the hub's links.
type registryLink struct{ r *link.Registry }

func (l registryLink) Online(machineID string) bool { return l.r.Get(machineID) != nil }

func (l registryLink) Do(ctx context.Context, machineID, op string, params any, timeout time.Duration) (json.RawMessage, error) {
	return l.r.Do(ctx, machineID, op, params, timeout)
}

// hubAutomationsSink hands a machine agent's automations.result to Dot when the run is a Dot worker's, else
// to the automations; Dot is made after the machines.
type hubAutomationsSink struct{ h *Hub }

func (a hubAutomationsSink) Event(m store.Machine, ev link.Event) {
	if ev.Name == hubproto.EventAutomationResult && a.h.Dot != nil && a.h.Dot.MachineReport(m.ID, ev.Raw) {
		return
	}
	if a.h.Automations != nil {
		a.h.Automations.Event(m, ev)
	}
}

// hubNoticeSlot hands the machines' smart notice to the hub's notices, made after the machines.
type hubNoticeSlot struct{ h *Hub }

func (n hubNoticeSlot) Slot(ctx context.Context, m store.Machine, raw json.RawMessage) {
	if n.h.Notices != nil {
		n.h.Notices.Slot(ctx, m, raw)
	}
}

// wireTriggerModes is the hub's own consumer of the journal that does what a trigger's mode asks (HRN-1727,
// docs/hub/event-bus.md): «notify» rings the owner's bell, «agent» queues a run of the agent; «digest» needs nothing
// here (the digest reads the journal itself), «off» never reaches the journal.
func (h *Hub) wireTriggerModes() {
	h.Bus.Consume("modes", func(ctx context.Context, _ eventbus.Subscription, e eventbus.Event) error {
		if e.Owner == "" {
			return nil
		}
		switch h.Bus.ModeOf(ctx, e) {
		case eventbus.ModeNotify:
			if h.Notices == nil {
				return nil
			}
			u, err := h.db.S().UserByID(ctx, e.Owner)
			if err != nil {
				return nil // the owner is gone: nobody to tell
			}
			title := noticeTitle(e)
			text := e.Actor
			if e.Thread != "" {
				text = strings.TrimSpace(text + " · " + e.Thread)
			}
			link := e.URL
			if link == "" {
				link = strings.TrimRight(h.cfg.PublicURL, "/") + "/events"
			}
			h.Notices.RingAs(ctx, u.ID, u.Email, "bell", "bus:"+e.ID, title, text, link)
		case eventbus.ModeAgent:
			return h.Automations.AgentForEvent(ctx, e)
		}
		return nil
	})
}

// noticeTitle is the title of a trigger's notice: a recipe's event is named by its trigger, not «feed.item ·
// mcp-recipe»; the title of the thing itself stays on the machine.
func noticeTitle(e eventbus.Event) string {
	if name := e.Facts["trigger"]; name != "" && e.Source == "mcp-recipe" {
		return name
	}
	return e.Type + " · " + e.Source
}

// isLoopbackHost is whether a host[:port] names this machine: localhost or a loopback address.
func isLoopbackHost(hostport string) bool {
	host := strings.ToLower(hostport)
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = strings.ToLower(h)
	}
	host = strings.Trim(host, "[]")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// accessChanged hears that the members, teams or roles of a space changed outside Sinopia: with the bus it is
// said there as access.changed (the space's machines get their new snapshot and scope, its pages read the library
// again, on every replica); without it the space's machines and pages are woken over the relay.
func (h *Hub) accessChanged(spaceID, userID string) {
	if spaceID == "" {
		return
	}
	if h.Bus != nil && h.Design != nil {
		h.Design.AccessChanged(spaceID, "", userID)
		return
	}
	if h.rolesChanged != nil {
		h.rolesChanged(spaceID)
	}
}

// renderQueue is the render worker's queue as the design access service asks it.
type renderQueue struct{ s *designrender.Service }

func (q renderQueue) WantCover(ctx context.Context, j designaccess.RenderJob) error {
	return q.s.Want(ctx, designrender.Job{SpaceID: j.SpaceID, MachineID: j.MachineID, OwnerID: j.OwnerID, Prefix: j.Prefix,
		Project: j.Project, Board: j.Board, Kind: designrender.KindCover, Rev: j.Rev, BoardW: j.BoardW, BoardH: j.BoardH})
}

func (q renderQueue) DrawPage(ctx context.Context, j designaccess.RenderJob) ([]byte, error) {
	return q.s.Page(ctx, designrender.Job{SpaceID: j.SpaceID, MachineID: j.MachineID, OwnerID: j.OwnerID, Prefix: j.Prefix,
		Project: j.Project, Board: j.Board, Kind: designrender.KindPage, Rev: j.Rev, BoardW: j.BoardW, BoardH: j.BoardH})
}

func (q renderQueue) Works() bool { return q.s.Works() }

func (q renderQueue) RunWork(ctx context.Context, kind string, j designaccess.RenderJob) (designaccess.Work, error) {
	wk, err := q.s.Run(ctx, designrender.Job{SpaceID: j.SpaceID, MachineID: j.MachineID, OwnerID: j.OwnerID, Prefix: j.Prefix,
		Project: j.Project, Board: j.Board, Kind: kind, Rev: j.Rev, Who: j.Who})
	return accessWork(wk), err
}

func (q renderQueue) LastWork(ctx context.Context, spaceID, project, kind string) (designaccess.Work, bool, error) {
	wk, ok, err := q.s.Last(ctx, spaceID, project, kind)
	return accessWork(wk), ok, err
}

func (q renderQueue) WorkOf(ctx context.Context, spaceID, project, kind, id string) (designaccess.Work, bool, error) {
	wk, ok, err := q.s.WorkOf(ctx, spaceID, project, kind, id)
	return accessWork(wk), ok, err
}

func (q renderQueue) FollowWork(ctx context.Context, spaceID, project, kind, id, who string) (designaccess.Work, bool, error) {
	wk, ok, err := q.s.Follow(ctx, spaceID, project, kind, id, who)
	return accessWork(wk), ok, err
}

func (q renderQueue) CancelWork(ctx context.Context, spaceID, project, kind, id, who string) (designaccess.Work, bool, error) {
	wk, ok, err := q.s.Cancel(ctx, spaceID, project, kind, id, who)
	return accessWork(wk), ok, err
}

func (q renderQueue) OpenResult(ctx context.Context, spaceID, sha string) (io.ReadCloser, error) {
	return q.s.OpenResult(ctx, spaceID, sha)
}

func accessWork(wk designrender.Work) designaccess.Work {
	return designaccess.Work{ID: wk.ID, Args: wk.Board, State: wk.State, Error: wk.Error, Result: wk.Result,
		Disposition: wk.Disposition, Note: wk.Note, Slide: wk.Slide, Slides: wk.Slides, Canceled: wk.Canceled, Created: wk.Created, Updated: wk.Updated}
}

func (q renderQueue) WantThumb(ctx context.Context, j designaccess.RenderJob) error {
	return q.s.Want(ctx, designrender.Job{SpaceID: j.SpaceID, MachineID: j.MachineID, OwnerID: j.OwnerID, Prefix: j.Prefix,
		Project: j.Project, Board: j.Board, Kind: designrender.KindThumb, Rev: j.Rev, BoardW: j.BoardW, BoardH: j.BoardH})
}
