// Package design is the design library of a machine: projects of a design tool kept as plain folders, listed, served
// to the right panel's browser by a small loopback server, checked in a headless browser, claimed board by board by
// the agents that edit them and saved to a private history. The folder can be shared by several runtimes (several
// Unix users) and is written by every agent, so everything read from it is untrusted.
package design

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	ProjectDirname = "project"
	ArtifactFile   = "artifact.json"
)

// Texts are the words of the deployment the library speaks to people and agents with.
type Texts struct {
	// CLI is the command agents run (`<cli> design check …`).
	CLI string
	// Host is the platform's address people open on a phone.
	Host string
	// AppName names the platform in a dialog's instructions.
	AppName string
	// Tag names what this runtime writes into shared places: the history's author and marker, the rules file's marker,
	// a check's temporary profile.
	Tag string
	// HistoryEmail is the history's author address.
	HistoryEmail string
	// SharedDir is where the team's shared library lives on the platform's machines, named in the rules file.
	SharedDir string
	// KitGlobal, PagesGlobal and ArgsGlobal are the window globals of a project's UI kit, its page renderer and the
	// renderer's arguments.
	KitGlobal, PagesGlobal, ArgsGlobal string
	// People maps the local part of the owner's address to the name a claim shows.
	People map[string]string
}

// Config is what the deployment names.
type Config struct {
	// CheckPreview serves a browser check through a temporary sandboxed preview slot.
	CheckPreview func(port int) (base string, closeSlot func(), err error)
	// Offline starts the browser with no network but this machine: for a page of code nobody here wrote (a kit from a
	// package an HTTP request named). Everything but loopback goes to a proxy that is not there.
	Offline bool
	DataDir string
	// Passive is a library a hub reads or edits for a moment: no keepers, no history, no PDF builds.
	Passive bool
	// ShareProbe stands in for ProbeShareFS (a test of a runtime that fails it); it runs on every call, uncached.
	ShareProbe func(dir string) ShareFSReport
	// AgentTokenHeader carries the token of agent.json to the machine agent's loopback routes.
	AgentTokenHeader string
	// ConfigFile is the runtime's config (the owner's address).
	ConfigFile string
	// Leases chooses where the leases on boards are kept: the library's .claims folder (default) or the design center.
	Leases LeaseConfig
	// LibraryDir is an explicit library folder; WorkspaceDir (or the workspace root of WorkspaceConfig) holds
	// design-artifacts otherwise; the data dir is the last resort.
	LibraryDir, WorkspaceDir, AltWorkspaceDir, WorkspaceConfig string
	// HistoryDir holds the private history repositories (the data dir when empty).
	HistoryDir string
	// KitsDir holds the UI kits installed by version, served at /kit/<id>/<version>/ (design-kits in the data dir
	// when empty).
	KitsDir string
	// KitOrigins are the origins, besides the library server's own loopback ones, that may read kit files from a page
	// (fonts and stylesheets are CORS requests): the platform hosts that show boards, as `https://host[:port]`.
	// Empty: only the loopback origins.
	KitOrigins []string
	// ReleasesDir is a design-upstream mirror: the releases of the board format a project can be pinned to (none when
	// empty).
	ReleasesDir string
	// Port is the library server's preferred loopback port.
	Port int
	// Chrome is the headless browser a check drives; the usual places are looked at when empty.
	Chrome string
	// PlatformAPI prefixes the platform's routes (a check's screenshot address).
	PlatformAPI string
	// ClaudeProjects and CodexSessions are the folders whose transcripts may be read.
	ClaudeProjects, CodexSessions string
	// MoreCodexRoots lists session folders of additional sign-ins.
	MoreCodexRoots func() []string
	// OwnerEmail is the owner when the runtime's config names none.
	OwnerEmail string
	// CanvasKey is the key of project/canvas.json under which the runtime keeps its own data (DefaultCanvasKey when empty).
	CanvasKey string
	// EngineFile is the board engine (support.js) a new project gets; the copy shipped with the runtime when empty.
	EngineFile string
	Texts      Texts
	// Log hears what goes wrong in the background.
	Log func(level, msg string, err error)
}

// Library is one runtime's view of its library: its caches, its server and its background work.
type Library struct {
	cfg Config

	// ready caches the render doctor's result (doctor.go).
	ready readyCache
	// shareFS is the share filesystem probe's last result (sharefs.go).
	shareFS shareFSCache

	mu         sync.Mutex
	locks      map[string]*sync.Mutex
	listing    listingCache
	srv        *server
	bg         background
	bgStarts   sync.WaitGroup
	live       liveState
	timeline   timelineState
	tabs       func() ([]Chat, bool)
	identity   identityCache
	hist       historyState
	views      viewCopies
	modes      modesState
	sources    sourcesState
	texts      sync.Map
	releases   releasesState
	osUser     func() string
	hashed     *hashIndex
	pinned     pinnedState
	kitPins    kitPinState
	briefed    sync.Map
	pageBuilds pageBuildState
	// revs is the store's history when the library syncs with one (revisions.go); nil keeps the git history.
	revs   atomic.Pointer[revisionsBox]
	pusher atomic.Pointer[storePusherBox]
	// storeSteps are the store's revisions (project/id) the restores of whole projects made and went over, each a point
	// of its own in the list of versions; a restart forgets them, as the editor's page forgets its steps.
	storeSteps sync.Map
	pinMu      sync.Mutex
	lastPin    string
	lastPinAt  time.Time
	access     accessState
	now        func() time.Time           // tests; nil is time.Now
	emitFn     func(kind, project string) // tests; nil sends to the agent
	// accessWrite orders snapshot posts so the file on disk is the snapshot in memory.
	accessWrite sync.Mutex
	// The board leases of the design center (lease_center.go): the backend, made on first use, and what each chat held.
	centerOnce sync.Once
	centerV    *centerLeases
	leaseMem   leaseMemory
	// LockUnbound says whether a project's hand edits are limited to the elements an app binds (data-hl-field): set by
	// the runtime from the apps on in the project; nil when no app locks anything.
	LockUnbound func(project string) bool
}

func New(cfg Config) *Library {
	if cfg.Port == 0 {
		cfg.Port = 18470
	}
	if cfg.Texts.Tag == "" {
		cfg.Texts.Tag = "design"
	}
	// The board script names these globals in code (`window.{{pages}} && …`): an empty one, as the hub's libraries
	// leave it, makes the guest script a syntax error and a guest link's board loses its links and live updates.
	if cfg.Texts.KitGlobal == "" {
		cfg.Texts.KitGlobal = "DesignKit"
	}
	if cfg.Texts.PagesGlobal == "" {
		cfg.Texts.PagesGlobal = "DesignPages"
	}
	if cfg.Texts.ArgsGlobal == "" {
		cfg.Texts.ArgsGlobal = "__DESIGN_ARGS"
	}
	l := &Library{cfg: cfg, locks: map[string]*sync.Mutex{}, hashed: &hashIndex{}}
	l.live.init()
	l.loadAccess()
	return l
}

func (l *Library) Config() Config { return l.cfg }

// lockOf is a mutex per key: the edits of one project queue instead of racing.
func (l *Library) lockOf(key string) *sync.Mutex {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := l.locks[key]
	if m == nil {
		m = &sync.Mutex{}
		l.locks[key] = m
	}
	return m
}

func (l *Library) configuredWorkspaceRoot() string {
	if l.cfg.WorkspaceConfig == "" {
		return ""
	}
	b, err := os.ReadFile(l.cfg.WorkspaceConfig)
	if err != nil {
		return ""
	}
	var raw map[string]any
	if json.Unmarshal(b, &raw) != nil {
		return ""
	}
	root, _ := raw["workspace_root"].(string)
	if strings.HasPrefix(root, "/") {
		return root
	}
	return ""
}

// RootOf is the library folder a configuration names, without starting a library (nothing is read or written but the
// workspace's config).
func RootOf(cfg Config) string { return (&Library{cfg: cfg}).Root() }

// Root is the one folder of all design projects.
func (l *Library) Root() string {
	if l.cfg.LibraryDir != "" {
		abs, err := filepath.Abs(l.cfg.LibraryDir)
		if err != nil {
			return filepath.Clean(l.cfg.LibraryDir)
		}
		return abs
	}
	ws := l.cfg.WorkspaceDir
	if ws == "" {
		ws = l.cfg.AltWorkspaceDir
	}
	if ws == "" {
		ws = l.configuredWorkspaceRoot()
	}
	if ws != "" {
		return filepath.Join(ws, "design-artifacts")
	}
	return filepath.Join(l.cfg.DataDir, "design-artifacts")
}

func (l *Library) ArtifactDir(id string) string { return filepath.Join(l.Root(), id) }
func (l *Library) ProjectDir(id string) string {
	return filepath.Join(l.ArtifactDir(id), ProjectDirname)
}

// ProjectDirOf is the folder an artifact's pages are served from; "" when the ref is not one.
func (l *Library) ProjectDirOf(ref string) string {
	if !IsLibraryID(ref) {
		return ""
	}
	return l.ProjectDir(ref)
}

var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8", ".htm": "text/html; charset=utf-8",
	".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8", ".jsx": "text/javascript; charset=utf-8",
	".ts": "text/javascript; charset=utf-8", ".tsx": "text/javascript; charset=utf-8",
	".css": "text/css; charset=utf-8", ".json": "application/json; charset=utf-8",
	".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".webp": "image/webp", ".avif": "image/avif", ".ico": "image/x-icon",
	".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".otf": "font/otf",
	".txt": "text/plain; charset=utf-8", ".mp4": "video/mp4",
}

// ContentType of a served extension; "" for one a design does not need.
func ContentType(ext string) string { return contentTypes[strings.ToLower(ext)] }

// extname is node's path.extname: from the last dot of the base name, none for a leading dot alone.
func extname(p string) string {
	base := p[strings.LastIndex(p, "/")+1:]
	i := strings.LastIndex(base, ".")
	if i <= 0 {
		return ""
	}
	return base[i:]
}

// isInside: child is root or lies under it.
func isInside(child, root string) bool {
	if child == root {
		return true
	}
	if !strings.HasSuffix(root, string(filepath.Separator)) {
		root += string(filepath.Separator)
	}
	return strings.HasPrefix(child, root)
}

// ResolveProjectFile is a requested file as a real path confined to the artifact's project folder, or "" when the
// ref is not one, the path escapes (.., a link) or the extension is not something a design needs.
func (l *Library) ResolveProjectFile(ref string, segments []string) string {
	dir := l.ProjectDirOf(ref)
	if dir == "" || len(segments) == 0 {
		return ""
	}
	for _, s := range segments {
		if s == "" || s == "." || s == ".." || strings.ContainsAny(s, "\\\x00") {
			return ""
		}
	}
	if ContentType(extname(segments[len(segments)-1])) == "" {
		return ""
	}
	requested := filepath.Join(append([]string{dir}, segments...)...)
	if rel, err := filepath.Rel(dir, requested); err != nil || strings.HasPrefix(rel, "..") {
		return ""
	}
	real, err := filepath.EvalSymlinks(requested)
	if err != nil {
		// ds/<mount>/... of a project pinned to a kit comes from the kit's version (kitpin.go).
		return l.kitFile(ref, segments)
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return ""
	}
	if real != realDir && !strings.HasPrefix(real, realDir+string(filepath.Separator)) {
		return ""
	}
	st, err := resolvedInfo(real)
	if err != nil || !st.Mode().IsRegular() {
		return ""
	}
	return real
}

func (l *Library) warn(msg string, err error) {
	if l.cfg.Log != nil {
		l.cfg.Log("warn", msg, err)
	}
}
