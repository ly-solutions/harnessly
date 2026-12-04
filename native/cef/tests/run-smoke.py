import math
import os
import signal
import subprocess
import struct
import sys
import tempfile
import time
import wave
from pathlib import Path


def living_processes(group):
    output = subprocess.check_output(["ps", "-axww", "-o", "pid=,pgid=,stat=,command="], text=True)
    members = []
    for row in output.splitlines():
        pid, pgid, state, executable = row.split(maxsplit=3)
        if int(pgid) == group and not state.startswith("Z"):
            role = next(
                (part.removeprefix("--type=") for part in executable.split() if part.startswith("--type=")),
                "browser",
            )
            members.append((int(pid), role))
    return members


def check_run(args, env, proof, timeout):
    shutdown_proof = proof.with_suffix(".shutdown")
    env = {**env, "HARNESSLY_CEF_SHUTDOWN_PROOF": str(shutdown_proof)}
    with subprocess.Popen(args, env=env, start_new_session=True) as app:
        completed = False
        try:
            deadline = time.monotonic() + timeout
            while not proof.exists():
                if app.poll() is not None or time.monotonic() >= deadline:
                    raise RuntimeError(f"{proof.name}: app did not finish its smoke assertions")
                time.sleep(0.05)
            if proof.read_text() != "passed\n":
                raise RuntimeError(f"{proof.name}: invalid smoke proof")
            before = living_processes(app.pid)
            if len(before) < 2:
                raise RuntimeError(f"{proof.name}: no running CEF helper to check")
            print(f"{proof.name}: issuing Command-Q with CEF processes {before}", flush=True)
            started = time.monotonic()
            proof.with_suffix(".quit").touch()
            until = started + 3
            while True:
                result = app.poll()
                remaining = living_processes(app.pid)
                elapsed = time.monotonic() - started
                if result == 0 and not remaining and elapsed <= 3:
                    if not shutdown_proof.is_file():
                        raise RuntimeError(f"{proof.name}: CEF required forced process exit")
                    completed = True
                    print(f"{proof.name}: Command-Q exited all CEF processes in {elapsed:.2f} s", flush=True)
                    return
                if result not in (0, None) or time.monotonic() >= until:
                    raise RuntimeError(
                        f"{proof.name}: quit did not finish within 3 s "
                        f"(exit={result}, remaining={remaining})"
                    )
                time.sleep(0.05)
        finally:
            # Preserve the failure above. Clean only this failed CI process group.
            if not completed:
                try:
                    os.killpg(app.pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass


app = Path(sys.argv[1]).resolve()
subprocess.run([sys.executable, Path(__file__).with_name("verify-media-signing.py"), app], check=True)
binary = app / "Contents" / "MacOS" / "harnessly-cef"
with tempfile.TemporaryDirectory(prefix="harnessly-cef-") as directory:
    temporary = Path(directory)
    recording = temporary / "microphone.wav"
    with wave.open(str(recording), "wb") as wav:
        wav.setparams((1, 2, 48_000, 0, "NONE", "not compressed"))
        wav.writeframes(b"".join(
            struct.pack("<h", int(10_000 * math.sin(math.tau * 220 * sample / 48_000)))
            for sample in range(48_000)
        ))
    url_file = temporary / "fixture-url"
    proof = temporary / "smoke-proof"
    with subprocess.Popen([sys.executable, Path(__file__).with_name("fixture.py"), url_file]) as fixture:
        try:
            deadline = time.monotonic() + 10
            while not url_file.exists():
                if fixture.poll() is not None or time.monotonic() >= deadline:
                    raise RuntimeError("The HTTP fixture did not start")
                time.sleep(0.1)
            check_run(
                [binary, url_file.read_text()],
                env={
                    **os.environ,
                    "HARNESSLY_CEF_SMOKE": str(proof),
                    "HARNESSLY_CEF_FAKE_MICROPHONE": str(recording),
                    "HARNESSLY_CEF_CACHE": str(temporary / "cache"),
                },
                proof=proof,
                timeout=150,
            )
            picker_proof = temporary / "picker-proof"
            check_run(
                [binary, "--hub", url_file.read_text()],
                env={
                    **os.environ,
                    "HARNESSLY_CEF_HOME": str(temporary / "picker-home"),
                    "HARNESSLY_CEF_LOCAL_SMOKE": str(picker_proof),
                    "HARNESSLY_CEF_LOCAL_URL": url_file.read_text() + "/",
                },
                proof=picker_proof,
                timeout=60,
            )

        finally:
            fixture.terminate()
