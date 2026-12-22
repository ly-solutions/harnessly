package main

import (
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/design"
	"github.com/ly-solutions/harnessly/internal/design/ownengine"
)

// A board draws itself with the engine, which asks for React at the root of the site while the page runs.
func TestDesignCheckServesTheEngine(t *testing.T) {
	root := t.TempDir()
	lib := design.New(design.Config{DataDir: t.TempDir(), LibraryDir: root, Offline: true, Texts: design.Texts{Tag: "test-design", CLI: "acme"}})
	defer lib.StopWatching()
	defer lib.StopServer()
	if err := os.MkdirAll(filepath.Join(root, "demo", design.ProjectDirname), 0o755); err != nil {
		t.Fatal(err)
	}
	// A slide's title is its file's name, and "7 %" is a usual title.
	board := "From 18 % to 7 %.dc.html"
	if err := os.WriteFile(filepath.Join(root, "demo", design.ProjectDirname, board), []byte("<!doctype html><title>x</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	port, err := lib.EnsureServer()
	if err != nil {
		t.Fatal(err)
	}
	base, stop, err := designCheckPreview(port)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	for _, at := range []string{"http://127.0.0.1:" + strconv.Itoa(port), base} {
		res, err := http.Get(at + "/a/demo/p/" + url.PathEscape(board))
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Errorf("a board with a percent sign at %s: %d", at, res.StatusCode)
		}
	}
	site, _, _ := strings.Cut(base, "/m/check/")
	for _, at := range []string{site, base} {
		res, err := http.Get(at + "/__vendor/react@18.3.1.js")
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Errorf("React at %s: %d", at, res.StatusCode)
		}
	}
}

func TestDesignCheckPathSandbox(t *testing.T) {
	if testing.Short() {
		t.Skip("uses Chrome")
	}
	chrome, err := exec.LookPath("google-chrome")
	if err != nil {
		t.Skip("no Chrome")
	}
	root := t.TempDir()
	lib := design.New(design.Config{DataDir: t.TempDir(), LibraryDir: root, Offline: true, Chrome: chrome, CheckPreview: designCheckPreview, Texts: design.Texts{Tag: "test-design", CLI: "acme"}})
	defer lib.StopWatching()
	defer lib.StopServer()
	project := filepath.Join(root, "demo", design.ProjectDirname)
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	for name, script := range map[string]string{
		"Sandbox": "if (window.origin !== 'null' || !location.href.includes('/m/check/__pv/')) throw Error('missing sandbox')",
		"Storage": "localStorage.getItem('theme')",
	} {
		if err := os.WriteFile(filepath.Join(project, name+".dc.html"), []byte("<html><body><h1>Test board</h1><script>"+script+"</script></body></html>"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	// A board on the engine: React and ReactDOM come from the library's /__vendor/, at root-absolute addresses the
	// engine sets at run time. The checker's page has no bridge to put the slot's prefix before them.
	if err := os.WriteFile(filepath.Join(project, design.EngineFile), []byte(ownengine.Script), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "Engine.dc.html"), []byte(`<!doctype html><html><head><meta charset="utf-8"><script src="./support.js"></script></head><body><x-dc><div style="padding:40px;font-size:40px">Engine board</div></x-dc></body></html>`), 0644); err != nil {
		t.Fatal(err)
	}
	if lib.StartCheck("demo", nil) == nil {
		t.Fatal("check did not start")
	}
	for end := time.Now().Add(90 * time.Second); time.Now().Before(end); time.Sleep(250 * time.Millisecond) {
		_, r := lib.ReadCheckReport("demo")
		if r == nil || r.FinishedAt == nil {
			continue
		}
		if r.Failure != nil {
			t.Fatal(*r.Failure)
		}
		if len(r.Boards) != 3 {
			t.Fatal(r.Boards)
		}
		for _, b := range r.Boards {
			if len(b.Shots) != 2 {
				t.Fatal(b)
			}
			for _, s := range b.Shots {
				if s.Screenshot == nil || (b.Title == "Storage") != strings.Contains(strings.Join(s.Errors, " "), "localStorage") || (b.Title != "Storage" && (len(s.Errors) != 0 || len(s.FailedRequests) != 0 || s.Status != "ok")) {
					t.Errorf("%s: %+v", b.Title, s)
				}
			}
		}
		return
	}
	t.Fatal("check timed out")
}
