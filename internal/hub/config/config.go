// Package config reads the hub's configuration: every HUB_* variable of docs/hub/api.md, each also as <NAME>_FILE.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"

	"github.com/ly-solutions/harnessly/internal/apptoken"
	"github.com/ly-solutions/harnessly/internal/hub/installation"
	"github.com/ly-solutions/harnessly/internal/resetnews"
	"github.com/ly-solutions/harnessly/internal/secrets/vaultkv"
	"github.com/ly-solutions/harnessly/internal/workspaceui"
)

const (
	OrgsOff = "off"
	OrgsOn  = "on"

	EditionSelfHosted = "self-hosted"
	EditionCloud      = "cloud"
	SignupOpen        = "open"
	SignupInvite      = "invite"
)

// parseBaseURL reads http(s)://host[:port][/path]: the URL and its path without a trailing slash ("" at the root). A
// query, a fragment, a login, an empty segment or a dot segment is refused: the path becomes a prefix of routes and
// cookies, so it must be one plain thing.
func parseBaseURL(raw string) (*url.URL, string, error) {
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		return nil, "", err
	case u.Scheme != "http" && u.Scheme != "https":
		return nil, "", errors.New("the scheme is http or https")
	case u.Host == "":
		return nil, "", errors.New("no host")
	case u.RawQuery != "" || u.Fragment != "" || u.User != nil || u.RawPath != "":
		return nil, "", errors.New("no query, fragment, login or escapes")
	}
	base := strings.TrimRight(u.Path, "/")
	if base != "" {
		if first, _, _ := strings.Cut(base[1:], "/"); slices.Contains(reservedFirstSegments, first) {
			return nil, "", fmt.Errorf("/%s is a path of the hub itself", first)
		}
		for _, seg := range strings.Split(base[1:], "/") {
			if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "\\ ;%") {
				return nil, "", errors.New("the path is plain segments like /harnessly")
			}
		}
	}
	return u, base, nil
}

// reservedFirstSegments are the paths the hub answers at its root: a base path starting with one would be ambiguous.
var reservedFirstSegments = []string{"api", "agent", "dl", "m", "assets", "sites", "healthz", "readyz", "signin", "invite"}

// CookiePath is the Path of the hub's cookies: the base path, or / at the root of the host.
func (c *Config) CookiePath() string {
	if c.BasePath == "" {
		return "/"
	}
	return c.BasePath
}

// CookiePrefix is the name prefix a Secure cookie of the hub carries. __Host- needs Path=/, so under a base path the
// weaker __Secure- is what a browser can still be held to.
func (c *Config) CookiePrefix() string {
	switch {
	case !c.Secure:
		return ""
	case c.BasePath != "":
		return "__Secure-"
	default:
		return "__Host-"
	}
}

// Config is the validated configuration of one hub process.
type Config struct {
	// Replicas turns on several hub replicas (HUB_REPLICAS=on, docs/hub/replicas.md): machine links get a lease and a
	// fencing token in the database and a request reaches the replica that holds the link. ReplicaID names this replica
	// (random when empty), ReplicaAddr is where the other replicas reach it, ReplicaSecret is shared by all of them.
	// ReplicaListen is the address the replicas' hop is served at (HUB_REPLICA_LISTEN): a listener of its own, which
	// only the replicas should reach; the hub's public listener does not serve the hop.
	Replicas                              bool
	ReplicaID, ReplicaAddr, ReplicaSecret string
	ReplicaListen                         string
	// MetricsListen is the address /metrics is served at in the Prometheus text format (HUB_METRICS_LISTEN), a listener
	// of its own: the numbers are served to whoever reaches it, so it is never the hub's public one. Empty: no metrics.
	MetricsListen string
	// ShutdownGrace (HUB_SHUTDOWN_GRACE) is how long a stop may take in all; it must fit the time the process is given
	// to stop (a pod's terminationGracePeriodSeconds). DrainSettle (HUB_DRAIN_SETTLE) is how long a stopping hub stays
	// not ready and serving before it touches a link, so the balancer stops sending it requests; DrainLinks
	// (HUB_DRAIN_LINKS) the window its machines are asked to dial again over, one at a time. Both are 0 for a single
	// process, which stops at once as there is nowhere to dial; with HUB_REPLICAS=on they default to 5 s and 10 s.
	ShutdownGrace, DrainSettle, DrainLinks time.Duration
	// TunnelMemory (HUB_TUNNEL_MEMORY_MB, in bytes here) is how much of the machines' answers the tunnels of this process
	// hold together for readers that have not taken them yet. With it full no new tunnel is opened.
	TunnelMemory int64

	Listen string
	// PublicURL is the address people open the hub at, without a trailing slash. It may carry a path
	// (https://example.com/harnessly) when a reverse proxy serves the hub under one: every link the hub builds starts with it.
	PublicURL string
	// Origin is PublicURL without the path: what a browser calls the origin (sign-in with a passkey is bound to it).
	Origin string
	// BasePath is the path of PublicURL ("/harnessly"), "" when the hub is at the root of its host. A request may come
	// with it or without (the proxy may strip it); the hub answers both.
	BasePath string
	// Host is the public URL's host (with :port when not default), lower-case: what a machine signs its dial for.
	Host string
	// Secure is whether the public URL is https: cookies carry Secure and the __Host- prefix.
	Secure bool

	// AgentURL (HUB_AGENT_URL) is the address machines reach the hub at, without a trailing slash; the default is
	// PublicURL. Every URL built for a machine (installer, manifest, registration, ssh install, runtime domain) and the
	// host a machine signs its dial for come from it; people's links, cookies and sign-in come from PublicURL.
	AgentURL string
	// AgentHost is the agent URL's host (with :port when not default), lower-case.
	AgentHost string
	// AgentSecure is whether the agent URL is https.
	AgentSecure bool

	// Features (HUB_FEATURES_FORCE, HUB_FEATURES_DEFAULT, then the installation document) are the instance's say over the
	// organizations' flags.
	Features Features
	// Installation (HUB_INSTALLATION, or the file HUB_INSTALLATION_FILE) is the installation document
	// (docs/hub/installation.md); nil without one. InstallationWarnings are what its text alone gives to say.
	Installation         *installation.Document
	InstallationWarnings []installation.Problem
	hubFacts             installation.Hub

	DatabaseURL string
	// DBSchema (HUB_DB_SCHEMA) is the Postgres schema for the hub's tables; empty: the connection's search_path.
	DBSchema string
	// DBPooler (HUB_DB_POOLER) is "transaction" behind a connection pooler in transaction mode (PgBouncer), else "".
	DBPooler string
	// DBMigrateURL (HUB_DB_MIGRATE_URL) is a direct Postgres URL the migrations use instead of DatabaseURL.
	DBMigrateURL string
	// DBCheck (HUB_DB_CHECK) is what the hub does when the database is newer than the binary or its schema drifted:
	// "warn" (the default) logs, "strict" refuses to start, "off" does not look.
	DBCheck string
	DataDir string

	Edition string
	Signup  string
	// AdminEmails are lower-cased. Empty: the first account becomes the instance admin.
	AdminEmails    []string
	TrustedProxies []netip.Prefix

	SMTPURL  string
	MailFrom string
	// MailLogAllowed (HUB_MAIL_LOG=allow) accepts that, with no SMTP server, sign-in codes and invitation links are
	// written to the hub's log even though the hub is on https or in the cloud edition, where the log is read by more
	// people than the person signing in.
	MailLogAllowed bool
	// AuthEmailOff (HUB_AUTH_EMAIL=off) closes the sign-in by a code mailed to the person: the hub signs people in only
	// through an OpenID Connect provider, GitHub, Yandex or the gateway, needs no SMTP server, and gives invitations
	// as links. Off by default (the code sign-in stays).
	AuthEmailOff bool

	Passkey bool
	RPID    string
	RPName  string

	GitHub GitHub
	Yandex Yandex
	OIDC   []OIDC
	// ProxyJWT signs people in on the address of a gateway in front of the hub that vouches for them with a signed
	// assertion of its own (Teleport application access); off when JWKSURL is empty.
	ProxyJWT ProxyJWT

	RuntimeDomain string
	// AllowSameSiteRuntime (HUB_ALLOW_SAME_SITE_RUNTIME) lets the cloud edition run machines on a domain that shares its
	// registrable domain with the hub (app.example.com and run.example.com). Other editions only warn.
	AllowSameSiteRuntime bool
	DistDir              string
	// WebPackageURL (HUB_WEB_PACKAGE_URL) is the project's API in the package registry
	// (https://host/api/v4/projects/<id>) whose protected package web/<version> the hub hands the machines as their page
	// (internal/hub/webpkg); empty, the default: the hub hands out no page and the machines keep their own.
	// WebPackageToken (HUB_WEB_PACKAGE_TOKEN) reads it (read_api).
	WebPackageURL   string
	WebPackageToken string

	// Sites (internal/sites): published static sites. SitesDomain is the wildcard domain they live under
	// (<site>--<space>.<domain>); without it a self-hosted hub serves them under /sites/ on its own origin, sandboxed.
	SitesOff    bool
	SitesDomain string
	// PreviewSlotDomain is the wildcard domain a person's preview slots live under (<handle>-<n>.<domain>, one origin
	// per person and slot, internal/hub/proxy/slothost.go); empty: the slots go by path on the hub's origin, sandboxed.
	PreviewSlotDomain string
	// PreviewSlotPrefix is put in front of the handle in a slot's host (<prefix><handle>-<n>.<domain>), so slot hosts
	// never meet the other names under a shared domain; empty: no prefix.
	PreviewSlotPrefix string
	SitesAbuseURL     string
	// SitesDir holds the sites' files when no bucket is set.
	SitesDir string
	SitesS3  SitesS3
	// Storage is where the hub keeps its files: "disk" (the data folder, the default) or "s3" (HUB_STORAGE=s3 with
	// HUB_S3_*: one bucket for every kind of file the hub holds). S3 is that bucket when Storage is "s3".
	Storage string
	S3      SitesS3
	// Store (internal/filestore, docs/hub/store.md): the revisions and contents of the spaces' collections, which the
	// machines sync with. Always on.
	Store StoreConfig
	// DesignImport moves the designs' access from a cluster's gateway into the hub at start (HRN-880,
	// docs/hub/design-access.md): HUB_DESIGN_IMPORT_GATEWAY=dry-run|apply.
	DesignImport DesignImportConfig
	// DesignAccess is how the hub records design projects (GitHub #83, docs/hub/design-access.md):
	// HUB_DESIGN_DEFAULT_TEAM_LEVEL, HUB_DESIGN_UNRECORDED, HUB_DESIGN_REGISTER.
	DesignAccess DesignAccessConfig
	// FleetSites lets a fleet gateway mint narrow publishing sessions without registering its machines in the hub.
	FleetSitesSecret string
	FleetSitesSpace  string
	// SitesUpstream makes this hub ask another hub, which keeps the sites, for the publishing session of its machines
	// (HARNESSLY_SITES_UPSTREAM_*, docs/hub/sites.md): the sites stay where they are and keep their addresses.
	SitesUpstreamURL    string
	SitesUpstreamSecret string
	SitesUpstreamStrip  string
	// SitesUpstreamPeople limits it to machines registered by these people (lower-case addresses); empty: all machines.
	SitesUpstreamPeople []string
	// SafeVault is the Vault-compatible server the hub keeps its machines' safes on (HUB_SECRETS_VAULT_*, docs/safe.md);
	// nil: the hub keeps none. SafePrefix is the hub's folder in the mount, SafeRefPrefixes the folders a machine may
	// read references from (HUB_SECRETS_REF_PREFIXES).
	SafeVault       *vaultkv.Config
	SafePrefix      string
	SafeRefPrefixes []string
	// SafeOrgRefPrefixes are the folders of one tenant, by its key (an organization's id, "space:<id>" for a space
	// outside any), and "*" those of every tenant (HUB_SECRETS_ORG_REF_PREFIXES).
	SafeOrgRefPrefixes map[string][]string
	// AppToken is the platform's token for apps' backends (docs/build-apps/10-auth.md).
	AppToken AppToken
	// Warnings are what the hub starts with although its operator should look at it again: the binary logs each at
	// error level and check-config prints them.
	Warnings []string

	ContainerImage string
	LocalCodeFile  string
	// LocalCodeGID is the group that may read the local code file (HUB_LOCAL_CODE_GROUP); -1 when only the hub may.
	LocalCodeGID int
	SSH          bool
	// SSHAllowPrivate lets the SSH way connect to addresses that are not on the public internet (HUB_SSH_ALLOW_PRIVATE):
	// servers on the hub's LAN. Never on in the cloud edition.
	SSHAllowPrivate bool
	// SecretKey is what the hub encrypts the secrets it keeps for later with (HUB_SECRET_KEY); empty: a key file in
	// the data folder.
	SecretKey       string
	MinAgentVersion string
	// Orgs (HUB_ORGS) says whether organizations are switched on: OrgsOff (the schema is there, their endpoints answer
	// nobody) or OrgsOn (everyone, by their rights).
	Orgs string
	// MachineTrust (HUB_MACHINE_TRUST=on) lets an owner of a space trust a machine to run on the hub's own origin when
	// the hub has no HUB_RUNTIME_DOMAIN; off: only machines an instance administrator connected open there.
	MachineTrust bool
	// MachineAutoTrust grants revocable trust at first registration on an invite-only path-mode hub.
	MachineAutoTrust bool
	// OIDCEmailTrusted (HUB_OIDC_EMAIL_TRUSTED=on) takes the email of an OpenID Connect provider as verified even when
	// the provider does not say email_verified: for a provider the operator runs or trusts. It is how the
	// first person to sign in through it becomes the administrator of a fresh installation that names none.
	OIDCEmailTrusted bool
	// Docs (HUB_DOCS=on) switches on the documents and boards side: the hub answers <platform api>/docs and the agents'
	// doc.publish / doc.acl (docs/hub/docs.md). Off: nothing of it is served and the page says so.
	Docs bool
	// Automations (HUB_AUTOMATIONS, on by default; off switches them off) are the automations and the routines: rules that
	// turn an outside event or the clock into a conversation on the owner's machine (docs/hub/automations.md). Nothing
	// opens to the outside by itself: the event doors stay shut until their secrets are set. AutomationsSecret (HUB_AUTOMATIONS_SECRET) is what the sender of an
	// event puts in X-Automation-Secret; without it the event door stays shut. AutomationsPortEnv (HUB_AUTOMATIONS_PORT_ENV,
	// default AGENT_REPORT_PORT) is the variable the started conversation finds its machine agent's port in;
	// AutomationsTokenEnv (HUB_AUTOMATIONS_TOKEN_ENV, default HARNESS_AUTOMATION_RESULT_TOKEN) the one it finds its report
	// token in. The runtime lets a started conversation set only variables that begin with its own prefix
	// (RUNTIME_START_ENV_PREFIX, HARNESS_ by default), so a machine with another prefix needs the name set to match.
	// EventBus (HUB_EVENT_BUS=on) switches on the journal of events and its subscriptions (docs/hub/event-bus.md):
	// what reaches the automations is written to the journal first, and the subscriptions read it. EventBusRetention
	// (HUB_EVENT_BUS_RETENTION, default 720h) is how long the journal keeps an event.
	EventBus          bool
	EventBusRetention time.Duration
	// OAuthAllowPrivate (HUB_OAUTH_ALLOW_PRIVATE=on) lets the hub's own requests to the OAuth providers of managed
	// connections reach private addresses: a hub inside the company's network, never the cloud one. OAuthRoute
	// (HUB_OAUTH_ROUTE, auto or via_machine) is the route of a connection that asks for auto: via_machine where the
	// providers live inside the company's network and only the machines reach them (docs/hub/sources.md «OAuth в хабе»).
	OAuthAllowPrivate bool
	OAuthRoute        string
	// EventsEmitRate (HUB_EVENTS_EMIT_RATE, "<events a second>:<burst>", default 100:1000) is the default rate of a
	// token that sends events (POST /events); EventsEmitMax (HUB_EVENTS_EMIT_MAX, default 1000:10000) is the
	// ceiling a token's own rate may not pass. Zero fields: the built-in values.
	EventsEmitRate, EventsEmitBurst       int
	EventsEmitMaxRate, EventsEmitMaxBurst int
	Automations                           bool
	AutomationsSecret                     string
	AutomationsPortEnv                    string
	AutomationsTokenEnv                   string
	// What follows is what a finished run does after its report (docs/hub/automations.md); each part is off while its
	// address or token is empty. AutomationsNotifyURL (HUB_AUTOMATIONS_NOTIFY_URL) is the address the hub posts a
	// finished run to so that a messenger bot can show it with the decision buttons, with AutomationsNotifyToken
	// (HUB_AUTOMATIONS_NOTIFY_TOKEN) as the bearer. AutomationsGitLabURL (HUB_AUTOMATIONS_GITLAB_URL) and
	// AutomationsGitLabToken (HUB_AUTOMATIONS_GITLAB_TOKEN) let an approval merge, and a rejection close, the run's merge
	// request, and only in the projects AutomationsMRProjects (HUB_AUTOMATIONS_MR_PROJECTS, path prefixes such as
	// "team/,tools/") names: a conversation's report is not to point the hub's token at any project.
	// LaunchToken (HUB_LAUNCH_TOKEN, 32 characters or more) is the bearer a service (the messenger bot's /prompt) shows to
	// start a conversation for a person on their own machine (internal/hub/proxy/launch.go); empty keeps the door
	// shut. The rollout switch «prompt-launch» then decides, per person, whether it opens.
	LaunchToken string
	// InboxTriageToken is a separate service credential; it cannot start conversations.
	InboxTriageToken string
	// DotFilterKey is the OpenRouter key of Metis's cheap filter on the hub; empty: machines judge.
	DotFilterKey string
	// RolloutToken (HUB_ROLLOUT_TOKEN, 32 characters or more) opens POST /api/rollout, the pipeline's word that a rollout
	// of the hub or of the runtimes starts or ends (internal/hub/rollout); empty keeps the route shut.
	RolloutToken           string
	AutomationsNotifyURL   string
	AutomationsNotifyToken string
	// RoutinesModel (HUB_ROUTINES_MODEL, default sonnet) is the model a routine runs on when it names none.
	RoutinesModel          string
	AutomationsGitLabURL   string
	AutomationsGitLabToken string
	AutomationsMRProjects  []string
	// AutomationsOperators (HUB_AUTOMATIONS_OPERATORS, lower-cased addresses) are the people who, besides the instance
	// administrators, act for the deployment: their rules take the events of the shared /hook, and their decision merges
	// or closes a merge request with the hub's GitLab token. An address counts once its holder has proved it.
	AutomationsOperators []string
	// Quotas are the ceilings on what one person or one space may create.
	Quotas Quotas
	// ResourceAccess (HUB_RESOURCE_ACCESS=on) puts access to documents on the shared model of access to a resource
	// (docs/hub/resource-access.md): people, teams, guest links, requests and a log. Off: doc_meta.team_level as before.
	ResourceAccess bool
	// ArtifactsURL and ArtifactsToken (HUB_ARTIFACTS_URL, HUB_ARTIFACTS_TOKEN) reach the documents service with an editor
	// token. BoardsURL and BoardsToken (HUB_BOARDS_URL, HUB_BOARDS_TOKEN) reach the boards service. A document needs the
	// first pair, boards need the second; either may be missing and the page then says which one.
	ArtifactsURL, ArtifactsToken string
	BoardsURL, BoardsToken       string
	// ArtifactsPublicURL and BoardsPublicURL (HUB_ARTIFACTS_PUBLIC_URL, HUB_BOARDS_PUBLIC_URL) are the services'
	// addresses as machines and the person's browser reach them: they go to the apps as ${install:artifactsUrl} and
	// ${install:boardsUrl}. Empty: the same as ArtifactsURL / BoardsURL, which stay the hub's own way to the services.
	ArtifactsPublicURL, BoardsPublicURL string
	// DocsLegacyHosts (HUB_DOCS_LEGACY_HOSTS, comma separated hosts) are the old addresses of documents, /a/<slug>: the hub
	// answers them with a permanent redirect to the document's page, where the sign-in and the document's access decide.
	// Empty: none.
	DocsLegacyHosts []string
	// ArtifactsAccessToken (HUB_ARTIFACTS_ACCESS_TOKEN) is the documents service's secret for asking the hub what a
	// person may do with documents (POST <platform api>/docs/_rights); empty: the route is not there.
	ArtifactsAccessToken string
	// BoardEventsSecret (HUB_BOARD_EVENTS_SECRET) is the secret the boards service sends with each comment event of a
	// board (X-Boards-Webhook-Secret, POST <platform api>/docs/_board-events); empty: the route is not there.
	BoardEventsSecret string
	// BoardEventsForwardURL (HUB_BOARD_EVENTS_FORWARD_URL) is where an event goes that the hub does not take (a board
	// it holds no binding for, or whose owner's rollout switch hub-board-events is off), with the same secret; empty: such
	// an event is answered and dropped.
	BoardEventsForwardURL string
	// BoardCommand (HUB_BOARD_COMMAND) is the name of the boards tool the agent is told to answer a comment with; empty: board.
	BoardCommand string
	// UsageIngest (HUB_USAGE_INGEST=on) lets the hub pull the machines' spend facts (docs/hub/usage.md); off: it never
	// asks, and the spend tables stay empty.
	UsageIngest bool
	// History (HUB_HISTORY, on by default) keeps the people's chats in the hub (docs/hub/history.md): the machines'
	// agents send their runtime's chat list and feeds, and the workspace reads them from here while a machine is off.
	History bool
	// HistoryDeletedKeep (HUB_HISTORY_DELETED_DAYS, 30 by default) is how long the hub keeps its copy of a chat after
	// the chat was deleted on its machine; then the copy is removed with its turns. 0 keeps the copies for good.
	HistoryDeletedKeep time.Duration
	// DBBlobs (HUB_DB_BLOBS=s3) moves the pictures of the chats and the audio of the dictation recordings out of the
	// database into the hub's bucket (docs/hub/db-blobs.md). Off, the default, they stay in their rows.
	DBBlobs bool
	// AuditKeep (HUB_AUDIT_DAYS) is how long a line of the audit journal is kept; 0, the default, keeps them for good.
	AuditKeep time.Duration
	// AnalyticsCache (HUB_ANALYTICS_CACHE, 20s by default; 0 turns it off) is how long an answer of a heavy analytics
	// screen (the overview, the KPIs, the effects of changes) is served as it is; past it the old answer is served while
	// a new one is computed (internal/hub/analytics/cache.go).
	AnalyticsCache time.Duration
	// VaultKeys (HUB_VAULT_KEYS="v2:<base64 32 bytes>,v1:<base64>", the first one current) turns on the hub's central
	// password safe (docs/hub/vault.md); empty: the safe is off. VaultSharedMembers and VaultSharedEditors
	// (HUB_VAULT_SHARED_MEMBERS, HUB_VAULT_SHARED_EDITORS, comma-separated emails) say who sees and who changes the
	// shared entries.
	VaultKeys, VaultSharedMembers, VaultSharedEditors string
	// VoiceTakes (HUB_VOICE_TAKES=on) keeps the people's dictation recordings in the hub (docs/hub/voice-takes.md);
	// off, the default: <platform api>/voice/takes answers 404 and the takes stay in the browser.
	VoiceTakes bool
	// Peers (HUB_PEERS=on) lets the machines' agents exchange messages between their chats through the hub
	// (docs/hub/peers.md); off: POST /agent/peers/* answer 404.
	Peers bool
	// Builders (HUB_BUILDERS, on by default) keeps the pool of builder machines and the queue of heavy jobs
	// (docs/hub/builders.md); off: /agent/jobs/* and the builders' routes answer 404 and no job is placed.
	Builders bool
	// TbotJoin (HUB_TBOT_JOIN=on) lets a machine ask for the join token of a Teleport machine identity its operator
	// prepared, which the person the bot belongs to approves in the hub (docs/hub/tbot-join.md); off: the machines'
	// requests are refused and GET /api/me/tbot-joins answers 404. The rollout switch tbot-join narrows it per person.
	TbotJoin TbotJoinConfig
	// APNs is the developer account's key for Apple's push service (HUB_APNS_KEY or HUB_APNS_KEY_FILE, a .p8, with
	// HUB_APNS_KEY_ID, HUB_APNS_TEAM_ID and HUB_APNS_TOPIC, the iOS app's bundle id): the machines' notifications for
	// the person's iOS app go through it. Unset: they are refused with 501.
	APNs APNsConfig
	// Memory (HUB_MEMORY_SYNC=on) keeps each person's agent memory for all of the person's machines
	// (docs/hub/memory-sync.md); off: POST /agent/memory/* answer 404.
	Memory bool
	// DesignShareURL (HUB_DESIGN_SHARE_URL) is the origin of the guest links to designs (docs/hub/design-access.md); it
	// must be an origin of its own, not the hub's and not a machine's. Empty: interactive guest links are off.
	DesignShareURL string
	// ChatGuestLinks allows snapshot authors to publish read-only links on the Hub or its separate guest origin.
	ChatGuestLinks bool
	// DesignSnapshotLinks enables read-only raster snapshots on the Hub without a separate guest origin.
	DesignSnapshotLinks bool
	// DesignShareAliases (HUB_DESIGN_SHARE_ALIASES, comma-separated origins) are former addresses of the guest links: a
	// request for /s/<token> on one is sent on to HUB_DESIGN_SHARE_URL (307), so links already in circulation keep
	// opening. Nothing else is served there. Empty: none.
	DesignShareAliases []string
	// DesignShareDocs (HUB_DESIGN_SHARE_DOCS=on) lets the guest links to documents (/d/<token>) open on the share host
	// and its aliases as well, under the same address a link was handed out at. Off: they open on the hub's origin only.
	DesignShareDocs bool
	// DesignDerived (HUB_DESIGN_DERIVED=on) keeps the answers about a revision of a design project in the store, so a
	// replica gives them without putting the project into a folder of its own. Off: every replica lays the
	// revision out, as before.
	DesignDerived bool
	// RenderToken (HUB_RENDER_TOKEN) is the bearer token of the hub's render worker (docs/hub/render-worker.md):
	// with it the hub queues the pictures of boards whose machine is off and the worker draws them. Empty: no queue.
	RenderToken string
	// AppsGuestURL (HUB_APPS_GUEST_URL) is the origin of the guest links to apps (docs/hub/apps-guest-host.md): it serves
	// /apps/guest/<token>/ and nothing else, so a guest's view never runs next to the hub's session. Empty: the links
	// are served on the hub's own origin only when the hub is on this machine (localhost, a loopback address: local
	// development); on any other hub they are not served at all.
	AppsGuestURL string
	// DesignPlatformAPI (HUB_DESIGN_PLATFORM_API) is the runtime's platform prefix the design page calls, /api/platform
	// by default; the hub learns a machine's own prefix from its page's first request.
	DesignPlatformAPI string
	// MRSourceURL, MRSourceGroups and MRSourceToken (HUB_MR_SOURCE_GITLAB_URL, _GROUPS, _TOKEN) name the GitLab whose merged
	// merge requests the hub polls for the KPI of docs/hub/analytics.md; no URL: it polls nothing. The token needs read_api.
	MRSourceURL    string
	MRSourceGroups []string
	MRSourceToken  string
	// MRSourceSkillsProject (HUB_MR_SOURCE_GITLAB_SKILLS_PROJECT) is the project of that GitLab whose SKILL.md files are
	// the team's skills; the commits that change them are read as the facts of skill upkeep. Empty reads none.
	MRSourceSkillsProject string
	// TrackerURL, TrackerToken and TrackerProject (HUB_EFFICIENCY_TRACKER_URL, _TOKEN, _PROJECT) name the YouTrack whose
	// comments and issues in progress the «Эффективность» hypotheses read. Empty reads none.
	TrackerURL, TrackerToken, TrackerProject string
	// EfficiencyMarkers (HUB_EFFICIENCY_MARKERS, or the file HUB_EFFICIENCY_MARKERS_FILE) is a JSON array of the dated changes
	// the «Эффективность» screen draws over its charts: [{key?, at, kind, title, detail?}]. The hub stores them on every
	// start; a marker with the same key is replaced, never doubled.
	EfficiencyMarkers string
	// EfficiencyRegressions (HUB_EFFICIENCY_REGRESSIONS, or the file HUB_EFFICIENCY_REGRESSIONS_FILE) is a JSON array of the
	// regression alerts of the old evaluation, [{id, metric, baseline, observed, band, addressee, created_at, ...}]. The hub
	// reads them on every start; an alert already stored is left as it is.
	EfficiencyRegressions string
	// Switches (HUB_SWITCHES, or the file HUB_SWITCHES_FILE) is a JSON array of rollout switch rows the hub writes on
	// every start: [{feature, person?, machine?, enabled, note?}], empty person or machine meaning anyone. It lets the
	// instance's repository turn a feature on pair by pair without an administrator's session.
	Switches string
	// LimitsEnforce (HUB_LIMITS_ENFORCE) is what the machines do with the limits (docs/hub/limits.md): off sends them
	// nothing (the hub still shows the limits), warn makes a stop only a notice, stop stops new chats.
	LimitsEnforce string
	// EnvFeatures (HUB_ENV_FEATURES) are the parts of the environment section that are on for every organization: "env"
	// (the layers and the machines' lists), "catalog" (the catalog of skills, MCP servers, repositories and documents);
	// empty: off, the endpoints answer 404 not_enabled (docs/hub/environment.md).
	EnvFeatures []string
	// EnvRecommended (HUB_ENV_RECOMMENDED, on by default) puts the platform's group «Рекомендованное» into every
	// organization's environment (docs/hub/environment.md, «Recommended»); off leaves it out everywhere.
	EnvRecommended bool
	// EnvApps (HUB_ENV_APPS, on by default) puts the platform's apps «Доски» and «Документы» into every organization's
	// environment while the hub has the address of their service (docs/hub/environment.md, «Built-in apps»); off
	// leaves them out everywhere, and an organization puts them in with `app` items of its own.
	EnvApps bool
	// BoardsAppRepo, BoardsAppBranch, ArtifactsAppRepo and ArtifactsAppBranch (HUB_BOARDS_APP_REPO,
	// HUB_BOARDS_APP_BRANCH, HUB_ARTIFACTS_APP_REPO, HUB_ARTIFACTS_APP_BRANCH) say where the machines take the two
	// packages from: an https address of a repository with the folder harnessly-app, and a branch or a tag of it.
	// Empty: the services' public repositories, branch main. A closed network names its mirrors here.
	BoardsAppRepo, BoardsAppBranch       string
	ArtifactsAppRepo, ArtifactsAppBranch string
	// Machines holds the settings of the machine resources and access (machines.go).
	Machines MachinesConfig
	// Extensions holds the settings of the extension protocol (extensions.go).
	Extensions         ExtensionsConfig
	WorkspaceExtension *workspaceui.Manifest
	// RatesURL (HUB_RATES_URL) is where the Central Bank's daily rates are read; "" is cbr.ru, "off" never fetches (money
	// is then shown in dollars).
	RatesURL string
	// CodexResetsURLs (HUB_CODEX_RESETS_URL) are the open sources of the news of Codex resets, in the order they are asked
	// (internal/resetnews); none: the hub asks nobody.
	CodexResetsURLs []string

	TermsURL  string
	WebDir    string
	LogLevel  string
	LogFormat string
}

// DefaultFeatures are the organizations' flags that are on for an organization that has not chosen, before
// HUB_FEATURES_DEFAULT is read. Only what needs nothing else to run: both change how screens are drawn or fed and
// ask for no service, domain or secret (docs/hub/api.md, «Feature flags»).
var DefaultFeatures = []string{"org.events", "machine.seats"}

// Features is the instance level of the organizations' flags (internal/hub/features). A name in Force is decided by the
// instance, on or off, whatever an organization chose (`name` forces it on, `-name` off); a name in Default is what an
// organization without a choice gets (`name` on, `-name` off). Without either a flag is off.
type Features struct {
	Force   map[string]bool
	Default map[string]bool
	// ForcedBy says what forces each name of Force: HUB_FEATURES_FORCE or SetByInstallation.
	ForcedBy map[string]string
}

// SitesS3 is an S3-compatible bucket for the sites' files (MinIO, Selectel). Endpoint empty: a folder.
type SitesS3 struct{ Endpoint, Region, Bucket, Prefix, AccessKey, SecretKey string }

// StoreConfig is where the store keeps its revisions and contents.
// DesignAccessConfig is how the hub records design projects and treats the ones it has no row for.
type DesignAccessConfig struct {
	// TeamLevel is the team level of a project the hub records (made, claimed, registered): none, view, comment or edit
	// (HUB_DESIGN_DEFAULT_TEAM_LEVEL, none by default). none makes every new project personal until its owner shares it.
	TeamLevel string
	// ClosedUnrecorded: a project the hub has no row for is closed to everyone but its machine's person, and its files
	// reach no other machine (HUB_DESIGN_UNRECORDED=closed|open). UnrecordedSet: the variable said which; unset, the
	// database's own default holds: closed for an installation that started so, open for an older one.
	ClosedUnrecorded bool
	UnrecordedSet    bool
	// Placement and Copies are the installation's rule for design projects of an organization that names none
	// (HUB_DESIGN_POLICY=<machine|hub>/<demand|auto>); empty, a new installation keeps new projects on their
	// owners' machines with copies on demand and an older one keeps every project in the hub, as before.
	Placement, Copies string
	// Register gives every project folder of the store's libraries that has no row an owner and the team level, at start:
	// "" (off), dry-run (the report only) or apply (HUB_DESIGN_REGISTER).
	Register string
}

// DesignImportConfig is the move of the designs' access from the gateway, run as a release step at start.
type DesignImportConfig struct {
	// Mode: "" (off), dry-run (the report only) or apply.
	Mode string
	// URL is the gateway's Postgres (HUB_DESIGN_IMPORT_GATEWAY_URL).
	URL string
	// Space is the slug of the space whose library holds the designs (HUB_DESIGN_IMPORT_SPACE, else HUB_STORE_LEGACY_SPACE).
	Space string
	// Teams map a gateway team to a hub team id (HUB_DESIGN_IMPORT_TEAMS=team=<id>,other=<id>).
	Teams map[string]string
	// Machines name the hub machine of a gateway pair (HUB_DESIGN_IMPORT_MACHINES=person@example.org@vm-1=<id>,…).
	Machines map[string]string
	// MachinePrefix is what the names of the hub's machines put before a gateway machine's
	// (HUB_DESIGN_IMPORT_MACHINE_PREFIX): a pair's hub machine is <prefix><machine>, or starts with it and «-» or «.».
	MachinePrefix string
	// DefaultMachine holds a project whose owner has no machine in the space (HUB_DESIGN_IMPORT_DEFAULT_MACHINE).
	DefaultMachine string
}

type StoreConfig struct {
	// DatabaseURL is the store's metadata: sqlite:///folder or postgres://… . Set by HUB_STORE_DATABASE_URL, it is a
	// database of the store's own (a design-sync center's database opens as it is); unset, the store shares the hub's
	// Postgres under PGPrefix, or keeps SQLite in Dir next to a SQLite hub.
	DatabaseURL string
	PGPrefix    string
	PGRoomConns int // HUB_STORE_PG_ROOM_CONNS; zero uses the filestore default
	// Dir is the store's folder: its SQLite and, without a bucket, its blobs (HUB_STORE_DIR, default <data>/store).
	Dir string
	// S3 is the bucket of the contents: a bucket of the store's own (HUB_STORE_S3_ENDPOINT and its keys, a design-sync
	// center's), else the hub's bucket when it keeps its files in one (HUB_STORAGE=s3) under the prefix store/ or
	// HUB_STORE_S3_BUCKET and HUB_STORE_S3_PREFIX. Endpoint empty: blobs in Dir.
	S3 SitesS3
	// LegacySpace (HUB_STORE_LEGACY_SPACE, a space's slug) is the space whose collections are the rooms of a store
	// that served one place (`design`, not `design-<space>`): how a design-sync center's library becomes a space's.
	LegacySpace string
	// ProfileRooms (HUB_STORE_PROFILE_ROOMS=<user id>=profile-sergey,…) are the rooms a design-sync center kept people's
	// Claude profiles in, bound to the person's user id (never an email: an account may claim one it does not own):
	// their machines sync those rooms instead of profile-<user id>.
	ProfileRooms map[string]string
	// MaxUpload is the biggest file a machine sends in parts (HUB_STORE_MAX_UPLOAD_MB); 0, the default, is no limit.
	MaxUpload int64
	// GCEvery (HUB_STORE_GC_HOURS) is how often the leader collects the store as `hub store gc` does with its defaults:
	// the newest 20 revisions of a file and those younger than 30 days stay, a blob nothing refers to goes after 24
	// hours. 0, the default, leaves it to the command.
	GCEvery time.Duration
}

// StorageS3 says the hub keeps its files in an S3-compatible bucket (HUB_STORAGE=s3), not in its data folder.
func (c *Config) StorageS3() bool { return c.Storage == "s3" }

// SitesMode says how published sites are reached: "subdomain" (own address per site under SitesDomain), "path"
// (/sites/<site>--<space>/ on the hub's origin, sandboxed) or "off".
func (c *Config) SitesMode() string {
	switch {
	case c.SitesOff:
		return "off"
	case c.SitesDomain != "":
		return "subdomain"
	case c.Edition == EditionCloud:
		// A stranger's page on the cloud hub's own origin is not something a sandbox makes safe enough.
		return "off"
	}
	return "path"
}

// SitesHost is the sites domain with the public URL's port when it has one (development).
func (c *Config) SitesHost() string {
	if c.SitesDomain == "" {
		return ""
	}
	h := c.SitesDomain
	if _, port, ok := strings.Cut(c.Host, ":"); ok && port != "" {
		h += ":" + port
	}
	return h
}

// GitHub is the GitHub OAuth app. URL is the base of GitHub Enterprise, https://github.com by default.
type GitHub struct{ ClientID, ClientSecret, URL string }

// Yandex is the Yandex ID app.
type Yandex struct{ ClientID, ClientSecret string }

// ProxyJWT is a gateway that answers for its people with a JWT on every request (HUB_PROXY_JWT_*). The hub
// believes the assertion only on Host, the address people reach the gateway by, and sets no cookie there.
type ProxyJWT struct {
	JWKSURL    string
	Issuer     string // empty: any issuer the keys sign for
	Audience   string
	Header     string
	EmailClaim string
	Host       string // lower-case host[:port]
}

// On says whether the hub takes the assertions.
func (p ProxyJWT) On() bool { return p.JWKSURL != "" }

// OIDC is one generic OpenID Connect provider. Scopes is empty for the default `openid email profile`.
type OIDC struct {
	ID, Name, Issuer, ClientID, ClientSecret string
	Scopes                                   []string
}

func (c *Config) GitHubOn() bool { return c.GitHub.ClientID != "" && c.GitHub.ClientSecret != "" }
func (c *Config) YandexOn() bool { return c.Yandex.ClientID != "" && c.Yandex.ClientSecret != "" }
func (c *Config) IsAdminEmail(email string) bool {
	email = strings.ToLower(strings.TrimSpace(email))
	for _, e := range c.AdminEmails {
		if e == email {
			return true
		}
	}
	return false
}

// MailLogRefused says the hub would write sign-in codes and invitation links to its log (no SMTP server) where that is
// not acceptable: on an https hub and in the cloud edition the log is kept and read by people other than the one who
// asked for the code, and a code in it is a sign-in as that person. HUB_MAIL_LOG=allow takes the decision from here.
func (c *Config) MailLogRefused() bool {
	return c.SMTPURL == "" && !c.AuthEmailOff && (c.Secure || c.Edition == EditionCloud) && !c.MailLogAllowed
}

// SubdomainMode is whether every machine gets its own origin under RuntimeDomain.
func (c *Config) SubdomainMode() bool { return c.RuntimeDomain != "" }

// RuntimeHost is the host of a machine's own origin in subdomain mode: <id>.<runtime domain>, with the public URL's
// port when it has one (development).
func (c *Config) RuntimeHost(machineID string) string {
	h := machineID + "." + c.RuntimeDomain
	if _, port, ok := strings.Cut(c.AgentHost, ":"); ok && port != "" {
		h += ":" + port
	}
	return h
}

// hostName is a host without its port, lower-case.
func hostName(host string) string {
	h := strings.ToLower(host)
	if i := strings.LastIndexByte(h, ':'); i >= 0 && !strings.Contains(h[i:], "]") {
		h = h[:i]
	}
	return h
}

// IsDocsLegacyHost says whether host is one of the old document addresses (HUB_DOCS_LEGACY_HOSTS).
func (c *Config) IsDocsLegacyHost(host string) bool {
	h := hostName(host)
	for _, l := range c.DocsLegacyHosts {
		if l == h {
			return true
		}
	}
	return false
}

// MachineIDFromHost reads the machine id out of a request host of the form <id>.<runtime domain>[:port]; "" when the
// host is not one. The hub's own host is never one, whatever the runtime domain is.
func (c *Config) MachineIDFromHost(host string) string {
	if c.RuntimeDomain == "" {
		return ""
	}
	h := hostName(host)
	if h == hostName(c.Host) || h == hostName(c.AgentHost) {
		return ""
	}
	id, ok := strings.CutSuffix(h, "."+c.RuntimeDomain)
	if !ok || id == "" || strings.Contains(id, ".") {
		return ""
	}
	return id
}

// PreviewSlotHost is the host of a person's preview slot n (1-6): <prefix><handle>-<n>.<preview slot domain>, with the hub's
// port when it has one (development); "" when the slot domain is not set.
func (c *Config) PreviewSlotHost(handle string, n int) string {
	if c.PreviewSlotDomain == "" {
		return ""
	}
	h := c.PreviewSlotPrefix + handle + "-" + strconv.Itoa(n) + "." + c.PreviewSlotDomain
	if _, port, ok := strings.Cut(c.Host, ":"); ok && port != "" {
		h += ":" + port
	}
	return h
}

var previewSlotPrefix = regexp.MustCompile(`^[a-z][a-z0-9-]{0,19}$`)

var previewSlotLabel = regexp.MustCompile(`^(p[a-z2-7]{12})-([1-8])$`)

// PreviewSlotFromHost reads the handle and the slot out of a request host of the form <prefix><handle>-<n>.<slot domain>[:port];
// false when the host is not one. The hub's own host is never one.
func (c *Config) PreviewSlotFromHost(host string) (handle string, n int, ok bool) {
	if c.PreviewSlotDomain == "" {
		return "", 0, false
	}
	h := hostName(host)
	if h == hostName(c.Host) || h == hostName(c.AgentHost) {
		return "", 0, false
	}
	label, found := strings.CutSuffix(h, "."+c.PreviewSlotDomain)
	if !found {
		return "", 0, false
	}
	label, found = strings.CutPrefix(label, c.PreviewSlotPrefix)
	if !found {
		return "", 0, false
	}
	m := previewSlotLabel.FindStringSubmatch(label)
	if m == nil {
		return "", 0, false
	}
	n, _ = strconv.Atoi(m[2])
	return m[1], n, true
}

// sameSite says that two hosts share a registrable domain (the public suffix list's eTLD+1), which makes their origins
// the same site: a browser sends a person's cookies from one to the other, and a page of one may set cookies for the
// other's parent domain. False when either has none (an address, localhost, a public suffix itself).
func sameSite(a, b string) bool {
	if net.ParseIP(a) != nil || net.ParseIP(b) != nil {
		return false
	}
	ra, errA := publicsuffix.EffectiveTLDPlusOne(a)
	rb, errB := publicsuffix.EffectiveTLDPlusOne(b)
	return errA == nil && errB == nil && ra == rb
}

var oidcID = regexp.MustCompile(`^[a-z0-9]+$`)
var domainName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}$|^localhost$`)

// machineBinDays is how many days a machine's runtime keeps a deleted chat restorable (convo.DeletedKept). The hub's
// copy of a deleted chat must live at least as long, so the two are changed together.
const machineBinDays = 7

// minAuditDays is the shortest term HUB_AUDIT_DAYS takes: a slip of the pen must not empty the journal.
const minAuditDays = 30

// Load reads the configuration through lookup (os.LookupEnv in the binary) and reports every problem at once.
func Load(lookup func(string) (string, bool)) (*Config, error) {
	var problems []string
	bad := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }

	// get returns NAME, else the content of the file NAME_FILE names; ok says a non-empty value was found.
	get := func(name string) string {
		if v, ok := lookup(name); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		if path, ok := lookup(name + "_FILE"); ok && strings.TrimSpace(path) != "" {
			b, err := os.ReadFile(strings.TrimSpace(path))
			if err != nil {
				bad("%s_FILE: %v", name, err)
				return ""
			}
			return strings.TrimSpace(string(b))
		}
		return ""
	}
	def := func(name, fallback string) string {
		if v := get(name); v != "" {
			return v
		}
		return fallback
	}

	c := &Config{
		Listen:            def("HUB_LISTEN", "0.0.0.0:8040"),
		DataDir:           def("HUB_DATA_DIR", "/var/lib/harnessly-hub"),
		Edition:           def("HUB_EDITION", EditionSelfHosted),
		Signup:            def("HUB_SIGNUP", SignupOpen),
		SMTPURL:           get("HUB_SMTP_URL"),
		MailFrom:          get("HUB_MAIL_FROM"),
		RPID:              get("HUB_RP_ID"),
		RPName:            def("HUB_RP_NAME", "harnessly"),
		RuntimeDomain:     strings.ToLower(strings.Trim(get("HUB_RUNTIME_DOMAIN"), ".")),
		DistDir:           def("HUB_DIST_DIR", "/opt/harnessly/dist"),
		WebPackageURL:     get("HUB_WEB_PACKAGE_URL"),
		WebPackageToken:   get("HUB_WEB_PACKAGE_TOKEN"),
		SitesDomain:       strings.ToLower(strings.Trim(get("HARNESSLY_SITES_DOMAIN"), ".")),
		PreviewSlotDomain: strings.ToLower(strings.Trim(get("HUB_PREVIEW_SLOT_DOMAIN"), ".")),
		PreviewSlotPrefix: strings.ToLower(get("HUB_PREVIEW_SLOT_PREFIX")),
		SitesAbuseURL:     get("HARNESSLY_SITES_ABUSE_URL"),
		FleetSitesSecret:  get("HARNESSLY_FLEET_SITES_SECRET"),
		FleetSitesSpace:   get("HARNESSLY_FLEET_SITES_SPACE"),

		SitesUpstreamURL:    strings.TrimRight(get("HARNESSLY_SITES_UPSTREAM_URL"), "/"),
		SitesUpstreamSecret: get("HARNESSLY_SITES_UPSTREAM_SECRET"),
		SitesUpstreamStrip:  strings.ToLower(get("HARNESSLY_SITES_UPSTREAM_STRIP")),
		SitesUpstreamPeople: splitLower(get("HARNESSLY_SITES_UPSTREAM_PEOPLE")),

		ContainerImage: get("HUB_CONTAINER_IMAGE"),
		LocalCodeFile:  get("HUB_LOCAL_CODE_FILE"),
		LocalCodeGID:   -1,
		MinAgentVersion: strings.TrimPrefix(
			get("HUB_MIN_AGENT_VERSION"), "v"),
		TermsURL:  get("HUB_TERMS_URL"),
		WebDir:    get("HUB_WEB_DIR"),
		LogFormat: strings.ToLower(def("HUB_LOG_FORMAT", "text")),
		LogLevel:  strings.ToLower(def("HUB_LOG_LEVEL", "info")),
	}
	c.DBSchema = get("HUB_DB_SCHEMA")
	c.DBPooler = strings.ToLower(get("HUB_DB_POOLER"))
	c.DBMigrateURL = get("HUB_DB_MIGRATE_URL")
	c.DBCheck = strings.ToLower(def("HUB_DB_CHECK", "warn"))
	c.DatabaseURL = get("HUB_DATABASE_URL")
	if c.DatabaseURL == "" {
		c.DatabaseURL = "sqlite://" + filepath.Join(c.DataDir, "hub.db")
	}

	// Public URL: the one required setting.
	raw := strings.TrimRight(get("HUB_PUBLIC_URL"), "/")
	switch u, base, err := parseBaseURL(raw); {
	case raw == "":
		bad("HUB_PUBLIC_URL is required, e.g. https://hub.example.com")
	case err != nil:
		bad("HUB_PUBLIC_URL must be http(s)://host[:port][/path], got %q (%v)", raw, err)
	default:
		c.PublicURL = raw
		c.Origin = u.Scheme + "://" + u.Host
		c.BasePath = base
		c.Host = strings.ToLower(u.Host)
		c.Secure = u.Scheme == "https"
		if c.RPID == "" {
			c.RPID = strings.ToLower(u.Hostname())
		}
	}

	// The machines' address: the public one unless HUB_AGENT_URL says otherwise.
	c.AgentURL, c.AgentHost, c.AgentSecure = c.PublicURL, c.Host, c.Secure
	if raw := strings.TrimRight(get("HUB_AGENT_URL"), "/"); raw != "" {
		switch u, _, err := parseBaseURL(raw); {
		case err != nil:
			bad("HUB_AGENT_URL must be http(s)://host[:port][/path], got %q (%v)", raw, err)
		default:
			c.AgentURL, c.AgentHost, c.AgentSecure = raw, strings.ToLower(u.Host), u.Scheme == "https"
		}
	}
	c.loadFeatures(get, bad)
	documentProblems := c.loadInstallation(lookup)

	if c.Edition != EditionSelfHosted && c.Edition != EditionCloud {
		bad("HUB_EDITION must be self-hosted or cloud, got %q", c.Edition)
	}
	if c.Signup != SignupOpen && c.Signup != SignupInvite {
		bad("HUB_SIGNUP must be open or invite, got %q", c.Signup)
	}
	switch strings.ToLower(def("HUB_PASSKEY", "on")) {
	case "on", "true", "1", "yes":
		c.Passkey = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_PASSKEY must be on or off")
	}
	switch strings.ToLower(def("HUB_SSH", "on")) {
	case "on", "true", "1", "yes":
		c.SSH = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_SSH must be on or off")
	}
	switch strings.ToLower(def("HUB_OIDC_EMAIL_TRUSTED", "off")) {
	case "on", "true", "1", "yes":
		c.OIDCEmailTrusted = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_OIDC_EMAIL_TRUSTED must be on or off")
	}
	switch strings.ToLower(def("HUB_MACHINE_TRUST", "off")) {
	case "on", "true", "1", "yes":
		c.MachineTrust = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_MACHINE_TRUST must be on or off")
	}
	switch strings.ToLower(def("HUB_MACHINE_AUTO_TRUST", "off")) {
	case "on", "true", "1", "yes":
		if !c.MachineTrust || c.SubdomainMode() || c.Signup != SignupInvite {
			bad("HUB_MACHINE_AUTO_TRUST requires HUB_MACHINE_TRUST=on, HUB_SIGNUP=invite and no HUB_RUNTIME_DOMAIN")
		}
		c.MachineAutoTrust = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_MACHINE_AUTO_TRUST must be on or off")
	}
	switch strings.ToLower(def("HUB_REPLICAS", "off")) {
	case "on", "true", "1", "yes":
		c.Replicas = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_REPLICAS must be on or off")
	}
	c.ReplicaID, c.ReplicaAddr, c.ReplicaSecret = def("HUB_REPLICA_ID", ""), strings.TrimRight(def("HUB_REPLICA_ADDR", ""), "/"), def("HUB_REPLICA_SECRET", "")
	c.ReplicaListen = def("HUB_REPLICA_LISTEN", "0.0.0.0:8041")
	if c.Replicas {
		if u, err := url.Parse(c.ReplicaAddr); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			bad("HUB_REPLICAS=on needs HUB_REPLICA_ADDR, the address the other replicas reach this one's HUB_REPLICA_LISTEN at (http://<pod ip>:8041)")
		}
		if c.ReplicaListen == c.Listen {
			bad("HUB_REPLICA_LISTEN must not be HUB_LISTEN: the replicas talk on a listener of their own, closed to everybody else")
		}
		if len(c.ReplicaSecret) < 16 {
			bad("HUB_REPLICAS=on needs HUB_REPLICA_SECRET of at least 16 characters, the same on every replica")
		}
	}
	span := func(name string, d time.Duration) time.Duration {
		v := def(name, "")
		if v == "" {
			return d
		}
		got, err := time.ParseDuration(v)
		if err != nil || got < 0 {
			bad("%s must be a duration (5s, 1m)", name)
			return d
		}
		return got
	}
	settle, window := time.Duration(0), time.Duration(0)
	if c.Replicas {
		settle, window = 5*time.Second, 10*time.Second
	}
	c.ShutdownGrace = span("HUB_SHUTDOWN_GRACE", 20*time.Second)
	c.AnalyticsCache = span("HUB_ANALYTICS_CACHE", 20*time.Second)
	c.DrainSettle, c.DrainLinks = span("HUB_DRAIN_SETTLE", settle), span("HUB_DRAIN_LINKS", window)
	if c.DrainSettle+c.DrainLinks >= c.ShutdownGrace {
		bad("HUB_DRAIN_SETTLE and HUB_DRAIN_LINKS together must be shorter than HUB_SHUTDOWN_GRACE: the requests under way need the rest")
	}
	c.TunnelMemory = 256 << 20
	if v := def("HUB_TUNNEL_MEMORY_MB", ""); v != "" {
		mb, err := strconv.Atoi(v)
		if err != nil || mb < 1 || mb > 1<<20 {
			bad("HUB_TUNNEL_MEMORY_MB must be a number of megabytes, 1 or more")
		} else {
			c.TunnelMemory = int64(mb) << 20
		}
	}
	c.MetricsListen = def("HUB_METRICS_LISTEN", "")
	if c.MetricsListen != "" {
		if _, _, err := net.SplitHostPort(c.MetricsListen); err != nil {
			bad("HUB_METRICS_LISTEN must be host:port (0.0.0.0:8042), or empty for no metrics")
		}
		if c.MetricsListen == c.Listen || (c.Replicas && c.MetricsListen == c.ReplicaListen) {
			bad("HUB_METRICS_LISTEN must be a listener of its own, not HUB_LISTEN or HUB_REPLICA_LISTEN: /metrics is served without sign-in")
		}
	}
	switch c.Orgs = strings.ToLower(def("HUB_ORGS", OrgsOn)); c.Orgs {
	case OrgsOff, OrgsOn:
	case "shadow":
		bad("HUB_ORGS=shadow is no longer a value: set on (organizations for everyone) or off")
	default:
		bad("HUB_ORGS must be off or on, got %q", c.Orgs)
	}
	switch strings.ToLower(def("HUB_RESOURCE_ACCESS", "off")) {
	case "on", "true", "1", "yes":
		c.ResourceAccess = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_RESOURCE_ACCESS must be on or off")
	}
	switch strings.ToLower(def("HUB_DOCS", "off")) {
	case "on", "true", "1", "yes":
		c.Docs = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_DOCS must be on or off")
	}
	switch strings.ToLower(def("HUB_EVENT_BUS", "off")) {
	case "on", "true", "1", "yes":
		c.EventBus = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_EVENT_BUS must be on or off")
	}
	switch strings.ToLower(def("HUB_OAUTH_ALLOW_PRIVATE", "off")) {
	case "on", "true", "1", "yes":
		c.OAuthAllowPrivate = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_OAUTH_ALLOW_PRIVATE must be on or off")
	}
	switch c.OAuthRoute = strings.ToLower(def("HUB_OAUTH_ROUTE", "auto")); c.OAuthRoute {
	case "auto", "via_machine":
	default:
		bad("HUB_OAUTH_ROUTE must be auto or via_machine")
	}
	if v := get("HUB_EVENT_BUS_RETENTION"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Hour {
			bad("HUB_EVENT_BUS_RETENTION must be a duration of an hour or more (720h)")
		} else {
			c.EventBusRetention = d
		}
	}
	for _, v := range []struct {
		name        string
		rate, burst *int
	}{{"HUB_EVENTS_EMIT_RATE", &c.EventsEmitRate, &c.EventsEmitBurst}, {"HUB_EVENTS_EMIT_MAX", &c.EventsEmitMaxRate, &c.EventsEmitMaxBurst}} {
		raw := get(v.name)
		if raw == "" {
			continue
		}
		r, b, _ := strings.Cut(raw, ":")
		rate, err1 := strconv.Atoi(strings.TrimSpace(r))
		burst, err2 := rate*10, error(nil)
		if b != "" {
			burst, err2 = strconv.Atoi(strings.TrimSpace(b))
		}
		if err1 != nil || err2 != nil || rate < 1 || burst < 1 {
			bad("%s must be <events a second>[:<burst>], e.g. 100:1000", v.name)
			continue
		}
		*v.rate, *v.burst = rate, burst
	}
	switch strings.ToLower(def("HUB_AUTOMATIONS", "on")) {
	case "on", "true", "1", "yes":
		c.Automations = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_AUTOMATIONS must be on or off")
	}
	c.AutomationsSecret, c.AutomationsPortEnv = get("HUB_AUTOMATIONS_SECRET"), def("HUB_AUTOMATIONS_PORT_ENV", "HARNESS_AGENT_REPORT_PORT")
	c.AutomationsTokenEnv = def("HUB_AUTOMATIONS_TOKEN_ENV", "HARNESS_AUTOMATION_RESULT_TOKEN")
	if c.RolloutToken = get("HUB_ROLLOUT_TOKEN"); c.RolloutToken != "" && len(c.RolloutToken) < 32 {
		bad("HUB_ROLLOUT_TOKEN must be 32 characters or more")
	}
	if c.LaunchToken = get("HUB_LAUNCH_TOKEN"); c.LaunchToken != "" && len(c.LaunchToken) < 32 {
		bad("HUB_LAUNCH_TOKEN must be 32 characters or more")
	}
	if c.InboxTriageToken = get("HUB_INBOX_TRIAGE_TOKEN"); c.InboxTriageToken != "" &&
		(len(c.InboxTriageToken) < 32 || c.InboxTriageToken == c.LaunchToken) {
		bad("HUB_INBOX_TRIAGE_TOKEN must be at least 32 characters and distinct from HUB_LAUNCH_TOKEN")
	}
	c.DotFilterKey = strings.TrimSpace(get("HUB_DOT_FILTER_OPENROUTER_KEY"))
	c.AutomationsNotifyURL, c.AutomationsNotifyToken = strings.TrimRight(get("HUB_AUTOMATIONS_NOTIFY_URL"), "/"), get("HUB_AUTOMATIONS_NOTIFY_TOKEN")
	if c.RoutinesModel = strings.TrimSpace(get("HUB_ROUTINES_MODEL")); c.RoutinesModel == "" {
		c.RoutinesModel = "sonnet"
	}
	c.AutomationsGitLabURL, c.AutomationsGitLabToken = strings.TrimRight(get("HUB_AUTOMATIONS_GITLAB_URL"), "/"), get("HUB_AUTOMATIONS_GITLAB_TOKEN")
	for _, p := range strings.Split(get("HUB_AUTOMATIONS_MR_PROJECTS"), ",") {
		if p = strings.TrimSpace(p); p != "" {
			c.AutomationsMRProjects = append(c.AutomationsMRProjects, p)
		}
	}
	for _, e := range strings.Split(get("HUB_AUTOMATIONS_OPERATORS"), ",") {
		if e = strings.ToLower(strings.TrimSpace(e)); e != "" {
			c.AutomationsOperators = append(c.AutomationsOperators, e)
		}
	}
	for _, u := range []struct{ name, v string }{{"HUB_AUTOMATIONS_NOTIFY_URL", c.AutomationsNotifyURL}, {"HUB_AUTOMATIONS_GITLAB_URL", c.AutomationsGitLabURL}} {
		if u.v != "" && !strings.HasPrefix(u.v, "http://") && !strings.HasPrefix(u.v, "https://") {
			bad("%s must be an http(s) address", u.name)
		}
	}
	c.ArtifactsURL, c.ArtifactsToken = strings.TrimRight(get("HUB_ARTIFACTS_URL"), "/"), get("HUB_ARTIFACTS_TOKEN")
	c.BoardsURL, c.BoardsToken = strings.TrimRight(get("HUB_BOARDS_URL"), "/"), get("HUB_BOARDS_TOKEN")
	c.ArtifactsAccessToken = get("HUB_ARTIFACTS_ACCESS_TOKEN")
	c.BoardEventsSecret = get("HUB_BOARD_EVENTS_SECRET")
	c.BoardEventsForwardURL = get("HUB_BOARD_EVENTS_FORWARD_URL")
	c.BoardCommand = get("HUB_BOARD_COMMAND")
	c.ArtifactsPublicURL = strings.TrimRight(def("HUB_ARTIFACTS_PUBLIC_URL", c.ArtifactsURL), "/")
	c.BoardsPublicURL = strings.TrimRight(def("HUB_BOARDS_PUBLIC_URL", c.BoardsURL), "/")
	for _, h := range strings.FieldsFunc(strings.ToLower(get("HUB_DOCS_LEGACY_HOSTS")), func(r rune) bool { return r == ',' || r == ' ' }) {
		h = strings.Trim(h, ".")
		if !domainName.MatchString(h) {
			bad("HUB_DOCS_LEGACY_HOSTS: %q is not a host name", h)
			continue
		}
		c.DocsLegacyHosts = append(c.DocsLegacyHosts, h)
	}
	for _, u := range []struct{ name, v string }{{"HUB_ARTIFACTS_URL", c.ArtifactsURL}, {"HUB_BOARDS_URL", c.BoardsURL},
		{"HUB_ARTIFACTS_PUBLIC_URL", c.ArtifactsPublicURL}, {"HUB_BOARDS_PUBLIC_URL", c.BoardsPublicURL}} {
		if u.v != "" && !strings.HasPrefix(u.v, "http://") && !strings.HasPrefix(u.v, "https://") {
			bad("%s must be an http(s) address", u.name)
		}
	}
	for _, f := range strings.FieldsFunc(strings.ToLower(def("HUB_ENV_FEATURES", "")), func(r rune) bool { return r == ',' || r == ' ' }) {
		switch f {
		case "env", "catalog":
			c.EnvFeatures = append(c.EnvFeatures, f)
		case "all":
			c.EnvFeatures = append(c.EnvFeatures, "env", "catalog")
		default:
			bad("HUB_ENV_FEATURES takes env, catalog or all, got %q", f)
		}
	}
	switch strings.ToLower(def("HUB_ENV_RECOMMENDED", "on")) {
	case "on", "true", "1", "yes":
		c.EnvRecommended = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_ENV_RECOMMENDED must be on or off")
	}
	switch strings.ToLower(def("HUB_ENV_APPS", "on")) {
	case "on", "true", "1", "yes":
		c.EnvApps = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_ENV_APPS must be on or off")
	}
	c.BoardsAppRepo, c.BoardsAppBranch = strings.TrimSpace(get("HUB_BOARDS_APP_REPO")), strings.TrimSpace(get("HUB_BOARDS_APP_BRANCH"))
	c.ArtifactsAppRepo, c.ArtifactsAppBranch = strings.TrimSpace(get("HUB_ARTIFACTS_APP_REPO")), strings.TrimSpace(get("HUB_ARTIFACTS_APP_BRANCH"))
	for _, u := range []struct{ name, v string }{{"HUB_BOARDS_APP_REPO", c.BoardsAppRepo}, {"HUB_ARTIFACTS_APP_REPO", c.ArtifactsAppRepo}} {
		if u.v != "" && !strings.HasPrefix(u.v, "https://") {
			bad("%s must be an https address of a repository, got %q", u.name, u.v)
		}
	}
	switch strings.ToLower(def("HUB_HISTORY", "on")) {
	case "on", "true", "1", "yes":
		c.History = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_HISTORY must be on or off")
	}
	c.HistoryDeletedKeep = 30 * 24 * time.Hour
	if v := def("HUB_HISTORY_DELETED_DAYS", ""); v != "" {
		days, err := strconv.Atoi(v)
		switch {
		case err != nil || days < 0 || days > 36500:
			bad("HUB_HISTORY_DELETED_DAYS must be a whole number of days, 0 to keep the copies of deleted chats for good")
		case days > 0 && days < machineBinDays:
			bad("HUB_HISTORY_DELETED_DAYS must be 0 or at least %d: a machine keeps a deleted chat in its bin for %d days, and a chat restored from the bin must find its copy in the hub", machineBinDays, machineBinDays)
		default:
			c.HistoryDeletedKeep = time.Duration(days) * 24 * time.Hour
		}
	}
	switch strings.ToLower(def("HUB_DB_BLOBS", "db")) {
	case "db":
	case "s3":
		c.DBBlobs = true
	default:
		bad("HUB_DB_BLOBS must be db or s3")
	}
	if v := def("HUB_AUDIT_DAYS", ""); v != "" {
		days, err := strconv.Atoi(v)
		if err != nil || days < 0 || days > 36500 || (days > 0 && days < minAuditDays) {
			bad("HUB_AUDIT_DAYS must be a whole number of days: 0 to keep the audit journal for good, or at least %d", minAuditDays)
		} else {
			c.AuditKeep = time.Duration(days) * 24 * time.Hour
		}
	}
	switch strings.ToLower(def("HUB_VOICE_TAKES", "off")) {
	case "on", "true", "1", "yes":
		c.VoiceTakes = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_VOICE_TAKES must be on or off")
	}
	switch strings.ToLower(def("HUB_USAGE_INGEST", "off")) {
	case "on", "true", "1", "yes":
		c.UsageIngest = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_USAGE_INGEST must be on or off")
	}
	switch strings.ToLower(def("HUB_BUILDERS", "on")) {
	case "on", "true", "1", "yes":
		c.Builders = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_BUILDERS must be on or off")
	}
	switch strings.ToLower(def("HUB_PEERS", "off")) {
	case "on", "true", "1", "yes":
		c.Peers = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_PEERS must be on or off")
	}
	switch strings.ToLower(def("HUB_TBOT_JOIN", "off")) {
	case "on", "true", "1", "yes":
		c.TbotJoin.On = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_TBOT_JOIN must be on or off")
	}
	c.TbotJoin.Namespace = def("HUB_TBOT_JOIN_NAMESPACE", "teleport-operator")
	c.TbotJoin.KubeURL = strings.TrimRight(def("HUB_TBOT_JOIN_KUBE_URL", "https://kubernetes.default.svc"), "/")
	c.TbotJoin.TokenFile = def("HUB_TBOT_JOIN_KUBE_TOKEN_FILE", "/var/run/secrets/kubernetes.io/serviceaccount/token")
	c.TbotJoin.CAFile = def("HUB_TBOT_JOIN_KUBE_CA_FILE", "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt")
	c.APNs = APNsConfig{Key: get("HUB_APNS_KEY"), KeyID: get("HUB_APNS_KEY_ID"), TeamID: get("HUB_APNS_TEAM_ID"), Topic: def("HUB_APNS_TOPIC", "ru.harnessly.app")}
	if c.APNs.Key != "" && (c.APNs.KeyID == "" || c.APNs.TeamID == "") {
		bad("HUB_APNS_KEY needs HUB_APNS_KEY_ID and HUB_APNS_TEAM_ID")
	}
	switch strings.ToLower(def("HUB_MEMORY_SYNC", "off")) {
	case "on", "true", "1", "yes":
		c.Memory = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_MEMORY_SYNC must be on or off")
	}
	if u := get("HUB_DESIGN_SHARE_URL"); u != "" {
		pu, err := url.Parse(u)
		if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" || (pu.Path != "" && pu.Path != "/") {
			bad("HUB_DESIGN_SHARE_URL must be an http(s) origin")
		} else if hu, err := url.Parse(c.PublicURL); err == nil && strings.EqualFold(hu.Host, pu.Host) {
			bad("HUB_DESIGN_SHARE_URL must not be the hub's own origin")
		}
		c.DesignShareURL = strings.TrimRight(u, "/")
	}
	c.RenderToken = strings.TrimSpace(os.Getenv("HUB_RENDER_TOKEN"))
	if c.RenderToken != "" && len(c.RenderToken) < 32 {
		bad("HUB_RENDER_TOKEN must be at least 32 characters")
	}
	switch strings.ToLower(def("HUB_DESIGN_DERIVED", "off")) {
	case "on", "true", "1", "yes":
		c.DesignDerived = true
	}
	switch strings.ToLower(def("HUB_DESIGN_SHARE_DOCS", "off")) {
	case "on", "true", "1", "yes":
		c.DesignShareDocs = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_DESIGN_SHARE_DOCS must be on or off")
	}
	switch strings.ToLower(def("HUB_DESIGN_SNAPSHOT_LINKS", "off")) {
	case "on":
		c.DesignSnapshotLinks = true
	case "off":
	default:
		bad("HUB_DESIGN_SNAPSHOT_LINKS must be on or off")
	}
	switch strings.ToLower(def("HUB_CHAT_GUEST_LINKS", "off")) {
	case "on", "true", "1", "yes":
		c.ChatGuestLinks = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_CHAT_GUEST_LINKS must be on or off")
	}
	if c.DesignShareDocs && c.DesignShareURL == "" {
		bad("HUB_DESIGN_SHARE_DOCS needs HUB_DESIGN_SHARE_URL")
	}
	if list := get("HUB_DESIGN_SHARE_ALIASES"); list != "" {
		if c.DesignShareURL == "" {
			bad("HUB_DESIGN_SHARE_ALIASES needs HUB_DESIGN_SHARE_URL")
		}
		for _, u := range strings.Split(list, ",") {
			u = strings.TrimSpace(u)
			if u == "" {
				continue
			}
			pu, err := url.Parse(u)
			if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" || (pu.Path != "" && pu.Path != "/") {
				bad("HUB_DESIGN_SHARE_ALIASES must be http(s) origins")
				continue
			}
			if hu, err := url.Parse(c.PublicURL); err == nil && strings.EqualFold(hu.Host, pu.Host) {
				bad("HUB_DESIGN_SHARE_ALIASES must not hold the hub's own origin")
			} else if du, err := url.Parse(c.DesignShareURL); err == nil && strings.EqualFold(du.Host, pu.Host) {
				bad("HUB_DESIGN_SHARE_ALIASES must not repeat HUB_DESIGN_SHARE_URL")
			}
			c.DesignShareAliases = append(c.DesignShareAliases, strings.TrimRight(u, "/"))
		}
	}
	if u := get("HUB_APPS_GUEST_URL"); u != "" {
		pu, err := url.Parse(u)
		if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" || (pu.Path != "" && pu.Path != "/") {
			bad("HUB_APPS_GUEST_URL must be an http(s) origin")
		} else if hu, err := url.Parse(c.PublicURL); err == nil && strings.EqualFold(hu.Host, pu.Host) {
			bad("HUB_APPS_GUEST_URL must not be the hub's own origin")
		} else if du, err := url.Parse(c.DesignShareURL); c.DesignShareURL != "" && err == nil && strings.EqualFold(du.Host, pu.Host) {
			bad("HUB_APPS_GUEST_URL must not be the design share origin")
		} else {
			for _, a := range c.DesignShareAliases {
				if au, err := url.Parse(a); err == nil && strings.EqualFold(au.Host, pu.Host) {
					bad("HUB_APPS_GUEST_URL must not be a design share alias")
				}
			}
		}
		c.AppsGuestURL = strings.TrimRight(u, "/")
	}
	c.DesignPlatformAPI = "/api/platform"
	if p := get("HUB_DESIGN_PLATFORM_API"); p != "" {
		if !regexp.MustCompile(`^/api/[A-Za-z0-9_-]+$`).MatchString(p) {
			bad("HUB_DESIGN_PLATFORM_API must look like /api/<name>")
		}
		c.DesignPlatformAPI = p
	}
	if m := get("HUB_EFFICIENCY_MARKERS"); m != "" {
		if !json.Valid([]byte(m)) {
			bad("HUB_EFFICIENCY_MARKERS must be a JSON array")
		}
		c.EfficiencyMarkers = m
	}
	if m := get("HUB_EFFICIENCY_REGRESSIONS"); m != "" {
		if !json.Valid([]byte(m)) || !strings.HasPrefix(strings.TrimSpace(m), "[") {
			bad("HUB_EFFICIENCY_REGRESSIONS must be a JSON array")
		}
		c.EfficiencyRegressions = m
	}
	if m := get("HUB_SWITCHES"); m != "" {
		if !json.Valid([]byte(m)) || !strings.HasPrefix(strings.TrimSpace(m), "[") {
			bad("HUB_SWITCHES must be a JSON array")
		}
		c.Switches = m
	}
	if u := get("HUB_MR_SOURCE_GITLAB_URL"); u != "" {
		pu, err := url.Parse(u)
		if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" {
			bad("HUB_MR_SOURCE_GITLAB_URL must be an http(s) URL")
		}
		c.MRSourceURL = strings.TrimRight(u, "/")
		for _, g := range strings.Split(get("HUB_MR_SOURCE_GITLAB_GROUPS"), ",") {
			if g = strings.Trim(strings.TrimSpace(g), "/"); g != "" {
				c.MRSourceGroups = append(c.MRSourceGroups, g)
			}
		}
		if len(c.MRSourceGroups) == 0 {
			bad("HUB_MR_SOURCE_GITLAB_GROUPS must list at least one group when HUB_MR_SOURCE_GITLAB_URL is set")
		}
		if c.MRSourceToken = get("HUB_MR_SOURCE_GITLAB_TOKEN"); c.MRSourceToken == "" {
			bad("HUB_MR_SOURCE_GITLAB_TOKEN is required when HUB_MR_SOURCE_GITLAB_URL is set")
		}
		c.MRSourceSkillsProject = strings.Trim(get("HUB_MR_SOURCE_GITLAB_SKILLS_PROJECT"), "/ ")
	}
	if u := get("HUB_EFFICIENCY_TRACKER_URL"); u != "" {
		if pu, err := url.Parse(u); err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" {
			bad("HUB_EFFICIENCY_TRACKER_URL must be an http(s) URL")
		}
		c.TrackerURL = strings.TrimRight(u, "/")
		if c.TrackerToken = get("HUB_EFFICIENCY_TRACKER_TOKEN"); c.TrackerToken == "" {
			bad("HUB_EFFICIENCY_TRACKER_TOKEN is required when HUB_EFFICIENCY_TRACKER_URL is set")
		}
		if c.TrackerProject = get("HUB_EFFICIENCY_TRACKER_PROJECT"); c.TrackerProject == "" {
			bad("HUB_EFFICIENCY_TRACKER_PROJECT is required when HUB_EFFICIENCY_TRACKER_URL is set")
		}
	}
	switch c.LimitsEnforce = strings.ToLower(def("HUB_LIMITS_ENFORCE", "off")); c.LimitsEnforce {
	case "off", "warn", "stop":
	default:
		bad("HUB_LIMITS_ENFORCE must be off, warn or stop, got %q", c.LimitsEnforce)
	}
	c.RatesURL = get("HUB_RATES_URL")
	if urls, err := resetnews.ParseURLs(get("HUB_CODEX_RESETS_URL")); err != nil {
		bad("HUB_CODEX_RESETS_URL %v", err)
	} else {
		c.CodexResetsURLs = urls
	}
	c.Machines = loadMachines(lookup, def, bad)
	c.Extensions = loadExtensions(lookup, def, bad)
	if ui, err := workspaceui.Parse(get("HUB_UI_EXTENSIONS")); err != nil {
		bad("HUB_UI_EXTENSIONS: %v", err)
	} else {
		c.WorkspaceExtension = ui
	}
	switch strings.ToLower(def("HUB_SSH_ALLOW_PRIVATE", "off")) {
	case "on", "true", "1", "yes":
		c.SSHAllowPrivate = true
	case "off", "false", "0", "no":
	default:
		bad("HUB_SSH_ALLOW_PRIVATE must be on or off")
	}
	c.VaultKeys, c.VaultSharedMembers, c.VaultSharedEditors = get("HUB_VAULT_KEYS"), get("HUB_VAULT_SHARED_MEMBERS"), get("HUB_VAULT_SHARED_EDITORS")
	if c.SecretKey = get("HUB_SECRET_KEY"); c.SecretKey != "" && len(c.SecretKey) < 32 {
		bad("HUB_SECRET_KEY must be at least 32 characters (openssl rand -base64 32)")
	}
	if c.LogFormat != "text" && c.LogFormat != "json" {
		bad("HUB_LOG_FORMAT must be text or json")
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		bad("HUB_LOG_LEVEL must be debug, info, warn or error")
	}

	// Database.
	if u, err := url.Parse(c.DatabaseURL); err != nil {
		bad("HUB_DATABASE_URL is not a URL")
	} else {
		switch u.Scheme {
		case "sqlite":
		case "postgres", "postgresql":
			if u.Host == "" && u.Query().Get("host") == "" {
				bad("HUB_DATABASE_URL: postgres needs a host")
			}
		default:
			bad("HUB_DATABASE_URL must start with sqlite:// or postgres://")
		}
	}

	switch c.DBCheck {
	case "warn", "strict", "off":
	default:
		bad("HUB_DB_CHECK must be warn, strict or off")
	}
	switch c.DBPooler {
	case "", "off", "transaction":
		if c.DBPooler == "off" {
			c.DBPooler = ""
		}
	default:
		bad("HUB_DB_POOLER must be transaction (PgBouncer in transaction mode) or empty")
	}
	if c.DBSchema != "" && !regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`).MatchString(c.DBSchema) {
		bad("HUB_DB_SCHEMA must be lower-case letters, digits and _, starting with a letter or _ (63 characters at most)")
	}
	if !c.IsPostgres() && (c.DBSchema != "" || c.DBPooler != "" || c.DBMigrateURL != "") {
		bad("HUB_DB_SCHEMA, HUB_DB_POOLER and HUB_DB_MIGRATE_URL work with a postgres:// HUB_DATABASE_URL only")
	}
	if c.DBMigrateURL != "" {
		if u, err := url.Parse(c.DBMigrateURL); err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
			bad("HUB_DB_MIGRATE_URL must be a postgres:// URL")
		}
	}

	for _, e := range strings.Split(get("HUB_ADMIN_EMAILS"), ",") {
		if e = strings.ToLower(strings.TrimSpace(e)); e != "" {
			c.AdminEmails = append(c.AdminEmails, e)
		}
	}

	proxies := def("HUB_TRUSTED_PROXIES", "127.0.0.1/32,::1/128")
	for _, p := range strings.Split(proxies, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if prefix, err := netip.ParsePrefix(p); err == nil {
			c.TrustedProxies = append(c.TrustedProxies, prefix.Masked())
		} else if addr, err := netip.ParseAddr(p); err == nil {
			c.TrustedProxies = append(c.TrustedProxies, netip.PrefixFrom(addr, addr.BitLen()))
		} else {
			bad("HUB_TRUSTED_PROXIES: %q is not a CIDR", p)
		}
	}

	if c.SMTPURL != "" {
		u, err := url.Parse(c.SMTPURL)
		if err != nil || (u.Scheme != "smtp" && u.Scheme != "smtps") || u.Hostname() == "" {
			bad("HUB_SMTP_URL must be smtp://[user:pass@]host[:587] or smtps://[user:pass@]host[:465]")
		}
	}
	switch strings.ToLower(def("HUB_AUTH_EMAIL", "on")) {
	case "on", "true", "1", "yes":
	case "off", "false", "0", "no":
		c.AuthEmailOff = true
	default:
		bad("HUB_AUTH_EMAIL must be on or off")
	}
	switch strings.ToLower(get("HUB_MAIL_LOG")) {
	case "":
	case "allow":
		c.MailLogAllowed = true
	default:
		bad("HUB_MAIL_LOG must be allow, or not set")
	}
	if c.MailLogRefused() {
		bad("HUB_SMTP_URL is required on an https hub and in the cloud edition: without it every sign-in code and invitation link " +
			"is written to the hub's log, and whoever can read the log can sign in as anyone (HUB_MAIL_LOG=allow accepts that, " +
			"for a hub whose log is as private as its database)")
	}
	if c.MailFrom == "" {
		host := "localhost"
		if c.Host != "" {
			host, _, _ = strings.Cut(c.Host, ":")
		}
		c.MailFrom = "harnessly <no-reply@" + host + ">"
	}

	c.GitHub = GitHub{ClientID: get("HUB_GITHUB_CLIENT_ID"), ClientSecret: get("HUB_GITHUB_CLIENT_SECRET"), URL: strings.TrimRight(def("HUB_GITHUB_URL", "https://github.com"), "/")}
	if (c.GitHub.ClientID == "") != (c.GitHub.ClientSecret == "") {
		bad("HUB_GITHUB_CLIENT_ID and HUB_GITHUB_CLIENT_SECRET go together")
	}
	if u, err := url.Parse(c.GitHub.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		bad("HUB_GITHUB_URL must be an http(s) URL")
	}
	c.Yandex = Yandex{ClientID: get("HUB_YANDEX_CLIENT_ID"), ClientSecret: get("HUB_YANDEX_CLIENT_SECRET")}
	if (c.Yandex.ClientID == "") != (c.Yandex.ClientSecret == "") {
		bad("HUB_YANDEX_CLIENT_ID and HUB_YANDEX_CLIENT_SECRET go together")
	}

	// OIDC providers: the cloud edition runs none.
	seen := map[string]bool{}
	for _, id := range strings.Split(get("HUB_OIDC_PROVIDERS"), ",") {
		id = strings.ToLower(strings.TrimSpace(id))
		if id == "" {
			continue
		}
		if !oidcID.MatchString(id) {
			bad("HUB_OIDC_PROVIDERS: %q must be [a-z0-9]+", id)
			continue
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		prefix := "HUB_OIDC_" + strings.ToUpper(id) + "_"
		p := OIDC{ID: id, Issuer: get(prefix + "ISSUER"), ClientID: get(prefix + "CLIENT_ID"), ClientSecret: get(prefix + "CLIENT_SECRET"), Name: get(prefix + "NAME")}
		p.Scopes = append(p.Scopes, strings.Fields(strings.ReplaceAll(get(prefix+"SCOPES"), ",", " "))...)
		if p.Name == "" {
			p.Name = id
		}
		if p.Issuer == "" || p.ClientID == "" || p.ClientSecret == "" {
			bad("%sISSUER, %sCLIENT_ID and %sCLIENT_SECRET are required", prefix, prefix, prefix)
		} else if u, err := url.Parse(p.Issuer); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			bad("%sISSUER must be an http(s) URL", prefix)
		}
		c.OIDC = append(c.OIDC, p)
	}
	sort.Slice(c.OIDC, func(i, j int) bool { return c.OIDC[i].ID < c.OIDC[j].ID })

	c.ProxyJWT = ProxyJWT{
		JWKSURL: get("HUB_PROXY_JWT_JWKS_URL"), Issuer: get("HUB_PROXY_JWT_ISSUER"), Audience: get("HUB_PROXY_JWT_AUDIENCE"),
		Header: def("HUB_PROXY_JWT_HEADER", "Teleport-Jwt-Assertion"), EmailClaim: def("HUB_PROXY_JWT_EMAIL_CLAIM", "sub"),
		Host: strings.ToLower(strings.TrimSpace(get("HUB_PROXY_JWT_HOST"))),
	}
	if c.ProxyJWT.On() {
		if u, err := url.Parse(c.ProxyJWT.JWKSURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			bad("HUB_PROXY_JWT_JWKS_URL must be an http(s) URL")
		}
		if c.ProxyJWT.Audience == "" || c.ProxyJWT.Host == "" {
			bad("HUB_PROXY_JWT_JWKS_URL needs HUB_PROXY_JWT_AUDIENCE and HUB_PROXY_JWT_HOST")
		}
		if c.ProxyJWT.Host == c.Host {
			bad("HUB_PROXY_JWT_HOST must be the gateway's address, not the hub's own %q", c.Host)
		}
	}

	switch strings.ToLower(def("HUB_ALLOW_SAME_SITE_RUNTIME", "0")) {
	case "1", "on", "true", "yes":
		c.AllowSameSiteRuntime = true
	case "0", "off", "false", "no":
	default:
		bad("HUB_ALLOW_SAME_SITE_RUNTIME must be 1 or 0")
	}
	if c.RuntimeDomain != "" {
		if !domainName.MatchString(c.RuntimeDomain) {
			bad("HUB_RUNTIME_DOMAIN must be a domain name like m.example.com")
		}
		switch hub := hostName(c.Host); {
		case hub == c.RuntimeDomain:
			bad("HUB_RUNTIME_DOMAIN must differ from the hub's own host")
		case strings.HasSuffix(hub, "."+c.RuntimeDomain):
			// MachineIDFromHost("app.example.com") would read "app" and send every request of the hub to the proxy.
			bad("HUB_RUNTIME_DOMAIN %s is a parent of the hub's own host %s: use a domain that is not above it", c.RuntimeDomain, hub)
		case sameSite(hub, c.RuntimeDomain):
			msg := fmt.Sprintf("HUB_RUNTIME_DOMAIN %s and the hub's host %s are on one registrable domain, so they are one site: "+
				"a script of any machine can set cookies for the whole domain and send the hub's and the other machines' pages requests with a person's cookies; "+
				"the __Host- cookies and the cross-site checks narrow that, they do not remove it. Use a domain of its own for machines, or get it onto the public suffix list",
				c.RuntimeDomain, hub)
			switch {
			case c.AllowSameSiteRuntime:
				c.Warnings = append(c.Warnings, "HUB_ALLOW_SAME_SITE_RUNTIME is set: "+msg)
			case c.Edition == EditionCloud:
				bad("%s (HUB_ALLOW_SAME_SITE_RUNTIME=1 accepts it in the cloud edition)", msg)
			default:
				c.Warnings = append(c.Warnings, msg)
			}
		}
	}
	c.loadSites(get, def, bad)
	c.loadSafe(lookup, bad)
	if c.Edition == EditionCloud && c.RuntimeDomain == "" {
		// The cloud's machines belong to people who do not trust each other (and the hub): a machine's page is its own
		// script, and on the hub's origin it would act with the signed-in person's session.
		bad("HUB_EDITION=cloud needs HUB_RUNTIME_DOMAIN: machines of strangers must not run on the hub's origin")
	}
	for _, q := range []struct {
		name string
		to   *int
		def  int
	}{
		{"HUB_MAX_SPACES_PER_PERSON", &c.Quotas.Spaces, DefaultMaxSpaces},
		{"HUB_MAX_ORGS_PER_PERSON", &c.Quotas.Orgs, DefaultMaxOrgs},
		{"HUB_MAX_SERVERS_PER_SPACE", &c.Quotas.Servers, DefaultMaxServers},
	} {
		*q.to = q.def
		if v := get(q.name); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				*q.to = n
			} else {
				bad("%s must be a whole number above zero, got %q", q.name, v)
			}
		}
	}
	// The three switches that keep one organization's people, machines and documents from another's.
	for _, f := range []struct {
		name string
		on   bool
		off  string
	}{
		{"HUB_ORGS", c.Orgs == OrgsOn, "roles and organizations are not asked: every member of a space is treated alike"},
		{"HUB_ACCESS_ENFORCE", c.Machines.AccessEnforce == AccessOn, "a machine's access list is not kept: every member of its space opens it"},
		{"HUB_RESOURCE_ACCESS", c.ResourceAccess, "documents are not on the shared access model"},
	} {
		switch {
		case f.on:
		case c.Edition == EditionCloud:
			bad("HUB_EDITION=cloud needs %s=on: %s", f.name, f.off)
		default:
			c.Warnings = append(c.Warnings, f.name+" is not on: "+f.off+" (the cloud edition does not start without it)")
		}
	}
	if g := get("HUB_LOCAL_CODE_GROUP"); g != "" {
		if gid, err := strconv.Atoi(g); err == nil && gid >= 0 {
			c.LocalCodeGID = gid
		} else if gr, err := user.LookupGroup(g); err == nil {
			c.LocalCodeGID, _ = strconv.Atoi(gr.Gid)
		} else {
			bad("HUB_LOCAL_CODE_GROUP must be a group id or the name of a group on this host, got %q", g)
		}
	}
	if c.Edition == EditionCloud {
		// The cloud runs no OIDC and no machine next to the hub (docs/hub/architecture.md, OSS and cloud).
		c.OIDC = nil
		c.ProxyJWT = ProxyJWT{}
		c.LocalCodeFile = ""
		c.SSHAllowPrivate = false
	}
	if c.AuthEmailOff && !c.GitHubOn() && !c.YandexOn() && len(c.OIDC) == 0 && !c.ProxyJWT.On() {
		bad("HUB_AUTH_EMAIL=off leaves no way to sign in: set an OpenID Connect provider (HUB_OIDC_*), GitHub, Yandex or the gateway sign-in (HUB_PROXY_JWT_*)")
	}

	if len(problems) > 0 || len(documentProblems) > 0 {
		return nil, &LoadError{Problems: problems, Installation: documentProblems}
	}
	return c, nil
}

// FromEnv is Load over the process environment.
func FromEnv() (*Config, error) { return Load(os.LookupEnv) }

// SQLitePath is the file of a sqlite:// database URL; "" for any other.
func (c *Config) SQLitePath() string {
	u, err := url.Parse(c.DatabaseURL)
	if err != nil || u.Scheme != "sqlite" {
		return ""
	}
	// sqlite:///abs/path.db → Path /abs/path.db; sqlite://rel.db → Host rel.db.
	return u.Host + u.Path
}

// IsPostgres says whether DatabaseURL is a Postgres DSN.
func (c *Config) IsPostgres() bool {
	u, err := url.Parse(c.DatabaseURL)
	return err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql")
}

// ParseIP is net.ParseIP with the zone and brackets a Host may carry removed.
func ParseIP(s string) net.IP {
	s = strings.Trim(s, "[]")
	if i := strings.IndexByte(s, '%'); i >= 0 {
		s = s[:i]
	}
	return net.ParseIP(s)
}

// loadSafe reads the HUB_SECRETS_* settings: a server for the machines' safes, set when HUB_SECRETS_VAULT_ADDR is.
// The names are read as they are (not NAME_FILE): the logins name their files themselves.
func (c *Config) loadSafe(lookup func(string) (string, bool), bad func(string, ...any)) {
	plain := func(k string) string {
		v, _ := lookup(k)
		return strings.TrimSpace(v)
	}
	if plain("HUB_SECRETS_VAULT_ADDR") == "" {
		return
	}
	vc, err := vaultkv.FromEnv("HUB_SECRETS_VAULT_", plain)
	if err != nil {
		bad("%v", err)
		return
	}
	c.SafeVault = &vc
	c.SafePrefix = strings.Trim(plain("HUB_SECRETS_VAULT_PREFIX"), "/")
	if c.SafePrefix == "" {
		c.SafePrefix = "harnessly"
	}
	if !vaultkv.ValidPath(c.SafePrefix) {
		bad("HUB_SECRETS_VAULT_PREFIX must be a path like harnessly")
	}
	c.SafeRefPrefixes = vaultkv.SplitPrefixes(plain("HUB_SECRETS_REF_PREFIXES"))
	for _, entry := range strings.Split(plain("HUB_SECRETS_ORG_REF_PREFIXES"), ";") {
		if entry = strings.TrimSpace(entry); entry == "" {
			continue
		}
		key, list, found := strings.Cut(entry, "=")
		key, prefixes := strings.TrimSpace(key), vaultkv.SplitPrefixes(list)
		if !found || key == "" || len(prefixes) == 0 {
			bad("HUB_SECRETS_ORG_REF_PREFIXES must be <organization id>=<folder>,<folder> entries separated by ';' (\"*\" for every organization)")
			continue
		}
		if c.SafeOrgRefPrefixes == nil {
			c.SafeOrgRefPrefixes = map[string][]string{}
		}
		c.SafeOrgRefPrefixes[key] = append(c.SafeOrgRefPrefixes[key], prefixes...)
	}
}

// loadDesignAccess reads HUB_DESIGN_DEFAULT_TEAM_LEVEL, HUB_DESIGN_UNRECORDED, HUB_DESIGN_POLICY and HUB_DESIGN_REGISTER.
func (c *Config) loadDesignAccess(get func(string) string, bad func(string, ...any)) {
	d := &c.DesignAccess
	switch l := strings.ToLower(strings.TrimSpace(get("HUB_DESIGN_DEFAULT_TEAM_LEVEL"))); l {
	case "":
		d.TeamLevel = "none"
	case "none", "view", "comment", "edit":
		d.TeamLevel = l
	default:
		bad("HUB_DESIGN_DEFAULT_TEAM_LEVEL must be none, view, comment or edit")
	}
	switch v := strings.ToLower(strings.TrimSpace(get("HUB_DESIGN_UNRECORDED"))); v {
	case "":
	case "open":
		d.UnrecordedSet = true
	case "closed":
		d.ClosedUnrecorded, d.UnrecordedSet = true, true
	default:
		bad("HUB_DESIGN_UNRECORDED must be open or closed")
	}
	if v := strings.ToLower(strings.TrimSpace(get("HUB_DESIGN_POLICY"))); v != "" {
		placement, copies, _ := strings.Cut(v, "/")
		if (placement == "machine" || placement == "hub") && (copies == "demand" || copies == "auto") {
			d.Placement, d.Copies = placement, copies
		} else {
			bad("HUB_DESIGN_POLICY must be machine/demand, machine/auto, hub/demand or hub/auto")
		}
	}
	switch v := strings.ToLower(strings.TrimSpace(get("HUB_DESIGN_REGISTER"))); v {
	case "", "off":
	case "dry-run", "apply":
		d.Register = v
	default:
		bad("HUB_DESIGN_REGISTER must be off, dry-run or apply")
	}
}

// loadDesignImport reads HUB_DESIGN_IMPORT_*.
func (c *Config) loadDesignImport(get func(string) string, bad func(string, ...any)) {
	d := &c.DesignImport
	switch mode := strings.ToLower(strings.TrimSpace(get("HUB_DESIGN_IMPORT_GATEWAY"))); mode {
	case "", "off":
		return
	case "dry-run", "apply":
		d.Mode = mode
	default:
		bad("HUB_DESIGN_IMPORT_GATEWAY must be off, dry-run or apply")
		return
	}
	d.URL = strings.TrimSpace(get("HUB_DESIGN_IMPORT_GATEWAY_URL"))
	if u, err := url.Parse(d.URL); d.URL == "" || err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		bad("HUB_DESIGN_IMPORT_GATEWAY_URL must be the gateway's postgres://… when HUB_DESIGN_IMPORT_GATEWAY is on")
	}
	d.Space = strings.TrimSpace(get("HUB_DESIGN_IMPORT_SPACE"))
	if d.Space == "" {
		d.Space = c.Store.LegacySpace
	}
	if d.Space == "" {
		bad("HUB_DESIGN_IMPORT_SPACE (or HUB_STORE_LEGACY_SPACE) names the space the designs go to")
	}
	var err error
	if d.Teams, err = ParsePairs(get("HUB_DESIGN_IMPORT_TEAMS")); err != nil {
		bad("HUB_DESIGN_IMPORT_TEAMS: %v", err)
	}
	if d.Machines, err = ParsePairs(get("HUB_DESIGN_IMPORT_MACHINES")); err != nil {
		bad("HUB_DESIGN_IMPORT_MACHINES: %v", err)
	}
	d.DefaultMachine = strings.TrimSpace(get("HUB_DESIGN_IMPORT_DEFAULT_MACHINE"))
	d.MachinePrefix = strings.ToLower(strings.TrimSpace(get("HUB_DESIGN_IMPORT_MACHINE_PREFIX")))
}

// ParsePairs reads «a=b,c=d»: the key is everything before the last «=».
func ParsePairs(raw string) (map[string]string, error) {
	out := map[string]string{}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		i := strings.LastIndexByte(part, '=')
		if i <= 0 || i == len(part)-1 {
			return nil, fmt.Errorf("%q is not key=value", part)
		}
		out[strings.TrimSpace(part[:i])] = strings.TrimSpace(part[i+1:])
	}
	return out, nil
}

// validRoomName is a store room's name (filestore.ValidRoom): lowercase letters, digits, dashes, at most 64.
func validRoomName(room string) bool {
	if room == "" || len(room) > 64 {
		return false
	}
	for _, c := range room {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// loadStore reads HUB_STORE_*: the store reuses the hub's database and bucket unless told otherwise. The hub always
// has it: HUB_STORE=off, the mode where machines kept their designs to themselves, is gone.
func (c *Config) loadStore(get func(string) string, def func(string, string) string, bad func(string, ...any)) {
	switch strings.ToLower(def("HUB_STORE", "on")) {
	case "on", "true", "1", "yes":
	case "off", "false", "0", "no":
		bad("HUB_STORE=off is gone: the hub always keeps the store (HRN-1795); remove the variable")
	default:
		bad("HUB_STORE must be on")
	}
	c.Store.Dir = def("HUB_STORE_DIR", filepath.Join(c.DataDir, "store"))
	if v := strings.TrimSpace(get("HUB_STORE_PG_ROOM_CONNS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.Store.PGRoomConns = n
		} else {
			bad("HUB_STORE_PG_ROOM_CONNS must be a positive whole number, got %q", v)
		}
	}
	c.Store.MaxUpload = 0
	if v := strings.TrimSpace(get("HUB_STORE_MAX_UPLOAD_MB")); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 && n <= 1<<30 {
			c.Store.MaxUpload = n << 20
		} else {
			bad("HUB_STORE_MAX_UPLOAD_MB must be a whole number of megabytes (0: no limit), got %q", v)
		}
	}
	if v := strings.TrimSpace(get("HUB_STORE_GC_HOURS")); v != "" {
		h, err := strconv.Atoi(v)
		if err != nil || h < 0 || h > 24*30 {
			bad("HUB_STORE_GC_HOURS must be a whole number of hours between collections of the store (0: off), got %q", v)
		}
		c.Store.GCEvery = time.Duration(h) * time.Hour
	}
	c.Store.LegacySpace = strings.TrimSpace(get("HUB_STORE_LEGACY_SPACE"))
	if raw := strings.TrimSpace(get("HUB_STORE_PROFILE_ROOMS")); raw != "" {
		c.Store.ProfileRooms = map[string]string{}
		for _, pair := range strings.Split(raw, ",") {
			pair = strings.TrimSpace(pair)
			at := strings.LastIndex(pair, "=")
			who, room := "", ""
			if at > 0 {
				who, room = strings.TrimSpace(pair[:at]), strings.TrimSpace(pair[at+1:])
			}
			if who == "" || strings.Contains(who, "@") || !strings.HasPrefix(room, "profile-") || !validRoomName(room) {
				bad("HUB_STORE_PROFILE_ROOMS must be <user id>=profile-<name>,…")
				break
			}
			c.Store.ProfileRooms[who] = room
		}
	}
	switch raw := get("HUB_STORE_DATABASE_URL"); {
	case raw != "":
		c.Store.DatabaseURL = raw
		if u, err := url.Parse(raw); err != nil || (u.Scheme != "sqlite" && u.Scheme != "postgres" && u.Scheme != "postgresql") {
			bad("HUB_STORE_DATABASE_URL must be sqlite:///folder or postgres://…")
		}
	case c.IsPostgres():
		// Prefer the direct connection: LISTEN and session advisory locks need session affinity.
		c.Store.DatabaseURL = c.DatabaseURL
		if c.DBMigrateURL != "" {
			c.Store.DatabaseURL = c.DBMigrateURL
		}
		c.Store.PGPrefix = "filestore_"
	default:
		c.Store.DatabaseURL = "sqlite://" + c.Store.Dir
	}
	switch {
	case get("HUB_STORE_S3_ENDPOINT") != "":
		// A bucket of the store's own (a design-sync center's), with its own keys: the hub's other files stay where
		// HUB_STORAGE keeps them.
		c.Store.S3 = SitesS3{Endpoint: get("HUB_STORE_S3_ENDPOINT"), Region: get("HUB_STORE_S3_REGION"), Bucket: get("HUB_STORE_S3_BUCKET"),
			Prefix: get("HUB_STORE_S3_PREFIX"), AccessKey: get("HUB_STORE_S3_ACCESS_KEY"), SecretKey: get("HUB_STORE_S3_SECRET_KEY")}
		if c.Store.S3.Bucket == "" || c.Store.S3.AccessKey == "" || c.Store.S3.SecretKey == "" {
			bad("HUB_STORE_S3_ENDPOINT needs HUB_STORE_S3_BUCKET, HUB_STORE_S3_ACCESS_KEY and HUB_STORE_S3_SECRET_KEY")
		}
		if u, err := url.Parse(c.Store.S3.Endpoint); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			bad("HUB_STORE_S3_ENDPOINT must be http(s)://host[:port]")
		}
	case c.StorageS3():
		c.Store.S3 = c.S3
		c.Store.S3.Prefix = def("HUB_STORE_S3_PREFIX", c.S3.Prefix+"store/")
		c.Store.S3.Bucket = def("HUB_STORE_S3_BUCKET", c.S3.Bucket)
	case get("HUB_STORE_S3_PREFIX") != "" || get("HUB_STORE_S3_BUCKET") != "":
		bad("HUB_STORE_S3_PREFIX and HUB_STORE_S3_BUCKET need HUB_STORE_S3_ENDPOINT or HUB_STORAGE=s3")
	}
}

// loadSites reads the HARNESSLY_SITES_* settings and checks the domain the way the runtime domain is checked: sites run
// pages of strangers, so their domain must not be one the hub's cookies reach.
func (c *Config) loadSites(get func(string) string, def func(string, string) string, bad func(string, ...any)) {
	switch strings.ToLower(def("HARNESSLY_SITES", "on")) {
	case "on", "true", "1", "yes":
	case "off", "false", "0", "no":
		c.SitesOff = true
	default:
		bad("HARNESSLY_SITES must be on or off")
	}
	c.SitesDir = def("HARNESSLY_SITES_DIR", filepath.Join(c.DataDir, "sites"))
	switch strings.ToLower(def("HUB_STORAGE", "disk")) {
	case "disk":
		c.Storage = "disk"
	case "s3":
		c.Storage = "s3"
		c.S3 = SitesS3{Endpoint: get("HUB_S3_ENDPOINT"), Region: get("HUB_S3_REGION"), Bucket: get("HUB_S3_BUCKET"),
			Prefix: get("HUB_S3_PREFIX"), AccessKey: get("HUB_S3_ACCESS_KEY"), SecretKey: get("HUB_S3_SECRET_KEY")}
		if c.S3.Endpoint == "" || c.S3.Bucket == "" || c.S3.AccessKey == "" || c.S3.SecretKey == "" {
			bad("HUB_STORAGE=s3 needs HUB_S3_ENDPOINT, HUB_S3_BUCKET, HUB_S3_ACCESS_KEY and HUB_S3_SECRET_KEY")
		}
		if u, err := url.Parse(c.S3.Endpoint); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			bad("HUB_S3_ENDPOINT must be http(s)://host[:port]")
		}
	default:
		bad("HUB_STORAGE must be disk or s3")
	}
	c.SitesS3 = SitesS3{
		Endpoint: get("HARNESSLY_SITES_S3_ENDPOINT"), Region: get("HARNESSLY_SITES_S3_REGION"), Bucket: get("HARNESSLY_SITES_S3_BUCKET"),
		Prefix: get("HARNESSLY_SITES_S3_PREFIX"), AccessKey: get("HARNESSLY_SITES_S3_ACCESS_KEY"), SecretKey: get("HARNESSLY_SITES_S3_SECRET_KEY"),
	}
	if c.SitesS3.Endpoint != "" && (c.SitesS3.Bucket == "" || c.SitesS3.AccessKey == "" || c.SitesS3.SecretKey == "") {
		bad("HARNESSLY_SITES_S3_ENDPOINT needs HARNESSLY_SITES_S3_BUCKET, HARNESSLY_SITES_S3_ACCESS_KEY and HARNESSLY_SITES_S3_SECRET_KEY")
	}
	if c.StorageS3() && c.SitesS3.Endpoint == "" {
		// The one setting: the sites go to the hub's bucket, under their own prefix. HARNESSLY_SITES_S3_* still wins.
		c.SitesS3 = c.S3
		c.SitesS3.Prefix = c.S3.Prefix + "sites/"
	}
	c.loadStore(get, def, bad)
	if c.DBBlobs && !c.StorageS3() && c.Store.S3.Endpoint == "" {
		bad("HUB_DB_BLOBS=s3 needs a bucket: HUB_STORAGE=s3 with HUB_S3_*, or HUB_STORE_S3_*")
	}
	c.loadDesignImport(get, bad)
	c.loadDesignAccess(get, bad)
	c.loadAppToken(get, def, bad)
	if c.SitesAbuseURL != "" {
		if u, err := url.Parse(c.SitesAbuseURL); err != nil || (u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "mailto") {
			bad("HARNESSLY_SITES_ABUSE_URL must be an http(s) or mailto: address")
		}
	}
	if (c.FleetSitesSecret == "") != (c.FleetSitesSpace == "") {
		bad("HARNESSLY_FLEET_SITES_SECRET and HARNESSLY_FLEET_SITES_SPACE must be set together")
	}
	if c.FleetSitesSecret != "" && len(c.FleetSitesSecret) < 32 {
		bad("HARNESSLY_FLEET_SITES_SECRET must be at least 32 characters")
	}
	if c.PreviewSlotDomain != "" {
		c.validatePreviewSlotDomain(bad)
	}
	if (c.SitesUpstreamURL == "") != (c.SitesUpstreamSecret == "") {
		bad("HARNESSLY_SITES_UPSTREAM_URL and HARNESSLY_SITES_UPSTREAM_SECRET must be set together")
	}
	if c.SitesUpstreamURL != "" {
		if u, err := url.Parse(c.SitesUpstreamURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			bad("HARNESSLY_SITES_UPSTREAM_URL must be an http(s) address")
		}
		if len(c.SitesUpstreamSecret) < 32 {
			bad("HARNESSLY_SITES_UPSTREAM_SECRET must be at least 32 characters")
		}
	}
	if c.SitesDomain == "" {
		return
	}
	if !domainName.MatchString(c.SitesDomain) {
		bad("HARNESSLY_SITES_DOMAIN must be a domain name like sites.example.com")
		return
	}
	hub := hostName(c.Host)
	switch {
	case hub == c.SitesDomain:
		bad("HARNESSLY_SITES_DOMAIN must differ from the hub's own host")
	case strings.HasSuffix(hub, "."+c.SitesDomain):
		bad("HARNESSLY_SITES_DOMAIN %s is a parent of the hub's own host %s: use a domain that is not above it", c.SitesDomain, hub)
	case c.RuntimeDomain != "" && (c.SitesDomain == c.RuntimeDomain || strings.HasSuffix(c.SitesDomain, "."+c.RuntimeDomain) || strings.HasSuffix(c.RuntimeDomain, "."+c.SitesDomain)):
		bad("HARNESSLY_SITES_DOMAIN %s and HUB_RUNTIME_DOMAIN %s must not contain one another", c.SitesDomain, c.RuntimeDomain)
	case sameSite(hub, c.SitesDomain):
		msg := fmt.Sprintf("HARNESSLY_SITES_DOMAIN %s and the hub's host %s are on one registrable domain, so they are one site: "+
			"a published page could set cookies for the whole domain and send the hub requests with a person's cookies. "+
			"Use a domain of its own for sites, or get it onto the public suffix list", c.SitesDomain, hub)
		if c.Edition == EditionCloud && !c.AllowSameSiteRuntime {
			bad("%s (HUB_ALLOW_SAME_SITE_RUNTIME=1 accepts it in the cloud edition)", msg)
		} else {
			c.Warnings = append(c.Warnings, msg)
		}
	}
}

var featureName = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)

// featureList reads `a,b,-c` into a→true, b→true, c→false.
func featureList(raw, env string, bad func(string, ...any)) map[string]bool {
	out := map[string]bool{}
	for _, f := range strings.Split(raw, ",") {
		f = strings.ToLower(strings.TrimSpace(f))
		if f == "" {
			continue
		}
		on := true
		if rest, ok := strings.CutPrefix(f, "-"); ok {
			f, on = rest, false
		}
		if !featureName.MatchString(f) {
			bad("%s: %q is not a feature name", env, f)
			continue
		}
		out[f] = on
	}
	return out
}

// AppToken is how the hub signs the platform's token for apps' backends (HUB_APP_TOKEN_*). KeyFile is the Ed25519 key
// (PKCS#8 PEM; made there when missing; every replica reads the same file); "" when HUB_APP_TOKEN=off. PreviousKeys are
// public keys (PKIX PEM) of earlier rotations, still published. Exchange is the hub's client at the organization's
// identity provider for token exchange (RFC 8693); its TokenURL is "" when there is none. ExchangeAudience is the aud
// of the platform token the provider is handed (the provider's issuer or the hub's client id there).
type AppToken struct {
	KeyFile          string
	PreviousKeys     []string
	Exchange         apptoken.ExchangeConfig
	ExchangeAudience string
	ExchangeScope    string
	// ExchangeAudiences are the provider audiences the hub exchanges for, each with the origin of the backend it may be
	// sent to (HUB_APP_TOKEN_EXCHANGE_AUDIENCES=aud=https://host,…): an app gets no exchange for anything else.
	ExchangeAudiences map[string]string
}

// On says whether the hub mints tokens.
func (a AppToken) On() bool { return a.KeyFile != "" }

func (c *Config) loadAppToken(get func(string) string, def func(string, string) string, bad func(string, ...any)) {
	switch strings.ToLower(def("HUB_APP_TOKEN", "on")) {
	case "on", "true", "1", "yes":
		c.AppToken.KeyFile = def("HUB_APP_TOKEN_KEY_FILE", filepath.Join(c.DataDir, "app-token.pem"))
	case "off", "false", "0", "no":
		return
	default:
		bad("HUB_APP_TOKEN must be on or off")
	}
	for _, f := range strings.Split(get("HUB_APP_TOKEN_PREVIOUS_KEYS"), ",") {
		if f = strings.TrimSpace(f); f != "" {
			c.AppToken.PreviousKeys = append(c.AppToken.PreviousKeys, f)
		}
	}
	x := apptoken.ExchangeConfig{TokenURL: get("HUB_APP_TOKEN_EXCHANGE_URL"), ClientID: get("HUB_APP_TOKEN_EXCHANGE_CLIENT_ID"),
		ClientSecret: get("HUB_APP_TOKEN_EXCHANGE_CLIENT_SECRET"), SubjectTokenType: get("HUB_APP_TOKEN_EXCHANGE_SUBJECT_TOKEN_TYPE")}
	if x.TokenURL == "" {
		return
	}
	if u, err := url.Parse(x.TokenURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		bad("HUB_APP_TOKEN_EXCHANGE_URL must be an http(s) URL")
	}
	if x.ClientID == "" {
		bad("HUB_APP_TOKEN_EXCHANGE_URL needs HUB_APP_TOKEN_EXCHANGE_CLIENT_ID")
	}
	c.AppToken.Exchange = x
	c.AppToken.ExchangeAudience = def("HUB_APP_TOKEN_EXCHANGE_AUDIENCE", x.ClientID)
	c.AppToken.ExchangeScope = get("HUB_APP_TOKEN_EXCHANGE_SCOPE")
	c.AppToken.ExchangeAudiences = map[string]string{}
	for _, pair := range strings.Split(get("HUB_APP_TOKEN_EXCHANGE_AUDIENCES"), ",") {
		if pair = strings.TrimSpace(pair); pair == "" {
			continue
		}
		aud, origin, ok := strings.Cut(pair, "=")
		u, err := url.Parse(origin)
		if !ok || aud == "" || err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.Path != "" {
			bad("HUB_APP_TOKEN_EXCHANGE_AUDIENCES: %q is not audience=https://host[:port]", pair)
			continue
		}
		c.AppToken.ExchangeAudiences[aud] = strings.ToLower(u.Scheme + "://" + u.Host)
	}
	if len(c.AppToken.ExchangeAudiences) == 0 {
		bad("HUB_APP_TOKEN_EXCHANGE_URL needs HUB_APP_TOKEN_EXCHANGE_AUDIENCES: the audiences apps may get, each with its backend")
	}
}

// Quotas are how much may be created: generous enough that people at work never meet them, low enough that a script
// with one account does not fill the database or the provider's bill.
type Quotas struct {
	// Spaces (HUB_MAX_SPACES_PER_PERSON) is how many spaces one person may own.
	Spaces int
	// Orgs (HUB_MAX_ORGS_PER_PERSON) is how many organizations one person may have created.
	Orgs int
	// Servers (HUB_MAX_SERVERS_PER_SPACE) is how many servers a space may have asked the provider for.
	Servers int
}

// The quotas of a hub that sets none.
const (
	DefaultMaxSpaces  = 20
	DefaultMaxOrgs    = 10
	DefaultMaxServers = 50
)

// MaxSpaces, MaxOrgs and MaxServers are the quotas in force; a hub built without a configuration has the defaults.
func (c *Config) MaxSpaces() int {
	if c == nil || c.Quotas.Spaces <= 0 {
		return DefaultMaxSpaces
	}
	return c.Quotas.Spaces
}

func (c *Config) MaxOrgs() int {
	if c == nil || c.Quotas.Orgs <= 0 {
		return DefaultMaxOrgs
	}
	return c.Quotas.Orgs
}

func (c *Config) MaxServers() int {
	if c == nil || c.Quotas.Servers <= 0 {
		return DefaultMaxServers
	}
	return c.Quotas.Servers
}

// validatePreviewSlotDomain: the slots' origins must be sites of their own. A page of a slot is a person's app, and on
// the hub's registrable domain it could set cookies for the hub or send it requests with a person's cookies.
func (c *Config) validatePreviewSlotDomain(bad func(format string, args ...any)) {
	d := c.PreviewSlotDomain
	if !domainName.MatchString(d) {
		bad("HUB_PREVIEW_SLOT_DOMAIN must be a domain name like slots.example.com")
		return
	}
	if c.PreviewSlotPrefix != "" && !previewSlotPrefix.MatchString(c.PreviewSlotPrefix) {
		bad("HUB_PREVIEW_SLOT_PREFIX must be 1-20 lower-case letters, digits and hyphens, starting with a letter (like ai-)")
		return
	}
	hub := hostName(c.Host)
	within := func(a, b string) bool { return a == b || strings.HasSuffix(a, "."+b) }
	switch {
	case hub == d:
		bad("HUB_PREVIEW_SLOT_DOMAIN must differ from the hub's own host")
	case strings.HasSuffix(hub, "."+d):
		bad("HUB_PREVIEW_SLOT_DOMAIN %s is a parent of the hub's own host %s: use a domain that is not above it", d, hub)
	case c.RuntimeDomain != "" && (within(d, c.RuntimeDomain) || within(c.RuntimeDomain, d)):
		bad("HUB_PREVIEW_SLOT_DOMAIN %s and HUB_RUNTIME_DOMAIN %s must not contain one another", d, c.RuntimeDomain)
	case c.SitesDomain != "" && (within(d, c.SitesDomain) || within(c.SitesDomain, d)):
		bad("HUB_PREVIEW_SLOT_DOMAIN %s and HARNESSLY_SITES_DOMAIN %s must not contain one another", d, c.SitesDomain)
	case sameSite(hub, d):
		msg := fmt.Sprintf("HUB_PREVIEW_SLOT_DOMAIN %s and the hub's host %s are on one registrable domain, so they are one site: "+
			"a person's app in a slot could set cookies for the whole domain and send the hub requests with a person's cookies. "+
			"Use a domain of its own for the slots, or get it onto the public suffix list", d, hub)
		if c.Edition == EditionCloud && !c.AllowSameSiteRuntime {
			bad("%s (HUB_ALLOW_SAME_SITE_RUNTIME=1 accepts it in the cloud edition)", msg)
		} else {
			c.Warnings = append(c.Warnings, msg)
		}
	}
}

// splitLower is a comma-separated list as lower-case words, without empty ones.
func splitLower(s string) []string {
	var out []string
	for _, w := range strings.Split(s, ",") {
		if w = strings.ToLower(strings.TrimSpace(w)); w != "" {
			out = append(out, w)
		}
	}
	return out
}

// APNsConfig is the key the hub signs requests to Apple's push service with; Key is the PEM of the .p8, empty when off.
type APNsConfig struct {
	Key    string
	KeyID  string
	TeamID string
	Topic  string
}

// TbotJoinConfig is where the hub creates the join tokens of the machines' Teleport identities: the namespace the
// Teleport operator watches, and the cluster's API with the hub's own service account (docs/hub/tbot-join.md).
type TbotJoinConfig struct {
	On        bool
	Namespace string
	KubeURL   string
	TokenFile string
	CAFile    string
}
