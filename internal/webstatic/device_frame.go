package webstatic

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
)

// DeviceFramePath is served by the UI host, not by the machine proxy. The destination is a fragment so it is never
// part of the request to the server. Only this fixed document may frame external sites; the app shell keeps its CSP.
const DeviceFramePath = "/__hl/device-frame.html"

const deviceFrameScript = `(() => {
  try {
    const address = decodeURIComponent(location.hash.slice(1));
    const url = new URL(address);
    if ((url.protocol !== 'https:' && url.protocol !== 'http:') || url.username || url.password) return;
    const frame = document.createElement('iframe');
    frame.title = url.host;
    frame.setAttribute('sandbox', 'allow-forms allow-scripts');
    frame.referrerPolicy = 'no-referrer';
    frame.src = address;
    document.body.append(frame);
  } catch {}
})();`

const deviceFrameHTML = `<!doctype html><html><head><meta charset="utf-8"><title>Website</title>
<style>html,body,iframe{margin:0;width:100%;height:100%;border:0;display:block}</style>
</head><body><script>` + deviceFrameScript + `</script></body></html>`

var deviceFramePolicy = func() string {
	sum := sha256.Sum256([]byte(deviceFrameScript))
	return "default-src 'none'; script-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) +
		"'; style-src 'unsafe-inline'; frame-src https: http:; frame-ancestors 'self'; base-uri 'none'; sandbox allow-forms allow-scripts"
}()

func ServeDeviceFrame(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", deviceFramePolicy)
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "SAMEORIGIN")
	h.Set("Cache-Control", "no-store")
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(deviceFrameHTML))
	}
}
