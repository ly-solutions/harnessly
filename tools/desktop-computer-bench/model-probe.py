"""Log the Holo2 response and inputs from the disposable Safari test window."""
import base64
import http.server
import json
import sys
import urllib.error
import urllib.request
from pathlib import Path


output = Path(sys.argv[1])
output.mkdir(parents=True, exist_ok=True)


class Probe(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        if self.path != "/v1/chat/completions":
            self.send_error(404)
            return
        length = int(self.headers.get("Content-Length", "0"))
        if length < 1 or length > 8 * 1024 * 1024:
            self.send_error(413)
            return
        request = self.rfile.read(length)
        decoded = json.loads(request)
        image = next(part["image_url"]["url"] for part in decoded["messages"][-1]["content"] if part["type"] == "image_url")
        count = len(list(output.glob("*.jpg"))) + 1
        (output / f"model-input-{count}.jpg").write_bytes(base64.b64decode(image.split(",", 1)[1]))
        call = urllib.request.Request(
            "http://127.0.0.1:8765/v1/chat/completions", request, {"Content-Type": "application/json"}
        )
        try:
            response = urllib.request.urlopen(call, timeout=40)
        except urllib.error.HTTPError as error:
            response = error
        with response:
            payload = response.read()
            self.send_response(response.status)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(payload)
            body = json.loads(payload)
            message = (body.get("choices") or [{}])[0].get("message") or {}
            print(f"Holo2 fixture response {count}: HTTP {response.status}, content {str(message.get('content'))[:160]}", flush=True)


http.server.HTTPServer(("127.0.0.1", 8766), Probe).serve_forever()
