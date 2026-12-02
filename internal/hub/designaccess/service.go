// Package designaccess is the hub's side of who may see and change a machine's designs (Sinopia): the access records
// of each project, the page's access API (<platform api>/design/access/*), the snapshot the runtime enforces, and the
// guest links (/s/<token>) served on a host of their own.
package designaccess

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/ly-solutions/harnessly/internal/searchindex"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/link"
	"github.com/ly-solutions/harnessly/internal/hub/resaccess"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/safego"
)

const (
	maxBody         = 64 << 10
	pushDebounce    = 300 * time.Millisecond
	pushTimeout     = 15 * time.Second
	sweepEvery      = time.Minute
	refreshEvery    = 5 * time.Minute
	eventsPerDay    = 200
	defaultPlatform = "/api/platform"
)

// Deps are what the service needs from the hub.
type Deps struct {
	DB  *store.DB
	Reg *link.Registry
	Log *slog.Logger
	Now func() time.Time
	// HubURL is the hub's public address: the invite links point there.
	HubURL string
	// ShareURL is the origin of the guest links; "" leaves them off. It must not be the hub's origin: a guest page of a
	// project would run next to the hub's session.
	ShareURL     string
	StaticGuests bool
	// ShareAliases are other origins that used to carry the guest links: a request there is sent on to ShareURL.
	ShareAliases []string
	// PlatformAPI is the runtime's platform prefix when a machine's page never said its own.
	PlatformAPI string
	// Transport reaches a machine's runtime through its tunnel.
	Transport func(id string) http.RoundTripper
	// LinkKey is the hub's own secret: the guest links' addresses are kept sealed with a key derived from it, so they
	// can be copied again. Empty keeps no addresses.
	LinkKey []byte
	// Notice mails a person about access to a project (a request, a decision); nil sends nothing.
	Notice Notice
	// Bell puts the same news into the bell of the person's hub notices; nil, or a person without the switch
	// hub-notices, leaves the mail alone.
	Bell Bell
	// Shared: the hub's store keeps every space's design library, so a project is the space's, not one
	// machine's: its access rows are found under whichever machine of the space recorded it first, and a change of
	// them reaches the snapshot of every machine of the space.
	Shared bool
	// Kits answers the access dialog of a UI kit, /access/kit/<id>; nil leaves kits unshared.
	Kits *resaccess.Service
	// View reads a project from the hub's store for a guest link (internal/hub/designview); nil asks the
	// machine as before.
	View Viewer
	// TeamLevel is the team level a project gets when the hub records it (made on a machine, claimed, registered):
	// none, view, comment or edit. "" is edit, as before (HUB_DESIGN_DEFAULT_TEAM_LEVEL, GitHub #83).
	TeamLevel string
	// ClosedUnrecorded: a project the hub has no row for gives nobody a role, its files reach no other machine, and the
	// runtimes are told so; false keeps it open to everyone who may open the machine (HUB_DESIGN_UNRECORDED=closed).
	ClosedUnrecorded bool
	// Opens says whether a person may read what a machine holds (machaccess.Checker.Opens). A project's team level
	// counts only for the people who may open the machine its rows are under: a private machine's projects are open to
	// their owner, members and granted teams, never to the space by default. nil opens every machine.
	Opens func(ctx context.Context, userID string, m store.Machine) bool
	// HomeOn says whether Sinopia's home in one answer (GET <platform>/design/home) is on for a person on a
	// machine: the rollout switch hub-design-home. Off, the hub answers 404 and the page asks part by part, as before;
	// on, the request goes on to the machine. nil is off.
	HomeOn func(ctx context.Context, email, machineID string) bool
	// TrustedProxies are the peers whose X-Forwarded-For names the guest (HUB_TRUSTED_PROXIES).
	TrustedProxies []netip.Prefix
	// DesignPolicy is the installation's rule for design projects of an organization that names none (HRN-1775,
	// store.DesignPolicyDefault); empty is the hub's old way: every project in the hub, copies automatic.
	DesignPolicy store.DesignPolicy
	// Who identifies the signed-in hub user on a guest link request, when present, so an invited project member
	// opening a view-only share link keeps their project comment rights.
	Who func(r *http.Request) (store.User, bool)
}

type Service struct {
	// accessChanged hears every change of a space's roles (OnAccessChanged); nil hears nothing.
	accessChanged func(spaceID string)
	db            *store.DB
	reg           *link.Registry
	log           *slog.Logger
	now           func() time.Time
	hubURL        string
	shareURL      string
	shareHost     string
	staticGuests  bool
	aliasHosts    map[string]bool
	platformAPI   string
	transport     func(id string) http.RoundTripper
	seal          *sealer
	files         *fileKeyer // the keys of the store's board addresses (filekey.go)
	notice        Notice
	bell          Bell
	shared        bool
	revs          grantedRevs
	// spaces wakes the library's long polls held on a space when its roles change (SpaceChanged), on any replica.
	spaces        spaceNudges
	opens         func(ctx context.Context, userID string, m store.Machine) bool
	homeOn        func(ctx context.Context, email, machineID string) bool
	search        searchindex.Index
	searchOn      func(ctx context.Context, email, machineID string) bool
	appKinds      AppKinder
	appsCatalogOn func(ctx context.Context, email, machineID string) bool
	view          Viewer
	render        RenderQueue  // the hub's render worker's queue (thumbs.go, HRN-1798); nil without a worker
	renderChecks  renderChecks // when each board's picture was last looked at for the queue
	folders       Folders
	// records reads the apps' verdict a machine that is off left in a project's record (verdict.go).
	records RecordReader
	// forward sends a request to a machine as a person, the proxy's way (UseForward); the queue of comments to the
	// agent hands them on by it.
	forward func(w http.ResponseWriter, r *http.Request, u store.User, m store.Machine)
	agentQ  agentQueueState
	// sites deploys a project published with the machine off (publish.go).
	sites  SitePublisher
	sheets *sheetCache // the store's stylesheets with their fonts inside, by revision (sheetcache.go)
	// cover is the count of the recorded projects the store has (coverage.go).
	cover     coverage
	warm      warmState
	sigMu     sync.Mutex
	bus       Signaler // where the changes of access are said (UseBus, HRN-1796); nil without the hub's bus
	kits      *resaccess.Service
	teamLevel string
	closed    bool
	// policyDefault is Deps.DesignPolicy; purger removes the files of a project put back on its machine (placement.go).
	policyDefault store.DesignPolicy
	purger        Purger

	mu       sync.Mutex
	serving  map[string]bool   // machines whose agent serves design-access
	prefixes map[string]string // a machine's platform prefix, as its page uses it
	timers   map[string]*time.Timer
	lastAt   time.Time
	events   map[string]*dayCount
	tokens   map[string]cachedToken
	budget   *budget
	trusted  []netip.Prefix
	who      func(r *http.Request) (store.User, bool)
}

type dayCount struct {
	day string
	n   int
}

func New(d Deps) *Service {
	s := &Service{
		db: d.DB, reg: d.Reg, log: d.Log, now: d.Now, hubURL: strings.TrimRight(d.HubURL, "/"), platformAPI: d.PlatformAPI,
		staticGuests: d.StaticGuests && d.ShareURL == "", transport: d.Transport, seal: newSealer(d.LinkKey), files: newFileKeyer(d.LinkKey), notice: d.Notice, bell: d.Bell, shared: d.Shared, opens: d.Opens, homeOn: d.HomeOn, view: d.View, kits: d.Kits,
		serving: map[string]bool{}, prefixes: map[string]string{}, timers: map[string]*time.Timer{},
		events: map[string]*dayCount{}, tokens: map[string]cachedToken{}, budget: newBudget(), trusted: d.TrustedProxies,
		teamLevel: roleEdit, closed: d.ClosedUnrecorded, policyDefault: d.DesignPolicy, sheets: newSheetCache(sheetCacheMax),
		who: d.Who,
	}
	if l := strings.ToLower(strings.TrimSpace(d.TeamLevel)); teamLevelOK(l) {
		s.teamLevel = l
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.platformAPI == "" {
		s.platformAPI = defaultPlatform
	}
	if u, err := url.Parse(strings.TrimRight(d.ShareURL, "/")); err == nil && u.Host != "" && (u.Scheme == "https" || u.Scheme == "http") {
		s.shareURL = u.Scheme + "://" + u.Host
		s.shareHost = strings.ToLower(u.Host)
		for _, a := range d.ShareAliases {
			if au, err := url.Parse(strings.TrimRight(a, "/")); err == nil && au.Host != "" && !strings.EqualFold(au.Host, u.Host) {
				if s.aliasHosts == nil {
					s.aliasHosts = map[string]bool{}
				}
				s.aliasHosts[strings.ToLower(au.Host)] = true
			}
		}
	}
	return s
}

// ClosedUnrecorded: a project the hub has no row for is closed to everyone (HUB_DESIGN_UNRECORDED=closed).
func (s *Service) ClosedUnrecorded() bool { return s.closed }

func teamLevelOK(l string) bool {
	switch l {
	case levelNone, roleView, roleComment, roleEdit:
		return true
	}
	return false
}

// IsShareHost: the request is for the guest links' host.
func (s *Service) IsShareHost(host string) bool {
	return s.shareHost != "" && strings.EqualFold(host, s.shareHost)
}

// IsShareAlias: the request is for a former address of the guest links (not the share host itself).
func (s *Service) IsShareAlias(host string) bool {
	return s.aliasHosts[strings.ToLower(host)]
}

// ShareRedirect sends a request for a guest link made at a former address to the share host, with the same path and
// query. Only /s/<token>... is sent; anything else there is not found.
func (s *Service) ShareRedirect(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/s/") || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		w.Header().Set("Cache-Control", "no-store")
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, s.shareURL+r.URL.RequestURI(), http.StatusTemporaryRedirect)
}

// Connected is a machine's link coming up: a machine that serves design access gets its snapshot at once.
func (s *Service) Connected(m store.Machine, features []string) {
	on := false
	for _, f := range features {
		if f == hubproto.FeatureDesignAccess {
			on = true
		}
	}
	s.mu.Lock()
	s.serving[m.ID] = on
	s.mu.Unlock()
	if on {
		safego.Go("designaccess push", func() { s.push(context.Background(), m.ID) })
	}
	// The comments to the agent that waited for the machine go to it now (agentqueue.go).
	s.drainAgentQueue(m.ID)
}

// Event is a project made, taken or deleted on the machine.
func (s *Service) Event(m store.Machine, e hubproto.DesignEvent) {
	if !projectIDRe.MatchString(e.Project) || !s.spendEvent(m.ID) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// A delete is believed only from a machine of the owner: the address in the event is the machine's own
	// word, and a runtime names nobody there anyway (the owner file went to the trash with the project).
	person := e.Person
	if e.Kind == "design.deleted" {
		person = ""
	}
	who, err := s.eventPerson(ctx, m, person)
	if err != nil {
		s.log.Warn("design event person not resolved", "machine", m.ID, "error", err)
		return
	}
	if e.Kind != "design.deleted" {
		if taken, err := s.takesFolder(ctx, m, e.Project); err != nil || taken {
			if err != nil {
				s.log.Warn("design event: the project's folder not read", "machine", m.ID, "project", e.Project, "error", err)
			} else {
				s.log.Warn("design event over a folder others filled records nothing", "machine", m.ID, "kind", e.Kind, "project", e.Project)
			}
			return
		}
	}
	switch e.Kind {
	case "design.created":
		_, err = s.registerCreated(ctx, m, e.Project, who)
	case "design.claim":
		_, err = s.registerClaim(ctx, m, e.Project, who)
	case "design.deleted":
		_, err = s.registerDeleted(ctx, m, e.Project, who)
	default:
		return
	}
	if err != nil {
		s.log.Warn("design event not recorded", "machine", m.ID, "kind", e.Kind, "error", err)
	}
	s.kickSpace(ctx, m)
}

// Folders says what the hub's store holds of the projects (storehub).
type Folders interface {
	// WrittenByOthers: the project's folder holds a revision that no machine of m's person wrote.
	WrittenByOthers(ctx context.Context, m store.Machine, project string) (bool, error)
}

// UseFolders lets the machines' events be checked against the store; it is set once, before the hub serves.
func (s *Service) UseFolders(f Folders) {
	s.folders = f
	if p, ok := f.(Purger); ok {
		s.purger = p
	}
}

// takesFolder: an event of the machine would record a project the hub has no row for over files other people's machines
// put into the store, and so hand them to whoever sent it first. Such a folder waits for the registration an
// administrator runs (register.go), as an owner file written into a filled folder does.
func (s *Service) takesFolder(ctx context.Context, m store.Machine, project string) (bool, error) {
	if s.folders == nil || m.SpaceID == "" {
		return false, nil
	}
	t, err := s.read(ctx, m)
	if err != nil {
		return false, err
	}
	if p, err := t.getProject(project, false); err != nil || p != nil {
		return false, err
	}
	return s.folders.WrittenByOthers(ctx, m, project)
}

// kickSpace sends the new snapshot to the machine, and with a shared library to every machine of its space: the
// project's rows count on each of them.
func (s *Service) kickSpace(ctx context.Context, m store.Machine) {
	s.AccessChanged(m.SpaceID, "", "")
	if m.SpaceID != "" {
		s.spaces.wake(m.SpaceID)
	}
	if s.accessChanged != nil && m.SpaceID != "" {
		s.accessChanged(m.SpaceID)
	}
	if !s.shared || m.SpaceID == "" {
		s.kick(m.ID)
		return
	}
	for _, id := range s.spaceMachines(ctx, m.SpaceID) {
		s.kick(id)
	}
}

// SpaceChanged wakes the library's long polls held on the space at once: a grant made on any replica reaches
// the pages without their waiting for the next look at the access tables.
func (s *Service) SpaceChanged(spaceID string) { s.spaces.wake(spaceID) }

// OnAccessChanged sets who hears that a space's roles changed: the store wakes its machines with it (GitHub #193). It is
// set once, before the hub serves.
func (s *Service) OnAccessChanged(fn func(spaceID string)) { s.accessChanged = fn }

// spaceMachines are the machines of a space that are not revoked.
func (s *Service) spaceMachines(ctx context.Context, spaceID string) []string {
	rows, err := s.db.S().Q().Query(ctx, `SELECT id FROM machines WHERE space_id = ? AND revoked_at IS NULL ORDER BY id`, spaceID)
	if err != nil {
		s.log.Warn("design: the space's machines not read", "space", spaceID, "error", err)
		return nil
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

// eventPerson: the address the owner file names, when that person may open the machine; otherwise the machine's
// person. A machine cannot make someone else the owner of its projects.
func (s *Service) eventPerson(ctx context.Context, m store.Machine, person string) (string, error) {
	if person = normEmail(person); person != "" {
		w, err := newWorld(ctx, s.db.S(), m)
		if err != nil {
			return "", err
		}
		if w.mayOpen(person) {
			return person, nil
		}
	}
	u, err := s.db.S().UserByID(ctx, m.CreatedBy)
	if err != nil {
		return "", err
	}
	return normEmail(u.Email), nil
}

func (s *Service) spendEvent(id string) bool {
	day := s.now().UTC().Format("2006-01-02")
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.events[id]
	if c == nil || c.day != day {
		c = &dayCount{day: day}
		s.events[id] = c
	}
	c.n++
	return c.n <= eventsPerDay
}

// kick sends a machine its snapshot soon; changes in a burst go as one.
func (s *Service) kick(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.serving[id] {
		return
	}
	if t := s.timers[id]; t != nil {
		t.Reset(pushDebounce)
		return
	}
	s.timers[id] = time.AfterFunc(pushDebounce, func() {
		s.mu.Lock()
		delete(s.timers, id)
		s.mu.Unlock()
		s.push(context.Background(), id)
	})
}

// Run sweeps what ran out (grants, invites) and keeps every machine's snapshot fresh.
func (s *Service) Run(ctx context.Context) {
	s.warmOnce()
	sweep := time.NewTicker(sweepEvery)
	defer sweep.Stop()
	last := s.now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sweep.C:
		}
		ids, err := s.expireDue(ctx)
		if err != nil && ctx.Err() == nil {
			s.log.Warn("design access sweep failed", "error", err)
		}
		for _, id := range ids {
			s.kick(id)
			if s.onBus() {
				s.AccessChanged(s.spaceOf(ctx, id), "", "")
			}
		}
		s.budget.sweep(s.now())
		s.dropTokens()
		s.coverageDue()
		if s.now().Sub(last) >= refreshEvery {
			last = s.now()
			s.mu.Lock()
			var all []string
			for id, on := range s.serving {
				if on {
					all = append(all, id)
				}
			}
			s.mu.Unlock()
			for _, id := range all {
				s.kick(id)
			}
		}
	}
}

// ---- the page's API ---------------------------------------------------------------------------------------------

// apiPath: <prefix>/design/access[/...], <prefix>/design/store/<project>/... (team.go), <prefix>/docs/people or the one access API <prefix>/access/{design/...,me,
// directory} under a platform prefix /api/<name>.
var apiPath = regexp.MustCompile(`^(/api/[A-Za-z0-9_-]+)(/design/access(?:/.*)?|/design/store/.+|/design/store-library(?:/changes)?|/design/store-(?:cover|records-check|work-machine)|/docs/people|/access/(?:design(?:/.*)?|kit(?:/.*)?|me|directory))$`)

// homePath is Sinopia's home in one answer, which the machine serves behind the switch hub-design-home.
var homePath = regexp.MustCompile(`^/api/[A-Za-z0-9_-]+/design/home$`)

// HomeSwitch is the rollout switch of Sinopia's home in one answer.
const HomeSwitch = "hub-design-home"

// ServeMachine answers the design access API of a machine the person may open; anything else goes to the machine.
func (s *Service) ServeMachine(w http.ResponseWriter, r *http.Request, u store.User, m store.Machine) bool {
	if s.serveAgentQueue(w, r, u, m) || s.serveKits(w, r, u, m) || s.servePublish(w, r, u, m) || s.serveWork(w, r, u, m) {
		return true
	}
	if s.serveEdit(w, r, u, m) {
		return true
	}
	p := r.URL.EscapedPath()
	p = strings.TrimPrefix(p, "/m/"+m.ID)
	if r.Method == http.MethodGet && homePath.MatchString(p) {
		if s.homeOn == nil || !s.homeOn(r.Context(), normEmail(u.Email), m.ID) {
			writeJSON(w, http.StatusNotFound, map[string]string{"code": "home_off", "error": "Главная Синопии одним ответом выключена"})
			return true
		}
		return false
	}
	if r.Method == http.MethodGet && thumbPath.MatchString(p) {
		return s.serveThumb(w, r, u, m)
	}
	if r.Method == http.MethodGet && searchPath.MatchString(p) {
		s.searchRoute(w, r, u, m)
		return true
	}
	if mm := appsKindsPath.FindStringSubmatch(p); mm != nil && r.Method == http.MethodGet {
		return s.appsCatalogRoute(w, r, u, m, mm[1] != "")
	}
	match := apiPath.FindStringSubmatch(p)
	if match == nil {
		return false
	}
	s.mu.Lock()
	s.prefixes[m.ID] = match[1]
	s.mu.Unlock()
	rest := match[2]
	if rest == "/docs/people" {
		if r.Method != http.MethodGet {
			return false
		}
		s.people(w, r, m)
		return true
	}
	if rest == storeLibraryPath+"/changes" {
		if r.Method != http.MethodGet {
			return false
		}
		s.libraryChanges(w, r, u, m)
		return true
	}
	if rest == storeCoverPath {
		if r.Method != http.MethodGet {
			return false
		}
		if err := s.coverRoute(w, r, u, m); err != nil {
			s.writeError(w, err)
		}
		return true
	}
	if rest == placementPath || rest == copyPath {
		return s.placementRoute(w, r, u, m, rest)
	}
	if rest == takeWorkPath {
		if r.Method != http.MethodPost {
			return false
		}
		body, err := readBody(r)
		if err == nil {
			project, _ := body["project"].(string)
			err = s.TakeWork(r.Context(), u, m, project)
		}
		if err != nil {
			s.writeError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "workMachine": m.ID})
		return true
	}
	if rest == recordsCheckPath {
		if r.Method != http.MethodGet {
			return false
		}
		rep, err := s.RecordsCheck(r.Context(), u, m)
		if err != nil {
			s.writeError(w, err)
			return true
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, rep)
		return true
	}
	if rest == storeLibraryPath {
		if r.Method != http.MethodGet {
			return false
		}
		if err := s.libraryRoute(w, r, u, m); err != nil {
			s.writeError(w, err)
		}
		return true
	}
	if sub, ok := strings.CutPrefix(rest, "/design/store/"); ok {
		s.serveStore(w, r, u, m, sub)
		return true
	}
	if strings.HasPrefix(rest, "/access/") {
		s.serveAccess(w, r, u, m, strings.TrimPrefix(rest, "/access/"))
		return true
	}
	s.serveOld(w, r, u, m, strings.TrimPrefix(strings.TrimPrefix(rest, "/design/access"), "/"))
	return true
}

func (s *Service) prefixOf(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.prefixes[id]; p != "" {
		return p
	}
	return s.platformAPI
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Service) writeError(w http.ResponseWriter, err error) {
	if e, ok := asError(err); ok {
		status := statusOf[e.Code]
		if status == 0 {
			status = http.StatusBadRequest
		}
		writeJSON(w, status, map[string]string{"error": e.Message, "code": e.Code})
		return
	}
	s.log.Error("design access request failed", "error", err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Внутренняя ошибка", "code": "internal"})
}

var errBadBody = fail("bad_request", "Некорректное тело запроса")

// readBody is the request's JSON object; an empty body is an empty object.
func readBody(r *http.Request) (map[string]any, error) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(raw) > maxBody {
		return nil, errBadBody
	}
	if strings.TrimSpace(string(raw)) == "" {
		return map[string]any{}, nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, errBadBody
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, errBadBody
	}
	return obj, nil
}

// people is the docs' person search: the members of the machine's space whose name or address holds the query.
func (s *Service) people(w http.ResponseWriter, r *http.Request, m store.Machine) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	members, err := s.db.S().Members(r.Context(), m.SpaceID)
	if err != nil {
		s.writeError(w, err)
		return
	}
	out := []map[string]string{}
	for _, mb := range members {
		email := normEmail(mb.Email)
		if q != "" && !strings.Contains(email, q) && !strings.Contains(strings.ToLower(mb.Name), q) {
			continue
		}
		name := mb.Name
		if name == "" {
			name = localPart(email)
		}
		out = append(out, map[string]string{"id": email, "name": name})
		if len(out) >= 20 {
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"people": out})
}

var errNoMachine = errors.New("machine offline")
