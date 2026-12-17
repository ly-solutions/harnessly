package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/design"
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
		if len(r.Boards) != 2 {
			t.Fatal(r.Boards)
		}
		for _, b := range r.Boards {
			if len(b.Shots) != 2 {
				t.Fatal(b)
			}
			for _, s := range b.Shots {
				if s.Screenshot == nil || (b.Title == "Storage") != strings.Contains(strings.Join(s.Errors, " "), "localStorage") || (b.Title == "Sandbox" && (len(s.Errors) != 0 || len(s.FailedRequests) != 0)) {
					t.Errorf("%s: %+v", b.Title, s)
				}
			}
		}
		return
	}
	t.Fatal("check timed out")
}
