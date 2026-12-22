package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/design"
	"github.com/ly-solutions/harnessly/internal/design/ownengine"
)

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
