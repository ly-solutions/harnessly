use crate::device_link;
use crate::protocol::{self, now_ms};
use crate::workspace::Registry;
use serde::Deserialize;
use serde_json::{json, Value};
use std::collections::BTreeMap;
use std::ffi::OsStr;
use std::fs;
use std::io::{self, Write};
use std::net::Shutdown;
use std::os::unix::fs::{FileTypeExt, MetadataExt, PermissionsExt};
use std::os::unix::net::{UnixListener as StdListener, UnixStream as StdStream};
use std::path::Path;
use std::sync::atomic::AtomicU8;
use std::sync::Arc;
use std::time::Duration;
use tokio::io::{AsyncBufRead, AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader};
use tokio::net::{UnixListener, UnixStream};
use tokio::sync::Semaphore;

const SOCKET: &str = "mcp.sock";
const MAX_MESSAGE: u64 = 128 << 10;
const MAX_CONNECTIONS: usize = 32;

#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
struct Attach {
    workspace_id: String,
}

pub fn bind(root: &Path) -> io::Result<StdListener> {
    fs::set_permissions(root, fs::Permissions::from_mode(0o700))?;
    let socket = root.join(SOCKET);
    if let Ok(meta) = fs::symlink_metadata(&socket) {
        if !meta.file_type().is_socket() || meta.uid() != unsafe { libc::geteuid() } {
            return Err(io::Error::other("invalid local MCP socket path"));
        }
        match StdStream::connect(&socket) {
            Ok(_) => {
                return Err(io::Error::new(
                    io::ErrorKind::AddrInUse,
                    "Agent already running",
                ))
            }
            Err(error) if error.kind() == io::ErrorKind::ConnectionRefused => {
                fs::remove_file(&socket)?
            }
            Err(error) => return Err(error),
        }
    }
    let listener = StdListener::bind(&socket)?;
    fs::set_permissions(socket, fs::Permissions::from_mode(0o600))?;
    listener.set_nonblocking(true)?;
    Ok(listener)
}

pub async fn serve(listener: StdListener, registry: Arc<Registry>) -> io::Result<()> {
    let listener = UnixListener::from_std(listener)?;
    let connections = Arc::new(Semaphore::new(MAX_CONNECTIONS));
    loop {
        let (connection, _) = listener.accept().await?;
        if !connection
            .peer_cred()
            .is_ok_and(|peer| peer.uid() == unsafe { libc::geteuid() })
        {
            continue;
        }
        let Ok(permit) = connections.clone().try_acquire_owned() else {
            continue;
        };
        let registry = registry.clone();
        tokio::spawn(async move {
            let _permit = permit;
            let _ = serve_mcp(connection, registry).await;
        });
    }
}

async fn read_frame(reader: &mut (impl AsyncBufRead + Unpin)) -> io::Result<Option<Value>> {
    let mut line = Vec::new();
    let size = reader
        .take(MAX_MESSAGE + 1)
        .read_until(b'\n', &mut line)
        .await?;
    if size == 0 {
        return Ok(None);
    }
    if size as u64 > MAX_MESSAGE || line.last() != Some(&b'\n') {
        return Err(io::Error::other("invalid MCP frame size"));
    }
    Ok(Some(serde_json::from_slice(&line)?))
}

async fn serve_mcp(connection: UnixStream, registry: Arc<Registry>) -> io::Result<()> {
    let (reader, mut writer) = connection.into_split();
    let mut reader = BufReader::new(reader);
    let registration = tokio::time::timeout(Duration::from_secs(5), read_frame(&mut reader))
        .await
        .map_err(io::Error::other)??
        .ok_or_else(|| io::Error::other("missing workspace attachment"))?;
    let registration: Attach = serde_json::from_value(registration)?;
    let workspace = registration.workspace_id;
    if !registry.has_workspace(&workspace) {
        return Err(io::Error::other("unknown workspace"));
    }
    let conversation = format!(
        "local-{}",
        device_link::b64_url(&device_link::new_seed().map_err(io::Error::other)?[..16])
    );
    let session = Arc::new(AtomicU8::new(0));
    let mut issued = BTreeMap::<String, (u64, String)>::new();
    let mut changes = registry.local_changes();
    loop {
        let request = tokio::select! {
            frame = read_frame(&mut reader) => frame?,
            update = changes.changed() => {
                if update.is_err() { break; }
                if session.load(std::sync::atomic::Ordering::Acquire) == 2 {
                    writer.write_all(b"{\"jsonrpc\":\"2.0\",\"method\":\"notifications/tools/list_changed\"}\n").await?;
                }
                continue;
            }
        };
        let Some(mut request) = request else { break };
        if request["method"] == "tools/call"
            && request["params"].is_object()
            && !request["id"].is_null()
        {
            if issued.len() >= 4096 {
                return Err(io::Error::other(
                    "this MCP connection used too many request IDs",
                ));
            }
            let default_deadline = now_ms() + 45_000;
            let key = request["id"].to_string();
            let (deadline, idempotency) = issued.entry(key).or_insert_with(|| {
                let random = device_link::new_seed()
                    .map(|seed| device_link::b64_url(&seed[..16]))
                    .unwrap_or_default();
                (default_deadline, format!("{default_deadline}:{random}"))
            });
            request["params"]["_meta"] = json!({
                "harnessly/conversationId": conversation,
                "harnessly/machineId": "local",
                "harnessly/deadlineUnixMs": deadline,
                "harnessly/idempotencyKey": idempotency,
            });
        }
        let reply = protocol::handle(
            Arc::downgrade(&registry),
            &workspace,
            session.clone(),
            request,
            false,
        )
        .await;
        if !reply.is_null() {
            let mut raw = serde_json::to_vec(&reply)?;
            raw.push(b'\n');
            writer.write_all(&raw).await?;
        }
    }
    Ok(())
}

pub fn stdio(root: &Path, workspace: &OsStr) -> io::Result<()> {
    let workspace = workspace
        .to_str()
        .ok_or_else(|| io::Error::other("invalid workspace ID"))?;
    let mut socket = StdStream::connect(root.join(SOCKET))?;
    serde_json::to_writer(&mut socket, &json!({"workspaceId": workspace}))?;
    socket.write_all(b"\n")?;
    let mut sending = socket.try_clone()?;
    std::thread::spawn(move || {
        let _ = io::copy(&mut io::stdin().lock(), &mut sending);
        let _ = sending.shutdown(Shutdown::Write);
    });
    let _ = io::copy(&mut socket, &mut io::stdout().lock())?;
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn local_socket_initializes_and_uses_the_same_permissions() {
        let suffix = device_link::b64_url(&device_link::new_seed().unwrap()[..6]);
        let root = Path::new("/tmp").join(format!("hl-mcp-{suffix}"));
        fs::create_dir(&root).unwrap();
        let workspace = "844c65a5-98e4-4259-8c28-b02568ff89ab";
        fs::write(
            root.join("workspaces.json"),
            json!({workspace: {"origin": "https://hub.example.com"}}).to_string(),
        )
        .unwrap();
        let listener = bind(&root).unwrap();
        let registry = Registry::open(root.clone(), tokio::runtime::Handle::current()).unwrap();
        let run = tokio::spawn(serve(listener, registry.clone()));
        let mut connection = UnixStream::connect(root.join(SOCKET)).await.unwrap();
        for msg in [
            json!({"workspaceId": workspace}),
            json!({"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}),
            json!({"jsonrpc":"2.0","method":"notifications/initialized"}),
            json!({"jsonrpc":"2.0","id":2,"method":"tools/list"}),
        ] {
            connection
                .write_all(format!("{msg}\n").as_bytes())
                .await
                .unwrap();
        }
        let mut reader = BufReader::new(&mut connection);
        let init = read_frame(&mut reader).await.unwrap().unwrap();
        assert_eq!(init["result"]["capabilities"]["tools"]["listChanged"], true);
        assert_eq!(init["result"]["protocolVersion"], "2025-03-26");
        let tools = read_frame(&mut reader).await.unwrap().unwrap();
        assert_eq!(tools["id"], 2);
        assert_eq!(tools["result"]["tools"], json!([]));
        registry.pause(true);
        assert_eq!(
            read_frame(&mut reader).await.unwrap().unwrap()["method"],
            "notifications/tools/list_changed"
        );
        run.abort();
        drop(connection);
        fs::remove_dir_all(root).unwrap();
    }
}
