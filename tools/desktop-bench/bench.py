#!/usr/bin/env python3
"""Desktop bench, run on an Apple Silicon Mac (the GitHub macOS runner).

  bench.py shell --name tauri --app X.app --url URL --requests requests.log --runs 5 --out tauri-idle.json
  bench.py cef --app cefclient.app --page URL --chat URL --cdphost BIN --client mcp_chrome.py --out cef.json
  bench.py report results/ > results.md

Each run launches the app's binary with HARNESSLY_DESKTOP_URL, then reads:
  window_ms     — launch to the first on-screen window of the app's process (CGWindowList);
  request_ms    — launch to the page's first request to the runtime (the shell is up and loading);
  api_ms        — launch to the page's first /api/ request (the page's script runs);
  footprint_mb  — after a settle, the sum of phys_footprint (what Activity Monitor calls Memory) over the app's
                  processes: its own tree and, for WKWebView, the com.apple.WebKit.* services it started;
  rss_mb        — the same processes' resident size, for comparison.
The first run comes after `purge` (cold); the rest are warm.
"""
import argparse
import glob
import json
import os
import re
import signal
import statistics
import subprocess
import sys
import time

SETTLE = float(os.environ.get("BENCH_SETTLE", "20"))


def ps():
    out = subprocess.run(["ps", "-axo", "pid=,ppid=,rss=,comm="], capture_output=True, text=True).stdout
    rows = {}
    for line in out.splitlines():
        parts = line.split(None, 3)
        if len(parts) == 4 and parts[0].isdigit():
            rows[int(parts[0])] = (int(parts[1]), int(parts[2]), parts[3])
    return rows


def webkit(rows):
    return {pid for pid, (_, _, comm) in rows.items() if "com.apple.WebKit" in comm}


def tree(root, rows, extra=()):
    pids = {root}
    grew = True
    while grew:
        grew = False
        for pid, (ppid, _, _) in rows.items():
            if ppid in pids and pid not in pids:
                pids.add(pid)
                grew = True
    return pids | {p for p in extra if p in rows}


UNIT = {"B": 1 / 1024 / 1024, "K": 1 / 1024, "M": 1, "G": 1024}


def footprint(pid, keep):
    """phys_footprint of one process in MB, from footprint(1), or vmmap(1) when footprint is not there."""
    for cmd, pattern in (
        (["sudo", "-n", "footprint", "-p", str(pid)], r"(?:Footprint|phys_footprint):\s*([\d.]+)\s*([BKMG])"),
        (["sudo", "-n", "vmmap", "--summary", str(pid)], r"Physical footprint:\s*([\d.]+)([BKMG])"),
    ):
        try:
            out = subprocess.run(cmd, capture_output=True, text=True, timeout=60).stdout
        except (OSError, subprocess.TimeoutExpired):
            continue
        keep.append({"pid": pid, "cmd": cmd[2], "out": out[-4000:]})
        m = re.search(pattern, out)
        if m:
            return float(m.group(1)) * UNIT[m.group(2)]
    return None


def memory(pids, rows):
    raw, procs = [], []
    total, rss = 0.0, 0.0
    for pid in sorted(pids):
        if pid not in rows:
            continue
        fp = footprint(pid, raw)
        rss_mb = rows[pid][1] / 1024
        procs.append({"pid": pid, "comm": rows[pid][2], "footprint_mb": fp, "rss_mb": round(rss_mb, 1)})
        total += fp or 0
        rss += rss_mb
    return round(total, 1), round(rss, 1), procs, raw


def has_window(pids):
    import Quartz

    info = Quartz.CGWindowListCopyWindowInfo(Quartz.kCGWindowListOptionOnScreenOnly, Quartz.kCGNullWindowID) or []
    for w in info:
        if w.get("kCGWindowOwnerPID") in pids and w.get("kCGWindowLayer", 1) == 0:
            b = w.get("kCGWindowBounds") or {}
            if b.get("Width", 0) >= 200 and b.get("Height", 0) >= 200:
                return True
    return False


def requests_since(path, t0_ms):
    hits = []
    try:
        with open(path) as f:
            for line in f:
                parts = line.split(" ", 2)
                if len(parts) == 3 and int(parts[0]) >= t0_ms:
                    hits.append((int(parts[0]), parts[2].strip()))
    except FileNotFoundError:
        pass
    return hits


def binary_of(app):
    if app.endswith(".app"):
        found = [p for p in glob.glob(os.path.join(app, "Contents", "MacOS", "*")) if os.access(p, os.X_OK)]
        if not found:
            sys.exit(f"no binary in {app}")
        return sorted(found, key=len)[0]
    return app


def stop(proc, pids):
    for sig in (signal.SIGTERM, signal.SIGKILL):
        for pid in [proc.pid] + sorted(pids - {proc.pid}):
            try:
                os.kill(pid, sig)
            except (ProcessLookupError, PermissionError):
                pass
        try:
            proc.wait(timeout=5)
            break
        except subprocess.TimeoutExpired:
            continue
    deadline = time.time() + 10
    while time.time() < deadline and pids & set(ps()):
        time.sleep(0.2)


def launch(argv, env, requests, owner_tree=True, timeout=60):
    before = webkit(ps())
    t0 = time.time()
    t0_ms = int(t0 * 1000)
    proc = subprocess.Popen(argv, env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    window_ms = None
    while time.time() - t0 < timeout:
        rows = ps()
        if has_window(tree(proc.pid, rows) if owner_tree else {proc.pid}):
            window_ms = round((time.time() - t0) * 1000)
            break
        if proc.poll() is not None:
            break
        time.sleep(0.01)
    return proc, t0, t0_ms, before, window_ms


def run_once(args, run, cold):
    if cold:
        subprocess.run(["sudo", "-n", "purge"], check=False)
        time.sleep(3)
    env = dict(os.environ, HARNESSLY_DESKTOP_URL=args.url)
    proc, t0, t0_ms, before, window_ms = launch([binary_of(args.app)], env, args.requests)
    time.sleep(SETTLE)
    rows = ps()
    pids = tree(proc.pid, rows, webkit(rows) - before)
    total, rss, procs, raw = memory(pids, rows)
    hits = requests_since(args.requests, t0_ms)
    api = [t for t, line in hits if line.startswith("/api/")]
    stop(proc, pids)
    return {
        "run": run,
        "cold": cold,
        "window_ms": window_ms,
        "request_ms": hits[0][0] - t0_ms if hits else None,
        "api_ms": api[0] - t0_ms if api else None,
        "requests": len(hits),
        "footprint_mb": total,
        "rss_mb": rss,
        "processes": procs,
        "raw": raw,
    }


def cmd_shell(args):
    runs = [run_once(args, i, i == 0) for i in range(args.runs)]
    for r in runs:
        print(f"{args.name} run {r['run']}{' cold' if r['cold'] else ''}: window {r['window_ms']} ms, first request "
              f"{r['request_ms']} ms, first api {r['api_ms']} ms, footprint {r['footprint_mb']} MB, rss {r['rss_mb']} MB, "
              f"{len(r['processes'])} processes", flush=True)
    json.dump({"name": args.name, "url": args.url, "settle_s": SETTLE, "runs": runs}, open(args.out, "w"), indent=1)


def size_mb(path):
    if os.path.isdir(path):
        out = subprocess.run(["du", "-sk", path], capture_output=True, text=True).stdout.split()
        return round(int(out[0]) / 1024, 1)
    return round(os.path.getsize(path) / 1024 / 1024, 1)


def cmd_cef(args):
    """The helper prototype: cefclient (CEF's sample browser) with CDP on, the runtime's chrome_* tools through
    cdphost, one click on a test page; memory with that page and with a harnessly chat."""
    binary = binary_of(args.app)
    result = {"app_mb": size_mb(args.app)}
    for name in ("page", "chat"):
        url = args.page if name == "page" else args.chat
        port = 9333
        argv = [binary, f"--remote-debugging-port={port}", f"--url={url}", "--no-first-run", "--use-mock-keychain"]
        argv += os.environ.get("BENCH_CEF_ARGS", "").split()
        proc, t0, t0_ms, before, window_ms = launch(argv, dict(os.environ), "")
        time.sleep(SETTLE)
        rows = ps()
        pids = tree(proc.pid, rows)
        total, rss, procs, raw = memory(pids, rows)
        entry = {"window_ms": window_ms, "footprint_mb": total, "rss_mb": rss, "processes": procs, "raw": raw}
        if name == "page":
            host = subprocess.Popen([args.cdphost, "-cdp", f"http://127.0.0.1:{port}", "-listen", "127.0.0.1:9300",
                                     "-data", os.path.dirname(os.path.abspath(args.out))])
            time.sleep(2)
            click = subprocess.run([sys.executable, args.client, "--mcp", "http://127.0.0.1:9300/mcp", "--page", args.page,
                                    "--out", args.out + ".click.json"], capture_output=True, text=True, timeout=180)
            print(click.stdout[-3000:], click.stderr[-2000:], flush=True)
            entry["click"] = json.load(open(args.out + ".click.json")) if os.path.exists(args.out + ".click.json") else None
            entry["click_exit"] = click.returncode
            rows = ps()
            pids = tree(proc.pid, rows)
            entry["after_click_footprint_mb"], entry["after_click_rss_mb"], entry["after_click_processes"], _ = memory(pids, rows)
            host.terminate()
        stop(proc, pids)
        result[name] = entry
        print(f"cef {name}: window {window_ms} ms, footprint {total} MB, rss {rss} MB, {len(procs)} processes", flush=True)
    json.dump(result, open(args.out, "w"), indent=1)


def med(values):
    values = [v for v in values if v is not None]
    return round(statistics.median(values)) if values else None


def cmd_report(args):
    d = args.dir
    load = lambda n: json.load(open(os.path.join(d, n))) if os.path.exists(os.path.join(d, n)) else None
    sizes = load("sizes.json") or {}
    print("| | Tauri (WKWebView) | Electron |")
    print("|---|---|---|")
    rows = []
    for scen, label in (("idle", "без чата"), ("chat", "открыт чат")):
        t, e = load(f"tauri-{scen}.json"), load(f"electron-{scen}.json")
        for key, what, unit in (("window_ms", "окно на экране", "мс"), ("api_ms", "страница ожила (первый /api)", "мс"),
                                ("footprint_mb", "память, phys_footprint", "МБ"), ("rss_mb", "память, RSS", "МБ")):
            if key.endswith("_ms") and scen == "chat":
                continue
            cells = []
            for res in (t, e):
                if not res:
                    cells.append("—")
                    continue
                cold = [r[key] for r in res["runs"] if r["cold"]]
                warm = med([r[key] for r in res["runs"] if not r["cold"]])
                cells.append(f"{warm} (холодный {cold[0]})" if key.endswith("_ms") and cold else f"{warm}")
            rows.append(f"| {what}, {label}, {unit} | {cells[0]} | {cells[1]} |")
    print("\n".join(rows))
    print(f"| .dmg arm64, МБ | {sizes.get('tauri_dmg_mb', '—')} | {sizes.get('electron_dmg_mb', '—')} |")
    print(f"| .app, МБ | {sizes.get('tauri_app_mb', '—')} | {sizes.get('electron_app_mb', '—')} |")
    c = load("cef.json")
    if c:
        click = (c.get("page") or {}).get("click") or {}
        print()
        print("| CEF-хелпер (cefclient) | |")
        print("|---|---|")
        print(f"| .app, МБ | {c.get('app_mb')} |")
        print(f"| .dmg, МБ | {sizes.get('cef_dmg_mb', '—')} |")
        print(f"| окно на экране, мс | {c['page'].get('window_ms')} |")
        print(f"| память, тестовая страница, phys_footprint МБ | {c['page'].get('footprint_mb')} (после клика {c['page'].get('after_click_footprint_mb')}) |")
        print(f"| память, чат harnessly, phys_footprint МБ | {c['chat'].get('footprint_mb')} |")
        print(f"| chrome_* с хаба: open / snapshot / click, мс | {click.get('open_ms')} / {click.get('snapshot_ms')} / {click.get('click_ms')} |")
        print(f"| клик дошёл | {'да' if click.get('clicked') else 'нет'} |")


def main():
    ap = argparse.ArgumentParser()
    sub = ap.add_subparsers(dest="cmd", required=True)
    s = sub.add_parser("shell")
    s.add_argument("--name", required=True)
    s.add_argument("--app", required=True)
    s.add_argument("--url", required=True)
    s.add_argument("--requests", required=True)
    s.add_argument("--runs", type=int, default=5)
    s.add_argument("--out", required=True)
    c = sub.add_parser("cef")
    c.add_argument("--app", required=True)
    c.add_argument("--page", required=True)
    c.add_argument("--chat", required=True)
    c.add_argument("--cdphost", required=True)
    c.add_argument("--client", required=True)
    c.add_argument("--out", required=True)
    r = sub.add_parser("report")
    r.add_argument("dir")
    args = ap.parse_args()
    {"shell": cmd_shell, "cef": cmd_cef, "report": cmd_report}[args.cmd](args)


if __name__ == "__main__":
    main()
