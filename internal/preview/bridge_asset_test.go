package preview

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBridgeNegotiatesAndRevalidates(t *testing.T) {
	script := bytes.Repeat([]byte("window.bridge = function() { return 'ready'; };\n"), 1800)
	p := New(Config{Bridge: func() ([]byte, bool) { return script, true }})
	get := func(method, codings, tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, BridgePath, nil)
		r.Header.Set("Accept-Encoding", codings)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		p.serveBridge(&trackedWriter{ResponseWriter: w}, r, false)
		return w
	}
	plain := get("GET", "br;q=0, gzip;q=0", "")
	if plain.Header().Get("Content-Encoding") != "" || !bytes.Equal(plain.Body.Bytes(), script) {
		t.Fatal("identity changed")
	}
	for _, c := range []string{"br", "gzip"} {
		encoded := get("GET", c, plain.Header().Get("ETag"))
		h := encoded.Header()
		if encoded.Code != 200 || h.Get("Content-Encoding") != c || h.Get("Vary") != "Accept-Encoding" || encoded.Body.Len() >= len(script) {
			t.Fatalf("%s: %d %v", c, encoded.Code, h)
		}
		dec, err := decoderFor(c, encoded.Body)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(dec)
		if err != nil || !bytes.Equal(raw, script) {
			t.Fatalf("%s did not unpack", c)
		}
		head := get("HEAD", c, "")
		if head.Body.Len() != 0 || head.Header().Get("Content-Length") != h.Get("Content-Length") {
			t.Fatal("wrong HEAD")
		}
		tag := h.Get("ETag")
		if held := get("GET", c, "W/"+tag); tag == "" || held.Code != http.StatusNotModified || held.Body.Len() != 0 {
			t.Fatal("not revalidated")
		}
		script = append(script, ';')
		if next := get("GET", c, tag); next.Code != http.StatusOK || next.Header().Get("ETag") == tag {
			t.Fatal("served a stale bridge")
		}
	}
}
