package main

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/codexaccounts"
	"github.com/ly-solutions/harnessly/internal/files"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/imagegen"
	"github.com/ly-solutions/harnessly/internal/limits"
	"github.com/ly-solutions/harnessly/internal/mediagen"
)

// Pictures drawn by agent CLIs (internal/imagegen): the jobs an agent's generate_images, a Sinopia design or the page
// start, and `<platform>/images` that lists, reads and starts them. The pictures themselves are files the viewer
// shows (`<platform>/file-preview?path=`): the jobs' folder and Codex's own are among its roots.

func init() {
	bodyRouteGroups = append(bodyRouteGroups, imageRoutes)
}

var (
	imageJobsOnce sync.Once
	imageJobsSvc  *imagegen.Service
)

// imagesDir is where the jobs' pictures are kept.
func imagesDir(d deps) string { return filepath.Join(d.DataDir, "images") }

// codexImagesDir is where Codex saves the pictures it draws, in any chat.
func codexImagesDir(d deps) string {
	return filepath.Join(env("CODEX_HOME", filepath.Join(d.Home, ".codex")), "generated_images")
}

// codexLoginImagesDirs are the generated_images folders of all configured additional Codex sign-ins.
func codexLoginImagesDirs(d deps) []string {
	st := codexLoginStore.Load()
	if st == nil && d.DataDir != "" {
		st = &codexaccounts.Store{Dir: d.DataDir, Main: env("CODEX_HOME", filepath.Join(d.Home, ".codex"))}
	}
	if st == nil {
		return nil
	}
	list, err := st.List()
	if err != nil || len(list) == 0 {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, a := range list {
		out = append(out, filepath.Join(st.Home(a.ID), "generated_images"))
	}
	return out
}

func codexHomeSignedIn(home string) bool {
	if home == "" {
		return false
	}
	st, err := os.Stat(filepath.Join(home, "auth.json"))
	return err == nil && st.Mode().IsRegular() && st.Size() > 2
}

// eligibleCodexAccounts lists signed-in Codex accounts whose latest limits did not show a refusal or exhaustion,
// ordered with the preferred (Main) account first.
func eligibleCodexAccounts(d deps) []imagegen.CodexAccount {
	now := float64(time.Now().Unix())
	mainHome := env("CODEX_HOME", filepath.Join(d.Home, ".codex"))
	var rateLimits map[string]limits.Data
	var profLimits map[string]limits.Data
	if d.DataDir != "" {
		rateLimits = (&limits.Cache{File: filepath.Join(d.DataDir, "rate-limits.json")}).Read()
		profLimits = profileCacheFor(d.DataDir).Read()
	}
	st := codexLoginStore.Load()
	if st == nil && d.DataDir != "" {
		st = &codexaccounts.Store{Dir: d.DataDir, Main: mainHome}
	}
	var extras []imagegen.CodexAccount
	anyOtherMain := false
	if st != nil {
		if list, err := st.List(); err == nil {
			for _, a := range list {
				if a.Main {
					anyOtherMain = true
				}
				if !st.SignedIn(a.ID) {
					continue
				}
				profile := codexLoginProfileID(a.ID)
				if limits.Refused(profLimits[profile], now) {
					continue
				}
				id, store := a.ID, st
				extras = append(extras, imagegen.CodexAccount{
					ID:   profile,
					Name: a.Name,
					Home: store.Home(id),
					Main: a.Main,
					Sync: func() error { return store.Sync(id) },
				})
			}
		}
	}
	var out []imagegen.CodexAccount
	addDefault := !limits.Refused(rateLimits["codex"], now) && (codexHomeSignedIn(mainHome) || len(extras) == 0)
	if addDefault {
		out = append(out, imagegen.CodexAccount{
			ID:   "default",
			Name: "Codex",
			Home: mainHome,
			Main: !anyOtherMain,
		})
	}
	out = append(out, extras...)
	// Put Main: true first while preserving relative order of the rest.
	for i := 1; i < len(out); i++ {
		if out[i].Main && !out[0].Main {
			chosen := out[i]
			copy(out[1:i+1], out[0:i])
			out[0] = chosen
			break
		}
	}
	return out
}

// imageJobs is the machine's one picture service.
func imageJobs(d deps) *imagegen.Service {
	imageJobsOnce.Do(func() {
		envDir := agentEnvDir(d.DataDir)
		imageJobsSvc = &imagegen.Service{
			Dir:               imagesDir(d),
			Binary:            os.Getenv("RUNTIME_IMAGEGEN_BIN"),
			CodexHome:         env("CODEX_HOME", filepath.Join(d.Home, ".codex")),
			CodexAccounts:     func() []imagegen.CodexAccount { return eligibleCodexAccounts(d) },
			Env:               func() []string { return withAgentEnv(os.Environ(), envDir, agents.Codex) },
			DefaultProvider:   imagegen.Provider(env("RUNTIME_IMAGE_PROVIDER", "codex")),
			AntigravityBinary: env("RUNTIME_ANTIGRAVITY_BIN", "agy"),
			// ACP manages its own Google login; do not give it Codex's provider-specific environment.
			AntigravityEnv: os.Environ,
			Media:          mediaPictures{svc: mediaJobs(d)},
		}

	})
	return imageJobsSvc
}

func imageRoutes(d deps) []gate.BodyRoute {
	return []gate.BodyRoute{{
		Slice: "fsread",
		Match: func(r *http.Request) bool { return files.RouteIs(r, platformAPI+"/images") },
		Serve: func(w http.ResponseWriter, r *http.Request) {
			if _, _, _, no := d.APIRefusal(r); no {
				files.WriteUnauthorized(w)
				return
			}
			if !d.SessionOK(r) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			serveImages(imageJobs(d), mediaJobs(d), pictureReadable(d, workspaceAccess(d)), w, r)
		},
	}}
}

// serveImages answers <platform>/images: GET ?id= one job, GET ?conv=&owner= the jobs of a chat or an owner, GET
// ?providers=1 the generators a page may offer, POST {provider, model, prompt, count, shape, transparent, conv, owner} a
// new job, and with {source, mode, format, overlay (a base64 PNG)} a change of a picture; POST ?estimate=1 the price of
// a paid provider's request, nothing drawn.
func serveImages(s *imagegen.Service, media *mediagen.Service, readable func(string) bool, w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	switch r.Method {
	case http.MethodGet:
		if q.Get("providers") != "" {
			writeImagesJSON(w, http.StatusOK, map[string]any{"providers": imageProviders(r.Context(), s, media)})
			return
		}
		if id := q.Get("id"); id != "" {
			snap, ok := s.Get(id)
			if !ok {
				writeImagesJSON(w, http.StatusNotFound, map[string]string{"error": "no such job"})
				return
			}
			writeImagesJSON(w, http.StatusOK, snap)
			return
		}
		writeImagesJSON(w, http.StatusOK, map[string]any{"jobs": s.List(q.Get("conv"), q.Get("owner"))})
	case http.MethodPost:
		if site, present := fetchSite(r); present && site != "same-origin" && site != "none" {
			writeImagesJSON(w, http.StatusForbidden, map[string]string{"error": "cross-site request"})
			return
		}
		if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
			writeImagesJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "send JSON"})
			return
		}
		var req imagegen.Request
		if err := json.NewDecoder(io.LimitReader(r.Body, 24<<20)).Decode(&req); err != nil {
			writeImagesJSON(w, http.StatusBadRequest, map[string]string{"error": "the body is not a picture request"})
			return
		}
		req.CopyTo, req.Name, req.SaveOK, req.SourceOK = "", "", nil, readable
		if q.Get("estimate") != "" {
			price, err := estimatePictures(r.Context(), media, req)
			if err != nil {
				writeMediaError(w, err)
				return
			}
			writeImagesJSON(w, http.StatusOK, price)
			return
		}
		snap, err := s.Start(req)
		if err != nil {
			status := http.StatusInternalServerError
			switch {
			case errors.Is(err, imagegen.ErrBadRequest):
				status = http.StatusBadRequest
			case errors.Is(err, imagegen.ErrBusy):
				status = http.StatusTooManyRequests
			}
			writeImagesJSON(w, status, map[string]string{"error": err.Error()})
			return
		}
		writeImagesJSON(w, http.StatusOK, snap)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func writeImagesJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// pictureReadable says whether a picture may be changed: one the file viewer may show, its links followed.
func pictureReadable(d deps, access *files.Access) func(string) bool {
	return func(p string) bool {
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			return false
		}
		roots := []string{d.WorkspaceRoot, sharedProjects, imagesDir(d), mediaDir(d), codexImagesDir(d), antigravityBrainDir(d), files.NodeTempDir(), "/tmp"}
		roots = append(roots, codexLoginImagesDirs(d)...)
		return saveFolderOK(access, real, roots...)
	}
}

// saveFolderOK says whether the pictures may be copied into a folder: one inside the workspace or the shared projects,
// its links followed (the deepest part that exists is resolved, the rest is still to be made), not a secret one.
func saveFolderOK(access *files.Access, p string, roots ...string) bool {
	real, ok := resolveExisting(p)
	if !ok || access.Secret(real) || access.Secret(p) {
		return false
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		r, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		if rel, err := filepath.Rel(r, real); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
			return true
		}
	}
	return false
}

// resolveExisting follows the links of the deepest part of p that exists and joins the rest to it.
func resolveExisting(p string) (string, bool) {
	p = filepath.Clean(p)
	rest := ""
	for {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(real, rest), true
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", false
		}
		rest = filepath.Join(filepath.Base(p), rest)
		p = parent
	}
}
