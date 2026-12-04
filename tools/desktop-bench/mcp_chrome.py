#!/usr/bin/env python3
"""Drive the runtime's chrome_* tools over its MCP route, as an agent does: open a page, find a button in the
snapshot, click it, read the page's answer. Exit 0 only when the click changed the page (HRN-1897, stage 0)."""
import argparse
import base64
import json
import re
import sys
import time
import urllib.request

ap = argparse.ArgumentParser()
ap.add_argument("--mcp", required=True, help="the MCP address: the runtime's /api/cli/preview/mcp or cdphost's /mcp")
ap.add_argument("--token", help="file with the runtime's cli-token")
ap.add_argument("--page", required=True, help="the page to click on")
ap.add_argument("--out", help="JSON report")
ap.add_argument("--device", help="paired desktop ID; omit to drive the VM browser")
ap.add_argument("--conformance", action="store_true", help="check the shared Chrome tool contract beyond click timing")
ap.add_argument("--test-chat", help="chat header for the contract test's in-process MCP server")
a = ap.parse_args()
token = open(a.token).read().strip() if a.token else ""
url = a.mcp
seq = 0


def rpc(method, params=None):
    global seq
    seq += 1
    body = json.dumps({"jsonrpc": "2.0", "id": seq, "method": method, "params": params or {}}).encode()
    req = urllib.request.Request(url, body, {"Content-Type": "application/json", "Accept": "application/json, text/event-stream",
                                             **({"x-cli-token": token} if token else {}),
                                             **({"X-Test-Chat": a.test_chat} if a.test_chat else {})})
    with urllib.request.urlopen(req, timeout=120) as r:
        raw = r.read().decode()
    if raw.startswith("event:") or raw.startswith("data:"):
        raw = "\n".join(l[5:] for l in raw.splitlines() if l.startswith("data:"))
    out = json.loads(raw)
    if out.get("error"):
        raise SystemExit(f"{method}: {out['error']}")
    return out["result"]


def tool(name, **args):
    if a.device:
        args["device"] = a.device
    t = time.monotonic()
    r = rpc("tools/call", {"name": name, "arguments": args})
    text = "".join(c.get("text", "") for c in r.get("content", []) if c.get("type") == "text")
    ms = round((time.monotonic() - t) * 1000)
    print(f"{name} {json.dumps(args)} -> {ms} ms, error={bool(r.get('isError'))}\n{text[:600]}\n", flush=True)
    if r.get("isError"):
        raise SystemExit(f"{name} failed: {text}")
    return r, text, ms


def call(name, **args):
    _, text, ms = tool(name, **args)
    return text, ms


def reference(snapshot, label):
    return next((m.group(1) for line in snapshot.splitlines() if label in line and (m := re.search(r"\[(e\d+)\]", line))), None)


def wait_for_text(name, text):
    end = time.monotonic() + 10
    while time.monotonic() < end:
        result, _ = call(name)
        if text in result:
            return True
        time.sleep(0.25)
    return False


rpc("initialize", {"protocolVersion": "2025-03-26", "capabilities": {}, "clientInfo": {"name": "desktop-bench", "version": "0"}})
report = {}
_, report["open_ms"] = call("chrome_open", url=a.page)
snap, report["snapshot_ms"] = call("chrome_snapshot", interactive_only=True)
ref = reference(snap, "Press me")
if not ref:
    raise SystemExit("no button in the snapshot")
_, report["click_ms"] = call("chrome_click", id=ref)
started = time.monotonic()
report["clicked"] = wait_for_text("chrome_snapshot", "Clicked by the agent")
report["wait_ms"] = round((time.monotonic() - started) * 1000)
if a.conformance:
    if not report["clicked"]:
        raise SystemExit("The click did not change the page")
    snapshot, _ = call("chrome_snapshot", interactive_only=True)
    field = reference(snapshot, "Input for browser contract")
    if not field:
        raise SystemExit("The snapshot omitted the named input")
    call("chrome_type", id=field, text="typed in the shared browser contract")
    if not wait_for_text("chrome_snapshot", "typed in the shared browser contract"):
        raise SystemExit("The input did not update the page")
    image, _, _ = tool("chrome_screenshot")
    images = [item for item in image.get("content", []) if item.get("type") == "image"]
    if not any(item.get("mimeType") in ["image/jpeg", "image/png"] and len(base64.b64decode(item["data"], validate=True)) > 100 for item in images):
        raise SystemExit("The screenshot did not include image bytes")
    if not wait_for_text("chrome_console", "desktop-browser-contract-click"):
        raise SystemExit("The console omitted the page's click message")
    if not wait_for_text("chrome_network", "contract-ping=1"):
        raise SystemExit("The network log omitted the page's request")
    report["conformance"] = "passed"
if a.out:
    json.dump(report, open(a.out, "w"), indent=2)
print(json.dumps(report))
sys.exit(0 if report["clicked"] else 1)
