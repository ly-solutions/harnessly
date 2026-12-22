// Package dist serves what a machine downloads to join the hub: the installer script at /install and the binaries
// under /dl/, with a manifest of their SHA-256 sums. Nothing here needs a login: the binaries are the open-source
// ones, and a machine has no account to sign in with before it is registered.
package dist

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/egress"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/webpkg"
)

// maxInstaller bounds the installer script the hub is willing to read and serve.
const maxInstaller = 1 << 20

// binaryName is the file names under /dl/: runtime-<os>-<arch> and agent-<os>-<arch>.
var binaryName = regexp.MustCompile(`^(runtime|agent|harnessly|hub)-(linux|darwin)-(amd64|arm64)$`)

// Handler serves the installer and the binaries from a folder.
type Handler struct {
	Dir     string
	HubURL  string
	Version string
	// Image is the machine image of the container profile (HUB_CONTAINER_IMAGE); empty when the hub has none.
	Image string
	// PlatformAPI is the prefix the hub calls its machines' platform routes with (HUB_DESIGN_PLATFORM_API); the
	// installer writes one that is not the default into the machine's settings.
	PlatformAPI string
	// WebDir holds the machines' page the hub hands out (internal/hub/webpkg, HUB_WEB_PACKAGE_URL); empty: none.
	WebDir string

	mu   sync.Mutex
	sums map[string]cachedSum
}

type cachedSum struct {
	size  int64
	mtime time.Time
	sum   string
}

// New makes the handler. hubURL is the hub's public URL and image the machine image of the container profile, both put
// into the installer; version goes into the manifest.
func New(dir, hubURL, version, image string) *Handler {
	return &Handler{Dir: dir, HubURL: hubURL, Version: version, Image: image, sums: map[string]cachedSum{}}
}

// Mount registers /install and /dl/….
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.Handle("GET /install", httpx.Handler(h.install))
	mux.Handle("GET /dl/manifest.json", httpx.Handler(h.manifest))
	mux.Handle("GET /dl/release.json", httpx.Handler(h.releaseFile("release.json", "application/json")))
	mux.Handle("GET /dl/release.json.sig", httpx.Handler(h.releaseFile("release.json.sig", "application/json")))
	mux.Handle("GET /dl/network.json", httpx.Handler(h.network))
	mux.Handle("GET /dl/web.json", httpx.Handler(h.webPointer))
	mux.Handle("GET /dl/web.tar.gz", httpx.Handler(h.webArchive))
	mux.Handle("GET /dl/obsidian/{file}", httpx.Handler(h.obsidian))
	mux.Handle("GET /dl/{name}", httpx.Handler(h.binary))
}

// webPage is the page the hub hands out; ErrNotFound when it has none (no HUB_WEB_PACKAGE_URL, or nothing taken yet).
func (h *Handler) webPage() (webpkg.Page, error) {
	if h.WebDir == "" {
		return webpkg.Page{}, httpx.New(http.StatusNotFound, "not_found", "Этот хаб не раздаёт страницу машинам отдельно")
	}
	p, err := webpkg.Current(h.WebDir)
	if err != nil || p.Version == "" {
		return webpkg.Page{}, httpx.New(http.StatusNotFound, "not_found", "Этот хаб ещё не получил страницу для машин")
	}
	return p, nil
}

// webPointer serves web.json: the version and the SHA-256 of the page the machines may take.
func (h *Handler) webPointer(w http.ResponseWriter, r *http.Request) error {
	p, err := h.webPage()
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, p)
	return nil
}

// webArchive serves the archive web.json names.
func (h *Handler) webArchive(w http.ResponseWriter, r *http.Request) error {
	p, err := h.webPage()
	if err != nil {
		return err
	}
	f, err := os.Open(filepath.Join(h.WebDir, p.File))
	if err != nil {
		return httpx.ErrNotFound
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return httpx.ErrNotFound
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Web-Version", p.Version)
	w.Header().Set("X-Web-Sha256", p.SHA256)
	http.ServeContent(w, r, p.File, info.ModTime(), f)
	return nil
}

// shellQuote quotes a value for sh in single quotes.
func shellQuote(v string) string { return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'" }

// install serves install.sh with HARNESSLY_HUB_URL (and HARNESSLY_IMAGE, when the hub has a machine image) set on its
// first lines, after the shebang.
func (h *Handler) install(w http.ResponseWriter, r *http.Request) error {
	f, err := os.Open(filepath.Join(h.Dir, "install.sh"))
	if err != nil {
		return httpx.New(http.StatusNotFound, "not_found", "Установщик не найден на этом хабе")
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, maxInstaller+1))
	if err != nil || len(body) > maxInstaller {
		return httpx.ErrInternal
	}
	script := string(body)
	assign := "HARNESSLY_HUB_URL=" + shellQuote(h.HubURL) + "\n"
	if h.Image != "" {
		assign += "HARNESSLY_IMAGE=" + shellQuote(h.Image) + "\n"
	}
	if h.PlatformAPI != "" && h.PlatformAPI != "/api/platform" {
		assign += "HARNESSLY_PLATFORM_API=" + shellQuote(h.PlatformAPI) + "\n"
	}
	if strings.HasPrefix(script, "#!") {
		line, rest, _ := strings.Cut(script, "\n")
		script = line + "\n" + assign + rest
	} else {
		script = assign + script
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.WriteString(w, script)
	return nil
}

type manifestFile struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// Manifest lists the binaries present in the folder with their sums. A sum is computed once per file and again when
// the file changes.
func (h *Handler) Manifest() (map[string]manifestFile, error) {
	entries, err := os.ReadDir(h.Dir)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[string]manifestFile{}
	for _, e := range entries {
		name := e.Name()
		if !binaryName.MatchString(name) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		c, ok := h.sums[name]
		if !ok || c.size != info.Size() || !c.mtime.Equal(info.ModTime()) {
			sum, err := sha256File(filepath.Join(h.Dir, name))
			if err != nil {
				continue
			}
			c = cachedSum{size: info.Size(), mtime: info.ModTime(), sum: sum}
			h.sums[name] = c
		}
		out[name] = manifestFile{SHA256: c.sum, Size: c.size}
	}
	return out, nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func (h *Handler) manifest(w http.ResponseWriter, r *http.Request) error {
	files, err := h.Manifest()
	if errors.Is(err, os.ErrNotExist) {
		return httpx.New(http.StatusNotFound, "not_found", "На этом хабе нет бинарников для машин")
	}
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"version": h.Version, "files": files})
	return nil
}

func (h *Handler) binary(w http.ResponseWriter, r *http.Request) error {
	name := r.PathValue("name")
	if !binaryName.MatchString(name) {
		return httpx.ErrNotFound
	}
	f, err := os.Open(filepath.Join(h.Dir, name))
	if err != nil {
		return httpx.ErrNotFound
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return httpx.ErrNotFound
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, name, info.ModTime(), f)
	return nil
}

// releaseFile serves the signed release manifest (internal/release) and its signature when the folder holds them: the
// files are made and signed by the release, never by the hub. /dl/manifest.json is unchanged.
// network serves the deployment's network policy (network.json of the folder: internal hosts, the company's roots, the
// proxy; internal/egress.Wire) to the machines, which take it on their own. No file, no policy (404): a hub of the open
// internet has none. A file that is not a valid policy is refused at once, not passed to the machines.
func (h *Handler) network(w http.ResponseWriter, r *http.Request) error {
	body, err := os.ReadFile(filepath.Join(h.Dir, "network.json"))
	if err != nil {
		return httpx.New(http.StatusNotFound, "not_found", "На этом хабе нет политики контура")
	}
	var wire egress.Wire
	if err := json.Unmarshal(body, &wire); err != nil {
		return httpx.New(http.StatusInternalServerError, "bad_network_policy", "network.json не читается: "+err.Error())
	}
	if err := wire.Validate(); err != nil {
		return httpx.New(http.StatusInternalServerError, "bad_network_policy", "network.json: "+err.Error())
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(body)
	return nil
}

func (h *Handler) releaseFile(name, ctype string) func(http.ResponseWriter, *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		body, err := os.ReadFile(filepath.Join(h.Dir, name))
		if err != nil {
			return httpx.New(http.StatusNotFound, "not_found", "На этом хабе нет подписанного манифеста релиза")
		}
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(body)
		return nil
	}
}

// NetworkFile is the file of the deployment's network policy in the hub's dist folder.
const NetworkFile = "network.json"

// ReadNetwork is the policy the hub serves now; the zero one when there is none.
func (h *Handler) ReadNetwork() (egress.Wire, error) {
	var w egress.Wire
	body, err := os.ReadFile(filepath.Join(h.Dir, NetworkFile))
	if errors.Is(err, os.ErrNotExist) {
		return w, nil
	}
	if err != nil {
		return w, err
	}
	return w, json.Unmarshal(body, &w)
}

// WriteNetwork replaces the policy the hub serves; the machines take it at their next visit. A policy with problems is
// not written (the caller has told the admin which).
func (h *Handler) WriteNetwork(w egress.Wire) error {
	if ps := w.Problems(); len(ps) > 0 {
		return errors.New(ps[0].Message)
	}
	body, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(h.Dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(h.Dir, ".network-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(body, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(h.Dir, NetworkFile))
}

// MountAdmin registers the admin's side of the network policy: GET and PUT /api/admin/network, for an administrator of
// the installation only (admin: whether the signed-in person is one; nil person: not signed in).
func (h *Handler) MountAdmin(mux *http.ServeMux, require func(func(http.ResponseWriter, *http.Request, bool) error) httpx.Handler) {
	mux.Handle("GET /api/admin/network", require(func(w http.ResponseWriter, r *http.Request, admin bool) error {
		if !admin {
			return httpx.ErrForbidden
		}
		wire, err := h.ReadNetwork()
		if err != nil {
			return httpx.New(http.StatusInternalServerError, "bad_network_policy", "network.json не читается: "+err.Error())
		}
		httpx.WriteJSON(w, http.StatusOK, wire)
		return nil
	}))
	mux.Handle("PUT /api/admin/network", require(func(w http.ResponseWriter, r *http.Request, admin bool) error {
		if !admin {
			return httpx.ErrForbidden
		}
		var wire egress.Wire
		if err := httpx.Decode(r, &wire); err != nil {
			return err
		}
		if ps := wire.Problems(); len(ps) > 0 {
			e := httpx.New(http.StatusUnprocessableEntity, "invalid_request", ps[0].Message)
			return e.With("problems", ps)
		}
		if err := h.WriteNetwork(wire); err != nil {
			return httpx.New(http.StatusInternalServerError, "network_not_saved", "Политику не удалось сохранить: "+err.Error())
		}
		httpx.WriteJSON(w, http.StatusOK, wire)
		return nil
	}))
}
