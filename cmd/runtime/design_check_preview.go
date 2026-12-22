package main

import (
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/preview"
	"github.com/ly-solutions/harnessly/internal/preview/devtools"
)

// Give the checker the same URL rewriting, opaque origin and CORS as a path
// preview. The slot lasts one check and can only reach the library server.
func designCheckPreview(port int) (string, func(), error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	app := "http://" + ln.Addr().String()
	prefix := "/m/check/__pv/1-" + newPathKey()
	origin := app + prefix
	target := devtools.Target{Kind: "port", Port: port}
	session := &previewSession{sub: "check", slot: 1, app: app, origin: origin, target: target,
		targetJSON: previewTargetJSON(target), portSlots: map[string]string{strconv.Itoa(port): origin}}
	// Leave storage opaque. The editor bridge's storage shim would hide
	// exceptions on guest pages, and the checker has no parent to drive it.
	cfg := preview.Config{Path: "/preview", ClaimHeader: "x-preview-claim", Audience: "design-check", Secret: []byte(newPathKey()),
		PrivateHeaderPrefix: "x-preview-", LocalOrigins: true, UpstreamHost: "127.0.0.1", Store: devtools.NewStore()}
	slots := &previewSlots{}
	slots.attach(&previewSet{cfg: cfg, proxy: preview.New(cfg), store: cfg.Store}, cfg.Secret)
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI == "/favicon.ico" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Host != ln.Addr().String() || !strings.HasPrefix(r.RequestURI, "/") || r.Header.Get("Upgrade") != "" {
			http.NotFound(w, r)
			return
		}
		// The checker's page has no bridge (its storage stays opaque, above), and the bridge is what puts the prefix
		// before the root-absolute addresses a page builds at run time: the engine's React and ReactDOM at
		// /__vendor/ (vendor.go) came here without it, got a 404 and Chrome's ORB, and every board on the engine was
		// blank. The listener lives for one check and reaches only the library, so such an address is the slot's too.
		if strings.HasPrefix(r.RequestURI, prefix+"/") {
			r.RequestURI = strings.TrimPrefix(r.RequestURI, prefix)
			r.URL.Path = strings.TrimPrefix(r.URL.Path, prefix)
			r.URL.RawPath = strings.TrimPrefix(r.URL.RawPath, prefix)
		}
		if r.URL.Path == previewStoragePath {
			http.NotFound(w, r)
			return
		}
		slots.servePath(w, r, session)
	})}
	go func() { _ = server.Serve(ln) }()
	return origin, func() { _ = server.Close(); _ = ln.Close() }, nil
}
