package main

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ly-solutions/harnessly/internal/files"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/machines"
	"github.com/ly-solutions/harnessly/internal/nodejson"
)

// Stopping a heavy process from the load panel (slice fswrite), never shadowed; and the answers the state routes share.

// uploadsDir is where attachments are kept: RUNTIME_UPLOADS_DIR, else <data>/uploads.
func uploadsDir(d deps) string {
	return env("RUNTIME_UPLOADS_DIR", filepath.Join(d.DataDir, "uploads"))
}

func jsonAnswer(r *http.Request, status int, v any, h http.Header) (int, any, http.Header) {
	return nodejson.Answer(r, status, v, h)
}

func errorAnswer(r *http.Request, status int, text string, h http.Header) (int, any, http.Header) {
	return nodejson.Answer(r, status, jsvalue.NewObject("error", text), h)
}

func textRefusal(status int, text string) (int, any, http.Header) {
	return status, gate.Raw{ContentType: "text/plain", Body: []byte(text)}, nil
}

// fetchSite is the browser's Sec-Fetch-Site, repeated values joined; present is false without one.
func fetchSite(r *http.Request) (site string, present bool) {
	vs, ok := r.Header["Sec-Fetch-Site"]
	return strings.Join(vs, ", "), ok
}

// stopRoute: POST <platform API>/machine/stop {pid, starttime}, from the load panel.
func stopRoute(d deps, stopper *machines.Stopper) gate.JSONRoute {
	return gate.JSONRoute{
		Slice: "fswrite",
		Match: func(r *http.Request) bool {
			return r.Method == http.MethodPost && files.RouteIs(r, platformAPI+"/machine/stop") && nodejson.BodyUTF8(r)
		},
		Compute: func(r *http.Request) (int, any, http.Header) {
			if status, v, h, refused := d.APIRefusal(r); refused {
				return status, v, h
			}
			body, _, status, text := nodejson.ParseBody(r, 1<<20, "1mb")
			if status != 0 {
				return textRefusal(status, text)
			}
			if !d.SessionOK(r) {
				return errorAnswer(r, 403, "unauthorized", nil)
			}
			// SameSite=Lax still sends the cookie from a sibling subdomain: only the platform's own page may kill.
			if site, present := fetchSite(r); present && site != "same-origin" && site != "none" {
				return errorAnswer(r, 403, "cross-site", nil)
			}
			noStore := http.Header{"Cache-Control": {"no-store"}}
			kind, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
			req, ok := machines.StopRequest{}, false
			if strings.ToLower(strings.TrimSpace(kind)) == "application/json" {
				req, ok = machines.ParseStopRequest(body)
			}
			if !ok {
				return errorAnswer(r, 400, "bad-request", noStore)
			}
			res, err := stopper.Stop(req)
			if errors.Is(err, machines.ErrScanTimeout) {
				return errorAnswer(r, 503, "scan-timeout", noStore)
			}
			if err != nil {
				return errorAnswer(r, 500, "stop failed", noStore)
			}
			return jsonAnswer(r, res.Status, res.Body, noStore)
		},
	}
}

// newStopper stops what the load monitor lists, with the same runtime processes and release root.
func newStopper(load *machines.LoadMonitor, runtimePIDs, panePIDs func() []int) *machines.Stopper {
	listed := func() ([]machines.LoadProcess, error) {
		l, err := load.Load()
		if err != nil {
			return nil, err
		}
		return l.Top, nil
	}
	return &machines.Stopper{Listed: listed, UID: os.Getuid(), RuntimePIDs: runtimePIDs, PanePIDs: panePIDs,
		ReleaseRoot: os.Getenv("RUNTIME_RELEASE_ROOT"),
		Kill:        func(pid int, sig syscall.Signal) error { return syscall.Kill(pid, sig) },
		Sleep:       time.Sleep}
}
