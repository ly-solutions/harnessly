#!/usr/bin/env python3
"""Drive the runtime's chrome_* tools over its MCP route, as an agent does: open a page, find a button in the
snapshot, click it, read the page's answer. Exit 0 only when the click changed the page (HRN-1897, stage 0)."""
import argparse
import base64
import json
import re
import secrets
import sys
import time
import urllib.error
import urllib.request

ap = argparse.ArgumentParser()
endpoint = ap.add_mutually_exclusive_group(required=True)
endpoint.add_argument("--mcp", help="the test runtime MCP address")
endpoint.add_argument("--fixture-agent", help="path to the isolated test machine's agent.json")
endpoint.add_argument("--stdio", action="store_true", help="exchange JSON-RPC with the native browser smoke process")
ap.add_argument("--conversation", help="fixture conversation ID for a device call")
ap.add_argument("--token", help="file with the runtime's cli-token")
ap.add_argument("--page", required=True, help="the page to click on")
ap.add_argument("--out", help="JSON report")
ap.add_argument("--device", help="paired desktop ID; omit to drive the VM browser")
ap.add_argument("--conformance", action="store_true", help="check the shared Chrome tool contract beyond click timing")
ap.add_argument("--test-chat", help="chat header for the contract test's in-process MCP server")
a = ap.parse_args()
token = open(a.token).read().strip() if a.token else ""
url = a.mcp
output = sys.stderr if a.stdio else sys.stdout
fixture_agent = None
if a.fixture_agent:
    if not a.device or not a.conversation:
        ap.error("--fixture-agent requires --device and --conversation")
    with open(a.fixture_agent, encoding="utf-8") as file:
        fixture_agent = json.load(file)
seq = 0


def fixture_rpc(method, params):
    # The fixture's normal machine agent signs the request and hands it to the real hub.
    # This avoids modifying the runtime's socket-to-conversation authentication for tests.
    if method == "initialize":
        return {}
    if method != "tools/call":
        raise SystemExit("unsupported fixture RPC")
    tool = params["name"]
    arguments = dict(params["arguments"])
    arguments.pop("device", None)
    deadline = int(time.time() * 1000) + 35_000
    payload = {
        "device": a.device,
        "tool": tool,
        "params": arguments,
        "conversationId": a.conversation,
        "deadlineUnixMs": deadline,
        "idempotencyKey": f"{deadline}:{secrets.token_urlsafe(24)}",
    }
    port = int(fixture_agent["port"])
    if not 0 < port < 65536:
        raise SystemExit("invalid fixture agent port")
    req = urllib.request.Request(
        f"http://127.0.0.1:{port}/devices/call",
        json.dumps(payload).encode(),
        {"Content-Type": "application/json", "X-Agent-Local-Token": fixture_agent["token"]},
    )
    try:
        with urllib.request.urlopen(req, timeout=40) as response:
            return json.load(response)["result"]
    except urllib.error.HTTPError as error:
        raise SystemExit(f"{tool} refused by the fixture machine agent with HTTP {error.code}")


def rpc(method, params=None):
    if fixture_agent:
        return fixture_rpc(method, params)
    global seq
    seq += 1
    body = json.dumps({"jsonrpc": "2.0", "id": seq, "method": method, "params": params or {}}).encode()
    if a.stdio:
        print(body.decode(), flush=True)
        raw = sys.stdin.readline()
    else:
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
    print(f"{name} {json.dumps(args)} -> {ms} ms, error={bool(r.get('isError'))}\n{text[:600]}\n", file=output, flush=True)
    if r.get("isError"):
        raise SystemExit(f"{name} failed: {text}")
    return r, text, ms


def call(name, **args):
    _, text, ms = tool(name, **args)
    return text, ms


def reference(snapshot, role, label):
    prefix = re.compile(r"^\s*\[([A-Za-z0-9_-]+)\]\s+" + re.escape(role) + r"\s+")
    return next((match[1] for line in snapshot.splitlines() if label in line and (match := prefix.match(line))), None)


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
ref = reference(snap, "button", "Press me")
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
    field = reference(snapshot, "textbox", "Input for browser contract")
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
    if not wait_for_text("chrome_network", "/contract-ping"):
        raise SystemExit("The network log omitted the page's request")
    report["conformance"] = "passed"
if a.out:
    json.dump(report, open(a.out, "w"), indent=2)
print(json.dumps(report), file=output)
sys.exit(0 if report["clicked"] else 1)
