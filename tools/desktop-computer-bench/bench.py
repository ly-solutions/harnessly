#!/usr/bin/env python3
"""Exercise the macOS Agent through its public stdio MCP interface."""
import argparse
import base64
import concurrent.futures
import contextlib
import json
import os
import queue
import struct
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path


TEXTEDIT = "com.apple.TextEdit"
FINDER = "com.apple.finder"
SAFARI = "com.apple.Safari"
CALCULATOR = "com.apple.calculator"
SETTINGS = "com.apple.systempreferences"
FIXTURE_TEXT = "Harnessly fixture"
PAGE_MARKER = "Harnessly browser fixture"
DOCUMENT_MARKER = "Harnessly fixture updated — Мир こんにちは"


class Failure(Exception):
    pass


class DeviceRefusal(Failure):
    def __init__(self, code, message):
        super().__init__(f"{code}: {message}")


def require(condition, reason):
    if not condition:
        raise Failure(reason)


class Client:
    def __init__(self, command):
        self.command = command
        self.serial = 0
        self.messages = queue.Queue()

    def __enter__(self):
        self.process = subprocess.Popen(
            self.command, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
            text=True, encoding="utf-8"
        )
        threading.Thread(target=self.read, daemon=True).start()
        try:
            self.request("initialize", {
                "protocolVersion": "2025-11-25",
                "capabilities": {},
                "clientInfo": {"name": "desktop-computer-bench", "version": "1"},
            })
            self.send({"method": "notifications/initialized"})
        except BaseException:
            self.__exit__()
            raise
        return self

    def __exit__(self, *exc):
        self.process.stdin.close()
        try:
            self.process.wait(timeout=2)
        except subprocess.TimeoutExpired:
            self.process.terminate()
            try:
                self.process.wait(timeout=2)
            except subprocess.TimeoutExpired:
                self.process.kill()
                self.process.wait()
        self.process.stdout.close()

    def read(self):
        try:
            for line in self.process.stdout:
                self.messages.put(json.loads(line))
        except (ValueError, OSError):
            self.messages.put({"bench_error": "MCP stdout should contain newline-delimited JSON"})
        finally:
            self.messages.put({"bench_error": "MCP process closed its output"})

    def send(self, message):
        self.process.stdin.write(json.dumps({"jsonrpc": "2.0", **message}) + "\n")
        self.process.stdin.flush()

    def request(self, method, params=None):
        self.serial += 1
        self.send({"id": self.serial, "method": method, "params": params or {}})
        deadline = time.monotonic() + 62
        try:
            while time.monotonic() < deadline:
                response = self.messages.get(timeout=max(0.01, deadline - time.monotonic()))
                if "bench_error" in response:
                    raise Failure(response["bench_error"])
                if response.get("id") != self.serial:
                    continue
                if "error" in response:
                    error = response["error"]
                    code = (error.get("data") or {}).get("code")
                    if error.get("code") == -32001 and isinstance(code, str):
                        raise DeviceRefusal(code, error.get("message", "The Mac refused the request"))
                    raise Failure(f"{method} returned JSON-RPC error {error.get('code')}")
                return response["result"]
        except queue.Empty:
            pass
        raise Failure(f"{method} did not return before the deadline")

    def tool(self, name, **args):
        try:
            return self.request("tools/call", {"name": name, "arguments": args})
        except DeviceRefusal as error:
            return {"isError": True, "content": [{"type": "text", "text": str(error)}]}

    def content(self, name, **args):
        result = self.tool(name, **args)
        if result.get("isError"):
            detail = result.get("content", [{}])[0].get("text", "")
            code = detail.split(":", 1)[0].strip()
            raise Failure(f"{name} returned {code[:80]}")
        return result["content"]

    def json(self, name, **args):
        return json.loads(self.content(name, **args)[0]["text"])


def snapshot(client, app, **kwargs):
    args = {"app": app, **kwargs}
    return client.json("computer_snapshot", **args)


def observe(client, app, predicate, *, wait_seconds=15, **kwargs):
    last = "the expected state was absent"
    deadline = time.monotonic() + wait_seconds
    while time.monotonic() < deadline:
        try:
            state = snapshot(client, app, **kwargs)
        except Failure as err:
            last = str(err)
            if "needs_permission" in last:
                raise
        else:
            if predicate(state):
                return state
        time.sleep(0.25)
    raise Failure(last)


def rows_include(state, phrase):
    return any(phrase in str(row.get(key, "")) for row in state["elements"] for key in ("name", "value"))


def row_by_name(state, *names):
    candidates = [
        row for row in state["elements"]
        if row.get("name", "").strip().casefold() in names and "AXPress" in row.get("actions", ())
    ]
    require(len(candidates) == 1, "The fixture action does not have a unique Accessibility label")
    return candidates[0]["id"]


def text_area(state, phrase):
    candidates = [row for row in state["elements"] if row["role"] == "AXTextArea" and phrase in row.get("value", "")]
    require(len(candidates) == 1, "The fixture text area is not unique")
    return candidates[0]["id"]


def jpeg_dimensions(data):
    require(data.startswith(b"\xff\xd8"), "Image is not JPEG")
    pos = 2
    while pos + 4 < len(data) and data[pos] == 255:
        marker = data[pos + 1]
        length = int.from_bytes(data[pos + 2:pos + 4], "big")
        if marker in (0xC0, 0xC1, 0xC2):
            height, width = struct.unpack_from(">HH", data, pos + 5)
            return width, height
        require(length >= 2, "Invalid JPEG marker")
        pos += 2 + length
    raise Failure("JPEG dimensions are absent")


def image_at(content, index):
    image = content[index]
    require(image.get("type") == "image" and image.get("mimeType") == "image/jpeg", "Expected a JPEG image response")
    return base64.b64decode(image["data"], validate=True)


def expect_refusal(result, code, message=None):
    info = result.get("content", [{}])[0].get("text", "")
    require(result.get("isError") and code in info and (message is None or message in info), f"Expected refusal {code}")


def open_app(app, path=None):
    args = ["open", "-b", app]
    if path:
        args.append(str(path))
    completed = subprocess.run(args, capture_output=True, timeout=15, check=False)
    require(completed.returncode == 0, f"Could not open {app}")


class Bench:
    def __init__(self, a, b, root):
        self.a, self.b, self.root = a, b, root
        self.document = root / "Harnessly fixture.txt"
        self.page_number = 0
        self.document.write_text(FIXTURE_TEXT + "\n", encoding="utf-8")

    def text_open(self):
        open_app(TEXTEDIT, self.document)
        return observe(self.a, TEXTEDIT, lambda state: rows_include(state, FIXTURE_TEXT), mode="ax")

    def safari_open(self):
        self.page_number += 1
        marker = f"{PAGE_MARKER} {self.page_number}"
        page = self.root / f"Browser fixture {self.page_number}.html"
        page.write_text(
            '<meta charset="utf-8"><title>Harnessly fixture</title>'
            '<style>button {appearance:none;background:#eef0f4;color:#17233a;'
            'border:0;border-radius:6px;padding:8px} button:focus,button:active {outline:0}</style>'
            f'<h1>{marker}</h1>'
            '<button onclick="document.getElementById(\'state\').textContent=\'Harnessly result changed\'">'
            'Change fixture</button> <button>Pointer sample</button>'
            '<p id="state">Harnessly original state</p>',
            encoding="utf-8",
        )
        open_app(SAFARI, page)
        # A cold Safari process on hosted macOS can take over 12 seconds to expose its first window.
        return observe(self.b, SAFARI, lambda state: rows_include(state, marker), wait_seconds=35, mode="ax")

    def catalog(self):
        self.text_open()
        names = {tool["name"] for tool in self.a.request("tools/list")["tools"]}
        require({"computer_snapshot", "computer_click", "computer_type", "computer_acquire", "computer_release"} <= names,
                "The local MCP client did not receive the computer-use capability")
        apps = self.a.json("computer_list_apps")
        require(any(app["app"] == TEXTEDIT and app["pid"] > 0 for app in apps), "TextEdit was not listed with its PID")

    def text_observation(self):
        state = self.text_open()
        require(state["content_is_untrusted"], "Screen-derived text was not marked as untrusted")

    def text_mutation(self):
        state = self.text_open()
        effect = self.a.json("computer_type", snapshot=state["snapshot"],
                             element=text_area(state, FIXTURE_TEXT), text=DOCUMENT_MARKER)
        require(effect["effect"] in ("confirmed", "unverifiable"), "No effect was reported for TextEdit")
        observed = observe(self.a, TEXTEDIT, lambda fresh: rows_include(fresh, DOCUMENT_MARKER), mode="ax")
        available = {tool["name"] for tool in self.a.request("tools/list")["tools"]}
        if "computer_batch" in available:
            batch_marker = FIXTURE_TEXT + " verified batch"
            output = self.a.json("computer_batch", snapshot=observed["snapshot"], steps=[{
                "element_description": "AXTextArea", "text": batch_marker, "verify_text": batch_marker,
            }])
            require(output["confirmed_steps"] == 1, "The batch did not verify its Accessibility write")
            observe(self.a, TEXTEDIT, lambda fresh: rows_include(fresh, batch_marker), mode="ax")

    def stale_snapshot(self):
        old = self.text_open()
        self.text_open()
        result = self.a.tool("computer_type", snapshot=old["snapshot"],
                             element=text_area(old, FIXTURE_TEXT), text="Unsafe stale write")
        expect_refusal(result, "stale_document")

    def som_resolution(self):
        self.text_open()
        content = self.a.content("computer_snapshot", app=TEXTEDIT)
        metadata = json.loads(content[0]["text"])
        width, height = jpeg_dimensions(image_at(content, 1))
        require((width, height) == (metadata["image"]["width"], metadata["image"]["height"]), "Reported image dimensions differ")
        require(0 < width <= 1280 and 0 < height <= 720 and metadata["elements"], "Default SoM view is missing pixels or AX")

    def retina_crop(self):
        self.text_open()
        state = snapshot(self.a, TEXTEDIT, mode="vision")
        require(not state["elements"], "Vision mode returned indexed AX elements")
        content = self.a.content("computer_zoom", snapshot=state["snapshot"], x=20, y=20, width=80, height=60)
        width, height = jpeg_dimensions(image_at(content, 0))
        require(any(abs(width - 80 * scale) <= 1 and abs(height - 60 * scale) <= 1 for scale in (1, 2, 3)),
                "Crop pixel density or crop dimensions are incorrect")

    def finder_observation(self):
        open_app(FINDER, self.root)
        observe(self.a, FINDER, lambda state: rows_include(state, self.document.name), mode="ax")

    def window_isolation(self):
        self.text_open()
        first = snapshot(self.a, TEXTEDIT, mode="som")
        second = snapshot(self.b, TEXTEDIT, mode="ax", target=first["target"])
        self.a.json("computer_acquire", snapshot=first["snapshot"])
        try:
            expect_refusal(self.b.tool("computer_acquire", snapshot=second["snapshot"]), "ui_unavailable", "holds this window")
        finally:
            self.a.json("computer_release")
        self.b.json("computer_acquire", snapshot=second["snapshot"])
        self.b.json("computer_release")

    def safari_ground(self):
        state = self.safari_open()
        result = self.b.json("computer_ground", snapshot=state["snapshot"], element_description="Pointer sample")
        require(result.get("source") == "ax" and result["element"] == row_by_name(state, "pointer sample"),
                "Grounding did not return the exact AX element")

    def model_ground(self):
        app = "com.example.GroundingFixture"
        fixture = os.environ["HARNESSLY_GROUNDING_FIXTURE_APP"]
        process = subprocess.Popen([str(Path(fixture) / "Contents" / "MacOS" / "GroundingFixture")])
        try:
            state = observe(self.b, app, lambda fresh: fresh.get("degraded") and "image" in fresh, mode="som")
            require(not any("AXPress" in row.get("actions", ()) for row in state["elements"]),
                    "Expected the fixture with no actionable AX controls")
            point = self.b.json("computer_ground", snapshot=state["snapshot"],
                                element_description="the blue button labelled Pointer sample")
            if point.get("escalation") == "vision_zoom":
                # A cold vision pass can finish warming the model after the request deadline.
                # This second read has a new snapshot and never repeats an input action.
                time.sleep(2)
                state = snapshot(self.b, app, mode="som")
                point = self.b.json("computer_ground", snapshot=state["snapshot"],
                                    element_description="the blue button labelled Pointer sample")
            require(point.get("source") == "local_grounder",
                    "The live model returned no local grounding candidate")
            require(181 <= point["x"] <= 325 and 125 <= point["y"] <= 172,
                    f"The live model's point landed outside the fixture button: {point['x']}, {point['y']}")
        finally:
            process.terminate()
            process.wait(timeout=10)

    def safari_mutation(self):
        state = self.safari_open()
        self.b.json("computer_click", snapshot=state["snapshot"], element=row_by_name(state, "change fixture"))
        observe(self.b, SAFARI, lambda fresh: rows_include(fresh, "Harnessly result changed"), mode="ax")

    def simultaneous_apps(self):
        self.text_open()
        browser = self.safari_open()
        background = snapshot(self.a, TEXTEDIT, mode="ax")
        require(browser["frontmost"] and not background["frontmost"], "The two-app setup did not background TextEdit")
        changed = DOCUMENT_MARKER + " in parallel"
        require(not rows_include(background, changed), "The two-app fixture has already been edited")
        self.a.json("computer_acquire", snapshot=background["snapshot"])
        self.b.json("computer_acquire", snapshot=browser["snapshot"])
        with concurrent.futures.ThreadPoolExecutor(2) as jobs:
            edited = jobs.submit(self.a.json, "computer_type", snapshot=background["snapshot"],
                                 element=text_area(background, FIXTURE_TEXT), text=changed)
            clicked = jobs.submit(self.b.json, "computer_click", snapshot=browser["snapshot"],
                                  element=row_by_name(browser, "change fixture"))
            edited.result()
            clicked.result()
        observe(self.a, TEXTEDIT, lambda fresh: rows_include(fresh, changed) and not fresh["frontmost"], mode="ax")
        observe(self.b, SAFARI, lambda fresh: rows_include(fresh, "Harnessly result changed") and fresh["frontmost"], mode="ax")

    def cursor_filtered(self):
        state = self.safari_open()
        element = row_by_name(state, "pointer sample")
        frame = next(row.get("frame") for row in state["elements"] if row["id"] == element)
        require(frame is not None, "The pointer fixture needs an Accessibility frame")
        # Sample the cursor label's location, below the button and away from browser chrome.
        crop = {
            "x": frame["x"] + frame["width"] / 2 + 20,
            "y": frame["y"] + frame["height"] / 2 + 22,
            "width": 70, "height": 16,
        }
        before = image_at(self.b.content("computer_zoom", snapshot=state["snapshot"], **crop), 0)
        self.b.json("computer_click", snapshot=state["snapshot"], element=element)
        current = snapshot(self.b, SAFARI, mode="ax")
        after = image_at(self.b.content("computer_zoom", snapshot=current["snapshot"], **crop), 0)
        require(before == after, "The stable region under the cursor label changed during capture")

    def settings_protection(self):
        open_app(SETTINGS)
        for _ in range(10):
            result = self.a.tool("computer_snapshot", app=SETTINGS, mode="ax")
            if "target_closed" not in result.get("content", [{}])[0].get("text", ""):
                break
            time.sleep(0.25)
        expect_refusal(result, "needs_permission", "protected")

    def calculator_observation(self):
        open_app(CALCULATOR)
        observe(self.a, CALCULATOR, lambda state: sum(row.get("role") == "AXButton" for row in state["elements"]) >= 8, mode="ax")

    def notes_observation(self):
        open_app("com.apple.Notes")
        observe(self.a, "com.apple.Notes", lambda state: len(state["elements"]) > 3, mode="ax")


CASES = (
    "catalog", "text_observation", "text_mutation", "stale_snapshot", "som_resolution",
    "retina_crop", "finder_observation", "window_isolation", "safari_ground",
    "safari_mutation", "simultaneous_apps", "cursor_filtered", "settings_protection",
    "calculator_observation", "notes_observation",
)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--list", action="store_true", help="List checks and exit")
    parser.add_argument("--case", choices=CASES + ("model_ground",), action="append", help="Run selected cases")
    parser.add_argument("--out", type=Path, help="Write redacted JSON results")
    parser.add_argument("command", nargs=argparse.REMAINDER, help="Stdio MCP server command after --")
    args = parser.parse_args()
    if args.list:
        print("\n".join(CASES))
        return 0
    command = args.command[1:] if args.command[:1] == ["--"] else args.command
    if not command:
        parser.error("Provide the Agent's stdio MCP command after --")
    if sys.platform != "darwin":
        parser.error("The benchmark requires a macOS GUI session")
    report = []
    with contextlib.ExitStack() as stack:
        root = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="harnessly-computer-bench-")))
        a, b = [stack.enter_context(Client(command)) for _ in range(2)]
        bench = Bench(a, b, root)
        for name in args.case or CASES:
            started = time.monotonic()
            try:
                getattr(bench, name)()
                result = {"case": name, "status": "pass"}
            except Failure as error:
                result = {"case": name, "status": "fail", "reason": str(error)}
            finally:
                for client in (a, b):
                    client.tool("computer_release")
            result["milliseconds"] = round((time.monotonic() - started) * 1000)
            report.append(result)
            print(json.dumps(result), flush=True)
    successes = sum(case["status"] == "pass" for case in report)
    print(f"{successes}/{len(report)} passed")
    if args.out:
        args.out.write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    return int(any(case["status"] == "fail" for case in report))


if __name__ == "__main__":
    sys.exit(main())
