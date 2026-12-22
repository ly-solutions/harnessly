package hlcli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestDesignExportAsksForThePageAndPrintsItsFile(t *testing.T) {
	var last seen
	env := previewServer(t, `{"job":{"id":"j1","state":"done"},"path":"/tmp/harnessly-delivered/export-j1/Оплата.html"}`, &last)
	r := runWith(t, t.TempDir(), env, "", "design", "export", "shop", "Оплата", "--no-deliver")
	if r.code != 0 || !strings.Contains(r.out, "/tmp/harnessly-delivered/export-j1/Оплата.html") {
		t.Fatalf("%+v", r)
	}
	if last.method != "POST" || last.path != "/api/cli/design/export" {
		t.Fatalf("sent %+v", last)
	}
	if b := last.body; b["format"] != "html" || b["page"] != "Оплата" || b["project"] != "shop" {
		t.Fatalf("body %v", last.body)
	}
	r = runWith(t, t.TempDir(), env, "", "design", "export", "shop", "--zip", "--no-deliver")
	if b := last.body; r.code != 0 || b["format"] != "zip" {
		t.Fatalf("%+v %v", r, last.body)
	}
	// A page with --zip, or html without a page, is a mistake.
	if r := runWith(t, t.TempDir(), env, "", "design", "export", "shop"); r.code == 0 {
		t.Fatal("no page took")
	}
}

func TestDesignExportSaysWhatTheFileGoesWithout(t *testing.T) {
	var last seen
	env := previewServer(t, `{"job":{"id":"j1","state":"done","note":"«Home» lacks: a.png"},"path":"/tmp/x/Home.html"}`, &last)
	r := runWith(t, t.TempDir(), env, "", "design", "export", "shop", "Home", "--no-deliver")
	if r.code != 0 || r.out != "/tmp/x/Home.html\n" || !strings.Contains(r.errs, "a.png") {
		t.Fatalf("%+v", r)
	}
}

// A runtime whose export is at its fourth slide until it is stopped; a shared one goes on for somebody else.
func exportingServer(t *testing.T, shared bool) (env map[string]string, canceled *atomic.Int32) {
	t.Helper()
	canceled = &atomic.Int32{}
	var started atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["cancel"] == true {
			if r.URL.Path != "/api/cli/design/export" || body["project"] != "shop" || body["job"] != "j1" {
				t.Errorf("cancel: %s %v", r.URL.Path, body)
			}
			canceled.Add(1)
			if waiter, _ := body["waiter"].(string); waiter != "" {
				if waiter != started.Load() {
					t.Errorf("left as %q, waited as %q", waiter, started.Load())
				}
				if shared {
					_, _ = w.Write([]byte(`{"job":{"id":"j1","state":"running"}}`))
					return
				}
			}
			_, _ = w.Write([]byte(`{"job":{"id":"j1","state":"failed","error":"stopped","canceled":true}}`))
			return
		}
		if waiter, _ := body["waiter"].(string); r.Method == http.MethodPost {
			started.Store(waiter)
		} else if got := r.URL.Query().Get("waiter"); got == "" || got != started.Load() {
			t.Errorf("asked as %q, waits as %q", got, started.Load())
		}
		_, _ = w.Write([]byte(`{"job":{"id":"j1","state":"running","slide":4,"slides":35}}`))
	}))
	t.Cleanup(server.Close)
	return map[string]string{"HARNESSLY_URL": server.URL, "HARNESSLY_CLI_TOKEN": "fixture"}, canceled
}

func TestDesignExportCancels(t *testing.T) {
	env, canceled := exportingServer(t, false)
	r := runWith(t, t.TempDir(), env, "", "design", "export", "shop", "--cancel", "j1")
	if r.code != 0 || !strings.Contains(r.out, "export j1 is stopped") || canceled.Load() != 1 {
		t.Fatalf("%+v, %d canceled", r, canceled.Load())
	}
	// The wait of the command has an end, and the export ends with it.
	poll, wait := exportPoll, exportWait
	exportPoll, exportWait = 5*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { exportPoll, exportWait = poll, wait })
	r = runWith(t, t.TempDir(), env, "", "design", "export", "shop", "Home", "--no-deliver")
	if r.code == 0 || canceled.Load() != 2 || !strings.Contains(r.errs, "slide 4 of 35") || !strings.Contains(r.errs, "--cancel j1") {
		t.Fatalf("%+v, %d canceled", r, canceled.Load())
	}
	// One that had ended is not said to be stopped.
	var last seen
	done := previewServer(t, `{"job":{"id":"j1","state":"done"}}`, &last)
	if r = runWith(t, t.TempDir(), done, "", "design", "export", "shop", "--cancel", "j1"); r.code == 0 {
		t.Fatalf("%+v", r)
	}
}

func TestDesignExportLeavesASharedExport(t *testing.T) {
	poll := exportPoll
	exportPoll = 5 * time.Millisecond
	t.Cleanup(func() { exportPoll = poll })
	// Its own handler first, so that a signal that comes early does not end the test.
	keep := make(chan os.Signal, 1)
	signal.Notify(keep, syscall.SIGTERM)
	t.Cleanup(func() { signal.Stop(keep) })
	for shared, want := range map[bool]string{true: "goes on", false: "is stopped"} {
		env, canceled := exportingServer(t, shared)
		done := make(chan struct{})
		pressed := make(chan struct{})
		go func() {
			defer close(pressed)
			for {
				select {
				case <-done:
					return
				case <-time.After(50 * time.Millisecond):
					_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
				}
			}
		}()
		r := runWith(t, t.TempDir(), env, "", "design", "export", "shop", "Home", "--no-deliver")
		close(done)
		<-pressed
		if r.code == 0 || canceled.Load() != 1 || !strings.Contains(r.errs, want) {
			t.Errorf("shared %v: %+v, %d canceled", shared, r, canceled.Load())
		}
	}
}
