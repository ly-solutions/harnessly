package renderworker

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/design"
)

func bundleOf(t *testing.T, names ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, n := range names {
		if err := tw.WriteHeader(&tar.Header{Name: n, Mode: 0o600, Size: 2, Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte("hi"))
	}
	_ = tw.Close()
	_ = gz.Close()
	return b.Bytes()
}

// A project's copy lays out under the worker's folder only: the project and its kit, nothing else.
func TestUnpackKeepsTheCopyInItsFolder(t *testing.T) {
	dir := t.TempDir()
	if err := unpack(bytes.NewReader(bundleOf(t, "library/p1/index.html", "kits/k/kit.css")), dir, "p1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "kits", "k", "kit.css")); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"../x", "library/p1/../../x", "/etc/x", "library/p2/a.html", "other/a"} {
		if err := unpack(bytes.NewReader(bundleOf(t, "library/p1/index.html", bad)), t.TempDir(), "p1"); err == nil {
			t.Fatalf("%q was laid out", bad)
		}
	}
	if err := unpack(bytes.NewReader(bundleOf(t, "kits/k/kit.css")), t.TempDir(), "p1"); err == nil {
		t.Fatal("a copy without the project was taken")
	}
	// The check's folder goes back as a gzipped tar of its files.
	out := filepath.Join(t.TempDir(), "c.tar.gz")
	if err := packDir(filepath.Join(dir, "library", "p1"), out); err != nil {
		t.Fatal(err)
	}
	f, _ := os.Open(out)
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	h, err := tar.NewReader(gz).Next()
	if err != nil || h.Name != "index.html" {
		t.Fatalf("packed: %+v %v", h, err)
	}
}

// exportHub gives one export job of format and keeps what the worker says of it; told answers its progress.
type exportHub struct {
	*httptest.Server
	mu       sync.Mutex
	progress []string
	done     []*http.Request
}

func newExportHub(t *testing.T, format string, told int) *exportHub {
	t.Helper()
	h := &exportHub{}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		switch r.URL.Path {
		case claimPath:
			_, _ = io.WriteString(w, `{"id":"j1","project":"p1","board":"`+format+`\n\n","kind":"export","rev":3}`)
		case bundlePath:
			_, _ = w.Write(bundleOf(t, "library/p1/index.html"))
		case progressPath:
			h.progress = append(h.progress, r.URL.RawQuery)
			w.WriteHeader(told)
		case donePath:
			h.done = append(h.done, r)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(h.Close)
	return h
}

func (h *exportHub) once(t *testing.T) {
	t.Helper()
	poll := workPoll
	workPoll = 5 * time.Millisecond
	defer func() { workPoll = poll }()
	w := &Worker{Hub: h.URL, Token: "tok", Shoot: &fakeShooter{}, Client: h.Client(), Log: slog.New(slog.DiscardHandler)}
	if ok, err := w.Once(t.Context()); !ok || err != nil {
		t.Fatalf("once: %v %v", ok, err)
	}
}

func TestWorkerStopsAnExportThePersonStopped(t *testing.T) {
	ended := make(chan error, 1)
	design.RegisterDeckExporter("test-endless", design.DeckExporter{Ext: "bin", Run: func(ctx context.Context, run design.DeckExportRun) error {
		run.At(4, 35)
		select {
		case <-ctx.Done():
		case <-time.After(time.Minute):
		}
		ended <- ctx.Err()
		return ctx.Err()
	}})
	h := newExportHub(t, "test-endless", http.StatusConflict)
	h.once(t)
	select {
	case err := <-ended:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("the export ended by itself: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the export goes on after it was stopped")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.progress) != 1 || h.progress[0] != "id=j1&slide=4&slides=35" || len(h.done) != 0 {
		t.Errorf("progress %q, %d answers", h.progress, len(h.done))
	}
}

// A hub older than the worker has no route for the slide: the export runs as before.
func TestWorkerExportsForAnOlderHub(t *testing.T) {
	design.RegisterDeckExporter("test-short", design.DeckExporter{Ext: "bin", Run: func(_ context.Context, run design.DeckExportRun) error {
		run.Note("слайды вошли картинками")
		run.At(1, 2)
		time.Sleep(100 * time.Millisecond)
		run.At(2, 2)
		time.Sleep(100 * time.Millisecond)
		return os.WriteFile(run.Out, []byte("file"), 0o600)
	}})
	h := newExportHub(t, "test-short", http.StatusNotFound)
	h.once(t)
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.progress) != 2 || len(h.done) != 1 || h.done[0].URL.Query().Has("error") {
		t.Fatalf("progress %q, answers %v", h.progress, h.done)
	}
	// What the file goes without goes along.
	if note, err := base64.StdEncoding.DecodeString(h.done[0].Header.Get("X-Render-Note")); err != nil || !strings.Contains(string(note), "слайды вошли картинками") {
		t.Errorf("note %q: %v", note, err)
	}
}
