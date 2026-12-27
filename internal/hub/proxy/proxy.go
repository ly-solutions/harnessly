// Package proxy carries a person's browser to the runtime of a machine, through the machine's agent link
// (docs/hub/architecture.md, "Reaching a runtime through the hub").
//
// The page a person gets is the runtime's own. The hub checks who they are (the hub session in path mode, the machine
// origin's own cookie in subdomain mode) and that they belong to the machine's space, asks the agent for a runtime
// session for them, and forwards each request through a tunnel with the browser's cookies replaced by that session.
// The browser never holds a runtime token, and nothing of the hub's own session reaches the machine.
package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/config"
	"github.com/ly-solutions/harnessly/internal/hub/dbblobs"
	"github.com/ly-solutions/harnessly/internal/hub/events"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/link"
	"github.com/ly-solutions/harnessly/internal/hub/machaccess"
	"github.com/ly-solutions/harnessly/internal/hub/metrics"
	"github.com/ly-solutions/harnessly/internal/hub/ratelimit"
	"github.com/ly-solutions/harnessly/internal/hub/spaces"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hub/switches"
	"github.com/ly-solutions/harnessly/internal/hub/ticket"
	"github.com/ly-solutions/harnessly/internal/hub/vaultsvc"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/resetnews"
	"github.com/ly-solutions/harnessly/internal/sameorigin"
	"github.com/ly-solutions/harnessly/internal/viewonly"
	"github.com/ly-solutions/harnessly/internal/webstatic"
	"github.com/ly-solutions/harnessly/internal/wire"
)

const (
	grantTimeout = 15 * time.Second
	dialTimeout  = 10 * time.Second
	// grantMargin is how long before a runtime session ends the hub asks for a new one.
	grantMargin = 10 * time.Minute
	// authzTTL is how long "this person may open this machine" is believed, so that the dozens of requests of a page do
	// not each ask the database.
	authzTTL   = 5 * time.Second
	maxGrants  = 5000
	maxAuthz   = 10000
	idleTunnel = 30 * time.Second
)

var machineID = regexp.MustCompile(`^[a-z2-7]{20}$`)

// Deps are what the service is built from.
type Deps struct {
	Config  *config.Config
	DB      *store.DB
	Auth    *auth.Service
	Spaces  *spaces.Service
	Reg     *link.Registry
	Tickets *ticket.Store
	Log     *slog.Logger
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Design answers the design access API before a request would reach the machine; nil leaves it to the machine.
	Design Interceptor
	// Features says whether runtime.fleet is on for an organization (fleet.go); nil: off, the routes answer not found.
	Features FeatureGate
	// Workspace is the runtime's built page (web/dist): the hub serves it at /agents/ for the fleet (workspace.go). nil
	// leaves /agents/ to the hub's page.
	Workspace fs.FS
	// WebAssets serves hashed /agents/assets/* from shared storage (S3) when missing locally during rolling updates.
	WebAssets *webstatic.Fallback
	// History: the workspace's chat history is read from the hub's copy (internal/hub/history, history.go); false leaves
	// it to the home machine.
	History bool
	// VoiceTakes: the person's dictation recordings are kept here (voicetakes.go); false answers 404.
	VoiceTakes bool
	// Blobs has the audio of the recordings that is in the hub's bucket (internal/hub/dbblobs); nil: all of it is in
	// the database.
	Blobs *dbblobs.Blobs
	// Pictures gives a page of a chat its pictures back from there (history.Service.FillPictures); nil: they are inline.
	Pictures func(ctx context.Context, machine, conv string, entries []json.RawMessage) []json.RawMessage
	// Fleet is the bus of the workspace page's live channel (fleet.go, GET /api/v2/machines/events); nil: there is none.
	Fleet *events.FleetBus
	// Switches are the rollout switches (stale.go, the «fleet-stale» switch); nil: all off. The owner\'s rule of opening a machine
	// (machaccess.FeatureOwnWork) is one of them.
	Switches switches.Gate
	// SlotKey signs the preview slot hosts' handles and cookies (slothost.go); with Config.PreviewSlotDomain it turns the
	// slot hosts on, still subject to the «preview-slot-host» rollout switch. nil: there are none.
	SlotKey []byte
	// Rollout answers GET /api/v2/rollout: whether a rollout is under way (internal/hub/rollout); nil answers «no».
	Rollout http.HandlerFunc
	// CodexResets are the news of Codex resets, one answer for everybody (codex_resets.go); nil: the hub asks nobody.
	CodexResets *resetnews.Checker
}

// Interceptor answers some requests of a signed-in person to a machine itself; false lets them through to it.
type Interceptor interface {
	ServeMachine(w http.ResponseWriter, r *http.Request, u store.User, m store.Machine) bool
}

// Anchor names the machines that hold a hub route's project, newest first, so the route needs no ?machine=.
type Anchor interface {
	AnchorMachines(ctx context.Context, spaceIDs []string, rest string) []string
}

// HomeServer answers Sinopia's home itself, asking the machine through ask and its store at once.
type HomeServer interface {
	ServeHome(w http.ResponseWriter, r *http.Request, u store.User, m store.Machine, ask func(ctx context.Context, w http.ResponseWriter)) bool
}

// HubDesignOnly lets a signed-in person with no admitted machine view and comment on hub-stored Sinopia projects
// directly from the hub without ever forwarding to a machine.
type HubDesignOnly interface {
	HasHubDesignAccess(ctx context.Context, u store.User) bool
	ServeHubOnly(w http.ResponseWriter, r *http.Request, u store.User) bool
}

// serveHome gives Sinopia's home to the design service when it answers it; ask sends r to the machine.
func (s *Service) serveHome(w http.ResponseWriter, r *http.Request, u store.User, m store.Machine, ask func(ctx context.Context, w http.ResponseWriter)) bool {
	hs, ok := s.design.(HomeServer)
	return ok && hs.ServeHome(w, r, u, m, ask)
}

func (s *Service) hasHubDesignOnly(ctx context.Context, u store.User) bool {
	hd, ok := s.design.(HubDesignOnly)
	return ok && hd.HasHubDesignAccess(ctx, u)
}

// Service is the runtime proxy.
type Service struct {
	cfg *config.Config
	// looks keeps the pictures of the people's looks (personsettings.go lookBlobs).
	looks     wire.LookBlobs
	looksOnce sync.Once
	db        *store.DB
	auth      *auth.Service
	spaces    *spaces.Service
	reg       *link.Registry
	tickets   *ticket.Store
	log       *slog.Logger
	now       func() time.Time
	acc       *machaccess.Checker
	design    Interceptor
	gate      FeatureGate
	web       fs.FS
	// clientLim limits the calls of each personal token to the client API.
	clientLim *ratelimit.Limiter
	// static keeps the tags and gzipped copies of the workspace page's files.
	static    webstatic.Cache
	webAssets *webstatic.Fallback
	history   bool
	uploads   Uploads
	vault     *vaultsvc.Service
	// docs answers the workspace's documents under docsPrefix (UseDocs); nil: the machines answer.
	docs       http.Handler
	docsPrefix string
	// voiceTakes: HUB_VOICE_TAKES.
	voiceTakes bool
	blobs      *dbblobs.Blobs
	// fillPictures: Deps.Pictures.
	fillPictures func(ctx context.Context, machine, conv string, entries []json.RawMessage) []json.RawMessage
	fleetBus     *events.FleetBus
	// switches: the rollout switches; stale: the silent machines and the last lists (stale.go).
	switches switches.Gate
	stale    staleBook
	slotKey  []byte
	rollout  http.HandlerFunc
	// codexResets: the news of Codex resets (codex_resets.go).
	codexResets *resetnews.Checker
	// bell and notices: Inbox's urgent notices (inbox_notice.go).
	bell    Bell
	notices noticeBook
	// moves: the chat moves that run now, by person and operation (move.go).
	moves sync.Map

	mu         sync.Mutex
	transports map[string]*http.Transport
	grants     map[string]grantEntry
	calls      map[string]*grantCall
	authz      map[string]time.Time
	access     map[string]accessYes
	trust      map[string]time.Time
	pages      map[string]workspaceConfig
	asks       map[string]cardAsk
	tracked    map[string]map[uint64]context.CancelFunc
	// inflight counts the requests each person holds to each machine (deadline.go).
	inflight  map[string]int
	nextTrack uint64

	// bundleRefresh throttles background refreshes of machine_cards.settings_bundle.
	bundleRefresh map[string]time.Time

	// legacy: when the machines of a person without settings of their own were last asked for the old ones.
	legacy map[string]time.Time
}

type grantEntry struct {
	grant hubproto.SessionGrant
	until time.Time
}

type grantCall struct {
	done  chan struct{}
	grant hubproto.SessionGrant
	err   error
}

// New makes the proxy.
func New(d Deps) *Service {
	s := &Service{
		cfg: d.Config, db: d.DB, auth: d.Auth, spaces: d.Spaces, reg: d.Reg, tickets: d.Tickets, log: d.Log, now: d.Now, design: d.Design, gate: d.Features, web: d.Workspace, webAssets: d.WebAssets, history: d.History, voiceTakes: d.VoiceTakes, blobs: d.Blobs, fillPictures: d.Pictures, fleetBus: d.Fleet, switches: d.Switches, slotKey: d.SlotKey, rollout: d.Rollout, codexResets: d.CodexResets,
		clientLim: ratelimit.New(), transports: map[string]*http.Transport{}, grants: map[string]grantEntry{}, calls: map[string]*grantCall{},
		authz: map[string]time.Time{}, access: map[string]accessYes{}, trust: map[string]time.Time{}, pages: map[string]workspaceConfig{}, asks: map[string]cardAsk{}, bundleRefresh: map[string]time.Time{}, legacy: map[string]time.Time{}, tracked: map[string]map[uint64]context.CancelFunc{},
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	s.acc = &machaccess.Checker{Config: s.cfg, DB: s.db, Authz: s.spaces.Authz, IsAdmin: s.auth.IsInstanceAdmin, Log: s.log, Switches: d.Switches, Now: s.now}
	return s
}

// Mount registers the hub-origin side: /m/<id>/… (path mode runs it, subdomain mode sends people to the machine's own
// origin).
func (s *Service) Mount(mux *http.ServeMux) {
	mux.Handle("/m/", s)
	mux.HandleFunc("GET /design-invites/{token}", s.designInvite)
	s.mountFleet(mux)
	s.mountWorkspace(mux)
	s.mountLaunch(mux)
	s.mountClientAPI(mux)
	if s.slotKeyed() {
		mux.Handle("POST /api/preview/slot-open", s.auth.Require(s.slotOpen))
		mux.Handle("GET /api/admin/preview-slot-hosts", s.auth.Require(s.slotHosts))
	}
}

var (
	errOffline = errors.New("machine offline")
)

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if id := s.cfg.MachineIDFromHost(r.Host); id != "" {
		if previewPath(r.URL.Path, id) {
			s.servePreview(w, r, id)
			return
		}
		s.serveRuntimeHost(w, r, id)
		return
	}
	id, ok := pathMachine(r.URL.Path)
	if !ok {
		s.page(w, r, http.StatusNotFound, "Не найдено", "Такой машины нет.")
		return
	}
	if s.designElsewhere(w, r, id) {
		return
	}
	if r.Method == http.MethodGet && r.URL.Query().Get("runtime") != "1" {
		if token, found := strings.CutPrefix(r.URL.Path, "/m/"+id+"/designly/invite/"); found && store.ValidDesignInviteToken(token) {
			w.Header().Set("Referrer-Policy", "no-referrer")
			http.Redirect(w, r, "/design-invites/"+token, http.StatusFound)
			return
		}
	}
	if previewPath(r.URL.Path, id) && !s.cfg.SubdomainMode() {
		s.servePreview(w, r, id)
		return
	}
	if s.cfg.SubdomainMode() {
		// The machine's page must not run on the hub's origin: send the person to the machine's own.
		http.Redirect(w, r, "/api/machines/"+id+"/open?redirect=1&path="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
		return
	}
	s.servePath(w, r, id)
}

// pathMachine reads the machine id out of /m/<id> or /m/<id>/….
func pathMachine(path string) (string, bool) {
	rest, ok := strings.CutPrefix(path, "/m/")
	if !ok {
		return "", false
	}
	id, _, _ := strings.Cut(rest, "/")
	return id, machineID.MatchString(id)
}

// ---- who may come in ----

// admit finds the machine and checks the person may open it and give it tasks (machaccess.LevelTasks), and, in path
// mode, that the machine may run on the hub's origin at all. Whether a machine is one of those is told only to a person
// who belongs to its space.
func (s *Service) admit(ctx context.Context, userID, id string) (store.Machine, error) {
	m, _, err := s.admitAt(ctx, userID, id, machaccess.LevelTasks)
	return m, err
}

// admitView is admit for a person who may only watch: the level says what they got, at least machaccess.LevelView.
// What the runtime does with a request of theirs is then forward's question (viewonly.go).
func (s *Service) admitView(ctx context.Context, userID, id string) (store.Machine, machaccess.Level, error) {
	return s.admitAt(ctx, userID, id, machaccess.LevelView)
}

func (s *Service) admitAt(ctx context.Context, userID, id string, need machaccess.Level) (store.Machine, machaccess.Level, error) {
	m, err := s.db.S().MachineByID(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.Machine{}, machaccess.LevelNone, httpx.ErrNotFound
	}
	if err != nil {
		return store.Machine{}, machaccess.LevelNone, err
	}
	if m.RevokedAt != nil || m.SpaceID == "" {
		return store.Machine{}, machaccess.LevelNone, httpx.ErrNotFound
	}
	key := userID + "/" + m.SpaceID
	s.mu.Lock()
	until, ok := s.authz[key]
	s.mu.Unlock()
	if !ok || !s.now().Before(until) {
		if _, err := s.spaces.Access(ctx, userID, m.SpaceID); err != nil {
			return store.Machine{}, machaccess.LevelNone, err
		}
		s.mu.Lock()
		if len(s.authz) >= maxAuthz {
			s.authz = map[string]time.Time{}
		}
		s.authz[key] = s.now().Add(authzTTL)
		s.mu.Unlock()
	}
	lvl, err := s.allowed(ctx, userID, m)
	if err != nil {
		return store.Machine{}, machaccess.LevelNone, err
	}
	if lvl < need {
		return store.Machine{}, machaccess.LevelNone, machaccess.ErrViewOnly
	}
	if err := s.trusted(ctx, m); err != nil {
		return store.Machine{}, machaccess.LevelNone, err
	}
	return m, lvl, nil
}

// accessYes is a level the access list gave, believed until.
type accessYes struct {
	until time.Time
	level machaccess.Level
}

// allowed is the machine's access list (HUB_ACCESS_ENFORCE, internal/hub/machaccess): how far the machine opens to the
// person. Every way into a machine passes admit, so this is the one place the proxy asks; an answer is believed for
// authzTTL like the membership check. Requests already in flight and open sockets are not ended by a change of the
// list, so running chats go on.
func (s *Service) allowed(ctx context.Context, userID string, m store.Machine) (machaccess.Level, error) {
	if !s.acc.Enforcing() {
		return machaccess.LevelTasks, nil
	}
	key := userID + "/" + m.ID
	s.mu.Lock()
	yes, ok := s.access[key]
	s.mu.Unlock()
	if ok && s.now().Before(yes.until) {
		return yes.level, nil
	}
	lvl, err := s.acc.Level(ctx, userID, m)
	if err != nil {
		return machaccess.LevelNone, err
	}
	s.mu.Lock()
	if len(s.access) >= maxAuthz {
		s.access = map[string]accessYes{}
	}
	s.access[key] = accessYes{until: s.now().Add(authzTTL), level: lvl}
	s.mu.Unlock()
	return lvl, nil
}

// trusted is the rule of path mode (auth.Service.RequireTrustedMachine): only a machine an administrator connected runs on
// the hub's origin. What it found is believed for authzTTL, per machine and creator, like the access check.
func (s *Service) trusted(ctx context.Context, m store.Machine) error {
	if s.cfg.SubdomainMode() {
		return nil
	}
	return s.trustedOnHub(ctx, m)
}

// trustedOnHub is the rule of path mode in either mode: what the machine answers runs on the hub's origin (the
// workspace, workspace.go), so only a machine as trusted as the hub may answer.
func (s *Service) trustedOnHub(ctx context.Context, m store.Machine) error {
	key := m.ID + "/" + m.Connector()
	s.mu.Lock()
	until, ok := s.trust[key]
	s.mu.Unlock()
	if ok && s.now().Before(until) {
		return nil
	}
	if err := s.auth.RequireTrustedOnHub(ctx, m); err != nil {
		return err
	}
	s.mu.Lock()
	if len(s.trust) >= maxAuthz {
		s.trust = map[string]time.Time{}
	}
	s.trust[key] = s.now().Add(authzTTL)
	s.mu.Unlock()
	return nil
}

func isNavigation(r *http.Request) bool {
	return (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.Header.Get("Upgrade") == ""
}

// refuseCrossSite stops a request that a page of another origin made on a person's behalf. The browser attaches a
// person's cookie to a request of any page of the same site, and the machines' origins are siblings of each other (and
// of the hub, unless HUB_RUNTIME_DOMAIN is a domain of its own), so a page of one machine could otherwise write to
// another's, or open its sockets, as the person who has both open. Only a navigation of a whole page, a person
// following a link or the hub's own button, may come from elsewhere: that is not something a page can read or write
// through. A navigation of a frame (iframe, frame, embed, object) is the same mode but not the same thing: a page of
// another origin could show the machine under its own buttons and have the person click through (clickjacking), so
// only Sec-Fetch-Dest: document passes. Without Fetch Metadata the Origin header says the same for the requests that
// carry one, and frameHeaders closes the rest.
//
// The app's service worker (web/public/sw.js) answers the app's pages and fetches them itself; that fetch keeps the
// navigation's mode and has no destination (Sec-Fetch-Dest: empty). No page can make such a request: a navigate mode is
// the browser's own, and only the worker of the hub's origin sees the navigations to the hub. So a navigation with no
// destination is a whole page opened through the hub's worker — a link to a chat from another site — and
// passes as a document does; a frame is still closed by frameHeaders.
func pageDest(dest string) bool { return dest == "document" || dest == "empty" }

func refuseCrossSite(w http.ResponseWriter, r *http.Request) bool {
	if !sameorigin.CrossSite(r) {
		return false
	}
	if isNavigation(r) && r.Header.Get("Sec-Fetch-Mode") == "navigate" && pageDest(r.Header.Get("Sec-Fetch-Dest")) {
		return false
	}
	httpx.WriteError(w, r, httpx.ErrCrossSite)
	return true
}

// servePath is path mode: the hub session decides.
func (s *Service) servePath(w http.ResponseWriter, r *http.Request, id string) {
	if refuseCrossSite(w, r) {
		return
	}
	p, err := s.auth.Authenticate(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if p == nil {
		if isNavigation(r) {
			http.Redirect(w, r, "/signin?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
			return
		}
		httpx.WriteError(w, r, httpx.ErrUnauthenticated)
		return
	}
	m, lvl, err := s.admitView(r.Context(), p.User.ID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/m/"+id+"/api/auth/logout" {
		s.logout(w, r, "")
		return
	}
	if me, settings := machineMePath(r.URL.Path, id); me {
		s.serveMe(w, r, p.User, settings)
		return
	}
	if s.serveMachineHub(w, r, p, id) {
		return
	}
	if lvl < machaccess.LevelTasks {
		if s.serveViewer(w, r, p.User, m) {
			return
		}
		r = r.WithContext(viewonly.With(r.Context()))
	}
	if s.serveHome(w, r, p.User, m, func(ctx context.Context, w http.ResponseWriter) { s.forward(w, r.Clone(ctx), p.User, m) }) {
		return
	}
	if s.design != nil && s.design.ServeMachine(w, r, p.User, m) {
		return
	}
	s.forward(w, r, p.User, m)
}

// serveRuntimeHost is subdomain mode: the machine's own origin, the only thing that runs there.
func (s *Service) serveRuntimeHost(w http.ResponseWriter, r *http.Request, id string) {
	if r.URL.Path == "/" {
		http.Redirect(w, r, "/m/"+id+"/", http.StatusFound)
		return
	}
	if pid, ok := pathMachine(r.URL.Path); !ok || pid != id {
		s.page(w, r, http.StatusNotFound, "Не найдено", "Здесь открывается только машина "+id+".")
		return
	}
	if refuseCrossSite(w, r) {
		return
	}
	ctx := r.Context()
	var p *auth.Principal
	if c, err := r.Cookie(s.auth.RunCookieName()); err == nil {
		var err error
		if p, err = s.auth.RunSession(ctx, c.Value); err != nil {
			s.fail(w, r, err)
			return
		}
		if p != nil && p.Session.MachineID != id {
			p = nil
		}
	}
	if p == nil {
		if tk := r.URL.Query().Get("hl_ticket"); tk != "" && isNavigation(r) {
			s.redeem(w, r, id, tk)
			return
		}
		if isNavigation(r) {
			http.Redirect(w, r, s.cfg.PublicURL+"/api/machines/"+id+"/open?redirect=1&path="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
			return
		}
		httpx.WriteError(w, r, httpx.ErrUnauthenticated)
		return
	}
	m, lvl, err := s.admitView(ctx, p.User.ID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/m/"+id+"/api/auth/logout" {
		s.logout(w, r, p.Session.TokenHash)
		return
	}
	if me, settings := machineMePath(r.URL.Path, id); me {
		s.serveMe(w, r, p.User, settings)
		return
	}
	if s.serveMachineHub(w, r, p, id) {
		return
	}
	if lvl < machaccess.LevelTasks {
		if s.serveViewer(w, r, p.User, m) {
			return
		}
		r = r.WithContext(viewonly.With(r.Context()))
	}
	if s.serveHome(w, r, p.User, m, func(ctx context.Context, w http.ResponseWriter) { s.forward(w, r.Clone(ctx), p.User, m) }) {
		return
	}
	if s.design != nil && s.design.ServeMachine(w, r, p.User, m) {
		return
	}
	s.forward(w, r, p.User, m)
}

// redeem trades a ticket for the machine origin's cookie and sends the person on to the same address without it.
func (s *Service) redeem(w http.ResponseWriter, r *http.Request, id, tk string) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	userID, ok := s.tickets.Redeem(tk, id)
	if ok {
		if _, _, err := s.admitView(r.Context(), userID, id); err != nil {
			ok = false
		}
	}
	if !ok {
		// A ticket is single use: a reload of the ticket URL, or an old one, goes round again for a new one.
		http.Redirect(w, r, s.cfg.PublicURL+"/api/machines/"+id+"/open?redirect=1&path="+url.QueryEscape(stripTicket(r.URL)), http.StatusFound)
		return
	}
	token, expires, err := s.auth.CreateRunSession(r.Context(), userID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// Strict keeps the machine's session off requests that other sites start (a link on a page elsewhere, a form, an
	// image) and, with the __Host- prefix on https, a sibling machine's script cannot plant a cookie for this host. It
	// does not keep a sibling machine's own requests away: machines under one registrable domain are the same site, so
	// that separation is the job of refuseCrossSite (Fetch Metadata and Origin) and of HUB_RUNTIME_DOMAIN being a
	// domain of its own.
	http.SetCookie(w, &http.Cookie{
		Name: s.auth.RunCookieName(), Value: token, Path: "/", HttpOnly: true, Secure: s.cfg.Secure,
		SameSite: http.SameSiteStrictMode, Expires: expires, MaxAge: int(auth.RunSessionTTL.Seconds()),
	})
	s.landing(w, stripTicket(r.URL))
}

// landing sends the browser on to target with a page that refreshes into it, not with a redirect. The ticket arrived on a
// navigation that began on another origin (the hub's page), and a browser holds that origin against every request of
// the redirect chain that follows, so a Strict cookie would not go with a 302 to the clean address, and the machine
// would send the person round for another ticket for good. The refresh is a navigation of the machine's own page: its
// request is same-site, and the cookie goes with it.
func (s *Service) landing(w http.ResponseWriter, target string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	t := html.EscapeString(target)
	fmt.Fprintf(w, landingTemplate, t, t)
}

const landingTemplate = `<!doctype html>
<html lang="ru"><head><meta charset="utf-8"><meta name="referrer" content="no-referrer"><meta http-equiv="refresh" content="0;url=%s">
<title>harnessly</title></head>
<body><a href="%s">Продолжить</a></body></html>
`

func stripTicket(u *url.URL) string {
	c := *u
	q := c.Query()
	q.Del("hl_ticket")
	c.RawQuery = q.Encode()
	return c.RequestURI()
}

// logout: the runtime page's own «Выйти» is the hub's, so it ends nothing on the machine. In subdomain mode it ends the
// machine origin's session too.
func (s *Service) logout(w http.ResponseWriter, r *http.Request, runToken string) {
	if sameorigin.CrossSite(r) {
		httpx.WriteError(w, r, httpx.ErrCrossSite)
		return
	}
	if runToken != "" {
		if err := s.db.S().DeleteSession(r.Context(), runToken); err != nil {
			httpx.WriteError(w, r, err)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: s.auth.RunCookieName(), Value: "", Path: "/", HttpOnly: true, Secure: s.cfg.Secure, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	}
	w.WriteHeader(http.StatusNoContent)
}

// fail answers an error the way the caller can read it: a page for a person navigating, JSON for a script.
func (s *Service) fail(w http.ResponseWriter, r *http.Request, err error) {
	var he *httpx.Error
	if !errors.As(err, &he) {
		slog.Error("proxy request failed", "path", httpx.SafePath(r.URL.Path), "error", err)
		he = httpx.ErrInternal
	}
	if isNavigation(r) && strings.Contains(r.Header.Get("Accept"), "text/html") {
		title, text := "Нет доступа", "У вас нет доступа к этой машине. Попросите владельца пространства добавить вас."
		if he.Code == httpx.ErrMachineUntrusted.Code {
			title, text = "Эту машину здесь не открыть", he.Message
		} else if he.Status == http.StatusNotFound {
			title, text = "Не найдено", "Такой машины нет или её отключили."
		} else if he.Status >= 500 {
			title, text = "Что-то пошло не так", "Попробуйте ещё раз через минуту."
		}
		s.page(w, r, he.Status, title, text)
		return
	}
	httpx.WriteError(w, r, he)
}

// ---- forwarding ----

// grant is the runtime session for a person on a machine: the cookie the runtime takes for a signed-in page. It is
// cached per person and machine, and asked for again shortly before it ends.
func (s *Service) grant(ctx context.Context, u store.User, m store.Machine) (hubproto.SessionGrant, error) {
	return s.grantFor(ctx, u, m, false)
}

func (s *Service) grantFor(ctx context.Context, u store.User, m store.Machine, verifiedOwner bool) (hubproto.SessionGrant, error) {
	// A watcher's session is another one: it says so to the runtime.
	watching := viewonly.Watching(ctx)
	key := u.ID + "/" + m.ID
	if watching {
		verifiedOwner = false
		key = "view/" + key
	}
	if verifiedOwner {
		key = "verified-owner:" + u.Email + "/" + key
	}
	s.mu.Lock()
	if g, ok := s.grants[key]; ok && s.now().Before(g.until) {
		s.mu.Unlock()
		return g.grant, nil
	}
	if c, ok := s.calls[key]; ok {
		s.mu.Unlock()
		select {
		case <-c.done:
			return c.grant, c.err
		case <-ctx.Done():
			return hubproto.SessionGrant{}, ctx.Err()
		}
	}
	c := &grantCall{done: make(chan struct{})}
	s.calls[key] = c
	s.mu.Unlock()

	// Asked for on the hub's behalf, not the first caller's: if that caller leaves, the others still need the answer.
	gctx, cancel := context.WithTimeout(context.Background(), grantTimeout)
	defer cancel()
	var g hubproto.SessionGrant
	params := map[string]any{"subject": u.Email, "name": u.Name, "verifiedOwner": verifiedOwner}
	if watching {
		params["view"] = true
	}
	err := s.reg.DoInto(gctx, m.ID, hubproto.OpRuntimeSess, params, &g, grantTimeout)
	if err == nil && (g.Token == "" || g.CookieName == "" || strings.ContainsAny(g.Token+g.CookieName, "; \r\n,")) {
		err = httpx.New(http.StatusBadGateway, "machine_error", "Машина выдала непонятный сеанс")
	}
	s.mu.Lock()
	delete(s.calls, key)
	if err == nil {
		until := s.now().Add(time.Hour)
		if g.ExpiresAt > 0 {
			until = time.UnixMilli(g.ExpiresAt).Add(-grantMargin)
		}
		if len(s.grants) >= maxGrants {
			s.grants = map[string]grantEntry{}
		}
		s.grants[key] = grantEntry{grant: g, until: until}
	}
	s.mu.Unlock()
	c.grant, c.err = g, err
	close(c.done)
	return g, err
}

func (s *Service) dropGrant(userID, machineID string) {
	s.mu.Lock()
	key := userID + "/" + machineID
	delete(s.grants, key)
	for k := range s.grants {
		if strings.HasSuffix(k, "/"+key) {
			delete(s.grants, k)
		}
	}
	s.mu.Unlock()
}

// Transport is the machine's HTTP client over its tunnels, for the hub's own requests to it.
func (s *Service) Transport(id string) http.RoundTripper { return s.transport(id) }

// transport is the machine's HTTP client over tunnels. Connections are shared between the people opening the machine:
// a request carries its own credentials, and nothing is kept on the connection between requests.
func (s *Service) transport(id string) *http.Transport {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := s.transports[id]; t != nil {
		return t
	}
	t := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			l := s.reg.Await(ctx, id)
			if l == nil {
				return nil, errOffline
			}
			dctx, cancel := context.WithTimeout(ctx, dialTimeout)
			defer cancel()
			c, err := l.OpenConn(dctx)
			if errors.Is(err, link.ErrClosed) {
				// The link ended under the dial (its replica stops and sent the machine to another one): once more
				// over the machine's next link, if it comes within the handover wait.
				if next := s.reg.Await(dctx, id); next != nil && next != l {
					c, err = next.OpenConn(dctx)
				}
			}
			if err != nil {
				return nil, err
			}
			return c, nil
		},
		DisableCompression:  true,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     idleTunnel,
	}
	s.transports[id] = t
	return t
}

// Forget drops what the proxy holds for a machine: its idle tunnels and the sessions it asked for.
func (s *Service) Forget(id string) {
	s.mu.Lock()
	t := s.transports[id]
	delete(s.transports, id)
	for k := range s.grants {
		if strings.HasSuffix(k, "/"+id) {
			delete(s.grants, k)
		}
	}
	s.mu.Unlock()
	if t != nil {
		t.CloseIdleConnections()
	}
}

// track makes a request cancellable by Kick.
func (s *Service) track(key string, cancel context.CancelFunc) (untrack func()) {
	s.mu.Lock()
	s.nextTrack++
	n := s.nextTrack
	if s.tracked[key] == nil {
		s.tracked[key] = map[uint64]context.CancelFunc{}
	}
	s.tracked[key][n] = cancel
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		delete(s.tracked[key], n)
		if len(s.tracked[key]) == 0 {
			delete(s.tracked, key)
		}
		s.mu.Unlock()
	}
}

// Kick ends what a person has open on the machines of a space (they were removed, or lost the right): requests in
// flight, sockets and terminals included, and the belief that they may come in.
func (s *Service) Kick(spaceID, userID string) {
	key := userID + "/" + spaceID
	s.mu.Lock()
	cancels := s.tracked[key]
	delete(s.tracked, key)
	delete(s.authz, key)
	s.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// dropAssertion takes the gateway's sign-in assertion (config.ProxyJWT) off a request that goes on to a machine: it
// signs its bearer in to the hub, so it ends here, like the cookie.
func (s *Service) dropAssertion(h http.Header) {
	if s.cfg.ProxyJWT.On() {
		h.Del(s.cfg.ProxyJWT.Header)
	}
}

// runtimeCookie is the cookie header the runtime takes for a signed-in person.
func runtimeCookie(g hubproto.SessionGrant) string { return g.CookieName + "=" + g.Token }

func (s *Service) forward(w http.ResponseWriter, r *http.Request, u store.User, m store.Machine) {
	// Older runtimes can still have this WebSocket route. Refuse it before contacting the machine.
	runtimePath := strings.TrimPrefix(r.URL.Path, "/m/"+m.ID)
	if strings.TrimPrefix(runtimePath, workspaceBase) == "/api/agent-browser/desktop" {
		http.Error(w, "The desktop browser tunnel has been removed", http.StatusGone)
		return
	}
	raw := w
	staleKey, staleOn := staleList(r, u.ID, m.ID)
	staleOn = staleOn && s.staleOn(r.Context(), u, m)
	if staleOn && (s.reg.Get(m.ID) == nil || s.stale.isDown(m.ID, s.now())) && s.serveStale(w, staleKey) {
		return
	}
	if s.reg.Await(r.Context(), m.ID) == nil {
		// The machine's own settings are read from the hub's copy while it is away.
		if !s.serveSettingsCopy(w, r, m.ID) {
			s.offline(w, r)
		}
		return
	}
	leave, ok := s.enter(u.ID, m.ID)
	if !ok {
		s.upstreamFailed(w, r, errCrowded)
		return
	}
	defer leave()
	if machineSettingsDoc(r, m.ID) {
		tee := &usageTee{ResponseWriter: w}
		defer s.keepMachineSettings(r.Context(), m.ID, r, tee)
		w = tee
	}
	if staleOn {
		tee := &staleTee{ResponseWriter: w}
		defer s.keepList(m.ID, staleKey, tee)
		w = tee
	}
	person := s.personHeader(r, u, m.ID)
	// Check every app tool request before reusing the privileged grant. A generic
	// page session (including one for the same email) carries no owner assertion.
	var verifiedOwner bool
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/apps/tool") && u.ID != "" && u.ID == m.CreatedBy && u.DisabledAt == nil {
		owner, err := s.db.S().UserIDByVerifiedEmail(r.Context(), u.Email)
		verifiedOwner = err == nil && owner == u.ID
	}
	g, err := s.grantFor(r.Context(), u, m, verifiedOwner)
	if err != nil {
		s.upstreamFailed(w, r, err)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer s.track(u.ID+"/"+m.SpaceID, cancel)()
	if _, kept := s.stale.get(staleKey, s.now()); staleOn && kept {
		// A list that has a copy waits less for a silent machine: the copy answers instead.
		ctx = context.WithValue(ctx, staleWaitKey{}, staleListWait)
	}

	secure := s.cfg.Secure
	clientIP := s.auth.ClientIP(r)
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host = "http", "runtime"
			pr.Out.Host = pr.In.Host
			// A ticket is the hub's business and ends here.
			if q := pr.Out.URL.Query(); q.Has("hl_ticket") {
				q.Del("hl_ticket")
				pr.Out.URL.RawQuery = q.Encode()
			}
			h := pr.Out.Header
			h.Del("Authorization")
			h.Del("Proxy-Authorization")
			s.dropAssertion(h)
			h.Set("Cookie", runtimeCookie(g))
			// The person's settings a runtime works by are the hub's word, never the browser's.
			h.Del(wire.PersonHeader)
			if person != "" {
				h.Set(wire.PersonHeader, person)
			}
			h.Set("X-Forwarded-Host", pr.In.Host)
			h.Set("X-Forwarded-Proto", map[bool]string{true: "https", false: "http"}[secure])
			h.Set("X-Forwarded-For", clientIP)
		},
		Transport:     headerDeadline{s.transport(m.ID)},
		FlushInterval: -1,
		ModifyResponse: func(res *http.Response) error {
			// The runtime's cookies are the hub's business: none of them reaches the browser. In path mode a cookie from
			// here would be the hub's origin's, and a machine could plant a session of its choosing.
			res.Header.Del("Set-Cookie")
			frameHeaders(res.Header)
			if res.StatusCode == http.StatusUnauthorized {
				s.dropGrant(u.ID, m.ID)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil {
				return // the person went away, or was shown out
			}
			if staleOn && !crowded(err) {
				s.stale.markDown(m.ID, s.now())
				if s.serveStale(raw, staleKey) {
					return
				}
			}
			s.upstreamFailed(w, r, err)
		},
	}
	rp.ServeHTTP(w, r.WithContext(ctx))
	s.noteSettingsMutation(r, u, m)
}

// frameHeaders keeps a machine's pages out of frames of other origins, whatever the machine says: a page of another
// site cannot show the person's machine under its own buttons. The runtime's own frames (a preview of the person's app
// inside the page) are the same origin and stay. The CSP is added next to the machine's own; the older header is set
// only when the machine did not (a stricter DENY of its own stays).
func frameHeaders(h http.Header) {
	h.Add("Content-Security-Policy", "frame-ancestors 'self'")
	if h.Get("X-Frame-Options") == "" {
		h.Set("X-Frame-Options", "SAMEORIGIN")
	}
}

// ---- pages ----

func (s *Service) upstreamFailed(w http.ResponseWriter, r *http.Request, err error) {
	var he *httpx.Error
	var ae *hubproto.Error
	switch {
	case errors.Is(err, errOffline), errors.Is(err, link.ErrClosed), errors.As(err, &he) && he.Code == "machine_offline":
		s.offline(w, r)
	case errors.As(err, &he) && he.Code == "machine_policy", errors.As(err, &ae) && ae.Code == hubproto.CodePolicyDenied:
		s.reply(w, r, http.StatusForbidden, "machine_policy", "Запрещено настройками машины",
			"Владелец машины выключил открытие этой машины из harnessly в её настройках (policy.toml).")
	case crowded(err):
		// 503 with Retry-After: the page shows the text and asks again later instead of at once.
		w.Header().Set("Retry-After", "5")
		s.reply(w, r, http.StatusServiceUnavailable, "machine_busy", "Машина перегружена",
			"К машине открыто слишком много запросов сразу. Закройте лишние вкладки или подождите немного.")
	case errors.Is(err, errHeaderWait):
		s.log.Info("machine did not start answering in time", "path", httpx.SafePath(r.URL.Path))
		s.reply(w, r, http.StatusGatewayTimeout, "machine_timeout", "Машина не ответила вовремя", "Попробуйте ещё раз через минуту.")
	default:
		s.log.Info("machine did not take the request", "path", httpx.SafePath(r.URL.Path), "error", err)
		s.reply(w, r, http.StatusBadGateway, "machine_error", "Машина не отвечает", "Попробуйте ещё раз через минуту.")
	}
}

func (s *Service) offline(w http.ResponseWriter, r *http.Request) {
	s.reply(w, r, http.StatusBadGateway, "machine_offline", "Машина не на связи",
		"Агент на машине сейчас не подключён к harnessly. Проверьте, что машина включена, и обновите страницу.")
}

// reply is a page for a browser that navigates, JSON for everything else.
func (s *Service) reply(w http.ResponseWriter, r *http.Request, status int, code, title, text string) {
	if isNavigation(r) && strings.Contains(r.Header.Get("Accept"), "text/html") {
		metrics.CountErrorCode(code) // WriteError counts the other answers
		s.page(w, r, status, title, text)
		return
	}
	httpx.WriteError(w, r, httpx.New(status, code, title))
}

func (s *Service) page(w http.ResponseWriter, r *http.Request, status int, title, text string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	fmt.Fprintf(w, pageTemplate, html.EscapeString(title), html.EscapeString(title), html.EscapeString(text), html.EscapeString(s.cfg.PublicURL+"/"))
}

const pageTemplate = `<!doctype html>
<html lang="ru"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>%s</title>
<style>
body{margin:0;min-height:100vh;display:grid;place-items:center;background:#f6f5f2;color:#1c1b19;font:16px/1.5 system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:30rem;padding:2rem 1.5rem}
h1{font-size:1.5rem;margin:0 0 .75rem}p{margin:0 0 1.5rem;color:#55524c}
a{color:#1c1b19;font-weight:600}
@media (prefers-color-scheme:dark){body{background:#161614;color:#ecebe6}p{color:#a8a59d}a{color:#ecebe6}}
</style></head>
<body><main><h1>%s</h1><p>%s</p><a href="%s">Вернуться в harnessly</a></main></body></html>
`

// ForwardAs sends a request the hub made itself to the machine as the person u, the way their own would go (HRN-1799:
// a comment to the agent kept while the machine was off). path is the runtime's, without /m/<id>.
func (s *Service) ForwardAs(w http.ResponseWriter, r *http.Request, u store.User, m store.Machine) {
	s.forward(w, r, u, m)
}
