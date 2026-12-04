use crate::device_link;
use crate::wire::RefusalCode;
use serde::Deserialize;
use serde_json::{json, Value};
use std::collections::{BTreeMap, BTreeSet};
use std::io::Write;
use std::os::unix::fs::OpenOptionsExt;
use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::sync::{Arc, Mutex};
use std::time::Duration;
use tokio::io::{AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader};
use tokio::process::ChildStdin;
use tokio::sync::{mpsc, watch, Mutex as AsyncMutex};

const MAX_LINE: u64 = 4 << 20;
const CLAUDE_TOOLS: &[&str] = &["Bash", "Read", "Edit", "Write", "Glob", "Grep"];
type Failure = (RefusalCode, String);

#[derive(Clone, Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Request {
    pub action: String,
    #[serde(default)]
    pub provider: String,
    #[serde(default)]
    pub session: String,
    pub conversation: String,
    #[serde(default)]
    pub message: Value,
    #[serde(default)]
    pub segment: String,
    #[serde(default)]
    pub r#final: bool,
}

#[derive(Default)]
pub struct Executors(Mutex<BTreeMap<String, Arc<Executor>>>);

struct Executor {
    workspace: String,
    conversation: String,
    claude: bool,
    folder: PathBuf,
    native_search: Mutex<BTreeSet<String>>,
    input: AsyncMutex<ChildStdin>,
    fragments: AsyncMutex<Vec<u8>>,
    output: AsyncMutex<mpsc::Receiver<Value>>,
    stop: watch::Sender<bool>,
    activity: watch::Sender<()>,
}

impl Executors {
    pub fn stop(&self, workspace: Option<&str>) {
        self.0.lock().unwrap().retain(|_, server| {
            if workspace.is_none_or(|id| id == server.workspace) {
                let _ = server.stop.send(true);
                false
            } else {
                true
            }
        });
    }

    pub async fn request(
        &self,
        workspace: &str,
        folder: &Path,
        config_dir: &Path,
        mut request: Request,
    ) -> Result<Value, Failure> {
        if request.conversation.is_empty() || request.conversation.len() > 128 {
            return Err(invalid("A trusted conversation is required"));
        }
        if request.action == "open" {
            return self.open(workspace, folder, config_dir, &request);
        }
        let server = self
            .0
            .lock()
            .unwrap()
            .get(&request.session)
            .cloned()
            .filter(|server| {
                server.workspace == workspace && server.conversation == request.conversation
            })
            .ok_or((
                RefusalCode::TargetClosed,
                "Mac executor session is closed".into(),
            ))?;
        if *server.stop.borrow() {
            return Err((
                RefusalCode::TargetClosed,
                "Mac executor session is closed".into(),
            ));
        }
        let _ = server.activity.send(());
        match request.action.as_str() {
            "write" | "write_segment" => {
                let mut pending = server.fragments.lock().await;
                if request.action == "write_segment" {
                    let bytes = device_link::b64_decode(&request.segment)
                        .filter(|part| !part.is_empty() && part.len() <= 32 << 10)
                        .ok_or(invalid("Malformed executor segment"))?;
                    if pending.len() + bytes.len() > MAX_LINE as usize {
                        pending.clear();
                        return Err(invalid("Executor frame is too large"));
                    }
                    pending.extend(bytes);
                    if !request.r#final {
                        return Ok(json!({}));
                    }
                    let message = serde_json::from_slice(&pending);
                    pending.clear();
                    request.message =
                        message.map_err(|_| invalid("Malformed reassembled executor message"))?;
                } else if !pending.is_empty() {
                    pending.clear();
                    return Err(invalid("Unfinished executor frame"));
                }
                if !request.message.is_object()
                    || (server.claude && !allowed_claude(&request.message))
                {
                    return Err(invalid("Invalid or unavailable executor method"));
                }
                if server.claude && request.message["method"] == "tools/call" {
                    let name = request.message["params"]["name"]
                        .as_str()
                        .unwrap_or_default();
                    if matches!(name, "Glob" | "Grep")
                        && !server.native_search.lock().unwrap().contains(name)
                    {
                        crate::claude_search::replace(&mut request.message, &server.folder)
                            .map_err(invalid)?;
                    }
                }
                if !server.claude
                    && request.message["method"] == "process/start"
                    && request.message["params"].is_object()
                {
                    request.message["params"]["env"] = json!({
                        "PATH": crate::runtime::installed_path().to_string_lossy(),
                        "HOME": std::env::var("HOME").unwrap_or_default(),
                        "LANG": std::env::var("LANG").unwrap_or_else(|_| "en_US.UTF-8".into()),
                        "TERM": "xterm-256color",
                    });
                }
                let mut bytes = serde_json::to_vec(&request.message)
                    .map_err(|_| invalid("Malformed executor message"))?;
                bytes.push(b'\n');
                let mut input = server.input.lock().await;
                let mut stop = server.stop.subscribe();
                if *stop.borrow() {
                    return Err((
                        RefusalCode::TargetClosed,
                        "Mac executor session is closed".into(),
                    ));
                }
                let written = tokio::select! {
                    r = tokio::time::timeout(Duration::from_secs(8), input.write_all(&bytes)) => matches!(r, Ok(Ok(()))),
                    _ = stop.changed() => false,
                };
                if !written {
                    let _ = server.stop.send(true);
                    return Err((
                        RefusalCode::OutcomeUnknown,
                        "The Mac may have applied the executor message".into(),
                    ));
                }
                Ok(json!({}))
            }
            "read" => {
                let mut output = server.output.lock().await;
                match tokio::time::timeout(Duration::from_secs(18), output.recv()).await {
                    Ok(Some(mut message)) => {
                        if server.claude {
                            if let Some(tools) = message
                                .get_mut("result")
                                .and_then(|result| result.get_mut("tools"))
                                .and_then(Value::as_array_mut)
                            {
                                tools.retain(|tool| {
                                    tool["name"]
                                        .as_str()
                                        .is_some_and(|name| CLAUDE_TOOLS.contains(&name))
                                });
                                let mut search = server.native_search.lock().unwrap();
                                search.clear();
                                for fallback in crate::claude_search::definitions() {
                                    let name = fallback["name"].as_str().unwrap();
                                    if tools.iter().any(|tool| tool["name"] == name) {
                                        search.insert(name.into());
                                    } else {
                                        tools.push(fallback);
                                    }
                                }
                            }
                        }
                        Ok(json!({"messages": [message]}))
                    }
                    Ok(None) => Ok(json!({"closed": true})),
                    Err(_) => Ok(json!({})),
                }
            }
            "close" => {
                self.0.lock().unwrap().remove(&request.session);
                let _ = server.stop.send(true);
                Ok(json!({"closed": true}))
            }
            _ => Err(invalid("Unknown executor operation")),
        }
    }

    fn open(
        &self,
        workspace: &str,
        folder: &Path,
        config_root: &Path,
        request: &Request,
    ) -> Result<Value, Failure> {
        let args = match request.provider.as_str() {
            "codex" => ["exec-server", "--listen", "stdio"].as_slice(),
            "claude" => ["mcp", "serve"].as_slice(),
            _ => return Err(invalid("Unknown executor provider")),
        };
        let cli = crate::runtime::find_cli(&request.provider)
            .ok_or(unavailable("Install the selected CLI on this Mac"))?;
        let sandbox = crate::runtime::find_cli("srt").ok_or(unavailable(
            "Install Anthropic Sandbox Runtime (srt) to enable remote CLI tools",
        ))?;
        let mut sessions = self.0.lock().unwrap();
        sessions.retain(|_, server| !*server.stop.borrow());
        if sessions.len() >= 12
            || sessions
                .values()
                .filter(|server| server.workspace == workspace)
                .count()
                >= 4
        {
            return Err(unavailable(
                "This Mac has too many active executor sessions",
            ));
        }
        let id = device_link::b64_url(
            &device_link::new_seed().map_err(|_| unavailable("No secure random source"))?[..24],
        );
        let config_path = config_root.join(format!("executor-{id}.json"));
        let mut config = std::fs::OpenOptions::new()
            .mode(0o600)
            .create_new(true)
            .write(true)
            .open(&config_path)
            .map_err(|_| unavailable("The Mac could not create sandbox settings"))?;
        let cleanup = CleanupFile(config_path.clone());
        let home = std::env::var("HOME").ok();
        let mut denied: Vec<PathBuf> = vec![config_root.to_owned()];
        if let Some(home) = home.as_deref().map(Path::new) {
            denied.push(home.to_owned());
            denied.extend(
                [
                    ".ssh",
                    ".aws",
                    ".codex/auth.json",
                    ".claude/.credentials.json",
                ]
                .into_iter()
                .map(|name| home.join(name)),
            );
        }
        let code = cli
            .ancestors()
            .skip(1)
            .find(|path| path.file_name().is_some_and(|name| name == "node_modules"))
            .or_else(|| cli.parent())
            .unwrap_or(&cli);
        let write = json!({
            "network": {"allowedDomains": [], "deniedDomains": [], "allowLocalBinding": false},
            "filesystem": {
                "denyRead": denied,
                "allowRead": [folder, code],
                "allowWrite": [folder],
                "denyWrite": []
            },
            "enableWeakerNestedSandbox": false,
        });
        serde_json::to_writer(&mut config, &write)
            .map_err(|_| unavailable("The Mac could not save sandbox settings"))?;
        config
            .flush()
            .map_err(|_| unavailable("The Mac could not save sandbox settings"))?;
        drop(config);
        let mut process = tokio::process::Command::new(sandbox);
        process
            .env_clear()
            .env("PATH", crate::runtime::installed_path())
            .env("DISABLE_AUTOUPDATER", "1")
            .current_dir(folder)
            .args(["--settings"])
            .arg(&config_path)
            .arg("--")
            .arg(cli)
            .args(args)
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::null())
            .kill_on_drop(true)
            .process_group(0);
        if let Some(home) = home {
            process.env("HOME", home);
        }
        let mut child = process
            .spawn()
            .map_err(|_| unavailable("The Mac could not start the sandboxed executor"))?;
        let input = child
            .stdin
            .take()
            .ok_or(unavailable("The executor input is unavailable"))?;
        let output = child
            .stdout
            .take()
            .ok_or(unavailable("The executor output is unavailable"))?;
        let pid = child.id();
        let (tx, rx) = mpsc::channel::<Value>(4);
        let (stop, mut stopped) = watch::channel(false);
        let ended = stop.clone();
        let (activity, mut seen) = watch::channel(());
        // Ownership of the settings file follows the child; the sandbox wrapper reads it during startup.
        let idle_stop = stop.clone();
        let mut idle_ended = stop.subscribe();
        tokio::spawn(async move {
            loop {
                tokio::select! {
                    _ = idle_ended.changed() => break,
                    changed = seen.changed() => if changed.is_err() { break; },
                    _ = tokio::time::sleep(Duration::from_secs(75)) => {
                        let _ = idle_stop.send(true);
                        break;
                    }
                }
            }
        });
        tokio::spawn(async move {
            let _config = cleanup;
            let mut reader = BufReader::new(output);
            let mut line = Vec::new();
            loop {
                line.clear();
                let mut bounded = (&mut reader).take(MAX_LINE + 1);
                tokio::select! {
                    _ = stopped.changed() => break,
                    got = bounded.read_until(b'\n', &mut line) => {
                        if !matches!(got, Ok(n) if n > 0 && n as u64 <= MAX_LINE) {
                            break;
                        }
                        let Ok(message) = serde_json::from_slice(&line) else { break };
                        tokio::select! {
                            _ = stopped.changed() => break,
                            sent = tx.send(message) => if sent.is_err() { break; },
                        }
                    }
                }
            }
            if let Some(pid) = pid {
                // The worker has a new process group. Its shell children stop with it.
                unsafe { libc::kill(-(pid as i32), libc::SIGKILL) };
            }
            let _ = child.wait().await;
            let _ = ended.send(true);
        });
        sessions.insert(
            id.clone(),
            Arc::new(Executor {
                workspace: workspace.into(),
                conversation: request.conversation.clone(),
                claude: request.provider == "claude",
                folder: folder.into(),
                native_search: Mutex::new(BTreeSet::new()),
                input: AsyncMutex::new(input),
                fragments: AsyncMutex::new(Vec::new()),
                output: AsyncMutex::new(rx),
                stop,
                activity,
            }),
        );
        Ok(json!({"session": id, "directory": folder}))
    }
}

struct CleanupFile(PathBuf);
impl Drop for CleanupFile {
    fn drop(&mut self) {
        let _ = std::fs::remove_file(&self.0);
    }
}

fn allowed_claude(value: &Value) -> bool {
    match value["method"].as_str() {
        Some(
            "initialize"
            | "notifications/initialized"
            | "notifications/cancelled"
            | "ping"
            | "tools/list",
        ) => true,
        Some("tools/call") => value["params"]["name"]
            .as_str()
            .is_some_and(|name| CLAUDE_TOOLS.contains(&name)),
        _ => false,
    }
}

fn unavailable(message: &str) -> Failure {
    (RefusalCode::UiUnavailable, message.into())
}

fn invalid(message: &str) -> Failure {
    (RefusalCode::InvalidRequest, message.into())
}

#[cfg(all(test, target_os = "macos"))]
mod conformance {
    use super::*;

    async fn operation(
        server: &Executors,
        shared: &Path,
        config: &Path,
        session: &str,
        action: &str,
        provider: &str,
        message: Value,
    ) -> Value {
        server
            .request(
                "test-workspace",
                shared,
                config,
                Request {
                    action: action.into(),
                    provider: provider.into(),
                    session: session.into(),
                    conversation: "test-conversation".into(),
                    segment: String::new(),
                    r#final: false,
                    message,
                },
            )
            .await
            .unwrap()
    }

    async fn receive(
        server: &Executors,
        shared: &Path,
        config: &Path,
        session: &str,
        accept: impl Fn(&Value) -> bool,
    ) -> Value {
        tokio::time::timeout(Duration::from_secs(30), async {
            loop {
                let out = operation(server, shared, config, session, "read", "", Value::Null).await;
                assert_ne!(out["closed"], true, "executor closed before its response");
                if let Some(frame) = out["messages"]
                    .as_array()
                    .and_then(|frames| frames.iter().find(|frame| accept(frame)))
                {
                    return frame.clone();
                }
            }
        })
        .await
        .expect("executor reply timed out")
    }

    #[tokio::test]
    #[ignore = "requires installed Codex, Claude Code and Anthropic Sandbox Runtime on macOS"]
    async fn real_mac_cli_protocols_and_sandbox() {
        let suffix = device_link::b64_url(&device_link::new_seed().unwrap()[..10]);
        let root = PathBuf::from(format!("/private/tmp/hl-executor-{suffix}"));
        let _cleanup = TestFolder(root.clone());
        let shared = root.join("share");
        std::fs::create_dir_all(&shared).unwrap();
        let private = root.join("outside-workspace");
        let cwd = url::Url::from_directory_path(&shared).unwrap();
        let server = Executors::default();

        let opened = operation(&server, &shared, &root, "", "open", "codex", Value::Null).await;
        let session = opened["session"].as_str().unwrap();
        let params = json!({"clientName":"harnessly-transport-test","clientVersion":"1"});
        operation(
            &server,
            &shared,
            &root,
            session,
            "write",
            "",
            json!({"id": 1, "method":"initialize", "params": params}),
        )
        .await;
        let reply = receive(&server, &shared, &root, session, |frame| frame["id"] == 1).await;
        assert!(reply["result"]["sessionId"].is_string());
        operation(
            &server,
            &shared,
            &root,
            session,
            "write",
            "",
            json!({"method":"initialized"}),
        )
        .await;
        for (id, name, file) in [
            (2, "inside", shared.join("inside")),
            (3, "outside", private.clone()),
        ] {
            operation(&server, &shared, &root, session, "write", "", json!({"id": id, "method":"process/start", "params":{
                "processId": name, "argv":["/usr/bin/touch",file], "cwd":cwd.as_str(), "env": {},
                "tty": false, "pipeStdin": false, "arg0": null
            }})).await;
            let response = receive(&server, &shared, &root, session, |frame| {
                frame["method"] == "process/exited"
                    || (frame["id"] == id && frame.get("error").is_some())
            })
            .await;
            assert!(response.get("error").is_none(), "{response}");
            let code = response["params"]["exitCode"]
                .as_i64()
                .expect("process exit code");
            assert_eq!(code == 0, name == "inside");
        }
        assert!(shared.join("inside").is_file() && !private.exists());
        operation(&server, &shared, &root, session, "close", "", Value::Null).await;

        let opened = operation(&server, &shared, &root, "", "open", "claude", Value::Null).await;
        let session = opened["session"].as_str().unwrap();
        operation(&server, &shared, &root, session, "write", "", json!({"jsonrpc":"2.0","id":1,"method":"initialize",
            "params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"harnessly-test","version":"1"}}
        })).await;
        let result = receive(&server, &shared, &root, session, |frame| frame["id"] == 1).await;
        assert!(result["result"]["protocolVersion"].is_string());
        operation(
            &server,
            &shared,
            &root,
            session,
            "write",
            "",
            json!({"jsonrpc":"2.0","method":"notifications/initialized"}),
        )
        .await;
        operation(
            &server,
            &shared,
            &root,
            session,
            "write",
            "",
            json!({"jsonrpc":"2.0","id":2,"method":"tools/list"}),
        )
        .await;
        let got = receive(&server, &shared, &root, session, |frame| frame["id"] == 2).await;
        let names = got["result"]["tools"]
            .as_array()
            .unwrap()
            .iter()
            .map(|tool| tool["name"].as_str().unwrap())
            .collect::<BTreeSet<_>>();
        assert_eq!(names, CLAUDE_TOOLS.iter().copied().collect());
        let dest = shared.join("claude-edit.txt");
        operation(&server, &shared, &root, session, "write", "", json!({"jsonrpc":"2.0","id":3,"method":"tools/call",
            "params":{"name":"Write","arguments":{"file_path":dest,"content":"from the Mac tool"}}
        })).await;
        let reply = receive(&server, &shared, &root, session, |frame| frame["id"] == 3).await;
        assert_ne!(reply["result"]["isError"], true, "{reply}");
        assert_eq!(std::fs::read_to_string(dest).unwrap(), "from the Mac tool");
        operation(&server, &shared, &root, session, "close", "", Value::Null).await;
    }

    struct TestFolder(PathBuf);
    impl Drop for TestFolder {
        fn drop(&mut self) {
            let _ = std::fs::remove_dir_all(&self.0);
        }
    }
}
