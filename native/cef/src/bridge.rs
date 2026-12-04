use std::time::{Duration, Instant};

use serde::Deserialize;
use serde_json::{Value, json};
use tauri::{Manager, Webview};
use url::Url;
use uuid::Uuid;

use crate::{
    Result,
    desktop::{self, DesktopState, ShellWindow},
    signin, xpc,
};

const METHODS: &[&str] = &[
    "external.open",
    "notify.show",
    "notify.show.v2",
    "window.close",
    "workspace.current",
    "workspace.menu",
    "dock.badge",
    "app.theme",
    "web.update.required",
    "device.token.set",
    "device.token.get",
    "device.token.clear",
    "browser.pane.open.v2",
    "browser.pane.bounds",
    "browser.pane.go",
    "browser.pane.history",
    "browser.pane.close",
];
const EVENTS: &[&str] = &["notify.open", "quick.prompt", "browser.pane"];

#[tauri::command]
pub fn bridge_ready(view: Webview) -> Value {
    let managed = view.label().starts_with("ui-");
    json!({
        "protocol": crate::SHELL_PROTOCOL,
        "shell": {
            "kind": "tauri", "version": env!("CARGO_PKG_VERSION"), "os": std::env::consts::OS,
            "arch": std::env::consts::ARCH,
        },
        "methods": if managed { METHODS } else { &[] },
        "events": if managed { EVENTS } else { &[] },
    })
}

#[tauri::command]
pub async fn bridge_call(
    view: Webview,
    method: String,
    params: Value,
) -> std::result::Result<Value, String> {
    tauri::async_runtime::spawn_blocking(move || call(view, &method, params).map_err(desktop::err))
        .await
        .map_err(desktop::err)?
}

fn current(view: &Webview) -> Result<(Uuid, ShellWindow, Url)> {
    let state = view.state::<DesktopState>();
    let desktop = state.lock().unwrap();
    let workspace_id = desktop.active.ok_or("There is no active workspace")?;
    let shell = desktop
        .windows
        .get(&workspace_id)
        .filter(|shell| shell.ui.label() == view.label())
        .cloned()
        .ok_or("The calling page is not the active workspace")?;
    let workspace = desktop.registry.get(workspace_id)?;
    Ok((workspace_id, shell, workspace.url))
}

#[derive(Deserialize)]
struct Tab {
    tab: String,
}

#[derive(Deserialize)]
struct Navigation {
    tab: String,
    url: Url,
}

#[derive(Deserialize)]
struct Geometry {
    tab: String,
    bounds: crate::pane::Bounds,
    visible: bool,
}

#[derive(Deserialize)]
struct OpenPane {
    tab: String,
    url: Url,
    bounds: crate::pane::Bounds,
}

#[derive(Deserialize)]
struct History {
    tab: String,
    step: i32,
}

#[derive(Deserialize)]
struct Notification {
    title: String,
    body: String,
    #[serde(default)]
    chat: String,
    #[serde(default)]
    url: String,
}

fn call(view: Webview, method: &str, params: Value) -> Result<Value> {
    if !METHODS.contains(&method) {
        return Err("Unknown desktop capability".into());
    }
    if method == "workspace.current" {
        let id = view
            .label()
            .strip_prefix("ui-")
            .and_then(|id| Uuid::parse_str(id).ok())
            .ok_or("The calling page is not a workspace")?;
        let workspace = view
            .state::<DesktopState>()
            .lock()
            .unwrap()
            .registry
            .get(id)?;
        return Ok(json!({ "name": workspace.name, "icon": workspace.icon }));
    }
    let (id, shell, workspace_url) = current(&view)?;
    if method.starts_with("browser.pane.") {
        return call_browser(&shell, method, params);
    }
    match method {
        "external.open" => {
            let url = params["url"].as_str().ok_or("Expected a URL")?.parse()?;
            signin::open_external(&url)?;
        }
        "notify.show" | "notify.show.v2" => {
            if view.window().is_focused()? {
                return Ok(json!(false));
            }
            let notification: Notification = serde_json::from_value(params)?;
            let target = if notification.url.is_empty() {
                None
            } else {
                workspace_url
                    .join(&notification.url)
                    .ok()
                    .filter(|url| url.origin() == workspace_url.origin())
            };
            #[cfg(feature = "smoke")]
            let chat = notification.chat.clone();
            let shown = xpc::notify(
                id,
                notification.title,
                notification.body,
                notification.chat,
                target,
            );
            #[cfg(feature = "smoke")]
            crate::onboarding_smoke::record_notification(&chat, shown);
            return Ok(json!(shown));
        }
        "window.close" => view.window().hide()?,
        "web.update.required" => {
            let required = params["required"]
                .as_bool()
                .ok_or("Expected update requirement")?;
            let window = view.window();
            let target = window.clone();
            window.run_on_main_thread(move || crate::updates::window(&target, required))?;
        }
        "workspace.menu" => {
            let x = params["x"]
                .as_f64()
                .filter(|x| x.is_finite())
                .ok_or("Invalid menu position")?;
            let y = params["y"]
                .as_f64()
                .filter(|y| y.is_finite())
                .ok_or("Invalid menu position")?;
            let app = view.app_handle().clone();
            let handle = app.clone();
            app.run_on_main_thread(move || {
                if let Err(error) = desktop::show_workspace_menu(&handle, id, x, y) {
                    eprintln!("Could not open the workspace menu: {error}");
                }
            })?;
        }
        "dock.badge" => {
            let count = params["count"]
                .as_i64()
                .ok_or("Expected a dock badge count")?
                .clamp(0, 9999);
            view.window()
                .set_badge_count((count > 0).then_some(count))?;
        }
        "app.theme" => {
            let theme = match params["theme"].as_str() {
                Some("dark") => Some(tauri::Theme::Dark),
                Some("light") => Some(tauri::Theme::Light),
                Some("system") => None,
                _ => return Err("Invalid theme".into()),
            };
            view.window().set_theme(theme)?;
        }
        #[cfg(target_os = "macos")]
        "device.token.get" => {
            let token = crate::keychain::get(std::path::Path::new(""), &format!("workspace:{id}"))?;
            return Ok(json!(token));
        }
        #[cfg(target_os = "macos")]
        "device.token.set" => {
            let token = params["token"]
                .as_str()
                .filter(|value| crate::keychain::valid_token(value))
                .ok_or("Invalid device token")?;
            crate::keychain::set(std::path::Path::new(""), &format!("workspace:{id}"), token)?;
            return Ok(json!(true));
        }
        #[cfg(target_os = "macos")]
        "device.token.clear" => {
            crate::keychain::clear(std::path::Path::new(""), &format!("workspace:{id}"))?;
            return Ok(json!(true));
        }
        _ => return Err("Unknown desktop capability".into()),
    }
    Ok(Value::Null)
}

fn call_browser(shell: &ShellWindow, method: &str, params: Value) -> Result<Value> {
    if method == "browser.pane.open.v2" {
        let open: OpenPane = serde_json::from_value(params)?;
        if !crate::is_web_url(&open.url) {
            return Err("The browser requires an HTTP(S) URL".into());
        }
        let pane = shell.ensure_browser_pane()?;
        let _command = pane.begin_command()?;
        if pane.select_tab(&open.tab)? {
            pane.hide(&open.tab)?;
        }
        pane.navigate(open.url)?;
        pane.show(&open.tab, open.bounds)?;
        return Ok(Value::Null);
    }

    let Some(pane) = shell.browser_pane() else {
        return Ok(Value::Null);
    };
    let _command = pane.begin_command()?;
    match method {
        "browser.pane.bounds" => {
            let Geometry {
                tab,
                bounds,
                visible,
            } = serde_json::from_value(params)?;
            if pane.tab_is(&tab) {
                if visible {
                    pane.show(&tab, bounds)?;
                } else {
                    pane.hide(&tab)?;
                }
            }
        }
        "browser.pane.go" => {
            let Navigation { tab, url } = serde_json::from_value(params)?;
            if pane.tab_is(&tab) {
                pane.navigate(url)?;
            }
        }
        "browser.pane.history" => {
            let History { tab, step } = serde_json::from_value(params)?;
            if pane.tab_is(&tab) {
                pane.history(step)?;
            }
        }
        "browser.pane.close" => {
            let Tab { tab } = serde_json::from_value(params)?;
            pane.close(&tab, Instant::now() + Duration::from_secs(8))?;
        }
        _ => return Err("Unknown desktop capability".into()),
    }
    Ok(Value::Null)
}
