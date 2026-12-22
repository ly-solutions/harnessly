package design

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/files"
	"github.com/ly-solutions/harnessly/internal/jscompat"
)

// The public read of a design for a guest link: the platform's gateway signs a 60-second token for the link's project
// and fetches the board list and the project's files with it, so a guest sees the design without a session. The token's
// key is derived from the pair's secret under its own info, so it is never a session or a share-read token.

// PublicFileLimit is the largest file the public route sends. A variable only so that a test of the limit does not
// push 32 MB of HTML through the page's expansion under -race.
var PublicFileLimit int64 = 32 << 20

const (
	publicInfo   = "design-public/v1"
	publicMaxAge = 120
	// publicSkew is how far in the future an iat may be: the runtime's clock may lag the gateway's.
	publicSkew = 30
	// PublicAppDir and PublicGuestDir are first segments of a public path that are not project files: the guest page's
	// bundle, and the script the boards load.
	PublicAppDir    = "_app"
	PublicGuestDir  = "__guest"
	PublicVendorDir = "__vendor"
	// PublicLibDir holds what a snapshot needs to play without the machine: the motion kit (GSAP, the screen
	// and tk scripts, the fonts) and the video runtime. The library serves them from its own build; a board of the
	// snapshot is rewritten to ask for them here, under a version, so a browser keeps each for good.
	PublicLibDir = "__lib"
	// PublicRevDir answers the revision a new pinned link should hold (see PinRevision).
	PublicRevDir = "__rev"
	// PublicShareDir answers whether a link to the project may be made: the apps' checks of the share trigger ran and
	// none blocks (200), or one does (409, ShareRefusal). The gateway asks before it makes any link, pinned or not.
	PublicShareDir = "__share"
	// PublicRevHeader and PublicPagesHeader say on an answer which version and whether a page list it served.
	PublicRevHeader   = "X-Design-Rev"
	PublicPagesHeader = "X-Design-Pages"
)

// PublicConfig names how the public token is checked: the pair's secret, the HKDF salt (the share salt), the audience
// the gateway signs the token with and the header it carries the token in.
type PublicConfig struct {
	Secret   []byte
	Salt     string
	Audience string
	Header   string
	// Now is the clock (tests freeze it); nil is the real one.
	Now func() time.Time
}

func (c PublicConfig) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func b64url(s string) ([]byte, bool) {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
	return b, err == nil
}

// publicScope is what a link lets its guest see, as the gateway signed it into the token: a version of the design
// (rev, a history revision; empty is the design as the owner has it now) and the pages (board paths) the guest may
// open. limited tells "these pages only" from "all of them", so a list that came out empty hides everything instead
// of opening everything.
type publicScope struct {
	capture bool
	// pin is the gateway's own claim, for the one call that takes a new snapshot; a guest's token never has it.
	pin     bool
	rev     string
	pages   map[string]bool
	limited bool
}

// allows: the guest may open the board.
func (s publicScope) allows(b Board) bool { return !s.limited || s.pages[b.Path] }

// scopeOf reads the optional claims; false when they are not what a link could have been given.
func scopeOf(payload map[string]any) (publicScope, bool) {
	var s publicScope
	if v, has := payload["rev"]; has {
		rev, ok := v.(string)
		if !ok || !fullSHA.MatchString(rev) {
			return s, false
		}
		s.rev = rev
	}
	if v, has := payload["pin"]; has {
		pin, ok := v.(bool)
		if !ok {
			return s, false
		}
		s.pin = pin
	}
	if v, has := payload["pages"]; has && v != nil {
		list, ok := v.([]any)
		if !ok {
			return s, false
		}
		s.limited, s.pages = true, map[string]bool{}
		for _, item := range list {
			page, ok := item.(string)
			if !ok {
				return s, false
			}
			s.pages[page] = true
		}
	}
	if v, has := payload["capture"]; has {
		var ok bool
		s.capture, ok = v.(bool)
		if !ok || s.capture && (s.pin || s.rev == "") {
			return s, false
		}
	}
	// A pin token is for taking the version of a link, never for reading one.
	if s.pin && (s.rev != "" || s.limited) {
		return s, false
	}
	return s, true
}

// boardFile is the file of a board's path: a path may end in a query (`lib/page.html?Name`) naming the board inside it.
func boardFile(p string) string {
	file, _, _ := strings.Cut(p, "?")
	return path.Clean(file)
}

// hides: the file is a board that is not among the guest's pages. A file that no board owns (a style, an image, the
// engine) is not a page and stays open, the pages need it; a file shared by several boards is open when any of them is.
func (s publicScope) hides(boards []Board, file string) bool {
	if !s.limited {
		return false
	}
	file = path.Clean(file)
	isBoard := false
	for _, b := range boards {
		if boardFile(b.Path) != file {
			continue
		}
		if s.allows(b) {
			return false
		}
		isBoard = true
	}
	return isBoard
}

// isMarkup: a file a browser would run as a page, by its extension in any case.
func isMarkup(file string) bool {
	switch strings.ToLower(filepath.Ext(file)) {
	case ".html", ".htm", ".xhtml", ".xht", ".shtml":
		return true
	}
	return false
}

// isChosenBoard: the opened file is the very file of one of the chosen boards. It is the opened file that is compared
// (os.SameFile), not its spelling, so a case, a "./" or a link cannot name another page as a chosen one.
func (a *API) isChosenBoard(lib *Library, project string, boards []Board, scope publicScope, opened os.FileInfo) bool {
	dir := lib.ProjectDirOf(project)
	for _, b := range boards {
		if !scope.allows(b) {
			continue
		}
		st, err := os.Stat(filepath.Join(dir, filepath.FromSlash(boardFile(b.Path))))
		if err == nil && os.SameFile(opened, st) {
			return true
		}
	}
	return false
}

// hidesSource: the file tells of pages the guest may not open. canvas.json names every page of the project; what is
// under pages/ is what the boards are built from (tsxpage.go), whole texts and data, and no built board loads its .ts
// and .tsx; a script or data there, and a component source elsewhere, may be a part of a hidden page too, so it is open
// only when a chosen board names it. The files of a design kit are nobody's page.
func (l *Library) hidesSource(scope publicScope, project string, boards []Board, file string) bool {
	if !scope.limited {
		return false
	}
	file = path.Clean(file)
	if strings.EqualFold(file, canvasJSONName) {
		return true
	}
	ext := strings.ToLower(path.Ext(file))
	first, _, _ := strings.Cut(file, "/")
	switch first = strings.ToLower(first); {
	case first == pagesDirname:
		if ext == ".ts" || ext == ".tsx" {
			return true
		}
		if !compilable[ext] && ext != ".json" {
			return false
		}
	case first == "ds" || first == "_ds" || ext != ".ts" && ext != ".tsx" && ext != ".jsx":
		return false
	}
	name := path.Base(file)
	dir := l.ProjectDirOf(project)
	for _, b := range boards {
		if !scope.allows(b) {
			continue
		}
		src, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(boardFile(b.Path))))
		if err == nil && (strings.Contains(string(src), name) || strings.Contains(string(src), url.PathEscape(name))) {
			return false
		}
	}
	return true
}

// check verifies the token for one project and returns the scope it gives the guest: 0 when it is good, 401 for no,
// forged, expired or overlong token, 403 for a valid token of another project.
func (c PublicConfig) check(token, project string) (int, publicScope) {
	none := publicScope{}
	if token == "" || len(c.Secret) == 0 {
		return 401, none
	}
	key, err := hkdf.Key(sha256.New, c.Secret, []byte(c.Salt), publicInfo, 32)
	if err != nil {
		return 401, none
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return 401, none
	}
	rawHeader, ok := b64url(parts[0])
	if !ok {
		return 401, none
	}
	var header map[string]any
	if json.Unmarshal(rawHeader, &header) != nil || header["alg"] != "HS256" {
		return 401, none
	}
	if _, crit := header["crit"]; crit {
		return 401, none
	}
	sig, ok := b64url(parts[2])
	if !ok {
		return 401, none
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(parts[0] + "." + parts[1]))
	if !hmac.Equal(mac.Sum(nil), sig) {
		return 401, none
	}
	rawPayload, ok := b64url(parts[1])
	if !ok {
		return 401, none
	}
	var payload map[string]any
	if json.Unmarshal(rawPayload, &payload) != nil || payload == nil {
		return 401, none
	}
	epoch := math.Floor(float64(c.now().UnixMilli()) / 1000)
	iat, ok1 := payload["iat"].(float64)
	exp, ok2 := payload["exp"].(float64)
	if !ok1 || !ok2 || exp <= epoch || epoch-iat > publicMaxAge || epoch-iat < -publicSkew || exp-iat > publicMaxAge {
		return 401, none
	}
	if aud, ok := payload["aud"].(string); !ok || aud != c.Audience {
		return 401, none
	}
	if prj, ok := payload["prj"].(string); !ok || prj != project {
		return 403, none
	}
	scope, ok := scopeOf(payload)
	if !ok {
		return 401, none
	}
	return 0, scope
}

// publicSignTTL is how long a token the runtime signs for a hub lasts: the hub asks for one per guest's request burst.
const publicSignTTL = 60

// Sign is a guest's token over one project, as the gateway signs it: the hub of a self-hosted machine has no share of
// the pair's secret, so the runtime signs for it (GuestToken, the machine agent only). At most one of rev, pin and
// pages, as check reads them.
func (c PublicConfig) Sign(project, rev string, pin bool, pages []string) (string, int64, error) {
	return c.sign(project, rev, pin, pages, false)
}
func (c PublicConfig) sign(project, rev string, pin bool, pages []string, capture bool) (string, int64, error) {
	if len(c.Secret) == 0 {
		return "", 0, errors.New("no secret")
	}
	key, err := hkdf.Key(sha256.New, c.Secret, []byte(c.Salt), publicInfo, 32)
	if err != nil {
		return "", 0, err
	}
	now := c.now().Unix()
	claims := map[string]any{"aud": c.Audience, "iat": now, "exp": now + publicSignTTL, "prj": project}
	if rev != "" {
		claims["rev"] = rev
	}
	if pin {
		claims["pin"] = true
	}
	if capture {
		claims["capture"] = true
	}
	if pages != nil {
		claims["pages"] = pages
	}
	if _, ok := scopeOf(jsonRoundTrip(claims)); !ok {
		return "", 0, errors.New("rev, pin and pages do not go together")
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", 0, err
	}
	enc := base64.RawURLEncoding
	signing := enc.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." + enc.EncodeToString(payload)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(signing))
	return signing + "." + enc.EncodeToString(mac.Sum(nil)), (now + publicSignTTL) * 1000, nil
}

func jsonRoundTrip(v map[string]any) map[string]any {
	raw, _ := json.Marshal(v)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

// Limits of a guest token's request.
const (
	guestTokenBodyMax = 64 << 10
	guestTokenPages   = 500
)

// GuestToken is POST design/guest-token {project, rev?, pin?, pages?} of the platform's API, for the machine agent
// only: a short token for the public read of one project, which the hub carries to fetch a share link's guest view.
func (a *API) GuestToken(r *http.Request) Answer {
	h := noStore()
	if a.MachineAgent == nil || !a.MachineAgent(r) {
		return JSON(r, http.StatusForbidden, errorBody("Forbidden"), h)
	}
	if r.Method != http.MethodPost {
		h.Set("Allow", "POST")
		return Empty(http.StatusMethodNotAllowed, h)
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, guestTokenBodyMax+1))
	var req struct {
		Project string   `json:"project"`
		Rev     string   `json:"rev"`
		Pin     bool     `json:"pin"`
		Capture bool     `json:"capture"`
		Pages   []string `json:"pages"`
	}
	bad := err != nil || len(raw) > guestTokenBodyMax || json.Unmarshal(raw, &req) != nil || !IsLibraryID(req.Project) ||
		(req.Rev != "" && !fullSHA.MatchString(req.Rev)) || len(req.Pages) > guestTokenPages
	for _, p := range req.Pages {
		if p == "" || len(p) > 512 {
			bad = true
		}
	}
	if bad {
		return JSON(r, http.StatusBadRequest, errorBody("Bad request"), h)
	}
	token, until, err := a.PublicToken.sign(req.Project, req.Rev, req.Pin, req.Pages, req.Capture)
	if err != nil {
		return JSON(r, http.StatusBadRequest, errorBody("Bad request"), h)
	}
	return JSON(r, http.StatusOK, map[string]any{"token": token, "header": a.PublicToken.Header, "expiresAt": until}, h)
}

type publicBoard struct {
	DefaultDevice string `json:"defaultDevice,omitempty"`
	ID            string `json:"id"`
	Title         string `json:"title"`
	Path          string `json:"path"`
	W             *int   `json:"w"`
	H             *int   `json:"h"`
}

type publicIndex struct {
	Title  string        `json:"title"`
	Kind   *string       `json:"kind"`
	Deck   *publicDeck   `json:"deck"`
	Boards []publicBoard `json:"boards"`
}

func publicText(w http.ResponseWriter, status int, msg string) {
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(msg))
}

// publicSegment: a segment of a guest's path; one starting with a dot (hidden files, "..") or holding a separator is
// never served.
func publicSegment(s string) bool {
	return s != "" && !strings.HasPrefix(s, ".") && !strings.ContainsAny(s, "/\\\x00")
}

// PublicMatch: the request is for design-public of the platform's API.
func (a *API) PublicMatch(r *http.Request) bool {
	parts, _, ok := files.APIParts(r)
	want := append(strings.Split(strings.Trim(a.PlatformAPI, "/"), "/"), "design-public")
	if !ok || len(parts) <= len(want) {
		return false
	}
	for i, p := range want {
		if parts[i] != p {
			return false
		}
	}
	return true
}

// Public answers GET design-public/<project>[/<path>] of the platform's API: the board list of the project, or one
// file of its folder, for a request carrying a good token of the project and nothing else.
func (a *API) Public(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		publicText(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	parts, _, ok := files.APIParts(r)
	prefix := strings.Split(strings.Trim(a.PlatformAPI, "/"), "/")
	if !ok || len(parts) < len(prefix)+2 {
		publicText(w, 404, "Not found")
		return
	}
	rest := parts[len(prefix)+1:]
	project, segments := rest[0], rest[1:]
	code, scope := a.PublicToken.check(strings.Join(r.Header.Values(a.PublicToken.Header), ", "), project)
	if code != 0 {
		publicText(w, code, http.StatusText(code))
		return
	}
	if !IsLibraryID(project) {
		publicText(w, 404, "Not found")
		return
	}
	a.servePublic(w, r, project, segments, scope)
}

// ServeSnapshot answers a public read of a project from the library as it is, with no token: the hub's own read of a
// store revision it put into a folder and judged itself (the link, its pages; HRN-881). A pinned read says its version
// in rev, as the runtime's answer to a pinned token does; pages nil opens every board.
func (a *API) ServeSnapshot(w http.ResponseWriter, r *http.Request, project string, segments []string, rev string, pages []string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		publicText(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if !IsLibraryID(project) {
		publicText(w, 404, "Not found")
		return
	}
	scope := publicScope{}
	if pages != nil {
		scope.limited, scope.pages = true, map[string]bool{}
		for _, p := range pages {
			scope.pages[p] = true
		}
	}
	if rev != "" {
		w.Header().Set(PublicRevHeader, rev)
	}
	a.servePublic(w, r, project, segments, scope)
}

func (a *API) servePublic(w http.ResponseWriter, r *http.Request, project string, segments []string, scope publicScope) {
	// Fail closed: while the filesystem does not keep the guarantees a guest read relies on, nothing is served and no
	// link is made (sharefs.go).
	if a.refuseUnsafeFS(w, r, scope.pin) {
		return
	}
	// A pinned link reads the snapshot of its version; the others read the folder as it is.
	lib := a.L
	if scope.rev != "" {
		var ok bool
		if lib, ok = a.L.pinnedLibrary(project, scope.rev); !ok {
			publicText(w, 404, "Not found")
			return
		}
	}
	// The gateway refuses an answer that does not say it kept the scope: a runtime too old to know the claims would
	// serve the latest version and every page, and these headers are how it tells the two apart.
	if scope.rev != "" {
		w.Header().Set(PublicRevHeader, scope.rev)
	}
	if scope.limited {
		w.Header().Set(PublicPagesHeader, "limited")
	}
	art := lib.ReadArtifact(project)
	if art == nil {
		publicText(w, 404, "Not found")
		return
	}
	head := r.Method == http.MethodHead
	if len(segments) == 0 {
		kind := a.publicKind(lib, project)
		idx := publicIndex{Title: art.Title, Kind: kind, Deck: a.publicDeckOf(lib, project, scope, kind), Boards: make([]publicBoard, 0, len(art.Boards))}
		for _, b := range art.Boards {
			if !scope.allows(b) {
				continue
			}
			id := b.ID
			if id == "" {
				id = BoardKeyOf(b)
			}
			idx.Boards = append(idx.Boards, publicBoard{DefaultDevice: b.DefaultDevice, ID: id, Title: b.Title, Path: b.Path, W: b.W, H: b.H})
		}
		body, err := json.Marshal(idx)
		if err != nil {
			publicText(w, 500, "Internal error")
			return
		}
		h := w.Header()
		h.Set("Content-Type", "application/json; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		w.WriteHeader(200)
		if !head {
			_, _ = w.Write(body)
		}
		return
	}
	for _, s := range segments {
		if !publicSegment(s) {
			publicText(w, 404, "Not found")
			return
		}
	}
	if scope.capture && segments[0] != "__raster" {
		publicText(w, 404, "Not found")
		return
	}
	switch segments[0] {
	case "__raster":
		if !scope.capture || scope.rev == "" || len(segments) != 2 || head {
			publicText(w, 404, "Not found")
			return
		}
		for _, board := range art.Boards {
			if scope.allows(board) && rasterPageKey(board.Path) == segments[1] {
				a.pinnedRaster(w, r, lib, project, board)
				return
			}
		}
		publicText(w, 404, "Not found")
		return
	case PublicAppDir:
		a.publicApp(w, r, segments[1:], head)
		return
	case PublicGuestDir:
		if len(segments) == 2 && segments[1] == "client.js" {
			serveLibScript(w, r, a.L.clientScript(), "", "private, max-age=300", head)
			return
		}
		publicText(w, 404, "Not found")
		return
	case PublicRevDir:
		if len(segments) != 1 {
			publicText(w, 404, "Not found")
			return
		}
		// A guest's file path reaches this route too, so it takes the gateway's own claim to snapshot anything.
		if !scope.pin {
			publicText(w, 403, "Forbidden")
			return
		}
		// The same checks as for any other link: a pinned one is a link too.
		if a.refuseShare(w, r, project) {
			return
		}
		rev, err := a.L.PinRevision()
		if err != nil {
			a.warn("could not take the version for a guest link", err)
			publicText(w, 503, "Unavailable")
			return
		}
		body, _ := json.Marshal(struct {
			Rev string `json:"rev"`
		}{rev})
		h := w.Header()
		h.Set("Content-Type", "application/json; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		w.WriteHeader(200)
		if !head {
			_, _ = w.Write(body)
		}
		return
	case PublicShareDir:
		if len(segments) != 1 {
			publicText(w, 404, "Not found")
			return
		}
		if !scope.pin {
			publicText(w, 403, "Forbidden")
			return
		}
		if a.refuseShare(w, r, project) {
			return
		}
		h := w.Header()
		h.Set("Content-Type", "application/json; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		w.WriteHeader(200)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(`{"blocked":false}`))
		}
		return
	case PublicMediaDir:
		a.publicMediaServe(w, r, lib, project, scope, segments[1:])
		return
	case PublicLibDir:
		a.publicLib(w, r, segments[1:], head)
		return
	case PublicVendorDir:
		if len(segments) == 2 {
			a.L.serveVendor(w, r, vendorPrefix+segments[1], head)
			return
		}
		publicText(w, 404, "Not found")
		return
	}
	typ := ContentType(extname(segments[len(segments)-1]))
	if typ == "" {
		publicText(w, 404, "Not found")
		return
	}
	if rel := strings.Join(segments, "/"); scope.hides(art.Boards, rel) || lib.hidesSource(scope, project, art.Boards, rel) {
		publicText(w, 404, "Not found")
		return
	}
	f, st, file, ok := a.openPublic(lib, project, viewSegments(a, lib, project, segments))
	if !ok {
		publicText(w, 404, "Not found")
		return
	}
	defer f.Close()
	if scope.limited && isMarkup(file) && !a.isChosenBoard(lib, project, art.Boards, scope, st) {
		publicText(w, 404, "Not found")
		return
	}
	if st.Size() > PublicFileLimit {
		publicText(w, 404, "Not found")
		return
	}
	h := w.Header()
	h.Set("Content-Type", typ)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	if strings.HasPrefix(typ, "text/html") {
		// A board gets the library's board script in guest mode: the bridge to the framing page (picking a block, the
		// board's settings, the canvas keys) without the owner's tools.
		src, err := readPublicFile(f, PublicFileLimit)
		if err != nil {
			publicText(w, 404, "Not found")
			return
		}
		root, err := filepath.EvalSymlinks(lib.ProjectDirOf(project))
		if err != nil {
			publicText(w, 404, "Not found")
			return
		}
		prefix := strings.Repeat("../", len(segments)-1)
		versioned := withAssetVersionsOf(jscompat.DecodeUTF8(src), filepath.Dir(file), root, lib.engineSwap(project), lib.kitMissing(project, root), nil)
		versioned = lib.libAddressesAt(versioned, prefix)
		body := []byte(withGuestClient(versioned, project, prefix+PublicGuestDir+"/client.js", prefix+PublicVendorDir+"/"))
		if lib.IsVideo(project) {
			body = []byte(lib.withVideoRuntime(string(body), prefix))
		}
		if int64(len(body)) > PublicFileLimit {
			publicText(w, 404, "Not found")
			return
		}
		h.Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(200)
		if !head {
			_, _ = w.Write(body)
		}
		return
	}
	ext := strings.ToLower(extname(file))
	policy := publicCachePolicy(r, FileVersion(st))
	// A guest's engine asks for a component file translated, as the owner's does (compile.go).
	if wantsCompiled(r.URL.Query(), ext) && st.Size() <= PublicFileLimit &&
		a.L.serveCompiledFrom(w, r, "public-open\n"+file, file, st, policy, head, func() ([]byte, error) { return readPublicFile(f, PublicFileLimit) }) {
		return
	}
	if !a.L.servePublicStatic(w, r, f, st, file, typ, ext, policy, head) {
		publicText(w, 404, "Not found")
	}
}

// HRN-1262 with HRN-1258. A video's scene read from the hub (the store or the snapshot) plays as it does from the
// machine: the runtime and the motion kit are served at the snapshot's __lib (publiclib.go), and the runtime finds its
// fonts beside itself and the board script by its guest address.
const guestMotionDir = "motion"

// guestSceneRuntime is video-runtime.js for a scene off the machine: its fonts come from beside the script, and the
// board script it tells apart by its address is the guest one.
func guestSceneRuntime(src string) string {
	src = strings.Replace(src, `link.href = '/__lib/motion/fonts.css';`,
		`link.href = new URL('`+guestMotionDir+`/fonts.css', document.currentScript ? document.currentScript.src : location.href).href;`, 1)
	return strings.Replace(src, `var LIB = '/__lib/client.js';`, `var LIB = '/`+PublicGuestDir+`/client.js';`, 1)
}

// withGuestClient puts the board script in guest mode at the head of a board; src is relative to the board, so it
// resolves under whatever address the board is served at.
func withGuestClient(source, project, src, vendor string) string {
	tag := `<script data-artifact="` + html.EscapeString(project) + `" data-guest="1" src="` + html.EscapeString(src) + `"></script>` + resourcesScriptAt(vendor)
	if m := headTag.FindString(source); m != "" {
		return strings.Replace(source, m, m+tag, 1)
	}
	return tag + source
}

func publicCachePolicy(r *http.Request, version string) string {
	if v, ok := search(r.URL.Query(), versionParam); ok && v == version {
		return "private, max-age=31536000, immutable"
	}
	return "private, no-cache"
}

// openPublic opens one stable handle inside the project. The Root keeps every path lookup confined while it runs, and
// the returned handle keeps serving the same inode if an attacker swaps a path after the lookup. A release engine is
// trusted runtime state outside the project, but is likewise opened once and served from that handle.
func (a *API) openPublic(lib *Library, project string, segments []string) (*os.File, os.FileInfo, string, bool) {
	if len(segments) == 1 && segments[0] == EngineFile {
		if engine := lib.EngineFor(project); engine != "" {
			f, st, ok := openRegular(engine)
			return f, st, engine, ok
		}
	}
	dir := lib.ProjectDirOf(project)
	library := lib.Root()
	if dir == "" || library == "" {
		return nil, nil, "", false
	}
	rel := filepath.Join(append([]string{project, ProjectDirname}, segments...)...)
	f, err := openBeneath(library, rel)
	if err != nil {
		// a kit's file of a project pinned to a kit (kitpin.go)
		if kit := lib.kitFile(project, segments); kit != "" {
			f, st, ok := openRegular(kit)
			return f, st, kit, ok
		}
		return nil, nil, "", false
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, nil, "", false
	}
	return f, st, filepath.Join(append([]string{dir}, segments...)...), true
}

func openRegular(path string) (*os.File, os.FileInfo, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, false
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, nil, false
	}
	return f, st, true
}

var errPublicFileLimit = errors.New("public file exceeds limit")

// readPublicFile reads at most one byte over limit from an already validated handle.
func readPublicFile(f *os.File, limit int64) ([]byte, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	body, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, errPublicFileLimit
	}
	return body, nil
}

// ShareRefusal is the answer when the checks of the share trigger block a link: Code is for the page, Results are the
// findings as POST <platform>/apps/sinopia/checks gives them, so the page shows the same list.
type ShareRefusal struct {
	Code    string `json:"code"`
	Error   string `json:"error"`
	Blocked bool   `json:"blocked"`
	Results any    `json:"results"`
}

// refuseUnsafeFS answers when the share filesystem probe fails: 409 with the findings to the gateway's own call (it is
// about to make a link), 503 marked with ShareRefusedHeader to a guest. false lets the request go on.
func (a *API) refuseUnsafeFS(w http.ResponseWriter, r *http.Request, gateway bool) bool {
	rep := a.L.ShareFS()
	if rep.OK {
		return false
	}
	if f := rep.Failed(); f != nil {
		a.warn("guest sharing is off: the filesystem probe failed ("+f.Code+" "+f.ID+")", errors.New(f.Detail))
	}
	status := http.StatusServiceUnavailable
	if gateway {
		status = http.StatusConflict
	}
	body, _ := json.Marshal(ShareRefusal{Code: ShareUnsafeRuntime, Error: "This runtime's filesystem does not keep the guarantees guest links need. " + rep.Hint, Blocked: true, Results: rep})
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set(ShareRefusedHeader, ShareUnsafeRuntime)
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
	return true
}

// ShareBlocked is the code of a refused link.
const ShareBlocked = "share_blocked"

// refuseShare answers 409 with the findings when the apps' checks block a link to the project; false lets it go on.
// A gate that cannot say (a check that could not run is not a finding) lets it go, as the editor's check does.
func (a *API) refuseShare(w http.ResponseWriter, r *http.Request, project string) bool {
	if a.ShareGate == nil {
		return false
	}
	ref := a.ShareGate(r.Context(), project)
	if ref == nil {
		return false
	}
	body, _ := json.Marshal(ref)
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusConflict)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
	return true
}
