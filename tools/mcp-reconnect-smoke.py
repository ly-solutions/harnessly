"""Probe a prebuilt CLI against a disposable loopback MCP endpoint.

Run from the checkout with Python 3 and the path to the CLI. This never starts
a model, uses the user's runtime, or requires actual account credentials.
Exit 0 means the CLI recovered. Exit 1 means the trace did not match.
"""

import argparse
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
from pathlib import Path
import subprocess
import tempfile
import threading


ROUTE = "/api/cli/mcp-proxy/example"
VERSION = "2025-06-18"


def request(method, ident=None, **params):
    message = {"jsonrpc": "2.0", "method": method, "params": params}
    if ident is not None:
        message["id"] = ident
    return json.dumps(message) + "\n"


def probe(binary):
    trace = []
    starts = 0

    class Endpoint(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def do_POST(self):
            nonlocal starts
            if self.path != ROUTE:
                self.send_error(404)
                return
            body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            method = body["method"]
            session = self.headers.get("Mcp-Session-Id", "")
            cursor = body.get("params", {}).get("cursor", "")
            trace.append((method, session, cursor))
            if method == "initialize":
                starts += 1
                session = "before" if starts == 1 else "after"
                result = {"protocolVersion": VERSION,
                          "capabilities": {"tools": {"listChanged": True}},
                          "serverInfo": {"name": "local-fixture", "version": "1"}}
            elif method == "notifications/initialized":
                self.send_response(202)
                self.end_headers()
                return
            elif method == "tools/list" and session == "before" and len(trace) == 3:
                result = {"tools": [{"name": "old_tool"}], "nextCursor": "old-page"}
            elif method == "tools/list" and session == "after" and not cursor:
                result = {"tools": [{"name": "new_tool"}]}
            else:
                # The action's outcome is unknown. All further requests using
                # that session ID fail identically. Do not retry the action.
                self.send_response(404)
                self.end_headers()
                return
            payload = json.dumps({"jsonrpc": "2.0", "id": body["id"], "result": result})
            payload = payload.replace("&", r"\u0026").replace("<", r"\u003c").replace(">", r"\u003e")
            self.send_response(200)
            self.send_header("Mcp-Session-Id", session)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(payload.encode())

    stdin = "".join([
        request("initialize", "hello&<1>", protocolVersion=VERSION,
                capabilities={}, clientInfo={"name": "probe", "version": "1"}),
        request("notifications/initialized"),
        request("tools/list", "first"),
        request("tools/call", "action", name="old_tool", arguments={}),
        request("tools/list", "page", cursor="old-page"),
        request("tools/list", "list&<2>"),
    ])
    with tempfile.TemporaryDirectory(dir=Path.cwd()) as home, HTTPServer(("127.0.0.1", 0), Endpoint) as server:
        marker = Path(home) / "fixture"
        marker.write_text("local-fixture")
        env = {
            "HOME": home, "HARNESSLY_DATA_DIR": home,
            "HARNESSLY_CLI_TOKEN_FILE": str(marker),
            "HARNESSLY_URL": f"http://127.0.0.1:{server.server_port}",
            "HARNESSLY_SESSION": "fixture",
            "HARNESSLY_ANTIGRAVITY_CONVERSATION": "fixture",
            "HARNESSLY_ANTIGRAVITY_GENERATION": "fixture",
        }
        worker = threading.Thread(target=server.serve_forever, args=(0.05,))
        worker.start()
        try:
            run = subprocess.run([binary, "antigravity-mcp", "--path", ROUTE],
                                 cwd=home, env=env, input=stdin, text=True,
                                 timeout=5, capture_output=True, check=False)
        finally:
            server.shutdown()
            worker.join()
    replies = [json.loads(line) for line in run.stdout.splitlines()]
    by_id = {m["id"]: m for m in replies if "id" in m}
    notices = sum(m.get("method") == "notifications/tools/list_changed" for m in replies)
    fresh = by_id.get("list&<2>", {}).get("result", {}).get("tools") == [{"name": "new_tool"}]
    expected = [
        ("initialize", "", ""), ("notifications/initialized", "before", ""),
        ("tools/list", "before", ""), ("tools/call", "before", ""),
        ("initialize", "", ""), ("notifications/initialized", "after", ""),
        ("tools/list", "after", ""),
    ]
    clean = (run.returncode == 0 and trace == expected and notices == 1 and fresh
             and len(replies) == 6 and list(by_id) == ["hello&<1>", "first", "action", "page", "list&<2>"]
             and "error" in by_id["action"] and "error" in by_id["page"])
    print(json.dumps({"cli_exit": run.returncode, "requests": trace, "list_changed": notices,
                      "fresh": fresh, "recovered": clean}))
    return 0 if clean else 1


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    raise SystemExit(probe(parser.parse_args().binary.resolve(strict=True)))
