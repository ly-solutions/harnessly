"""Run the signed app's built-in assertions with a loopback Hub fixture."""
import os
import signal
import subprocess
import sys
import tempfile
import time
from pathlib import Path


def wait_for_file(path, process, timeout):
    deadline = time.monotonic() + timeout
    while not path.is_file():
        if process.poll() is not None or time.monotonic() >= deadline:
            raise RuntimeError(f"{path.name}: process never wrote the expected proof")
        time.sleep(0.05)


def stop(process, group=False):
    if process.poll() is not None:
        return
    try:
        process.terminate()
        process.wait(timeout=5)
    except subprocess.TimeoutExpired:
        try:
            if group:
                os.killpg(process.pid, signal.SIGKILL)
            else:
                process.kill()
        except (ProcessLookupError, PermissionError):
            return


bundle = Path(sys.argv[1]).resolve()
binary = bundle / "Contents" / "MacOS" / "harnessly-cef"
with tempfile.TemporaryDirectory(prefix="notch-smoke-") as directory:
    root = Path(directory)
    url = root / "fixture-url"
    proof = root / "smoke-proof"
    log = root / "app.log"
    fixture = subprocess.Popen([sys.executable, Path(__file__).with_name("fixture.py"), url])
    try:
        wait_for_file(url, fixture, 10)
        with log.open("w") as output:
            app = subprocess.Popen(
                [binary, url.read_text()],
                env={
                    **os.environ,
                    "HARNESSLY_CEF_SMOKE": str(proof),
                    "HARNESSLY_CEF_CACHE": str(root / "cache"),
                },
                stdout=output,
                stderr=subprocess.STDOUT,
                start_new_session=True,
            )
            try:
                wait_for_file(proof, app, 150)
                if proof.read_text() != "passed\n":
                    raise RuntimeError("The signed app wrote an invalid smoke proof")
            finally:
                proof.with_suffix(".quit").touch()
                try:
                    app.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    stop(app, group=True)
                sys.stdout.write(log.read_text(errors="replace"))
    finally:
        stop(fixture)
