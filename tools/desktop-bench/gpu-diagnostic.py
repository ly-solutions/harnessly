"""Compare installed release rendering with two controls on the same Mac."""

import http.server
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import threading
import time
import uuid


FIXTURE = Path(__file__).with_name("host-ui-perf.js").read_text()


class Fixture(http.server.BaseHTTPRequestHandler):
    results = {}

    def do_GET(self):
        body = f"""<!doctype html><meta charset="utf-8"><title>Windowed GPU diagnostic</title>
<style>
body {{ font:16px -apple-system; margin:0; color:white; background:#14151b }}
main {{ width:min(64vw, 780px); height:90vh; overflow:auto; padding:24px; box-sizing:border-box }}
article {{ border:1px solid #494b58; border-radius:12px; margin:12px; padding:16px; background:#252634 }}
aside {{ position:fixed; right:20px; top:40px; width:27vw; height:75vh; border-radius:16px;
         background:#34364a; box-shadow:0 12px 40px #0008; padding:16px; will-change:transform,opacity }}
</style><main></main><aside>Browser pane</aside>
<script>{FIXTURE}
const main = document.querySelector('main');
main.innerHTML = Array.from({{ length: 240 }}, (_, i) =>
    `<article><b>Message ${{i}}</b><p>Rendering and layout diagnostic</p></article>`).join('');
const root = location.pathname;
const firstPaint = new Promise(resolve => requestAnimationFrame(() => fetch(root + '/paint', {{
  method:'POST', body:'{{}}'
}}).finally(resolve)));
const ui = window.harnesslyPerformanceFixture;
const gpu = ui.gpu().then(async result => {{
  await fetch(root + '/gpu', {{method:'POST', body:JSON.stringify(result)}});
  return result;
}});
firstPaint.then(async () => {{
  const report = {{ gpu: await gpu, frames: await ui.run(main, document.querySelector('aside')) }};
  await fetch(root + '/result', {{ method:'POST', body:JSON.stringify(report) }});
}});
</script>"""
        self.send_response(200)
        self.send_header("Content-Type", "text/html; charset=utf-8")
        self.end_headers()
        self.wfile.write(body.encode())

    def do_POST(self):
        self.results[self.path] = (
            time.monotonic(),
            json.loads(self.rfile.read(int(self.headers["Content-Length"]))),
        )
        self.send_response(204)
        self.end_headers()

    def log_message(self, *_):
        pass


def command(*args, **kwargs):
    return subprocess.run(args, check=True, **kwargs)


def helpers(app):
    return sorted(app.glob("Contents/Frameworks/**/*.app"))


def signature(app):
    result = []
    for bundle in [app, *helpers(app)]:
        info = subprocess.run(
            ["codesign", "-d", "--verbose=4", "--entitlements", ":-", bundle],
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, check=True,
        ).stdout
        result.append({"name": bundle.name, "signature": info})
    return result


def processes(root):
    rows = {}
    data = command("ps", "-axo", "pid=,ppid=,time=,rss=,command=", capture_output=True, text=True).stdout
    for line in data.splitlines():
        parts = line.split(None, 4)
        if len(parts) != 5:
            continue
        pid, parent, cpu, rss, description = parts
        seconds = sum(float(part) * 60**i for i, part in enumerate(reversed(cpu.split(":"))))
        kind = re.search(r"--type=([a-z-]+)", description)
        rows[int(pid)] = (int(parent), seconds, int(rss), kind[1] if kind else "browser")
    children = {root}
    while True:
        expanded = children | {pid for pid, row in rows.items() if row[0] in children}
        if expanded == children:
            return {pid: rows[pid][1:] for pid in children if pid in rows}
        children = expanded


def role_samples(first, last, elapsed):
    groups = {}
    for pid, (cpu, rss, role) in last.items():
        row = groups.setdefault(role, {"pids": [], "rssMB": 0, "cpuPercent": 0})
        row["pids"].append(pid)
        row["rssMB"] += rss / 1024
        if pid in first:
            row["cpuPercent"] += (cpu - first[pid][0]) * 100 / elapsed
    return groups


def run(name, binary, port, work, proof, chrome=False):
    url = f"http://127.0.0.1:{port}/{name}"
    home = work / name
    home.mkdir()
    env = dict(os.environ, HARNESSLY_CEF_HOME=str(home))
    args = [binary]
    if chrome:
        args += [f"--user-data-dir={home}", "--no-first-run", "--window-size=1200,800", url]
    else:
        id = str(uuid.uuid4())
        (home / "workspaces.json").write_text(json.dumps({
            "active": id, "pending_wipe": [], "spaces": [{
                "id": id, "name": "GPU diagnostic", "url": url, "icon": url,
                "signed_in": True, "sso": None, "browser_profile": str(uuid.uuid4()),
            }],
        }))
    with (proof / f"{name}.log").open("w") as log:
        t0 = time.monotonic()
        proc = subprocess.Popen(args, env=env, stdout=log, stderr=subprocess.STDOUT)
        try:
            gpu_pids = set()
            deadline = t0 + 65
            while time.monotonic() < deadline and f"/{name}/result" not in Fixture.results:
                if proc.poll() is not None:
                    raise RuntimeError(f"{name} exited with {proc.returncode}")
                gpu_pids.update(pid for pid, row in processes(proc.pid).items() if row[2] == "gpu-process")
                time.sleep(0.25)
            if f"/{name}/result" not in Fixture.results:
                report = {
                    "error": "No frame metrics before timeout",
                    "gpu": Fixture.results.get(f"/{name}/gpu", (None, None))[1],
                    "gpuPidsDuringLoad": sorted(gpu_pids),
                }
                print(f"{name}: {json.dumps(report)}", flush=True)
                return report
            report = Fixture.results[f"/{name}/result"][1]
            report["firstDocumentFrameMs"] = (Fixture.results[f"/{name}/paint"][0] - t0) * 1000
            report["gpuPidsDuringLoad"] = sorted(gpu_pids)
            time.sleep(4)
            tick = time.monotonic()
            before = processes(proc.pid)
            time.sleep(12)
            after = processes(proc.pid)
            report["idle"] = role_samples(before, after, time.monotonic() - tick)
            print(f"{name}: {json.dumps(report)}", flush=True)
            return report
        finally:
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=12)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait()


source, proof = (Path(arg).resolve() for arg in sys.argv[1:3])
proof.mkdir()
with tempfile.TemporaryDirectory(prefix="cef-gpu-") as directory:
    work = Path(directory)
    signed = work / "installed" / "Harnessly.app"
    comparison = work / "comparison" / "Harnessly.app"
    command("ditto", source, signed)
    command("codesign", "--verify", "--deep", "--strict", signed)
    (proof / "signatures.json").write_text(json.dumps(signature(signed), indent=2))
    command("ditto", signed, comparison)
    # This disposable control keeps valid ad hoc signatures on Apple Silicon,
    # but does not set hardened-runtime flags on the GPU helper. Never ship it.
    for helper in helpers(comparison):
        if "(GPU)" in helper.name:
            command("codesign", "--force", "--sign", "-", "--timestamp=none",
                    "--preserve-metadata=entitlements", helper)
    command("codesign", "--force", "--sign", "-", "--timestamp=none",
            "--preserve-metadata=entitlements,flags", comparison)
    command("codesign", "--verify", "--deep", "--strict", comparison)
    with http.server.ThreadingHTTPServer(("127.0.0.1", 0), Fixture) as server:
        thread = threading.Thread(target=server.serve_forever)
        thread.start()
        try:
            port = server.server_address[1]
            relative = Path("Contents/MacOS/harnessly-cef")
            chrome = Path("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
            results = {
                "signed": run("signed", signed / relative, port, work, proof),
                "chrome": run("chrome", chrome, port, work, proof, chrome=True),
                "adHocControl": run("control", comparison / relative, port, work, proof),
            }
            (proof / "gpu.json").write_text(json.dumps(results, indent=2))
        finally:
            server.shutdown()
            thread.join()
