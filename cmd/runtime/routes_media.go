package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/apps"
	"github.com/ly-solutions/harnessly/internal/files"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/mediagen"
	"github.com/ly-solutions/harnessly/internal/voice/realtime"
)

// Video and pictures made by a media provider (internal/mediagen, Higgsfield): the jobs an agent's generate_video, a Sinopia
// design or the page start, and `<platform>/media` that lists, reads, starts, prices and cancels them. The clips are files
// the viewer shows (`<platform>/file-preview?path=`): the jobs' folder is among its roots (pictureReadable).

func init() {
	bodyRouteGroups = append(bodyRouteGroups, mediaRoutes)
}

var (
	mediaJobsOnce sync.Once
	mediaJobsSvc  *mediagen.Service
)

// mediaDir is where the jobs' clips are kept.
func mediaDir(d deps) string { return filepath.Join(d.DataDir, "media") }

// mediaJobs is the machine's one media service: its providers are the registry's, its key of last resort the safe's.
func mediaJobs(d deps) *mediagen.Service {
	mediaJobsOnce.Do(func() {
		mediaJobsSvc = &mediagen.Service{
			Realtime: realtime.QwenAudioTurn,
			Dir:      mediaDir(d),
			Registry: extProvidersFor(d),
			Secrets:  extSecrets{store: safeFor(d).store},
			MCP:      higgsfieldConn{ms: mcpFor(d)},
		}
	})
	return mediaJobsSvc
}

// higgsfieldConn is the person's «Higgsfield (MCP)» connection of Settings → Connections, as the media jobs reach it.
type higgsfieldConn struct{ ms *mcpconn.Service }

func (h higgsfieldConn) server() (mcpconn.Server, bool) {
	for _, s := range h.ms.Enabled() {
		if s.Owner == "" && s.CatalogID == mediagen.MCPConnID {
			return s, true
		}
	}
	return mcpconn.Server{}, false
}

func (h higgsfieldConn) Connected() bool { _, ok := h.server(); return ok }

func (h higgsfieldConn) Call(ctx context.Context, tool string, args map[string]any) (json.RawMessage, error) {
	s, ok := h.server()
	if !ok {
		return nil, errors.New(mediagen.NoMCPMessage)
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	return h.ms.CallTool(ctx, s.ID, tool, raw)
}

func mediaRoutes(d deps) []gate.BodyRoute {
	return []gate.BodyRoute{{
		Slice: "fsread",
		Match: func(r *http.Request) bool {
			return files.RouteIs(r, platformAPI+"/media") || files.RouteIs(r, "/api/cli/media")
		},
		Serve: func(w http.ResponseWriter, r *http.Request) {
			if files.RouteIs(r, "/api/cli/media") {
				if d.CLI == nil || !d.CLI.OK(r) {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				scope := ""
				if launch, walled := d.CLI.AgentOf(r); walled {
					_, scope = apps.Open(d.DataDir).Grant(launch)
					if scope == "" {
						w.WriteHeader(http.StatusForbidden)
						return
					}
				}
				serveMediaFor(mediaJobs(d), pictureReadable(d, workspaceAccess(d)), w, r, scope)
				return
			}
			if _, _, _, no := d.APIRefusal(r); no {
				files.WriteUnauthorized(w)
				return
			}
			if !d.SessionOK(r) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			serveMedia(mediaJobs(d), pictureReadable(d, workspaceAccess(d)), w, r)
		},
	}}
}

// serveMedia answers <platform>/media: GET ?id= one job, GET ?conv=&owner= the jobs of a chat or an owner; POST {kind, model,
// prompt, frames, seconds, …} a new job, with ?estimate=1 only its price, and {cancel: <id>} a cancel.
func serveMedia(s *mediagen.Service, readable func(string) bool, w http.ResponseWriter, r *http.Request) {
	serveMediaFor(s, readable, w, r, "")
}

func serveMediaFor(s *mediagen.Service, readable func(string) bool, w http.ResponseWriter, r *http.Request, scope string) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	switch r.Method {
	case http.MethodGet:
		if q.Get("catalog") == "1" {
			models, err := s.Catalog()
			if err != nil {
				writeMediaError(w, err)
				return
			}
			type row struct {
				mediagen.CatalogModel
				ProfileID string `json:"profileId"`
				ChatModel string `json:"chatModel"`
			}
			rows := make([]row, 0, len(models))
			for _, m := range models {
				chatModel := m.Model
				if m.Proxied {
					chatModel = extAlias(m.Provider, m.Model)
				}
				rows = append(rows, row{m, extProfileID(m.Provider), chatModel})
			}
			writeImagesJSON(w, http.StatusOK, map[string]any{"models": rows})
			return
		}
		if id := q.Get("id"); id != "" {
			snap, ok := s.Get(id)
			if !ok || (scope != "" && snap.Conv != scope) {
				writeImagesJSON(w, http.StatusNotFound, map[string]string{"error": "no such job"})
				return
			}
			writeImagesJSON(w, http.StatusOK, snap)
			return
		}
		conv := q.Get("conv")
		if scope != "" {
			conv = scope
		}
		writeImagesJSON(w, http.StatusOK, map[string]any{"jobs": s.List(conv, q.Get("owner"))})
	case http.MethodPost:
		if site, present := fetchSite(r); present && site != "same-origin" && site != "none" {
			writeImagesJSON(w, http.StatusForbidden, map[string]string{"error": "cross-site request"})
			return
		}
		if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
			writeImagesJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "send JSON"})
			return
		}
		var body struct {
			mediagen.Request
			Cancel string `json:"cancel"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
			writeImagesJSON(w, http.StatusBadRequest, map[string]string{"error": "the body is not a media request"})
			return
		}
		ctx, stop := context.WithTimeout(r.Context(), 30*time.Second)
		defer stop()
		if body.Cancel != "" {
			if scope != "" {
				if snap, ok := s.Get(body.Cancel); !ok || snap.Conv != scope {
					writeImagesJSON(w, http.StatusNotFound, map[string]string{"error": "no such job"})
					return
				}
			}
			snap, err := s.Cancel(ctx, body.Cancel)
			if err != nil {
				writeImagesJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
				return
			}
			writeImagesJSON(w, http.StatusOK, snap)
			return
		}
		req := body.Request
		if scope != "" {
			req.Conv, req.Owner = scope, ""
		}
		req.CopyTo, req.Name, req.SaveOK, req.FrameOK = "", "", nil, readable
		if q.Get("estimate") != "" {
			p, err := s.Estimate(ctx, req)
			if err != nil {
				writeMediaError(w, err)
				return
			}
			writeImagesJSON(w, http.StatusOK, map[string]any{"usd": p.USD, "credits": p.Credits, "model": p.Model, "via": p.Via, "billing": p.Billing})
			return
		}
		snap, err := s.Start(req)
		if err != nil {
			writeMediaError(w, err)
			return
		}
		writeImagesJSON(w, http.StatusOK, snap)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func writeMediaError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, mediagen.ErrBadRequest):
		status = http.StatusBadRequest
	case errors.Is(err, mediagen.ErrNoMCP):
		status = http.StatusConflict
		err = errors.New(mediagen.NoMCPMessage)
	case errors.Is(err, mediagen.ErrNoKey):
		status = http.StatusFailedDependency
		err = errors.New(mediagen.NoKeyMessage)
	}
	writeImagesJSON(w, status, map[string]string{"error": err.Error()})
}
