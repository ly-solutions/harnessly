import os
import subprocess
import sys
import tempfile
import time
from pathlib import Path


app = Path(sys.argv[1]).resolve()
binary = app / "Contents" / "MacOS" / "harnessly-cef"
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
            subprocess.run(
                [binary, url_file.read_text()],
                env={
                    **os.environ,
                    "HARNESSLY_CEF_SMOKE": str(proof),
                    "HARNESSLY_CEF_CACHE": str(temporary / "cache"),
                },
                check=True,
                timeout=150,
            )
            if not proof.is_file() or proof.read_text() != "passed\n":
                raise RuntimeError("The app exited without completing the smoke assertions")
            picker_proof = temporary / "picker-proof"
            subprocess.run(
                [binary, "--hub", url_file.read_text()],
                env={
                    **os.environ,
                    "HARNESSLY_CEF_HOME": str(temporary / "picker-home"),
                    "HARNESSLY_CEF_LOCAL_SMOKE": str(picker_proof),
                    "HARNESSLY_CEF_LOCAL_URL": url_file.read_text() + "/",
                },
                check=True,
                timeout=60,
            )
            if not picker_proof.is_file() or picker_proof.read_text() != "passed\n":
                raise RuntimeError("The local picker did not complete its smoke assertions")

        finally:
            fixture.terminate()
