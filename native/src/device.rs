//! The bridge's `device` methods (HRN-1900, docs/hub/devices.md): the hub's settings page pairs this computer with the
//! hub and the person sets here what the hub's agents may do on it. The link itself is device_link.rs; it runs on the
//! app's runtime whether or not a window is open.
//!
//! Every right the person turns on is asked again in a system dialog of the app, not only on the page: a page of the
//! hub cannot give itself a right. A folder is added only through the system's folder picker.

use crate::device_link::{self, DeviceConfig, Grants, Identity, KeyStore, LinkHandle, Shared, Status};
use crate::{is_trusted_webview, origin_of, Shell};
use serde::Serialize;
use std::path::PathBuf;
use std::sync::{Arc, Mutex};
use tauri::{AppHandle, Manager, Webview};

pub struct Device {
    keys: KeyStore,
    /// The seed made by device_begin, kept until device_finish names the device.
    pending: Mutex<Option<[u8; 32]>>,
    link: Mutex<Option<Running>>,
}

struct Running {
    handle: LinkHandle,
    shared: Arc<Shared>,
}

impl Device {
    /// The keys live in the keychain on macOS; dir is where they go elsewhere.
    pub fn new(dir: PathBuf) -> Device {
        Device { keys: KeyStore::new(dir), pending: Mutex::new(None), link: Mutex::new(None) }
    }

    fn stop(&self) {
        if let Some(r) = self.link.lock().unwrap().take() {
            r.handle.stop();
        }
    }
}

/// What the settings show of this computer.
#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct State {
    paired: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    id: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    hub: Option<String>,
    grants: Grants,
    link: Status,
    /// Whether macOS lets the app read the screen (System Settings → Privacy → Screen Recording).
    screen_permission: bool,
}

/// What the hub takes at pairing.
#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Begin {
    name: String,
    os: String,
    arch: String,
    public_key: String,
}

fn config(app: &AppHandle) -> Option<DeviceConfig> {
    app.state::<Shell>().config().device
}

fn state(app: &AppHandle) -> State {
    let cfg = config(app);
    let device = app.state::<Device>();
    let running = device.link.lock().unwrap();
    let (grants, link) = match running.as_ref() {
        Some(r) => (r.shared.grants.lock().unwrap().clone(), r.shared.status.lock().unwrap().clone()),
        None => (cfg.as_ref().map(|c| c.grants.clone()).unwrap_or_default(), Status { state: "off".into(), ..Default::default() }),
    };
    State {
        paired: cfg.is_some(),
        id: cfg.as_ref().map(|c| c.id.clone()),
        hub: cfg.map(|c| c.hub),
        grants,
        link,
        screen_permission: device_link::screen_allowed(false),
    }
}

/// The origin of the calling page: a trusted page of http or https; once paired, only the hub it is paired with.
fn caller(app: &AppHandle, webview: &Webview, paired_only: bool) -> Result<String, String> {
    if !is_trusted_webview(app, webview) {
        return Err("forbidden".into());
    }
    let url = webview.url().map_err(|e| e.to_string())?;
    if url.scheme() != "http" && url.scheme() != "https" {
        return Err("forbidden".into());
    }
    let origin = origin_of(url.as_str()).ok_or("forbidden")?;
    if paired_only {
        if let Some(cfg) = config(app) {
            if origin_of(&cfg.hub).as_deref() != Some(origin.as_str()) {
                return Err("this computer is paired with another hub".into());
            }
        }
    }
    Ok(origin)
}

fn save(app: &AppHandle, device: Option<DeviceConfig>) {
    app.state::<Shell>().update_config(|c| c.device = device);
}

/// Starts the link of the saved pairing (at the app's start and after pairing).
pub fn resume(app: &AppHandle) {
    let Some(cfg) = config(app) else { return };
    let device = app.state::<Device>();
    device.stop();
    let seed = match device.keys.get(&cfg.id) {
        Ok(seed) => seed,
        Err(err) => {
            eprintln!("[native] device key: {err}");
            return;
        }
    };
    let saver = app.clone();
    let forgetter = app.clone();
    let shared = Shared::new(
        cfg.grants.clone(),
        Box::new(move |g: &Grants| {
            let g = g.clone();
            saver.state::<Shell>().update_config(|c| {
                if let Some(d) = c.device.as_mut() {
                    d.grants = g;
                }
            });
        }),
        Box::new(move || {
            // The person disconnected this computer in the hub: the pairing and its key go.
            if let Some(cfg) = config(&forgetter) {
                forgetter.state::<Device>().keys.delete(&cfg.id);
            }
            forgetter.state::<Device>().link.lock().unwrap().take();
            save(&forgetter, None);
        }),
    );
    let me = Identity { id: cfg.id, hub: cfg.hub, seed, shell_version: app.package_info().version.to_string() };
    let (handle, run) = device_link::start(me, shared.clone());
    tauri::async_runtime::spawn(run);
    *device.link.lock().unwrap() = Some(Running { handle, shared });
}

fn computer_name() -> String {
    #[cfg(target_os = "macos")]
    if let Ok(out) = std::process::Command::new("scutil").args(["--get", "ComputerName"]).output() {
        let name = String::from_utf8_lossy(&out.stdout).trim().to_string();
        if out.status.success() && !name.is_empty() {
            return name;
        }
    }
    #[cfg(desktop)]
    if let Some(name) = sysinfo::System::host_name().ok().filter(|n| !n.is_empty()) {
        return name;
    }
    "Computer".into()
}

/// A new key for pairing; the page sends its public half to the hub and then calls device_finish with the id.
#[tauri::command]
pub fn device_begin(app: AppHandle, webview: Webview) -> Result<Begin, String> {
    caller(&app, &webview, false)?;
    if !cfg!(target_os = "macos") {
        return Err("unsupported: the hub reaches a computer through the app on macOS".into());
    }
    let seed = device_link::new_seed()?;
    let public_key = device_link::public_key(&seed)?;
    *app.state::<Device>().pending.lock().unwrap() = Some(seed);
    Ok(Begin {
        name: computer_name(),
        os: std::env::consts::OS.into(),
        arch: std::env::consts::ARCH.into(),
        public_key,
    })
}

/// The hub named the device: its key goes to the keychain and the link starts, with no rights yet.
#[tauri::command]
pub fn device_finish(app: AppHandle, webview: Webview, id: String) -> Result<State, String> {
    let hub = caller(&app, &webview, false)?;
    if !id.starts_with("dv_") || id.len() > 64 || !id.chars().all(|c| c.is_ascii_alphanumeric() || c == '_' || c == '-') {
        return Err("invalid device id".into());
    }
    let device = app.state::<Device>();
    let seed = device.pending.lock().unwrap().take().ok_or("pairing was not begun")?;
    device.stop();
    if let Some(old) = config(&app) {
        device.keys.delete(&old.id);
    }
    device.keys.put(&id, &seed)?;
    save(&app, Some(DeviceConfig { id, hub, grants: Grants::default() }));
    resume(&app);
    Ok(state(&app))
}

#[tauri::command]
pub fn device_status(app: AppHandle, webview: Webview) -> Result<State, String> {
    caller(&app, &webview, true)?;
    Ok(state(&app))
}

/// Drops any stuck link or backoff sleep and redials the hub immediately (or restarts the link if paired and stopped).
#[tauri::command]
pub fn device_reconnect(app: AppHandle, webview: Webview) -> Result<State, String> {
    caller(&app, &webview, true)?;
    let has_link = {
        let device = app.state::<Device>();
        let running = device.link.lock().unwrap();
        if let Some(r) = running.as_ref() {
            r.handle.reconnect();
            true
        } else {
            false
        }
    };
    if !has_link && config(&app).is_some() {
        resume(&app);
    }
    Ok(state(&app))
}

fn right_name(r: &str) -> &'static str {
    match r {
        "screen" => "видеть экран (снимки экрана)",
        "browser" => "открывать сайты в браузере",
        "apps" => "открывать приложения",
        "clipboard" => "читать и менять буфер обмена",
        _ => "",
    }
}

/// A system dialog of the app; true when the person allowed.
async fn confirm(text: &str) -> bool {
    if !cfg!(target_os = "macos") {
        return false;
    }
    tokio::process::Command::new("osascript")
        .args([
            "-e",
            "on run argv",
            "-e",
            "display dialog (item 1 of argv) buttons {\"Отмена\", \"Разрешить\"} default button \"Разрешить\" \
             cancel button \"Отмена\" with title \"Harnessly\" with icon caution",
            "-e",
            "end run",
            text,
        ])
        .output()
        .await
        .map(|o| o.status.success())
        .unwrap_or(false)
}

fn apply(app: &AppHandle, grants: Grants) {
    let grants = grants.clean();
    app.state::<Shell>().update_config(|c| {
        if let Some(d) = c.device.as_mut() {
            d.grants = grants.clone();
        }
    });
    if let Some(r) = app.state::<Device>().link.lock().unwrap().as_ref() {
        r.shared.set_grants(grants);
    }
}

/// The person changes the rights: taking one away is at once; turning one on asks in the app's own dialog; folders
/// are only removed here (device_choose_folder adds them).
#[tauri::command]
pub async fn device_set_grants(app: AppHandle, webview: Webview, grants: Grants) -> Result<State, String> {
    caller(&app, &webview, true)?;
    let cfg = config(&app).ok_or("this computer is not paired")?;
    let cur = cfg.grants;
    if let Some(f) = grants.files.iter().find(|f| !cur.files.contains(f)) {
        return Err(format!("a folder is added with the folder picker, not {f}"));
    }
    let added: Vec<&str> = [
        ("screen", grants.screen && !cur.screen),
        ("browser", grants.browser && !cur.browser),
        ("apps", grants.apps && !cur.apps),
        ("clipboard", grants.clipboard && !cur.clipboard),
    ]
    .into_iter()
    .filter_map(|(r, on)| on.then_some(r))
    .collect();
    if !added.is_empty() {
        let list: Vec<&str> = added.iter().map(|r| right_name(r)).collect();
        let text = format!(
            "Разрешить агентам хаба {} на этом компьютере, даже когда окно приложения закрыто?\n\n— {}\n\nЗабрать право можно в любой момент в настройках.",
            cfg.hub,
            list.join("\n— ")
        );
        if !confirm(&text).await {
            return Ok(state(&app));
        }
        if added.contains(&"screen") {
            device_link::screen_allowed(true);
        }
    }
    apply(&app, grants);
    Ok(state(&app))
}

/// Adds a folder the agents may read, chosen in the system's folder picker.
#[tauri::command]
pub async fn device_choose_folder(app: AppHandle, webview: Webview) -> Result<State, String> {
    caller(&app, &webview, true)?;
    let cfg = config(&app).ok_or("this computer is not paired")?;
    if !cfg!(target_os = "macos") {
        return Err("unsupported".into());
    }
    let out = tokio::process::Command::new("osascript")
        .args([
            "-e",
            "on run argv",
            "-e",
            "POSIX path of (choose folder with prompt (item 1 of argv))",
            "-e",
            "end run",
            "Папка, которую агенты хаба смогут читать",
        ])
        .output()
        .await
        .map_err(|e| e.to_string())?;
    if !out.status.success() {
        return Ok(state(&app));
    }
    let mut folder = String::from_utf8_lossy(&out.stdout).trim().to_string();
    while folder.len() > 1 && folder.ends_with('/') {
        folder.pop();
    }
    if folder.is_empty() {
        return Ok(state(&app));
    }
    let mut grants = cfg.grants;
    grants.files.push(folder);
    apply(&app, grants);
    Ok(state(&app))
}

/// Unpairs this computer here: the link stops, the key leaves the keychain. The page removes the device in the hub.
#[tauri::command]
pub fn device_forget(app: AppHandle, webview: Webview) -> Result<State, String> {
    caller(&app, &webview, true)?;
    let device = app.state::<Device>();
    device.stop();
    if let Some(cfg) = config(&app) {
        device.keys.delete(&cfg.id);
    }
    save(&app, None);
    Ok(state(&app))
}
