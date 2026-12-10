//! The shell as a device of the hub (HRN-1900, docs/hub/devices.md): its own WebSocket link to the hub, signed with an
//! Ed25519 key kept in the system's keychain, open whether or not a window is. The hub carries an agent's tool call over
//! it (`device.call`); the shell does it only when the person allowed that right here, in the shell's own settings, and
//! answers with the result. The hub can take a right away (`device.revoke`): the shell turns it off and says what is left.
//!
//! This file knows nothing of Tauri (device.rs wires it to the app), so its logic is tested on its own.

use futures_util::{SinkExt, StreamExt};
use ring::rand::{SecureRandom, SystemRandom};
use ring::signature::{Ed25519KeyPair, KeyPair};
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::future::Future;
use std::path::{Path, PathBuf};
use std::pin::Pin;
use std::sync::atomic::AtomicU8;
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};
use tokio::sync::{mpsc, watch};
use tokio_tungstenite::tungstenite::client::IntoClientRequest;
use tokio_tungstenite::tungstenite::protocol::frame::coding::CloseCode;
use tokio_tungstenite::tungstenite::protocol::WebSocketConfig;
use tokio_tungstenite::tungstenite::{self, Message};
use url::Url;

/// The first line of the signed dial (hubproto.DeviceDialDomain).
pub const DIAL_DOMAIN: &str = "harnessly-device-dial-v1";
pub const DIAL_PATH: &str = "/device/v1";
const REQUESTS_DIAL_PATH: &str = "/device/requests/v1";
const DIAL_SCHEME: &str = "Harnessly-Ed25519";
/// The hub's close code for a device the person disconnected (hubproto.CloseRevoked).
const CLOSE_REVOKED: u16 = 4010;
const MAX_FRAME: usize = 32 << 20;
/// Client-side liveness: ping the hub and drop half-open sockets (sleep, Wi-Fi switch, NAT drop) if it stays silent.
const PING_EVERY: Duration = Duration::from_secs(25);
const PONG_TIMEOUT: Duration = Duration::from_secs(60);
/// The most of a file files.read gives, and of the clipboard.
pub const MAX_FILE: u64 = 2 << 20;
/// The long side of a screenshot, in pixels.
const MAX_SIDE: u32 = 1600;
const MAX_ENTRIES: usize = 2000;

/// The rights the person grants on this computer (hubproto.AllGrants). Files is the list of folders files.* may read.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct Grants {
    #[serde(default, skip_serializing_if = "is_false")]
    pub screen: bool,
    #[serde(default, skip_serializing_if = "is_false")]
    pub browser: bool,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub files: Vec<String>,
    #[serde(default, skip_serializing_if = "is_false")]
    pub apps: bool,
    #[serde(default, skip_serializing_if = "is_false")]
    pub clipboard: bool,
}

fn is_false(b: &bool) -> bool {
    !*b
}

impl Grants {
    /// The grants with the named rights taken away.
    pub fn without(&self, names: &[String]) -> Grants {
        let mut g = self.clone();
        for n in names {
            match n.as_str() {
                "screen" => g.screen = false,
                "browser" => g.browser = false,
                "files" => g.files.clear(),
                "apps" => g.apps = false,
                "clipboard" => g.clipboard = false,
                _ => {}
            }
        }
        g
    }

    /// Whether a tool may run: Ok, or the protocol's error string.
    pub fn allows(&self, tool: &str) -> Result<(), String> {
        let (granted, right) = match tool {
            "screenshot" => (self.screen, "экран"),
            "browser.open" => (self.browser, "браузер"),
            "files.list" | "files.read" => (!self.files.is_empty(), "папки"),
            "apps.open" => (self.apps, "приложения"),
            "clipboard.read" | "clipboard.write" => (self.clipboard, "буфер обмена"),
            _ => return Err(format!("unsupported: no tool {tool}")),
        };
        if granted {
            Ok(())
        } else {
            Err(format!("policy_denied: на этом компьютере не разрешено: {right}"))
        }
    }

    /// Absolute folders only, once each.
    pub fn clean(mut self) -> Grants {
        let mut seen = Vec::new();
        self.files.retain(|f| {
            let keep = Path::new(f).is_absolute() && !seen.contains(f);
            if keep {
                seen.push(f.clone());
            }
            keep
        });
        self
    }
}

/// What the app keeps of its pairing in config.json; the key itself is in the keychain under the id.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct DeviceConfig {
    pub id: String,
    /// The hub's origin, `https://hub.example.com`.
    pub hub: String,
    #[serde(default)]
    pub grants: Grants,
}

// ── keys and the signed dial ────────────────────────────────────────────────────────────────────────────────────────

/// A fresh Ed25519 seed.
pub fn new_seed() -> Result<[u8; 32], String> {
    let mut seed = [0u8; 32];
    SystemRandom::new().fill(&mut seed).map_err(|_| "no randomness".to_string())?;
    Ok(seed)
}

/// The public key of a seed, as the hub takes it at pairing (base64 with padding).
pub fn public_key(seed: &[u8; 32]) -> Result<String, String> {
    let pair = Ed25519KeyPair::from_seed_unchecked(seed).map_err(|e| e.to_string())?;
    Ok(b64_std(pair.public_key().as_ref()))
}

/// The host of a dial URL as both sides spell it in the signature (hubproto.DialHost): lower-case, the port only when
/// it is not the scheme's own.
pub fn dial_host(u: &Url) -> Option<String> {
    let host = u.host_str()?.to_ascii_lowercase();
    Some(match u.port() {
        Some(p) => format!("{host}:{p}"),
        None => host,
    })
}

/// The WebSocket address of the device link of a hub's origin.
pub fn dial_url(hub: &str) -> Result<Url, String> {
    let mut u = Url::parse(hub).map_err(|e| format!("bad hub address: {e}"))?;
    let scheme = match u.scheme() {
        "https" => "wss",
        "http" => "ws",
        other => return Err(format!("bad hub address scheme: {other}")),
    };
    u.set_scheme(scheme).map_err(|_| "bad hub address".to_string())?;
    u.set_path(DIAL_PATH);
    u.set_query(None);
    u.set_fragment(None);
    Ok(u)
}

/// The Authorization value of a dial (hubproto.SignDeviceDial): the domain, the device, the time, the nonce and the
/// host, one per line, signed.
pub fn dial_header(seed: &[u8; 32], id: &str, t: i64, nonce: &[u8; 16], host: &str) -> Result<String, String> {
    let pair = Ed25519KeyPair::from_seed_unchecked(seed).map_err(|e| e.to_string())?;
    let n = b64_url(nonce);
    let msg = format!("{DIAL_DOMAIN}\n{id}\n{t}\n{n}\n{}", host.to_ascii_lowercase());
    let sig = pair.sign(msg.as_bytes());
    Ok(format!("{DIAL_SCHEME} m={id}, t={t}, n={n}, s={}", b64_url(sig.as_ref())))
}

const STD: &[u8; 64] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
const URL_SAFE: &[u8; 64] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_";

fn b64(data: &[u8], alphabet: &[u8; 64], pad: bool) -> String {
    let mut out = String::with_capacity(data.len().div_ceil(3) * 4);
    for chunk in data.chunks(3) {
        let b = [chunk[0], *chunk.get(1).unwrap_or(&0), *chunk.get(2).unwrap_or(&0)];
        let n = (u32::from(b[0]) << 16) | (u32::from(b[1]) << 8) | u32::from(b[2]);
        for i in 0..4 {
            if i <= chunk.len() {
                out.push(alphabet[(n >> (18 - 6 * i) & 63) as usize] as char);
            } else if pad {
                out.push('=');
            }
        }
    }
    out
}

pub fn b64_std(data: &[u8]) -> String {
    b64(data, STD, true)
}

pub fn b64_url(data: &[u8]) -> String {
    b64(data, URL_SAFE, false)
}

/// Where the device's key lives: the macOS keychain; elsewhere a file only its owner reads, beside config.json.
pub struct KeyStore {
    #[cfg_attr(target_os = "macos", allow(dead_code))]
    dir: PathBuf,
}

impl KeyStore {
    pub fn new(dir: PathBuf) -> KeyStore {
        KeyStore { dir }
    }

    #[cfg(target_os = "macos")]
    fn entry(id: &str) -> Result<keyring::Entry, String> {
        keyring::Entry::new(crate::keychain::SERVICE, &format!("device-key:{id}")).map_err(|e| format!("keychain: {e}"))
    }

    #[cfg(target_os = "macos")]
    pub fn get_or_create(&self, id: &str) -> Result<[u8; 32], String> {
        let entry = Self::entry(id)?;
        match entry.get_password() {
            Ok(raw) => seed_from_text(&raw),
            Err(keyring::Error::NoEntry) => {
                let key = new_seed()?;
                self.put(id, &key)?;
                Ok(key)
            }
            Err(err) => Err(err.to_string()),
        }
    }

    #[cfg(not(target_os = "macos"))]
    pub fn get_or_create(&self, id: &str) -> Result<[u8; 32], String> {
        match std::fs::read_to_string(self.path(id)) {
            Ok(raw) => seed_from_text(&raw),
            Err(err) if err.kind() == std::io::ErrorKind::NotFound => {
                let key = new_seed()?;
                self.put(id, &key)?;
                Ok(key)
            }
            Err(err) => Err(err.to_string()),
        }
    }

    #[cfg(target_os = "macos")]
    pub fn erase(&self, id: &str) -> Result<(), String> {
        match Self::entry(id)?.delete_credential() {
            Ok(()) | Err(keyring::Error::NoEntry) => Ok(()),
            Err(err) => Err(err.to_string()),
        }
    }

    #[cfg(not(target_os = "macos"))]
    pub fn erase(&self, id: &str) -> Result<(), String> {
        match std::fs::remove_file(self.path(id)) {
            Ok(()) => Ok(()),
            Err(err) if err.kind() == std::io::ErrorKind::NotFound => Ok(()),
            Err(err) => Err(err.to_string()),
        }
    }

    #[cfg(target_os = "macos")]
    pub fn put(&self, id: &str, seed: &[u8; 32]) -> Result<(), String> {
        Self::entry(id)?.set_password(&b64_std(seed)).map_err(|e| format!("keychain: {e}"))
    }

    #[cfg(target_os = "macos")]
    pub fn get(&self, id: &str) -> Result<[u8; 32], String> {
        seed_from_text(&Self::entry(id)?.get_password().map_err(|e| format!("keychain: {e}"))?)
    }

    #[cfg(target_os = "macos")]
    pub fn delete(&self, id: &str) {
        if let Ok(e) = Self::entry(id) {
            let _ = e.delete_credential();
        }
    }

    #[cfg(not(target_os = "macos"))]
    fn path(&self, id: &str) -> PathBuf {
        self.dir.join(format!("device-{}.key", id.replace(['/', '\\', '.'], "_")))
    }

    #[cfg(not(target_os = "macos"))]
    pub fn put(&self, id: &str, seed: &[u8; 32]) -> Result<(), String> {
        std::fs::create_dir_all(&self.dir).map_err(|e| e.to_string())?;
        let path = self.path(id);
        std::fs::write(&path, b64_std(seed)).map_err(|e| e.to_string())?;
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o600)).map_err(|e| e.to_string())?;
        }
        Ok(())
    }

    #[cfg(not(target_os = "macos"))]
    pub fn get(&self, id: &str) -> Result<[u8; 32], String> {
        seed_from_text(&std::fs::read_to_string(self.path(id)).map_err(|e| e.to_string())?)
    }

    #[cfg(not(target_os = "macos"))]
    pub fn delete(&self, id: &str) {
        let _ = std::fs::remove_file(self.path(id));
    }
}

fn seed_from_text(s: &str) -> Result<[u8; 32], String> {
    let raw = b64_decode(s.trim()).ok_or("the kept key is unreadable")?;
    raw.try_into().map_err(|_| "the kept key is unreadable".to_string())
}

pub(crate) fn b64_decode(s: &str) -> Option<Vec<u8>> {
    let mut out = Vec::with_capacity(s.len() * 3 / 4);
    let (mut acc, mut bits) = (0u32, 0u32);
    for c in s.bytes().filter(|&c| c != b'=') {
        let v = STD.iter().position(|&a| a == c)? as u32;
        acc = (acc << 6) | v;
        bits += 6;
        if bits >= 8 {
            bits -= 8;
            out.push((acc >> bits) as u8);
            acc &= (1 << bits) - 1;
        }
    }
    Some(out)
}

// ── the link ────────────────────────────────────────────────────────────────────────────────────────────────────────

/// The link's state as the settings show it.
#[derive(Debug, Clone, Default, PartialEq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Status {
    /// off, connecting, online, waiting (redials after an error), revoked.
    pub state: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
    /// The last tool the hub asked for, and which machine asked.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub last_call: Option<String>,
}

pub type MCPReply = Pin<Box<dyn Future<Output = Value> + Send>>;
pub type MCPHandler = dyn Fn(Arc<AtomicU8>, Value) -> MCPReply + Send + Sync;
type PersistRevocation = dyn Fn(&Grants, &[String]) -> Result<(), String> + Send + Sync;
type ReceiveChatFeed = dyn Fn(Value) + Send + Sync;

/// What the link shares with the app: the rights (the app changes them, the link reads them), the status, and what
/// the app does when the hub changes them or disconnects the device.
pub struct Shared {
    pub grants: Mutex<Grants>,
    mcp: Option<Box<MCPHandler>>,
    persist_revocation: Option<Box<PersistRevocation>>,
    chat_feed: Option<Box<ReceiveChatFeed>>,
    online_changed: Option<Box<dyn Fn() + Send + Sync>>,
    pub status: Mutex<Status>,
    out: Mutex<Option<mpsc::UnboundedSender<String>>>,
    /// Saves the rights after the hub took some away.
    pub on_grants: Box<dyn Fn(&Grants) + Send + Sync>,
    /// The person disconnected the device in the hub: the app forgets the pairing.
    pub on_revoked: Box<dyn Fn() + Send + Sync>,
}

impl Shared {
    pub fn new(
        grants: Grants,
        on_grants: Box<dyn Fn(&Grants) + Send + Sync>,
        on_revoked: Box<dyn Fn() + Send + Sync>,
    ) -> Arc<Shared> {
        Arc::new(Shared {
            grants: Mutex::new(grants),
            mcp: None,
            persist_revocation: None,
            chat_feed: None,
            online_changed: None,
            status: Mutex::new(Status { state: "off".into(), ..Default::default() }),
            out: Mutex::new(None),
            on_grants,
            on_revoked,
        })
    }

    pub fn new_mcp(
        grants: Grants,
        persist_revocation: Box<PersistRevocation>,
        on_revoked: Box<dyn Fn() + Send + Sync>,
        mcp: Box<MCPHandler>,
        chat_feed: Box<ReceiveChatFeed>,
        online_changed: Box<dyn Fn() + Send + Sync>,
    ) -> Arc<Shared> {
        let mut shared = Self::new(grants, Box::new(|_| {}), on_revoked);
        let config = Arc::get_mut(&mut shared).unwrap();
        config.mcp = Some(mcp);
        config.chat_feed = Some(chat_feed);
        config.online_changed = Some(online_changed);
        config.persist_revocation = Some(persist_revocation);
        shared
    }

    pub fn announce_mcp_tools(&self) {
        if let Some(out) = self.out.lock().unwrap().as_ref() {
            if self.mcp.is_some() {
                let _ = out.send(json!({"event": "device.mcp", "message": {
                    "jsonrpc": "2.0", "method": "notifications/tools/list_changed"
                }}).to_string());
            }
        }
    }

    fn set_state(&self, state: &str, error: Option<String>) {
        let mut s = self.status.lock().unwrap();
        let changed = (s.state == "online") != (state == "online");
        s.state = state.into();
        s.error = error;
        drop(s);
        if changed {
            if let Some(callback) = &self.online_changed {
                callback();
            }
        }
    }

    /// The person changed the rights here: kept, and told to the hub when the link is up.
    pub fn set_grants(&self, g: Grants) {
        let g = g.clean();
        *self.grants.lock().unwrap() = g.clone();
        if let Some(out) = self.out.lock().unwrap().as_ref() {
            let _ = out.send(json!({"event": "device.grants", "grants": g}).to_string());
        }
        self.announce_mcp_tools();
    }
}

/// A running link; dropping it does not stop it, stop() does.
pub struct LinkHandle {
    stop: watch::Sender<bool>,
    reconnect: watch::Sender<u64>,
}

impl LinkHandle {
    pub fn stop(&self) {
        let _ = self.stop.send(true);
    }

    /// Drops any stuck socket or backoff wait and redials the hub immediately.
    pub fn reconnect(&self) {
        self.reconnect.send_modify(|n| *n = n.wrapping_add(1));
    }
}

/// What the app tells the hub of itself.
#[derive(Clone)]
pub struct Identity {
    pub id: String,
    pub hub: String,
    pub seed: [u8; 32],
    pub shell_version: String,
}

/// The link and the future that runs it (the app spawns it on its runtime): it dials, keeps the link, and redials with a
/// backoff until stopped or until the hub says the device was disconnected.
pub fn start(me: Identity, shared: Arc<Shared>) -> (LinkHandle, impl std::future::Future<Output = ()> + Send + 'static) {
    start_with_keepalive(me, shared, PING_EVERY, PONG_TIMEOUT)
}

fn start_with_keepalive(
    me: Identity,
    shared: Arc<Shared>,
    ping_every: Duration,
    pong_timeout: Duration,
) -> (LinkHandle, impl std::future::Future<Output = ()> + Send + 'static) {
    let (stop_tx, stop_rx) = watch::channel(false);
    let (reconnect_tx, reconnect_rx) = watch::channel(0u64);
    (
        LinkHandle { stop: stop_tx, reconnect: reconnect_tx },
        run(me, shared, stop_rx, reconnect_rx, ping_every, pong_timeout),
    )
}

enum End {
    RequestsOnly,
    RestoreToolLink,
    Reconnect,
    Stopped,
    Revoked,
    Lost(String),
}

async fn run(
    me: Identity,
    shared: Arc<Shared>,
    mut stop: watch::Receiver<bool>,
    mut reconnect: watch::Receiver<u64>,
    ping_every: Duration,
    pong_timeout: Duration,
) {
    let mut backoff = Duration::from_secs(1);
    loop {
        if *stop.borrow() {
            break;
        }
        let _ = reconnect.borrow_and_update();
        shared.set_state("connecting", None);
        let started = Instant::now();
        let mut end = link_once(&me, &shared, &mut stop, &mut reconnect, false, ping_every, pong_timeout).await;
        if matches!(end, End::RequestsOnly) {
            shared.set_state("waiting", Some("Device tools are off".into()));
            end = link_once(&me, &shared, &mut stop, &mut reconnect, true, ping_every, pong_timeout).await;
        }
        match end {
            End::RestoreToolLink => {
                backoff = Duration::from_secs(1);
            }
            End::Reconnect => {
                backoff = Duration::from_secs(1);
                continue;
            }
            End::RequestsOnly => unreachable!("the requests link does not fall back"),
            End::Stopped => break,
            End::Revoked => {
                shared.set_state("revoked", None);
                (shared.on_revoked)();
                return;
            }
            End::Lost(err) => shared.set_state("waiting", Some(err)),
        }
        if started.elapsed() > Duration::from_secs(60) {
            backoff = Duration::from_secs(1);
        }
        tokio::select! {
            _ = tokio::time::sleep(backoff) => {
                backoff = (backoff * 2).min(Duration::from_secs(60));
            }
            _ = stop.changed() => {}
            _ = reconnect.changed() => {
                backoff = Duration::from_secs(1);
            }
        }
    }
    *shared.out.lock().unwrap() = None;
    shared.set_state("off", None);
}

fn now_unix() -> i64 {
    SystemTime::now().duration_since(UNIX_EPOCH).map(|d| d.as_secs() as i64).unwrap_or(0)
}

/// Whether the body of a refused dial is the hub's word that the device is gone (hubproto.IsRevokedDial).
pub fn is_revoked_dial(body: &[u8]) -> bool {
    let v: Value = serde_json::from_slice(body).unwrap_or(Value::Null);
    v["details"]["reason"] == "revoked"
}

async fn link_once(
    me: &Identity,
    shared: &Arc<Shared>,
    stop: &mut watch::Receiver<bool>,
    reconnect: &mut watch::Receiver<u64>,
    requests_only: bool,
    ping_every: Duration,
    pong_timeout: Duration,
) -> End {
    let mut url = match dial_url(&me.hub) {
        Ok(u) => u,
        Err(e) => return End::Lost(e),
    };
    if requests_only {
        url.set_path(REQUESTS_DIAL_PATH);
    }
    let Some(host) = dial_host(&url) else { return End::Lost("bad hub address".into()) };
    let mut nonce = [0u8; 16];
    if SystemRandom::new().fill(&mut nonce).is_err() {
        return End::Lost("no randomness".into());
    }
    let auth = match dial_header(&me.seed, &me.id, now_unix(), &nonce, &host) {
        Ok(a) => a,
        Err(e) => return End::Lost(e),
    };
    let mut req = match url.as_str().into_client_request() {
        Ok(r) => r,
        Err(e) => return End::Lost(e.to_string()),
    };
    let headers = req.headers_mut();
    if let Ok(v) = auth.parse() {
        headers.insert("Authorization", v);
    }
    if let Ok(v) = me.shell_version.parse() {
        headers.insert("X-Harnessly-Shell-Version", v);
    }
    let mut cfg = WebSocketConfig::default();
    let limit = if requests_only { 256 << 10 } else { MAX_FRAME };
    cfg.max_message_size = Some(limit);
    cfg.max_frame_size = Some(limit);
    let dial = tokio_tungstenite::connect_async_with_config(req, Some(cfg), false);
    let ws = tokio::select! {
        r = tokio::time::timeout(Duration::from_secs(30), dial) => r,
        _ = stop.changed() => return End::Stopped,
        _ = reconnect.changed() => return End::Reconnect,
    };
    let ws = match ws {
        Err(_) => return End::Lost("the hub did not answer".into()),
        Ok(Err(tungstenite::Error::Http(resp))) => {
            if resp.status() == 403 && is_revoked_dial(resp.body().as_deref().unwrap_or_default()) {
                return End::Revoked;
            }
            if !requests_only && resp.status() == 404 && shared.chat_feed.is_some() {
                return End::RequestsOnly;
            }
            return End::Lost(format!("the hub refused the link: {}", resp.status()));
        }
        Ok(Err(e)) => return End::Lost(e.to_string()),
        Ok(Ok((ws, _))) => ws,
    };
    if requests_only {
        return request_feed(ws, shared, stop, reconnect, ping_every, pong_timeout).await;
    }
    let (mut sink, mut stream) = ws.split();
    let (out_tx, mut out_rx) = mpsc::unbounded_channel::<String>();
    let hello = {
        let g = shared.grants.lock().unwrap().clone();
        json!({"event": "device.hello", "shellVersion": me.shell_version, "os": std::env::consts::OS,
            "arch": std::env::consts::ARCH, "grants": g, "mcp": shared.mcp.is_some(),
            "chatFeed": shared.chat_feed.is_some()})
    };
    if sink.send(Message::text(hello.to_string())).await.is_err() {
        return End::Lost("the link broke at hello".into());
    }
    *shared.out.lock().unwrap() = Some(out_tx.clone());
    shared.set_state("online", None);
    let mcp_session = Arc::new(AtomicU8::new(0));
    let mut ping = tokio::time::interval(ping_every);
    ping.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Delay);
    ping.tick().await;
    let mut last_rx = Instant::now();
    let end = loop {
        tokio::select! {
            _ = stop.changed() => {
                let _ = sink.send(Message::Close(None)).await;
                break End::Stopped;
            }
            _ = reconnect.changed() => {
                let _ = sink.send(Message::Close(None)).await;
                break End::Reconnect;
            }
            _ = ping.tick() => {
                if last_rx.elapsed() > pong_timeout {
                    let _ = sink.send(Message::Close(None)).await;
                    break End::Lost("the hub stopped answering pings".into());
                }
                if sink.send(Message::Ping(Default::default())).await.is_err() {
                    break End::Lost("the link broke".into());
                }
            }
            Some(frame) = out_rx.recv() => {
                if sink.send(Message::text(frame)).await.is_err() {
                    break End::Lost("the link broke".into());
                }
            }
            msg = stream.next() => match msg {
                None => break End::Lost("the hub closed the link".into()),
                Some(Err(e)) => break End::Lost(e.to_string()),
                Some(Ok(Message::Text(text))) => {
                    last_rx = Instant::now();
                    let shared = shared.clone();
                    let out = out_tx.clone();
                    let text = text.to_string();
                    let session = mcp_session.clone();
                    tokio::spawn(async move {
                        if let Some(answer) = handle_session(&shared, session, &text).await {
                            let _ = out.send(answer);
                        }
                    });
                }
                Some(Ok(Message::Ping(_))) => {
                    last_rx = Instant::now();
                    // Flush the Pong tungstenite queued on the split stream even when the link is idle.
                    if sink.flush().await.is_err() {
                        break End::Lost("the link broke".into());
                    }
                }
                Some(Ok(Message::Close(frame))) => {
                    if frame.as_ref().map(|f| f.code) == Some(CloseCode::from(CLOSE_REVOKED)) {
                        break End::Revoked;
                    }
                    break End::Lost(frame.map(|f| f.reason.to_string()).filter(|r| !r.is_empty())
                        .unwrap_or_else(|| "the hub closed the link".into()));
                }
                Some(Ok(_)) => {
                    last_rx = Instant::now();
                }
            },
        }
    };
    *shared.out.lock().unwrap() = None;
    end
}

// The fallback link is deliberately read-only. It does not publish grants or use
// the tool dispatcher, even if a tool frame reaches this connection.
async fn request_feed(
    mut ws: tokio_tungstenite::WebSocketStream<tokio_tungstenite::MaybeTlsStream<tokio::net::TcpStream>>,
    shared: &Arc<Shared>,
    stop: &mut watch::Receiver<bool>,
    reconnect: &mut watch::Receiver<u64>,
    ping_every: Duration,
    pong_timeout: Duration,
) -> End {
    let feed = shared.chat_feed.as_ref().expect("only agents with a feed open this link");
    let mut ping = tokio::time::interval(ping_every);
    ping.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Delay);
    ping.tick().await;
    let mut last_rx = Instant::now();
    let end = loop {
        let message = tokio::select! {
            _ = stop.changed() => break End::Stopped,
            _ = reconnect.changed() => break End::Reconnect,
            _ = ping.tick() => {
                if last_rx.elapsed() > pong_timeout {
                    break End::Lost("the hub stopped answering pings".into());
                }
                if ws.send(Message::Ping(Default::default())).await.is_err() {
                    break End::Lost("The requests link broke".into());
                }
                continue;
            }
            message = ws.next() => message,
        };
        match message {
            Some(Ok(Message::Text(text))) => {
                last_rx = Instant::now();
                let Ok(frame) = serde_json::from_str::<Value>(&text) else { continue };
                let Some(id) = frame.get("id") else { continue };
                if frame["op"] != "device.chat_feed" || !frame["chats"].is_array() {
                    let refused = json!({"id": id, "ok": false, "error": "Unsupported on a requests link"});
                    if ws.send(Message::text(refused.to_string())).await.is_err() {
                        break End::Lost("The requests link could not answer".into());
                    }
                    continue;
                }
                let enabled = frame["enableToolLink"] == true;
                feed(json!({"chats": [], "desktopRequests": frame["desktopRequests"].as_array().cloned().unwrap_or_default()}));
                let reply = json!({"id": id, "ok": true, "result": {}});
                if ws.send(Message::text(reply.to_string())).await.is_err() {
                    break End::Lost("The requests link could not answer".into());
                }
                if enabled {
                    break End::RestoreToolLink;
                }
            }
            Some(Ok(Message::Ping(_))) => {
                last_rx = Instant::now();
                if ws.flush().await.is_err() {
                    break End::Lost("The requests link broke".into());
                }
            }
            Some(Ok(Message::Close(frame))) => {
                if frame.as_ref().map(|f| f.code) == Some(CloseCode::from(CLOSE_REVOKED)) {
                    break End::Revoked;
                }
                break End::Lost("The hub closed the requests link".into());
            }
            Some(Ok(_)) => {
                last_rx = Instant::now();
            }
            Some(Err(e)) => break End::Lost(e.to_string()),
            None => break End::Lost("The hub closed the requests link".into()),
        }
    };
    feed(json!({"chats": [], "desktopRequests": []}));
    let _ = ws.close(None).await;
    end
}

/// One request of the hub: the answer frame, or None for a frame that is not a request.
#[cfg(test)]
async fn handle(shared: &Shared, text: &str) -> Option<String> {
    handle_session(shared, Arc::new(AtomicU8::new(0)), text).await
}

async fn handle_session(shared: &Shared, session: Arc<AtomicU8>, text: &str) -> Option<String> {
    let req: Value = serde_json::from_str(text).ok()?;
    let id = req.get("id")?.clone();
    let op = req["op"].as_str()?.to_string();
    let result: Result<Value, String> = match op.as_str() {
        "device.revoke" => {
            let names: Vec<String> = serde_json::from_value(req["grants"].clone()).unwrap_or_default();
            let left = shared.grants.lock().unwrap().without(&names);
            *shared.grants.lock().unwrap() = left.clone();
            let saved = match &shared.persist_revocation {
                Some(save) => save(&left, &names),
                None => {
                    (shared.on_grants)(&left);
                    Ok(())
                }
            };
            shared.announce_mcp_tools();
            saved.map(|()| json!({"grants": left}))
        }
        "device.chat_feed" if shared.chat_feed.is_some() => {
            if req.get("chats").is_some_and(Value::is_array) {
                shared.chat_feed.as_ref().unwrap()(req.clone());
                Ok(json!({}))
            } else {
                Err("invalid: malformed chat feed".into())
            }
        }
        "device.mcp" if shared.mcp.is_some() => {
            Ok(shared.mcp.as_ref().unwrap()(session, req["message"].clone()).await)
        }
        "device.call" if shared.mcp.is_none() => {
            let tool = req["tool"].as_str().unwrap_or_default().to_string();
            let params = req.get("params").cloned().unwrap_or(Value::Null);
            let by = req["by"].as_str().unwrap_or_default();
            shared.status.lock().unwrap().last_call =
                Some(if by.is_empty() { tool.clone() } else { format!("{tool} · {by}") });
            let grants = shared.grants.lock().unwrap().clone();
            match grants.allows(&tool) {
                Err(e) => Err(e),
                Ok(()) => call(&grants, &tool, &params).await,
            }
        }
        other => Err(format!("unsupported: {other}")),
    };
    Some(match result {
        Ok(v) => json!({"id": id, "ok": true, "result": v}).to_string(),
        Err(e) => json!({"id": id, "ok": false, "error": e}).to_string(),
    })
}

// ── the tools ───────────────────────────────────────────────────────────────────────────────────────────────────────

async fn call(grants: &Grants, tool: &str, p: &Value) -> Result<Value, String> {
    let s = |k: &str| p[k].as_str().unwrap_or_default().trim().to_string();
    match tool {
        "screenshot" => screenshot(p["display"].as_u64()).await,
        "browser.open" => {
            let raw = s("url");
            let u = Url::parse(&raw).map_err(|_| format!("invalid: not an address: {raw}"))?;
            if u.scheme() != "http" && u.scheme() != "https" {
                return Err("invalid: only http and https addresses open".into());
            }
            run_cmd("open", &[u.as_str()], None).await?;
            Ok(json!({"opened": u.as_str()}))
        }
        "files.list" => list_dir(&inside(&s("path"), &grants.files)?),
        "files.read" => {
            let max = p["maxBytes"].as_u64().filter(|&n| n > 0).unwrap_or(MAX_FILE).min(MAX_FILE);
            read_file(&inside(&s("path"), &grants.files)?, max)
        }
        "apps.open" => {
            let app = s("app");
            if app.is_empty() || app.contains('/') || app.starts_with('-') {
                return Err("invalid: an app is named by its name, like Safari".into());
            }
            run_cmd("open", &["-a", &app], None).await?;
            Ok(json!({"opened": app}))
        }
        "clipboard.read" => {
            let out = run_cmd("pbpaste", &[], None).await?;
            let mut text = String::from_utf8_lossy(&out).into_owned();
            if text.len() as u64 > MAX_FILE {
                let mut cut = MAX_FILE as usize;
                while !text.is_char_boundary(cut) {
                    cut -= 1;
                }
                text.truncate(cut);
            }
            Ok(json!({"text": text}))
        }
        "clipboard.write" => {
            let text = p["text"].as_str().unwrap_or_default();
            if text.len() as u64 > MAX_FILE {
                return Err("invalid: the text is over 2 MiB".into());
            }
            run_cmd("pbcopy", &[], Some(text.as_bytes())).await?;
            Ok(json!({"written": text.chars().count()}))
        }
        _ => Err(format!("unsupported: no tool {tool}")),
    }
}

/// A folder of the rights may be named with `~/`; the path asked for must be inside one of them, links resolved.
pub fn inside(path: &str, folders: &[String]) -> Result<PathBuf, String> {
    let path = expand_home(path);
    if !path.is_absolute() {
        return Err("invalid: the path must be absolute (one of the shared folders, or inside one)".into());
    }
    let real = std::fs::canonicalize(&path).map_err(|_| format!("not_found: {}", path.display()))?;
    for f in folders {
        if let Ok(root) = std::fs::canonicalize(expand_home(f)) {
            if real.starts_with(&root) {
                return Ok(real);
            }
        }
    }
    Err(format!("policy_denied: {} is outside the folders shared on this computer", path.display()))
}

fn expand_home(p: &str) -> PathBuf {
    let p = p.trim();
    if let (Some(rest), Some(home)) = (p.strip_prefix("~/"), std::env::var_os("HOME")) {
        return PathBuf::from(home).join(rest);
    }
    PathBuf::from(p)
}

fn list_dir(dir: &Path) -> Result<Value, String> {
    let rd = std::fs::read_dir(dir).map_err(|e| format!("invalid: {}: {e}", dir.display()))?;
    let mut entries: Vec<Value> = Vec::new();
    let mut names: Vec<(String, bool, u64)> = rd
        .filter_map(|e| e.ok())
        .filter_map(|e| {
            let md = e.metadata().ok()?;
            Some((e.file_name().to_string_lossy().into_owned(), md.is_dir(), md.len()))
        })
        .collect();
    names.sort();
    for (name, is_dir, size) in names.into_iter().take(MAX_ENTRIES) {
        let mut e = json!({"name": name});
        if is_dir {
            e["dir"] = json!(true);
        } else if size > 0 {
            e["size"] = json!(size);
        }
        entries.push(e);
    }
    Ok(json!({"path": dir.to_string_lossy(), "entries": entries}))
}

fn read_file(path: &Path, max: u64) -> Result<Value, String> {
    use std::io::Read;
    let md = std::fs::metadata(path).map_err(|e| format!("not_found: {e}"))?;
    if !md.is_file() {
        return Err(format!("invalid: {} is not a file", path.display()));
    }
    let mut data = Vec::new();
    std::fs::File::open(path)
        .and_then(|f| f.take(max).read_to_end(&mut data))
        .map_err(|e| format!("failed: {e}"))?;
    let mut v = json!({"path": path.to_string_lossy(), "size": md.len(), "data": b64_std(&data)});
    if md.len() > data.len() as u64 {
        v["truncated"] = json!(true);
    }
    Ok(v)
}

async fn run_cmd(program: &str, args: &[&str], stdin: Option<&[u8]>) -> Result<Vec<u8>, String> {
    if !cfg!(target_os = "macos") {
        return Err("unsupported: this tool works on macOS".into());
    }
    use tokio::io::AsyncWriteExt;
    let mut cmd = tokio::process::Command::new(program);
    cmd.args(args)
        .stdin(if stdin.is_some() { std::process::Stdio::piped() } else { std::process::Stdio::null() })
        .stdout(std::process::Stdio::piped())
        .stderr(std::process::Stdio::piped())
        .kill_on_drop(true);
    let mut child = cmd.spawn().map_err(|e| format!("failed: {program}: {e}"))?;
    if let (Some(data), Some(mut pipe)) = (stdin, child.stdin.take()) {
        pipe.write_all(data).await.map_err(|e| format!("failed: {program}: {e}"))?;
    }
    let out = tokio::time::timeout(Duration::from_secs(30), child.wait_with_output())
        .await
        .map_err(|_| format!("failed: {program} did not finish"))?
        .map_err(|e| format!("failed: {program}: {e}"))?;
    if !out.status.success() {
        let err = String::from_utf8_lossy(&out.stderr).trim().chars().take(300).collect::<String>();
        return Err(format!("failed: {program}: {err}"));
    }
    Ok(out.stdout)
}

/// Whether the system lets the app read the screen (System Settings → Privacy → Screen Recording); without it macOS
/// gives a picture of the wallpaper only.
#[cfg(target_os = "macos")]
pub fn screen_allowed(ask: bool) -> bool {
    #[link(name = "CoreGraphics", kind = "framework")]
    extern "C" {
        fn CGPreflightScreenCaptureAccess() -> bool;
        fn CGRequestScreenCaptureAccess() -> bool;
    }
    // SAFETY: both take nothing and only read or ask for the app's permission.
    unsafe {
        if CGPreflightScreenCaptureAccess() {
            return true;
        }
        ask && CGRequestScreenCaptureAccess()
    }
}

#[cfg(not(target_os = "macos"))]
pub fn screen_allowed(_ask: bool) -> bool {
    false
}

async fn screenshot(display: Option<u64>) -> Result<Value, String> {
    if cfg!(target_os = "macos") && !screen_allowed(false) {
        return Err("policy_denied: macOS не дал приложению запись экрана: Системные настройки → Конфиденциальность → \
                    Запись экрана"
            .into());
    }
    let mut name = [0u8; 8];
    let _ = SystemRandom::new().fill(&mut name);
    let path = std::env::temp_dir().join(format!("harnessly-shot-{}.jpg", b64_url(&name)));
    let p = path.to_string_lossy().into_owned();
    let display = display.filter(|&d| d > 0).map(|d| d.to_string());
    let mut args = vec!["-x", "-t", "jpg"];
    if let Some(d) = display.as_deref() {
        args.extend(["-D", d]);
    }
    args.push(&p);
    let shot = async {
        run_cmd("screencapture", &args, None).await?;
        let (w, h) = image_size(&p).await?;
        let (w, h) = if w.max(h) > MAX_SIDE {
            run_cmd("sips", &["-Z", &MAX_SIDE.to_string(), &p], None).await?;
            image_size(&p).await?
        } else {
            (w, h)
        };
        let data = std::fs::read(&path).map_err(|e| format!("failed: {e}"))?;
        Ok(json!({"mime": "image/jpeg", "data": b64_std(&data), "width": w, "height": h}))
    }
    .await;
    let _ = std::fs::remove_file(&path);
    shot
}

async fn image_size(path: &str) -> Result<(u32, u32), String> {
    let out = run_cmd("sips", &["-g", "pixelWidth", "-g", "pixelHeight", path], None).await?;
    Ok(parse_sips_size(&String::from_utf8_lossy(&out)))
}

fn parse_sips_size(out: &str) -> (u32, u32) {
    let field = |k: &str| {
        out.lines()
            .find_map(|l| l.trim().strip_prefix(k).map(|v| v.trim_start_matches(':').trim().parse().unwrap_or(0)))
            .unwrap_or(0)
    };
    (field("pixelWidth"), field("pixelHeight"))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn requests_link_is_read_only_until_the_hub_enables_tools() {
        use tokio_tungstenite::{accept_hdr_async, tungstenite::handshake::server::Request};
        let server = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let (feed_tx, mut feed_rx) = mpsc::unbounded_channel();
        let shared = Shared::new_mcp(
            Grants::default(),
            Box::new(|_, _| Ok(())),
            Box::new(|| panic!("The fixture does not revoke the device")),
            Box::new(|_, _| panic!("A requests-only connection must not dispatch tools")),
            Box::new(move |frame| {
                let _ = feed_tx.send(frame);
            }),
            Box::new(|| {}),
        );
        let me = Identity {
            id: "dv_fixture".into(),
            hub: format!("http://{}", server.local_addr().unwrap()),
            seed: [5; 32],
            shell_version: "fixture".into(),
        };
        let (handle, task) = start(me, shared);
        let agent = tokio::spawn(task);
        tokio::time::timeout(Duration::from_secs(8), async {
            let (socket, _) = server.accept().await.unwrap();
            let refused = accept_hdr_async(socket, |request: &Request, _| {
                assert_eq!(request.uri().path(), DIAL_PATH);
                Err(tungstenite::http::Response::builder()
                    .status(404)
                    .body(None)
                    .unwrap())
            })
            .await;
            assert!(refused.is_err());

            let (socket, _) = server.accept().await.unwrap();
            let mut feed = accept_hdr_async(socket, |request: &Request, reply| {
                assert_eq!(request.uri().path(), REQUESTS_DIAL_PATH);
                assert!(request.headers().contains_key("Authorization"));
                Ok(reply)
            })
            .await
            .unwrap();
            feed.send(Message::text(
                json!({"id": "tool", "op": "device.mcp"}).to_string(),
            ))
            .await
            .unwrap();
            let denied = feed.next().await.unwrap().unwrap().into_text().unwrap();
            assert_eq!(serde_json::from_str::<Value>(&denied).unwrap()["ok"], false);

            let card = json!({"requestId": "abcdefghijkmnpqrstuv", "kind": "enableDevices"});
            feed.send(Message::text(
                json!({
                    "id": "card", "op": "device.chat_feed", "chats": [],
                    "desktopRequests": [card],
                })
                .to_string(),
            ))
            .await
            .unwrap();
            let acknowledged = feed.next().await.unwrap().unwrap().into_text().unwrap();
            assert_eq!(
                serde_json::from_str::<Value>(&acknowledged).unwrap()["ok"],
                true
            );
            assert_eq!(feed_rx.recv().await.unwrap()["desktopRequests"][0], card);

            feed.send(Message::text(
                json!({
                    "id": "resume", "op": "device.chat_feed", "chats": [], "enableToolLink": true,
                })
                .to_string(),
            ))
            .await
            .unwrap();
            let acknowledged = feed.next().await.unwrap().unwrap().into_text().unwrap();
            assert_eq!(
                serde_json::from_str::<Value>(&acknowledged).unwrap()["ok"],
                true
            );
            let (socket, _) = server.accept().await.unwrap();
            let mut tools = accept_hdr_async(socket, |request: &Request, reply| {
                assert_eq!(request.uri().path(), DIAL_PATH);
                Ok(reply)
            })
            .await
            .unwrap();
            let hello = tools.next().await.unwrap().unwrap().into_text().unwrap();
            assert_eq!(serde_json::from_str::<Value>(&hello).unwrap()["mcp"], true);
            handle.stop();
            agent.await.unwrap();
        })
        .await
        .unwrap();
    }

    #[test]
    fn status_observer_notifies_on_online_edges() {
        use std::sync::atomic::{AtomicUsize, Ordering};
        let changes = Arc::new(AtomicUsize::new(0));
        let observer = changes.clone();
        let mut shared = Shared::new(Grants::default(), Box::new(|_| {}), Box::new(|| {}));
        Arc::get_mut(&mut shared).unwrap().online_changed = Some(Box::new(move || {
            observer.fetch_add(1, Ordering::Relaxed);
        }));
        shared.set_state("connecting", None);
        shared.set_state("waiting", Some("Offline".into()));
        assert_eq!(changes.load(Ordering::Relaxed), 0);
        shared.set_state("online", None);
        shared.set_state("online", None);
        assert_eq!(changes.load(Ordering::Relaxed), 1);
        shared.set_state("off", None);
        assert_eq!(changes.load(Ordering::Relaxed), 2);
    }

    #[test]
    fn base64_matches_the_standard() {
        assert_eq!(b64_std(b""), "");
        assert_eq!(b64_std(b"f"), "Zg==");
        assert_eq!(b64_std(b"fo"), "Zm8=");
        assert_eq!(b64_std(b"foo"), "Zm9v");
        assert_eq!(b64_std(&[0xfb, 0xff]), "+/8=");
        assert_eq!(b64_url(&[0xfb, 0xff]), "-_8");
        let seed = [7u8; 32];
        assert_eq!(b64_decode(&b64_std(&seed)).unwrap(), seed.to_vec());
    }

    #[test]
    fn dial_host_and_url_follow_the_hub() {
        let u = dial_url("https://Hub.Example.com/some/page?x=1").unwrap();
        assert_eq!(u.as_str(), "wss://hub.example.com/device/v1");
        assert_eq!(dial_host(&u).unwrap(), "hub.example.com");
        let u = dial_url("http://localhost:8080").unwrap();
        assert_eq!(u.as_str(), "ws://localhost:8080/device/v1");
        assert_eq!(dial_host(&u).unwrap(), "localhost:8080");
        assert_eq!(dial_host(&dial_url("https://hub.example.com:443").unwrap()).unwrap(), "hub.example.com");
        assert!(dial_url("ftp://hub.example.com").is_err());
    }

    #[test]
    fn the_dial_is_signed_by_the_seed() {
        use ring::signature::{UnparsedPublicKey, ED25519};
        let seed = [3u8; 32];
        let nonce = [9u8; 16];
        let h = dial_header(&seed, "dv_1", 1700000000, &nonce, "Hub.Example.com").unwrap();
        let rest = h.strip_prefix("Harnessly-Ed25519 ").unwrap();
        let parts: Vec<&str> = rest.split(", ").collect();
        assert_eq!(parts[0], "m=dv_1");
        assert_eq!(parts[1], "t=1700000000");
        let n = parts[2].strip_prefix("n=").unwrap();
        assert_eq!(n, b64_url(&nonce));
        let sig = parts[3].strip_prefix("s=").unwrap();
        let sig = b64_decode(&sig.replace('-', "+").replace('_', "/")).unwrap();
        let pair = Ed25519KeyPair::from_seed_unchecked(&seed).unwrap();
        let msg = format!("{DIAL_DOMAIN}\ndv_1\n1700000000\n{n}\nhub.example.com");
        UnparsedPublicKey::new(&ED25519, pair.public_key().as_ref()).verify(msg.as_bytes(), &sig).unwrap();
        assert_eq!(public_key(&seed).unwrap(), b64_std(pair.public_key().as_ref()));
    }

    #[test]
    fn grants_gate_the_tools() {
        let g = Grants { screen: true, files: vec!["/tmp".into()], ..Default::default() };
        assert!(g.allows("screenshot").is_ok());
        assert!(g.allows("files.read").is_ok());
        assert!(g.allows("browser.open").unwrap_err().starts_with("policy_denied: "));
        assert!(g.allows("rm.rf").unwrap_err().starts_with("unsupported: "));
        let left = g.without(&["screen".into(), "files".into()]);
        assert_eq!(left, Grants::default());
        let g = Grants { files: vec!["/a".into(), "rel".into(), "/a".into()], ..Default::default() }.clean();
        assert_eq!(g.files, vec!["/a".to_string()]);
    }

    #[test]
    fn files_stay_inside_the_shared_folders() {
        let base = std::env::temp_dir().join(format!("hl-device-test-{}", std::process::id()));
        let shared = base.join("shared");
        std::fs::create_dir_all(shared.join("sub")).unwrap();
        std::fs::write(shared.join("a.txt"), b"hello world").unwrap();
        std::fs::write(base.join("secret.txt"), b"no").unwrap();
        let folders = vec![shared.to_string_lossy().into_owned()];
        let a = shared.join("a.txt");
        assert!(inside(a.to_str().unwrap(), &folders).is_ok());
        let escape = shared.join("../secret.txt");
        assert!(inside(escape.to_str().unwrap(), &folders).unwrap_err().starts_with("policy_denied: "));
        assert!(inside("shared/a.txt", &folders).unwrap_err().starts_with("invalid: "));
        let listed = list_dir(&shared).unwrap();
        assert_eq!(listed["entries"][0], json!({"name": "a.txt", "size": 11}));
        assert_eq!(listed["entries"][1], json!({"name": "sub", "dir": true}));
        let read = read_file(&std::fs::canonicalize(&a).unwrap(), 5).unwrap();
        assert_eq!(read["data"], b64_std(b"hello"));
        assert_eq!(read["truncated"], true);
        assert_eq!(read["size"], 11);
        let _ = std::fs::remove_dir_all(&base);
    }

    #[test]
    fn sips_output_is_read() {
        let out = "/tmp/x.jpg\n  pixelWidth: 3024\n  pixelHeight: 1964\n";
        assert_eq!(parse_sips_size(out), (3024, 1964));
    }

    #[test]
    fn revoked_dial_is_the_hubs_word() {
        assert!(is_revoked_dial(br#"{"error":"forbidden","details":{"reason":"revoked"}}"#));
        assert!(!is_revoked_dial(br#"{"error":"forbidden"}"#));
        assert!(!is_revoked_dial(b"<html>"));
    }

    #[tokio::test]
    async fn requests_are_answered_and_revoke_takes_rights_away() {
        let saved = Arc::new(Mutex::new(None::<Grants>));
        let s2 = saved.clone();
        let shared = Shared::new(
            Grants { screen: true, clipboard: true, ..Default::default() },
            Box::new(move |g| *s2.lock().unwrap() = Some(g.clone())),
            Box::new(|| {}),
        );
        let a = handle(&shared, r#"{"op":"device.call","id":4,"tool":"browser.open","url":"https://example.com"}"#)
            .await
            .unwrap();
        let a: Value = serde_json::from_str(&a).unwrap();
        assert_eq!(a["id"], 4);
        assert_eq!(a["ok"], false);
        assert!(a["error"].as_str().unwrap().starts_with("policy_denied: "));
        let a = handle(&shared, r#"{"op":"device.revoke","id":5,"grants":["screen"]}"#).await.unwrap();
        let a: Value = serde_json::from_str(&a).unwrap();
        assert_eq!(a, json!({"id": 5, "ok": true, "result": {"grants": {"clipboard": true}}}));
        assert_eq!(saved.lock().unwrap().clone().unwrap(), Grants { clipboard: true, ..Default::default() });
        assert!(handle(&shared, r#"{"event":"x"}"#).await.is_none());
    }

    #[tokio::test]
    async fn reconnect_breaks_backoff_and_reestablishes_link() {
        use tokio_tungstenite::accept_async;
        let server = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let shared = Shared::new(Grants::default(), Box::new(|_| {}), Box::new(|| {}));
        let me = Identity {
            id: "dv_reconn".into(),
            hub: format!("http://{}", server.local_addr().unwrap()),
            seed: [6; 32],
            shell_version: "fixture".into(),
        };
        let (handle, task) = start(me, shared.clone());
        let agent = tokio::spawn(task);
        tokio::time::timeout(Duration::from_secs(6), async {
            // First two connections drop right away so the link enters a multi-second backoff.
            for _ in 0..2 {
                let (socket, _) = server.accept().await.unwrap();
                let mut ws = accept_async(socket).await.unwrap();
                let _ = ws.next().await;
                let _ = ws.close(None).await;
            }
            // Wait briefly for the link to settle into "waiting", then trigger manual reconnect.
            loop {
                if shared.status.lock().unwrap().state == "waiting" {
                    break;
                }
                tokio::time::sleep(Duration::from_millis(15)).await;
            }
            let before = Instant::now();
            handle.reconnect();
            let (socket, _) = server.accept().await.unwrap();
            assert!(before.elapsed() < Duration::from_secs(1), "reconnect waited for backoff");
            let mut ws = accept_async(socket).await.unwrap();
            let hello = ws.next().await.unwrap().unwrap().into_text().unwrap();
            assert_eq!(serde_json::from_str::<Value>(&hello).unwrap()["event"], "device.hello");
            handle.stop();
            agent.await.unwrap();
        })
        .await
        .unwrap();
    }

    #[tokio::test]
    async fn silent_hub_is_dropped_by_keepalive_and_redialed() {
        use tokio_tungstenite::accept_async;
        let server = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let shared = Shared::new(Grants::default(), Box::new(|_| {}), Box::new(|| {}));
        let me = Identity {
            id: "dv_keepalive".into(),
            hub: format!("http://{}", server.local_addr().unwrap()),
            seed: [7; 32],
            shell_version: "fixture".into(),
        };
        let (handle, task) = start_with_keepalive(
            me,
            shared.clone(),
            Duration::from_millis(40),
            Duration::from_millis(120),
        );
        let agent = tokio::spawn(task);
        tokio::time::timeout(Duration::from_secs(6), async {
            // Accept the first socket and keep it open without reading pings (simulates a half-open network drop).
            let (socket, _) = server.accept().await.unwrap();
            let mut dead = accept_async(socket).await.unwrap();
            let hello = dead.next().await.unwrap().unwrap().into_text().unwrap();
            assert_eq!(serde_json::from_str::<Value>(&hello).unwrap()["event"], "device.hello");

            // Keep `dead` alive without polling it so tungstenite never answers the client's pings.
            let (socket2, _) = server.accept().await.unwrap();
            drop(dead);
            let mut live = accept_async(socket2).await.unwrap();
            let hello2 = live.next().await.unwrap().unwrap().into_text().unwrap();
            assert_eq!(serde_json::from_str::<Value>(&hello2).unwrap()["event"], "device.hello");
            handle.stop();
            agent.await.unwrap();
        })
        .await
        .unwrap();
    }
}
