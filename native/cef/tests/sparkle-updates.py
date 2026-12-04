"""Install real signed updates into disposable macOS app bundles over HTTPS."""

import functools
import http.server
import json
import os
import plistlib
from pathlib import Path
import re
import ssl
import subprocess
import sys
import tempfile
import threading
import time
from urllib.parse import urlsplit


START = "93.1.0"
END = "93.1.1"


def command(*args, **kwargs):
    return subprocess.run(args, check=True, **kwargs)


def until(label, condition, seconds=120):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        if result := condition():
            return result
        time.sleep(0.2)
    raise RuntimeError(f"Timed out waiting for {label}")


def plist(app):
    return app / "Contents" / "Info.plist"


def prepare(original, app, identifier, version, prefix, key):
    command("ditto", original, app)
    with plist(app).open("rb") as f:
        info = plistlib.load(f)
    info.update(
        CFBundleIdentifier=identifier,
        CFBundleVersion=version,
        CFBundleShortVersionString=version,
        SUFeedURL=prefix + "appcast.xml",
        SUPublicEDKey=key,
        SURequireSignedFeed=True,
        SUVerifyUpdateBeforeExtraction=True,
    )
    with plist(app).open("wb") as f:
        plistlib.dump(info, f)
    command("codesign", "--force", "--sign", "-", "--timestamp=none",
            "--preserve-metadata=entitlements,flags", "--identifier", identifier, app)
    command("codesign", "--verify", "--deep", "--strict", app)


def run_case(name, source, tools, root, server, private, public, proof, requests):
    identifier = "ru.harnessly.updates.smoke." + name
    directory = root / name
    directory.mkdir()
    archives = server / name
    archives.mkdir()
    app = directory / "Harnessly.app"
    target = directory / "target" / "Harnessly.app"
    prefix = f"https://127.0.0.1:{port}/{name}/"
    prepare(source, app, identifier, START, prefix, public)
    prepare(source, target, identifier, END, prefix, public)
    for package, version in ((app, START), (target, END)):
        command("ditto", "-c", "-k", "--keepParent", package, archives / f"Harnessly-{version}.zip")
    test_delta = name != "on-quit"
    command(tools / "generate_appcast", "--ed-key-file", "-", "--download-url-prefix", prefix,
            "--maximum-versions", "2", "--maximum-deltas", "1" if test_delta else "0",
            archives, input=private + "\n", text=True)
    deltas = {path.name for path in archives.glob("*.delta")}
    if test_delta:
        assert deltas, f"{name}: no signed delta was generated"
    binary = app / "Contents" / "MacOS" / "harnessly-cef"
    env = {
        **os.environ,
        "HARNESSLY_CEF_HOME": str(directory / "home"),
        "HARNESSLY_SPARKLE_SMOKE_DIR": str(directory),
    }
    with (proof / f"{name}.log").open("w") as log:
        proc = subprocess.Popen([binary], env=env, stdout=log, stderr=subprocess.STDOUT)
        try:
            ready = directory / "ready.json"
            until(f"{name} prepared update", lambda: ready.exists() or proc.poll() is not None)
            assert ready.exists(), f"{name}: application exited before the update was ready"
            assert json.loads(ready.read_text()) == {"version": END, "banner": True}

            def choose(action):
                result = directory / "action-result"
                result.unlink(missing_ok=True)
                action_file = directory / "action"
                temporary = directory / "pending-action"
                temporary.write_text(action)
                temporary.replace(action_file)
                if action not in ("quit", "close"):
                    until(f"{name} {action} applied", result.exists, seconds=15)
                    return result.read_text()

            if name == "restart":
                assert choose("restart") == "visible"
            elif name == "dismiss":
                assert choose("dismiss") == "hidden"
                # Dismissing leaves Sparkle's staged install intact.
                assert proc.poll() is None
                choose("quit")
            elif name == "on-quit":
                assert choose("onQuit") == "hidden"
                choose("close")
            else:
                choose("quit")
            proc.wait(timeout=45)

            def installed():
                try:
                    with plist(app).open("rb") as f:
                        return plistlib.load(f)["CFBundleVersion"] == END
                except FileNotFoundError:
                    return False

            until(f"{name} replaced the bundle", installed, seconds=60)
            command("codesign", "--verify", "--deep", "--strict", app)
            if name == "restart":
                until("Sparkle relaunched Harnessly", lambda: subprocess.run(
                    ["pgrep", "-f", re.escape(str(binary))], capture_output=True
                ).returncode == 0, seconds=30)
            downloaded = {Path(path).name for path in requests if path.startswith(f"/{name}/")}
            full = f"Harnessly-{END}.zip"
            if test_delta:
                assert deltas & downloaded and full not in downloaded, f"{name}: expected the delta, got {downloaded}"
            else:
                assert full in downloaded, f"{name}: expected the full archive, got {downloaded}"
            transport = "delta" if test_delta else "full archive"
            (proof / f"{name}.json").write_text(json.dumps({
                "from": START, "to": END, "action": name, "transport": transport,
                "assets": sorted(downloaded),
            }))
            print(f"Passed Sparkle {name}: {START} → {END} via {transport}", flush=True)
        finally:
            if proc.poll() is None:
                proc.terminate()
                proc.wait(timeout=20)
            # A relaunch is a new process. Terminate only this test's
            # uniquely located temporary application.
            subprocess.run(["pkill", "-TERM", "-f", re.escape(str(binary))], check=False)


source, sparkle, ca, proof = (Path(arg).resolve() for arg in sys.argv[1:5])
proof.mkdir()
applications = Path.home() / "Applications"
applications.mkdir(exist_ok=True)
with tempfile.TemporaryDirectory(prefix="sparkle-install-", dir=applications) as temp:
    root = Path(temp)
    keys = command(
        "swift", "-e",
        """
        import CryptoKit
        import Foundation
        let key = Curve25519.Signing.PrivateKey()
        print(key.rawRepresentation.base64EncodedString())
        print(key.publicKey.rawRepresentation.base64EncodedString())
        """,
        capture_output=True, text=True,
    ).stdout.splitlines()
    private, public = keys
    server = root / "serve"
    server.mkdir()
    requests = []

    class RecordingHandler(http.server.SimpleHTTPRequestHandler):
        def log_request(self, code="-", size="-"):
            if self.command == "GET" and code in (200, 206):
                requests.append(urlsplit(self.path).path)
            super().log_request(code, size)

    handler = functools.partial(RecordingHandler, directory=server)
    with http.server.ThreadingHTTPServer(("127.0.0.1", 0), handler) as httpd:
        tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        tls.load_cert_chain(ca / "hub.pem", ca / "hub.key")
        httpd.socket = tls.wrap_socket(httpd.socket, server_side=True)
        port = httpd.server_address[1]
        thread = threading.Thread(target=httpd.serve_forever, daemon=True)
        thread.start()
        try:
            for name in ("quit", "restart", "dismiss", "on-quit"):
                run_case(name, source, sparkle / "bin", root, server, private, public, proof, requests)
        finally:
            httpd.shutdown()
            thread.join()
