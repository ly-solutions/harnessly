package designaccess

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// The snapshot reader sits behind the real store route, file key and membership check.
type componentView struct{ versionsView }

func (v *componentView) Serve(w http.ResponseWriter, req *http.Request, _, _ string, _ int64, segs, _ []string, _ bool) error {
	if strings.Join(segs, "/") == "Home.dc.html" {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<script>fetch("components/SheetBar.jsx?tkc=1").then(r => r.text()).then(text => parent.postMessage(text.includes("window.SheetBar") ? "rendered" : "missing", "*")).catch(() => parent.postMessage("failed", "*"))</script>`)
		return nil
	}
	if strings.Join(segs, "/") == "components/Missing.jsx" {
		http.NotFound(w, req)
		return nil
	}
	if strings.Join(segs, "/") == "Badge.dc.html" {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("ETag", `"badge"`)
		if req.Header.Get("If-None-Match") == `"badge"` {
			w.WriteHeader(http.StatusNotModified)
			return nil
		}
		fmt.Fprint(w, `<x-dc><strong>Order ready</strong></x-dc>`)
		return nil
	}
	w.Header().Set("ETag", `"component"`)
	w.Header().Set("Content-Type", "text/javascript")
	if req.Header.Get("If-None-Match") == `"component"` {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	_, _ = w.Write([]byte("/*tk-compiled:script*/\nwindow.SheetBar = function SheetBar() {}"))
	return nil
}

func TestStoreComponentFetchByViewer(t *testing.T) {
	ctx := context.Background()
	r := newSpaceRig(t, true)
	r.svc.UseView(&componentView{versionsView{fakeLibrary: fakeLibrary{heads: map[string]int64{"plan": 5}}}})
	r.svc.files = newFileKeyer([]byte("unit-test"))
	if _, err := r.svc.registerCreated(ctx, r.owner, "plan", r.ownerU.Email); err != nil {
		t.Fatal(err)
	}
	if err := r.svc.write(ctx, r.owner, func(tx *txn) error {
		if err := tx.setTeam("plan", r.ownerU.Email, levelNone); err != nil {
			return err
		}
		return tx.grant("plan", r.ownerU.Email, r.mateU.Email, roleView, ttl{none: true}, false)
	}); err != nil {
		t.Fatal(err)
	}
	key := r.svc.files.mint(r.mateU.ID, "plan", r.svc.now())
	prefix := "k/" + key + "/"
	asset := "f/components/SheetBar.jsx?tkc=1"
	read := func(who store.User, path, origin, mode, tag, dest string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/m/"+r.mate.ID+"/api/platform/design/store/plan/"+path, nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Sec-Fetch-Mode", mode)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		req.Header.Set("Sec-Fetch-Dest", dest)
		if tag != "" {
			req.Header.Set("If-None-Match", tag)
		}
		w := httptest.NewRecorder()
		if !r.svc.ServeMachine(w, req, who, r.mate) {
			t.Fatalf("unhandled: %s", path)
		}
		return w
	}
	for _, path := range []string{prefix + asset, prefix + "v/3/" + asset} {
		for _, tag := range []string{"", `"component"`} {
			w := read(r.mateU, path, "null", "cors", tag, "empty")
			want := http.StatusOK
			if tag != "" {
				want = http.StatusNotModified
			}
			if w.Code != want || w.Header().Get("Access-Control-Allow-Origin") != "null" ||
				w.Header().Get("Access-Control-Allow-Credentials") != "" || !strings.Contains(w.Header().Get("Vary"), "Origin") {
				t.Fatalf("viewer component (conditional %q): %d %v", tag, w.Code, w.Header())
			}
			if tag == "" && !strings.Contains(w.Body.String(), "window.SheetBar") {
				t.Fatal("missing component")
			}
			if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") || strings.Contains(csp, "allow-same-origin") {
				t.Fatalf("sandbox = %q", csp)
			}
		}
	}
	for _, board := range []string{prefix + "f/Badge.dc.html", prefix + "v/3/f/Badge.dc.html"} {
		for _, tag := range []string{"", `"badge"`} {
			w := read(r.mateU, board, "null", "cors", tag, "empty")
			want := http.StatusOK
			if tag != "" {
				want = http.StatusNotModified
			}
			if w.Code != want || w.Header().Get("Access-Control-Allow-Origin") != "null" ||
				w.Header().Get("Access-Control-Allow-Credentials") != "" || !strings.Contains(strings.Join(w.Header().Values("Vary"), ","), "Sec-Fetch-Dest") {
				t.Fatalf("viewer sibling (conditional %q): %d %v", tag, w.Code, w.Header())
			}
			if tag == "" && !strings.Contains(w.Body.String(), "<strong>Order ready</strong>") {
				t.Fatal("missing sibling template")
			}
		}
	}
	for _, c := range []struct {
		path, origin, mode string
		code               int
	}{
		{asset, "null", "cors", 200},
		{prefix + asset, "https://example.test", "cors", 200},
		{prefix + asset, "null", "no-cors", 200},
		{prefix + "f/components/SheetBar.jsx", "null", "cors", 200},
		{prefix + "f/Home.dc.html?tkc=1", "null", "cors", 200},
		{prefix + "f/Badge.dc.html", "null", "navigate", 200},
		{prefix + "f/other.html", "null", "cors", 200},
		{"f/Badge.dc.html", "null", "cors", 200},
		{prefix + "f/Badge.dc.html", "https://example.test", "cors", 200},
		{"head", "null", "cors", 200},
		{prefix + "v/3/index.json", "null", "cors", 200},
		{prefix + "f/components/Missing.jsx?tkc=1", "null", "cors", 404},
	} {
		w := read(r.mateU, c.path, c.origin, c.mode, "", "empty")
		if w.Code != c.code || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s (%s %s): %d, CORS %q", c.path, c.origin, c.mode, w.Code, w.Header().Get("Access-Control-Allow-Origin"))
		}
	}
	t.Run("Chromium reads the project component from the opaque frame", func(t *testing.T) {
		bin := os.Getenv("RUNTIME_DESIGN_CHROME")
		if bin == "" {
			t.Skip("set RUNTIME_DESIGN_CHROME to run in a browser")
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/" {
				w.Header().Set("Content-Type", "text/html")
				fmt.Fprintf(w, `<!doctype html><body><output>waiting</output><script>window.onmessage = e => { if (e.origin === "null") document.querySelector("output").textContent = e.data }</script><iframe sandbox="allow-scripts" src="/m/%s/api/platform/design/store/plan/%sf/Home.dc.html"></iframe></body>`, r.mate.ID, prefix)
				return
			}
			if !r.svc.ServeMachine(w, req, r.mateU, r.mate) {
				http.NotFound(w, req)
			}
		}))
		defer srv.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, "--headless", "--no-first-run", "--disable-background-networking", "--user-data-dir="+t.TempDir(), "--dump-dom", "--virtual-time-budget=8000", srv.URL)
		dom, err := cmd.Output()
		if err != nil {
			t.Fatalf("headless browser: %v", err)
		}
		if !strings.Contains(string(dom), "<output>rendered</output>") {
			t.Fatal("the opaque frame could not read its component")
		}
	})
	if err := r.svc.write(ctx, r.owner, func(tx *txn) error { return tx.revoke("plan", r.ownerU.Email, r.mateU.Email, false) }); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{asset, "f/Badge.dc.html", "v/3/f/Badge.dc.html"} {
		w := read(r.mateU, prefix+path, "null", "cors", "", "empty")
		if w.Code != http.StatusNotFound || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("revoked read: %d %v", w.Code, w.Header())
		}
	}
}
