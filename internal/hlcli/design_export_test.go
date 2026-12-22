package hlcli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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

// A runtime whose export is at its fourth slide until it is stopped.
func exportingServer(t *testing.T) (env map[string]string, canceled *atomic.Int32) {
	t.Helper()
	canceled = &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["cancel"] == true {
			if r.URL.Path != "/api/cli/design/export" || body["project"] != "shop" || body["job"] != "j1" {
				t.Errorf("cancel: %s %v", r.URL.Path, body)
			}
			canceled.Add(1)
			_, _ = w.Write([]byte(`{"job":{"id":"j1","state":"failed","error":"stopped","canceled":true}}`))
			return
		}
		_, _ = w.Write([]byte(`{"job":{"id":"j1","state":"running","slide":4,"slides":35}}`))
	}))
	t.Cleanup(server.Close)
	return map[string]string{"HARNESSLY_URL": server.URL, "HARNESSLY_CLI_TOKEN": "fixture"}, canceled
}

func TestDesignExportCancels(t *testing.T) {
	env, canceled := exportingServer(t)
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
