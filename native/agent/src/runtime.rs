use crate::device_link;
use serde::{Deserialize, Serialize};
use std::io::{BufRead, BufReader, Write};
use std::net::TcpListener;
use std::os::unix::fs::{DirBuilderExt, PermissionsExt};
use std::os::unix::net::UnixStream;
use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::time::{Duration, Instant};

#[derive(Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct RuntimeSettings {
    pub folder: PathBuf,
    #[serde(default = "sandbox_default")]
    pub sandbox: bool,
}

fn sandbox_default() -> bool {
    true
}

pub struct LocalRuntime {
    runtime: Option<Child>,
    machine: Option<Child>,
    socket_dir: PathBuf,
    tmux_socket: String,
}

impl LocalRuntime {
    pub fn socket(&self) -> PathBuf {
        self.socket_dir.join("runtime.sock")
    }
}

pub fn prepare_for_sleep(socket: &Path) -> std::io::Result<()> {
    use std::io::Read;
    let mut connection = UnixStream::connect(socket)?;
    connection.set_read_timeout(Some(Duration::from_secs(17)))?;
    connection.set_write_timeout(Some(Duration::from_millis(500)))?;
    connection.write_all(
        b"POST /api/platform/desktop-sleep-move HTTP/1.1\r\nHost: localhost\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
    )?;
    // Keep the request alive while the runtime does the online two-phase transfer.
    let mut response = Vec::new();
    connection.take(8192).read_to_end(&mut response)?;
    Ok(())
}

impl Drop for LocalRuntime {
    fn drop(&mut self) {
        for child in [&mut self.machine, &mut self.runtime].into_iter().flatten() {
            if child.try_wait().ok().flatten().is_some() {
                continue;
            }
            unsafe { libc::kill(child.id() as i32, libc::SIGTERM) };
        }
        let deadline = Instant::now() + Duration::from_secs(2);
        for child in [&mut self.machine, &mut self.runtime].into_iter().flatten() {
            while Instant::now() < deadline && child.try_wait().ok().flatten().is_none() {
                std::thread::sleep(Duration::from_millis(25));
            }
            let _ = child.kill();
            let _ = child.wait();
        }
        if let Some(tmux) = cli_paths()
            .into_iter()
            .map(|dir| dir.join("tmux"))
            .find(|path| executable(path))
        {
            let _ = Command::new(tmux)
                .args(["-L", &self.tmux_socket, "kill-server"])
                .stdin(Stdio::null())
                .stdout(Stdio::null())
                .stderr(Stdio::null())
                .status();
        }
        let _ = std::fs::remove_dir_all(&self.socket_dir);
    }
}

fn app_binaries() -> Result<PathBuf, String> {
    std::env::current_exe()
        .ok()
        .and_then(|path| path.parent().map(Path::to_owned))
        .ok_or_else(|| "The application bundle was not found".into())
}

fn executable(path: &Path) -> bool {
    std::fs::metadata(path)
        .is_ok_and(|info| info.is_file() && info.permissions().mode() & 0o111 != 0)
}

fn cli_paths() -> Vec<PathBuf> {
    let mut list: Vec<PathBuf> = [
        "/opt/homebrew/bin",
        "/usr/local/bin",
        "/usr/bin",
        "/bin",
        "/usr/sbin",
        "/sbin",
    ]
    .into_iter()
    .map(PathBuf::from)
    .collect();
    if let Some(home) = std::env::var_os("HOME") {
        let home = PathBuf::from(home);
        list.extend([
            home.join(".local/bin"),
            home.join(".npm-global/bin"),
            home.join(".bun/bin"),
        ]);
    }
    if let Some(path) = std::env::var_os("PATH") {
        list.extend(std::env::split_paths(&path).filter(|path| path.is_absolute()));
    }
    if let Ok(bins) = app_binaries() {
        list.push(bins);
    }
    list
}

pub fn find_cli(name: &str) -> Option<PathBuf> {
    cli_paths()
        .into_iter()
        .map(|directory| directory.join(name))
        .find(|path| executable(path))
        .and_then(|path| path.canonicalize().ok())
}

pub fn installed_path() -> std::ffi::OsString {
    std::env::join_paths(cli_paths()).unwrap_or_default()
}

pub fn installed() -> Vec<&'static str> {
    let paths = cli_paths();
    ["codex", "claude"]
        .into_iter()
        .filter(|name| paths.iter().any(|dir| executable(&dir.join(name))))
        .collect()
}

fn run_command(binary: &Path, data: &Path) -> Command {
    let mut command = Command::new(binary);
    command.env_clear();
    for var in [
        "HOME", "USER", "LOGNAME", "SHELL", "LANG", "LC_ALL", "TMPDIR",
    ] {
        if let Some(value) = std::env::var_os(var) {
            command.env(var, value);
        }
    }
    command
        .env("AGENT_DATA_DIR", data)
        .env("AGENT_MACHINE_FILE", data.join("machine.json"))
        .env("AGENT_ENV_DIR", data.join("env"))
        .env(
            "PATH",
            std::env::join_paths(cli_paths()).unwrap_or_default(),
        )
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null());
    command
}

pub fn register(data: &Path, origin: &str, code: Option<&str>) -> Result<(), String> {
    std::fs::DirBuilder::new()
        .recursive(true)
        .mode(0o700)
        .create(data)
        .map_err(|err| err.to_string())?;
    if data.join("machine.json").exists() {
        return Ok(());
    }
    let code = code
        .filter(|value| {
            value.starts_with("hx_") && value.len() <= 512 && !value.contains(char::is_whitespace)
        })
        .ok_or_else(|| "A one-time machine registration code is required".to_owned())?;
    let machine = app_binaries()?.join("harnessly-machine");
    let mut command = run_command(&machine, data);
    command
        .args([
            "register",
            "--hub",
            origin,
            "--via",
            "local",
            "--code-file",
            "/dev/stdin",
            "--no-start",
        ])
        .stdin(Stdio::piped());
    let mut child = command
        .spawn()
        .map_err(|_| "The app's machine agent is unavailable".to_owned())?;
    let Some(mut input) = child.stdin.take() else {
        let _ = child.kill();
        let _ = child.wait();
        return Err("The registration input pipe could not open".into());
    };
    if input.write_all(code.as_bytes()).is_err() {
        let _ = child.kill();
        let _ = child.wait();
        return Err("The machine registration process stopped".into());
    }
    drop(input);
    if !child.wait().is_ok_and(|status| status.success()) {
        return Err("The hub did not accept the machine registration".into());
    }
    Ok(())
}

pub fn start(
    data: &Path,
    settings: &RuntimeSettings,
    grants: &[String],
) -> Result<LocalRuntime, String> {
    if installed().is_empty() {
        return Err("Install Codex or Claude Code to run a chat on this Mac".into());
    }
    let paths = cli_paths();
    if !paths.iter().any(|dir| executable(&dir.join("tmux"))) {
        return Err("Install tmux to run a chat on this Mac".into());
    }
    let bins = app_binaries()?;
    let runtime = bins.join("harnessly-runtime");
    let machine = bins.join("harnessly-machine");
    if !executable(&runtime) || !executable(&machine) {
        return Err("This app bundle is missing the local runtime and machine agent".into());
    }
    let cwd = settings
        .folder
        .canonicalize()
        .map_err(|_| "Choose an existing working directory".to_owned())?;
    if !cwd.is_dir() {
        return Err("The working directory is unavailable".into());
    }
    let suffix = device_link::b64_url(&device_link::new_seed()?[..12]);
    let socket_dir = PathBuf::from(format!("/tmp/harnessly-runtime-{suffix}"));
    std::fs::DirBuilder::new()
        .mode(0o700)
        .create(&socket_dir)
        .map_err(|e| e.to_string())?;
    let socket = socket_dir.join("runtime.sock");
    let mut running = LocalRuntime {
        runtime: None,
        machine: None,
        socket_dir,
        tmux_socket: format!("harnessly-{suffix}"),
    };
    let roots = std::env::join_paths(grants)
        .map_err(|_| "The shared folder path is not representable".to_owned())?;
    running.runtime = Some(
        run_command(&runtime, data)
            .env("RUNTIME_GATE_LISTEN", "127.0.0.1:0")
            .env("RUNTIME_GATE_UPSTREAM", "")
            .env("RUNTIME_DESKTOP_SOCKET", &socket)
            .env(
                "RUNTIME_DESKTOP_SANDBOX",
                if settings.sandbox { "on" } else { "off" },
            )
            .env("RUNTIME_DESKTOP_WRITABLE_ROOTS", roots)
            .env("RUNTIME_GENERATE_INIT_PASSWORD", "1")
            .env("RUNTIME_APP_BASE_PATH", "/")
            .env("RUNTIME_WORKSPACE_DIR", &cwd)
            .env("RUNTIME_TMUX_SOCKET", &running.tmux_socket)
            .env("RUNTIME_AGENT_SKILLS", "on")
            .env("RUNTIME_CLI_AUTOUPDATE", "off")
            .current_dir(&cwd)
            .spawn()
            .map_err(|_| "The local runtime did not start".to_owned())?,
    );
    let deadline = Instant::now() + Duration::from_secs(15);
    let port = loop {
        if let Some(port) = ready_port(&socket) {
            break port;
        }
        if Instant::now() >= deadline
            || running
                .runtime
                .as_mut()
                .unwrap()
                .try_wait()
                .ok()
                .flatten()
                .is_some()
        {
            return Err("The local runtime did not become ready".into());
        }
        std::thread::sleep(Duration::from_millis(100));
    };
    let reservation = TcpListener::bind("127.0.0.1:0").map_err(|err| err.to_string())?;
    let agent_port = reservation
        .local_addr()
        .map_err(|err| err.to_string())?
        .port();
    drop(reservation);
    running.machine = Some(
        run_command(&machine, data)
            .env("AGENT_AUTH", "ed25519")
            .env("AGENT_RUNTIME_SOCKET", &socket)
            .env("AGENT_PORT", agent_port.to_string())
            .env("RUNTIME_PORT", port.to_string())
            .env("AGENT_WORK_DIR", &cwd)
            .current_dir(&cwd)
            .spawn()
            .map_err(|_| "The machine agent did not start".to_owned())?,
    );
    Ok(running)
}

fn ready_port(path: &Path) -> Option<u16> {
    let mut connection = UnixStream::connect(path).ok()?;
    let budget = Some(Duration::from_millis(250));
    connection.set_read_timeout(budget).ok()?;
    connection.set_write_timeout(budget).ok()?;
    connection
        .write_all(b"GET /api/health HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n")
        .ok()?;
    let mut lines = BufReader::new(connection).lines();
    if lines.next()?.ok()?.split_ascii_whitespace().nth(1)? != "200" {
        return None;
    }
    for line in lines.take(30) {
        let line = line.ok()?;
        if line.is_empty() {
            break;
        }
        let Some((name, value)) = line.split_once(':') else {
            continue;
        };
        if name.eq_ignore_ascii_case("x-harnessly-cli-port") {
            return value.trim().parse::<u16>().ok().filter(|port| *port != 0);
        }
    }
    None
}
