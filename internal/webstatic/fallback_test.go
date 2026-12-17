package webstatic

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
)

type memBlobs struct {
	mu   sync.Mutex
	data map[string][]byte
	puts int
}

func (m *memBlobs) Has(_ context.Context, hash string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.data[hash]
	return ok, nil
}

func (m *memBlobs) Put(_ context.Context, hash string, r io.Reader, size int64) error {
	raw, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if int64(len(raw)) != size {
		return errors.New("size mismatch")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data == nil {
		m.data = map[string][]byte{}
	}
	m.data[hash] = raw
	m.puts++
	return nil
}

func (m *memBlobs) Open(_ context.Context, hash string) (io.ReadCloser, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, ok := m.data[hash]
	if !ok {
		return nil, 0, errors.New("not found")
	}
	return io.NopCloser(bytes.NewReader(raw)), int64(len(raw)), nil
}

func TestFallbackPublishAndServeAcrossBuilds(t *testing.T) {
	store := &memBlobs{}
	v1 := fstest.MapFS{
		"index.html":            {Data: []byte("<html>v1</html>")},
		"assets/app-OLD123.js":  {Data: []byte("console.log('v1');" + strings.Repeat(" ", 1500))},
		"assets/app-OLD123.css": {Data: []byte("body{color:#fff}")},
	}

	fb1 := NewFallback(store)
	if err := fb1.Publish(context.Background(), "hub", v1); err != nil {
		t.Fatalf("publish v1: %v", err)
	}
	firstPuts := store.puts
	if firstPuts != 3 { // 2 assets + 1 manifest marker
		t.Fatalf("expected 3 puts on first publish, got %d", firstPuts)
	}
	// A second replica of v1 skips every upload via the manifest marker.
	if err := fb1.Publish(context.Background(), "hub", v1); err != nil {
		t.Fatalf("publish v1 again: %v", err)
	}
	if store.puts != firstPuts {
		t.Fatalf("expected second publish of identical build to do 0 puts, got %d", store.puts-firstPuts)
	}

	// A v2 replica without app-OLD123.js in its local FS serves it from the shared store.
	fb2 := NewFallback(store)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/assets/app-OLD123.js", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	if !fb2.Serve(rec, req, "hub", "assets/app-OLD123.js") {
		t.Fatalf("expected fallback to serve v1 asset")
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("unexpected Cache-Control: %q", got)
	}
	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("expected gzip Content-Encoding, got %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("expected nosniff, got %q", got)
	}

	// Non-asset paths are never served from fallback.
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/index.html", nil)
	if fb2.Serve(rec2, req2, "hub", "index.html") {
		t.Fatalf("expected index.html to be rejected by fallback")
	}
}
