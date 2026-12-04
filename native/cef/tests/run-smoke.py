import json
import os
import signal
import subprocess
import sys
import tempfile
import time
from pathlib import Path


def living_processes(group, report_switches=False):
    output = subprocess.check_output(["ps", "-axww", "-o", "pid=,pgid=,stat=,command="], text=True)
    members = []
    for row in output.splitlines():
        pid, pgid, state, executable = row.split(maxsplit=3)
        if int(pgid) == group and not state.startswith("Z"):
            args = executable.split()
            role = next(
                (part.removeprefix("--type=") for part in args if part.startswith("--type=")),
                "browser",
            )
            if role == "utility":
                service = next(
                    (part.removeprefix("--utility-sub-type=") for part in args
                     if part.startswith("--utility-sub-type=")),
                    "unknown",
                )
                role = f"utility({service})"
            members.append((int(pid), role))
            if report_switches and role != "browser":
                summary = [part for part in args if part.startswith((
                    "--enable-features=", "--disable-features=", "--utility-sub-type=",
                ))]
                print(f"CEF {role} {pid} switches: {' '.join(summary)}", flush=True)
    return members


def report_crash(pid):
    reports = Path.home() / "Library" / "Logs" / "DiagnosticReports"
    until = time.monotonic() + 5
    while time.monotonic() < until:
        for report in reports.glob("harnessly-cef*.ips"):
            try:
                payload = json.loads(report.read_text().split("\n", 1)[1])
            except (OSError, ValueError, IndexError):
                continue
            if payload.get("pid") == pid:
                # Name the triggering stack without dumping process data.
                fault = payload.get("faultingThread")
                threads = payload.get("threads", [])
                if isinstance(fault, int) and 0 <= fault < len(threads):
                    images = payload.get("usedImages", [])
                    print("CEF crash:", payload.get("exception", {}), flush=True)
                    for frame in threads[fault].get("frames", [])[:18]:
                        index = frame.get("imageIndex")
                        image = images[index].get("name", "") if isinstance(index, int) and 0 <= index < len(images) else ""
                        print(f"{image} {frame.get('symbol', '')} + {frame.get('imageOffset', 0)}", flush=True)
                return
        time.sleep(0.1)


def check_run(args, env, proof, timeout):
    shutdown_proof = proof.with_suffix(".shutdown")
    audio_error = proof.with_suffix(".voice-error")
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
            before = living_processes(app.pid, os.getenv("HARNESSLY_CEF_REPORT_FEATURE_FLAGS") == "1")
            if len(before) < 2:
                raise RuntimeError(f"{proof.name}: no running CEF helper to check")
            print(f"{proof.name}: issuing Command-Q with CEF processes {before}", flush=True)
            started = time.monotonic()
            proof.with_suffix(".quit").touch()
            until = started + 3
            while True:
                result = app.poll()
                remaining = living_processes(app.pid)
                if result is None and not remaining:
                    result = app.poll()
                elapsed = time.monotonic() - started
                if result == 0 and not remaining and elapsed <= 3:
                    if not shutdown_proof.is_file():
                        raise RuntimeError(f"{proof.name}: CEF required forced process exit")
                    completed = True
                    print(f"{proof.name}: Command-Q exited all CEF processes in {elapsed:.2f} s", flush=True)
                    if audio_error.is_file():
                        raise RuntimeError(audio_error.read_text())
                    return
                if result not in (0, None) or time.monotonic() >= until:
                    if result is not None and result < 0:
                        report_crash(app.pid)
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
recording = app / "Contents" / "Resources" / "SmokeMicrophone.wav"
voice = {}
if os.environ.get("HARNESSLY_CEF_SKIP_VOICE_SMOKE") != "1":
    if not recording.is_file():
        raise SystemExit("The signed fixture has no microphone recording")
    voice["HARNESSLY_CEF_FAKE_MICROPHONE"] = str(recording)
with tempfile.TemporaryDirectory(prefix="harnessly-cef-") as directory:
    temporary = Path(directory)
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
                    **voice,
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
