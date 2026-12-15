package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
	"sync"

	"github.com/ly-solutions/harnessly/internal/webstatic"
)

// ui serves the hub's page: index.html for each route of the app, and the files under /assets/.
// Hidden paths and paths to missing files return 404 instead of the page.
type ui struct {
	fsys fs.FS
	// reload re-reads index.html on each request (HUB_WEB_DIR, for development); otherwise it is read once.
	reload bool
	// base is the path the hub is served under ("" at the root of its host).
	base string

	// frames are the origins of the extensions' views the page may frame (frame-src); empty: it frames nothing.
	frames []string

	mu    sync.Mutex
	index []byte
	// indexGz is index gzipped, made with it.
	indexGz []byte
	csp     string

	// static keeps the tags and gzipped copies of the build's files.
	static webstatic.Cache
	// fallback serves hashed assets from shared storage (S3) when missing locally during rolling updates.
	fallback *webstatic.Fallback
}

var inlineScript = regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script>`)

// contentSecurityPolicy allows the page's own files, and the inline scripts index.html carries (the theme before the
// first paint), each by its hash: nothing else may run. The page reaches only its own origin.
func contentSecurityPolicy(index []byte) string {
	scripts := []string{"'self'"}
	for _, m := range inlineScript.FindAllSubmatch(index, -1) {
		if bytes.Contains(bytes.ToLower(m[1]), []byte("src=")) {
			continue
		}
		sum := sha256.Sum256(m[2])
		scripts = append(scripts, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
	}
	return strings.Join([]string{
		"default-src 'self'",
		"script-src " + strings.Join(scripts, " "),
		"style-src 'self' 'unsafe-inline'",
		"img-src 'self' data: blob:",
		"font-src 'self' data:",
		"connect-src 'self'",
		"object-src 'none'",
		"base-uri 'none'",
		"form-action 'self'",
		"frame-ancestors 'none'",
	}, "; ")
}

// withFrames lets the page frame its own isolated device viewer and the configured extension views. The shell's
// default-src already permits same-origin frames; preserve that permission when adding extension origins.
func withFrames(csp string, origins []string) string {
	if len(origins) == 0 {
		return csp
	}
	return csp + "; frame-src 'self' " + strings.Join(origins, " ")
}

func newUI(fsys fs.FS, reload bool, base string) *ui {
	return &ui{fsys: fsys, reload: reload, base: base}
}

var (
	baseMeta   = regexp.MustCompile(`(<meta\s+name="hub-base"\s+content=")[^"]*(")`)
	assetAttrs = regexp.MustCompile(`((?:src|href)=")(/assets/)`)
)

// underPath writes the base path the hub is served under into the page: the meta the page reads it from, and the
// address of the files the page names itself. The base is validated at start (config) to plain path segments.
func underPath(index []byte, base string) []byte {
	if base == "" {
		return index
	}
	index = baseMeta.ReplaceAll(index, []byte("${1}"+base+"${2}"))
	return assetAttrs.ReplaceAll(index, []byte("${1}"+base+"${2}"))
}

// loadIndex returns the page, its gzipped copy and its content security policy.
func (u *ui) loadIndex() ([]byte, []byte, string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.index != nil && !u.reload {
		return u.index, u.indexGz, u.csp, nil
	}
	b, err := fs.ReadFile(u.fsys, "index.html")
	if err != nil {
		return nil, nil, "", err
	}
	b = underPath(b, u.base)
	u.index, u.indexGz, u.csp = b, webstatic.Gzip(b), withFrames(contentSecurityPolicy(b), u.frames)
	return u.index, u.indexGz, u.csp, nil
}

func (u *ui) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	// Hidden directories aren't UI routes, even if the last segment has no extension.
	if strings.HasPrefix(name, ".") || strings.Contains(name, "/.") {
		http.NotFound(w, r)
		return
	}
	if name != "" && name != "index.html" {
		if u.serveFile(w, r, name) {
			return
		}
		if strings.Contains(path.Base(name), ".") {
			http.NotFound(w, r)
			return
		}
	}
	u.serveIndex(w, r)
}

func (u *ui) serveIndex(w http.ResponseWriter, r *http.Request) {
	index, gz, csp, err := u.loadIndex()
	if err != nil {
		http.Error(w, "The hub page is not available", http.StatusServiceUnavailable)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", csp)
	webstatic.WriteBody(w, r, index, gz)
}

// serveFile serves one file of the build, gzipped for browsers that take it; false when there is none.
func (u *ui) serveFile(w http.ResponseWriter, r *http.Request, name string) bool {
	if u.static.Serve(w, r, u.fsys, name) {
		return true
	}
	if u.fallback != nil && strings.HasPrefix(name, "assets/") {
		return u.fallback.Serve(w, r, "hub", name)
	}
	return false
}

// noUI is what the hub answers at / when it was built without the page and HUB_WEB_DIR is not set.
const noUI = `<!doctype html><meta charset="utf-8"><title>harnessly hub</title>
<p style="font:16px system-ui;max-width:36rem;margin:3rem auto;padding:0 1rem">The hub is running, but this build has no web page.
Build it with <code>-tags hubui</code> after <code>pnpm build:hub</code>, or point <code>HUB_WEB_DIR</code> at a built <code>dist-hub</code> folder.
The API is up: <a href="/healthz">/healthz</a>.</p>`
