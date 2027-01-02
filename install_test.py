"""Run with python3 install_test.py. No package manager, user services or external network."""
import hashlib
import http.server
from pathlib import Path
import plistlib
import shutil
import subprocess
import tarfile
import tempfile
import threading
import unittest

ROOT = Path(__file__).resolve().parent
PROGRAMS = ("runtime", "agent", "harnessly")


class Health(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(self.server.code)
        self.end_headers()
        self.wfile.write(self.server.body)

    def log_message(self, *args):
        pass


class Installer(unittest.TestCase):
    def stub(self, name, body):
        path = self.tools / name
        path.write_text("#!/bin/sh\n" + body + "\n")
        path.chmod(0o755)

    def setUp(self):
        tmp = tempfile.TemporaryDirectory(dir=ROOT, prefix="install & test ")
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name)
        self.tools = self.home / "tools"
        self.tools.mkdir()
        self.bin = self.home / "my prefix" / "bin"
        self.archive = self.home / "release.tar.gz"
        self.env = dict(HOME=str(self.home), TMPDIR=str(self.home),
                        PATH=f"{self.tools}:/usr/bin:/bin", PLATFORM="Linux")
        self.stub("uname", 'case "$1" in -s) echo "$PLATFORM";; *) echo x86_64;; esac')
        for tool in ("git", "tmux", "sleep", "systemctl", "launchctl"):
            self.stub(tool, "exit 0")
        self.stub("loginctl", "echo yes")
        self.pack("old")

    def pack(self, value, programs=PROGRAMS):
        with tarfile.open(self.archive, "w:gz") as tar:
            for program in programs:
                path = self.home / program
                path.write_text("#!/bin/sh\necho " + value + "\n")
                tar.add(path, arcname=program)

    def install(self, *args, success=True, local=True):
        cmd = ["sh", str(ROOT / "install.sh"), "--no-browser", "--no-deps",
               "--prefix", "my prefix", *args]
        if local:
            cmd.extend(["--archive", str(self.archive)])
        result = subprocess.run(cmd, cwd=self.home, env=self.env, stdout=subprocess.PIPE,
                                stderr=subprocess.STDOUT, text=True, timeout=15)
        self.assertEqual(result.returncode == 0, success, result.stdout)
        if not success:
            self.assertNotIn("is running:", result.stdout)
        return result.stdout

    def listener(self):
        server = http.server.HTTPServer(("127.0.0.1", 0), Health)
        server.code = 200
        server.body = b'{"app":"harnessly","version":"1.0.0","commit":null}'
        threading.Thread(target=server.serve_forever, daemon=True).start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        return server

    def test_partial_update(self):
        self.install("--no-service")
        self.pack("new", PROGRAMS[:2])
        self.assertIn("invalid program", self.install("--no-service", success=False))
        self.pack("new")
        self.stub("mv", 'case "$2" in */.install.*/harnessly-agent) exit 1;; esac\nexec /bin/mv "$@"')
        self.assertIn("could not replace", self.install("--no-service", success=False))
        for name in ("harnessly-runtime", "harnessly-agent", "harnessly"):
            self.assertIn("echo old", (self.bin / name).read_text())
        self.assertFalse(list(self.bin.glob(".install.*")))

    def test_foreign_listener(self):
        server = self.listener()
        args = ("--port", str(server.server_port))
        for body in (b"OK", server.body):
            server.body = body
            self.assertIn("already in use", self.install(*args, success=False))
        self.assertFalse(self.bin.exists())
        self.install(*args, "--no-service")
        for port in ("0", "65536"):
            self.assertIn("--port", self.install("--port", port, success=False))

    def test_services_and_reinstall(self):
        server = self.listener()
        args = ("--port", str(server.server_port))
        ca = self.home / "company CA.pem"
        ca.write_text("-----BEGIN CERTIFICATE-----\n")
        # Simulate the free port until the first restart. Real curl handles health and updates.
        self.stub("curl", f'''case "$*" in
        *remote_port*) [ -f "$HOME/started" ] || exit 7;;
        esac
        exec "{shutil.which("curl")}" "$@"''')
        for tool in ("launchctl", "systemctl"):
            self.stub(tool, 'case "$*" in *bootstrap*|*restart*) touch "$HOME/started";; esac')
        for platform in ("Linux", "Darwin"):
            self.env["PLATFORM"] = platform
            (self.home / "started").unlink(missing_ok=True)
            self.install(*args, "--ca-file", str(ca))
            self.install(*args)
        unit = (self.home / ".config/systemd/user/harnessly.service").read_text()
        self.assertIn(f'ExecStart="{self.bin}/harnessly-runtime"', unit)
        self.assertIn(f'Environment="PATH={self.bin}:', unit)
        plist = next((self.home / "Library/LaunchAgents").glob("*.plist"))
        job = plistlib.loads(plist.read_bytes())
        self.assertEqual(job["ProgramArguments"], [str(self.bin / "harnessly-runtime")])
        self.assertEqual(job["EnvironmentVariables"]["SSL_CERT_FILE"], str(ca))
        self.assertEqual(job["WorkingDirectory"], str(self.home))
        server.body = b"OK"
        self.assertIn("already in use", self.install(*args, success=False))

    def test_stale_release(self):
        server = self.listener()
        (self.home / ".config/systemd/user").mkdir(parents=True)
        (self.home / ".config/systemd/user/harnessly.service").touch()
        name = "harnessly_2.0.0_linux_amd64.tar.gz"
        self.archive.rename(self.home / name)
        digest = hashlib.sha256((self.home / name).read_bytes()).hexdigest()
        (self.home / "checksums.txt").write_text(f"{digest}  {name}\n")
        args = ("--port", str(server.server_port), "--offline", str(self.home), "--version", "2.0.0")
        self.assertIn("could not confirm", self.install(*args, local=False, success=False))
        server.body = b'{"app":"harnessly","version":"2.0.0","commit":null}'
        self.assertIn("is running:", self.install(*args, local=False))

    def test_unrelated_pid(self):
        state = self.home / ".local/state/harnessly"
        state.mkdir(parents=True)
        pidfile = state / "runtime.pid"
        source = (ROOT / "install.sh").read_text().rsplit('main "$@"', 1)[0]
        with subprocess.Popen(["/bin/sleep", "60"]) as other:
            try:
                pidfile.write_text(str(other.pid))
                subprocess.run(["sh", "-c", source + '\nparse_args; stop_background'],
                               cwd=self.home, env=self.env, check=True, timeout=5)
                self.assertFalse(pidfile.exists())
                self.assertIsNone(other.poll())
            finally:
                other.terminate()

    def test_release_errors(self):
        self.stub("curl", 'echo "$*" >> "$HOME/calls"\nprintf 503\nexit 22')
        self.assertIn("could not read", self.install("--no-service", success=False, local=False))
        self.assertNotIn("latest", (self.home / "calls").read_text())
        self.stub("curl", "printf 1.2.3; exit 18")
        self.assertIn("could not read", self.install("--no-service", "--channel", "latest",
                      "--mirror", "https://example.invalid", success=False, local=False))
        self.assertFalse(self.bin.exists())


if __name__ == "__main__":
    unittest.main()
