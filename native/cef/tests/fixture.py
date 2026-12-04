import http.server
import json
import sys
from pathlib import Path


class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        cross = f"http://localhost:{self.server.server_port}"
        if self.path in ("/voice-smoke.js", "/voice-worklet.js"):
            self.send_response(200)
            self.send_header("Content-Type", "text/javascript")
            self.end_headers()
            self.wfile.write(Path(__file__).with_name(self.path[1:]).read_bytes())
            return
        if self.path == "/api/me/devices":
            if self.headers.get("Cookie") != "hl_session=notch_fixture_owner":
                self.send_error(403)
                return
            self.write_json({"devices": [{"id": "dv_notch_fixture"}]})
            return
        if self.path == "/contract-ping":
            self.send_response(204)
            self.end_headers()
            return
        self.send_response(200)
        if self.path == "/cookie":
            self.send_header("Content-Type", "text/plain")
            body = self.headers.get("Cookie", "")
        else:
            self.send_header("Content-Type", "text/html; charset=utf-8")
            self.send_header("Cache-Control", "no-store")
            body = self.page(cross)
        self.end_headers()
        self.wfile.write(body.encode())

    def write_json(self, body):
        body = json.dumps(body).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        if self.headers.get("Cookie") != "hl_session=notch_fixture_owner":
            self.send_error(403)
            return
        length = int(self.headers.get("Content-Length", "0"))
        body = json.loads(self.rfile.read(length))
        if self.path == "/agents/api/v2/cmd/answer?machine=notch-machine":
            expected = {
                "opId": "870fc98e-1b7d-4310-ac99-882127b30d49",
                "conversationId": "tab-notch-fixture",
                "questionId": "q:notch-fixture",
                "answers": [{"i": 0, "choices": [1]}, {"i": 1, "choices": [], "text": "My answer"}],
            }
            if body != expected or not self.headers.get("X-Harnessly-Device"):
                self.send_error(400)
                return
            self.write_json({"r": "accepted"})
        elif self.path == "/api/me/devices/dv_notch_fixture/permission-requests/10000000-0000-4000-8000-000000000001":
            if body == {"decision": "allow"}:
                self.write_json({"state": "allowed"})
            elif body == {"decision": "deny"}:
                self.write_json({"state": "denied"})
            else:
                self.send_error(400)
        else:
            self.send_error(404)

    def page(self, cross):
        match self.path:
            case "/":
                return f"""<!doctype html>
<title>Harnessly test hub</title>
<script src="/voice-smoke.js"></script>
<script>
const frames = window.fixtureState = {{}};
window.fixtureHandshake = typeof window.harnessly;
addEventListener('unhandledrejection', event => {{
  window.fixtureResult = {{error: String(event.reason)}};
}});
function report() {{
  if (frames.same && frames.opaque && frames.cross && frames.protocol) {{
    window.fixtureResult = {{ ...frames, mainIpc: typeof ipc }};
  }}
}}
addEventListener('message', event => {{
  for (const id of ['same', 'opaque', 'cross']) {{
    if (event.source === document.getElementById(id)?.contentWindow) {{
      frames[id] = event.data;
      report();
    }}
  }}
}});
window.harnessly?.ready().then(info => {{
  window.fixtureHandshake = "resolved";
  frames.protocol = info.protocol;
  report();
}}).catch(error => {{ window.fixtureResult = {{error: String(error)}}; }});
</script>
<input id="editor-smoke" aria-label="Hub editor">
<input hidden type="file" data-hl-notch-machine="notch-machine" data-hl-notch-chat="tab-other">
<input hidden type="file" data-hl-notch-machine="notch-machine" data-hl-notch-chat="tab-notch-fixture">
<script>
for (const input of document.querySelectorAll('input[type=file]')) {{
  input.addEventListener('change', () => {{
    const file = input.files?.item(0);
    if (!file || !input.dataset.hlNotchTransfer) return;
    input.dataset.hlNotchReceived = input.dataset.hlNotchTransfer;
    input.value = '';
    file.text().then(text => {{
      window.notchDropEvidence = {{ chat: input.dataset.hlNotchChat, name: file.name, text }};
    }});
  }});
}}
</script>
<iframe id="same" src="/frame"></iframe>
<iframe id="opaque" sandbox="allow-scripts" src="/opaque"></iframe>
<iframe id="cross" src="{cross}/frame"></iframe>
"""
            case "/frame":
                return """<!doctype html><script>
parent.postMessage([typeof harnessly, typeof ipc], '*');
</script>"""
            case "/opaque":
                return """<!doctype html><script>
let blocked = false;
try { void parent.harnessly; } catch (_) { blocked = true; }
parent.postMessage([typeof harnessly, typeof ipc, blocked], '*');
</script>"""
            case "/desktop-browser-contract":
                return (Path(__file__).resolve().parents[3] / "tools/desktop-bench/click-page.html").read_text(encoding="utf-8")
            case "/panel":
                return f"""<!doctype html><title>Panel</title>
<p>Panel fixture</p>
<input aria-label="Browser input" style="position:absolute;left:70px;top:45px;width:160px;height:30px">
<iframe style="margin-top:100px" src="{cross}/oopif"></iframe>
"""
            case "/oopif":
                return "<!doctype html><p>Cross-site frame</p>"
            case _:
                return "<!doctype html><p>Popup fixture</p>"


# Listen on IPv4; localhost falls back to IPv4 and is a distinct Chromium site.
with http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler) as server:
    Path(sys.argv[1]).write_text(f"http://127.0.0.1:{server.server_port}")
    server.serve_forever()
