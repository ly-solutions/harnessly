package preview

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
)

// Only the static script is shared. Its injection tag, origin, slot and DevTools settings
// remain in each document. Keep at most the two encodings of the current file per proxy.
type bridgeAsset struct {
	mu     sync.Mutex
	sum    [sha256.Size]byte
	packed map[string][]byte
}

func (b *bridgeAsset) variant(script []byte, coding string) ([]byte, string, string) {
	sum := sha256.Sum256(script)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.packed == nil || b.sum != sum {
		b.sum = sum
		b.packed = make(map[string][]byte)
	}
	if coding != "" {
		packed, known := b.packed[coding]
		if !known {
			var buf bytes.Buffer
			var w io.WriteCloser
			if coding == "br" {
				w = brotli.NewWriterLevel(&buf, 5)
			} else {
				w = gzip.NewWriter(&buf)
			}
			_, err := w.Write(script)
			if w.Close() == nil && err == nil && buf.Len() < len(script) {
				packed = buf.Bytes()
			}
			b.packed[coding] = packed
		}
		if packed != nil {
			script = packed
		} else {
			coding = ""
		}
	}
	tag := `"bridge-` + base64.RawURLEncoding.EncodeToString(sum[:]) + "-" + coding + `"`
	return script, coding, tag
}

func (b *bridgeAsset) serveVariant(w http.ResponseWriter, r *http.Request, script []byte) ([]byte, bool) {
	if len(script) < minCompressBytes || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return script, false
	}
	h := w.Header()
	coding := outgoingCoding(strings.Join(r.Header.Values("Accept-Encoding"), ","))
	body, coding, tag := b.variant(script, coding)
	h.Set("Vary", withVary(h.Get("Vary"), "Accept-Encoding"))
	h.Set("ETag", tag)
	if coding != "" {
		h.Set("Content-Encoding", coding)
	}
	for _, match := range entityTags(strings.Join(r.Header.Values("If-None-Match"), ",")) {
		if match == "*" || match == tag {
			w.WriteHeader(http.StatusNotModified)
			return nil, true
		}
	}
	return body, false
}
