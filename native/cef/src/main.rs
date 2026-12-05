mod bridge;
mod cdp;
mod desktop;
mod diagnostics;
mod hotkey;
#[cfg(target_os = "macos")]
mod microphone;
mod pane;
mod signin;
mod spaces;
#[cfg(target_os = "macos")]
mod startup_window;
mod updates;
mod xpc;

const SHELL_PROTOCOL: u32 = 2;

#[cfg(target_os = "macos")]
#[path = "../../src/keychain.rs"]
mod keychain;

#[cfg(target_os = "macos")]
mod takeover;

#[cfg(feature = "smoke")]
mod smoke;

#[cfg(all(feature = "smoke", target_os = "macos"))]
mod editor_smoke;

#[cfg(feature = "smoke")]
mod onboarding_smoke;
#[cfg(feature = "smoke")]
mod performance_smoke;

use std::{error::Error, path::PathBuf};
use tauri::{
    LogicalPosition, LogicalSize, Manager, Rect, Webview, WebviewUrl, Window, WindowEvent,
    ipc::CapabilityBuilder,
    webview::{NewWindowResponse, WebviewBuilder},
};
use tauri_runtime_cef::{AsCefWebviewAttributes, Cef, SandboxPolicy};
use url::Url;
use uuid::Uuid;

type Result<T> = std::result::Result<T, Box<dyn Error>>;

fn hub_url(value: &str) -> Result<Url> {
    let url = Url::parse(value)?;
    let secure =
        url.scheme() == "https" || (url.scheme() == "http" && url.host_str() == Some("127.0.0.1"));
    if !secure || !url.username().is_empty() || url.password().is_some() {
        return Err("The hub must be an HTTPS URL (HTTP is limited to loopback)".into());
    }
    Ok(url)
}

fn hub_view(
    window: &Window,
    label: &str,
    hub: Url,
    profile: Uuid,
    width: f64,
    height: f64,
) -> Result<Webview> {
    let origin = hub.origin();
    let origin_string = origin.ascii_serialization();
    let navigation_origin = origin.clone();
    let mut capability = CapabilityBuilder::new(label)
        .local(false)
        .webview(label)
        .remote(format!("{origin_string}/*"))
        .permission("allow-bridge-ready");
    if label.starts_with("ui-") {
        capability = capability.permission("allow-bridge-call");
    }
    window.add_capability(capability)?;
    let script = include_str!("bridge.js").replace(
        "__HARNESSLY_HUB_ORIGIN__",
        &serde_json::to_string(&origin_string)?,
    );
    let mut builder = WebviewBuilder::<tauri::DynRuntime>::new(label, WebviewUrl::External(hub))
        .on_navigation(move |url| {
            let allowed = is_web_url(url) && url.origin() == navigation_origin;
            #[cfg(feature = "smoke")]
            if allowed {
                startup_mark("hub_navigation_requested");
            }
            allowed
        })
        .on_new_window(|_, _| NewWindowResponse::Deny)
        .initialization_script(script)
        .disable_drag_drop_handler()
        .devtools(false)
        .data_store_identifier(*profile.as_bytes())
        .position(LogicalPosition::new(0.0, 0.0))
        .size(LogicalSize::new(width, height));
    let attrs = builder
        .runtime_specific_attributes_mut()
        .as_cef_webview_attributes_mut()
        .ok_or("Expected CEF attributes")?;
    #[cfg(target_os = "macos")]
    {
        attrs.microphone = Some((origin.clone(), microphone::authorize));
    }
    attrs.ipc_origin = Some(origin);
    attrs.initialize_in_renderer = true;
    #[cfg(feature = "smoke")]
    if std::env::var_os("HARNESSLY_CEF_BENCH_DEFERRED_HUB").is_some() {
        attrs.initialize_in_renderer = false;
    }
    if label.starts_with("ui-") {
        let window = window.clone();
        attrs.desktop_protocol = Some((
            SHELL_PROTOCOL,
            std::sync::Arc::new(move |required| {
                let target = window.clone();
                let _ = window.run_on_main_thread(move || updates::window(&target, required));
            }),
        ));
    }
    Ok(window.add_child(builder)?)
}

fn panel_view(window: &Window, profile: Uuid, x: f64, width: f64, height: f64) -> Result<Webview> {
    let builder = WebviewBuilder::new(
        "panel-browser",
        WebviewUrl::External(Url::parse("about:blank")?),
    )
    .on_navigation(|url| is_web_url(url) || url.as_str() == "about:blank")
    .on_new_window(|url, _| {
        if is_web_url(&url) {
            NewWindowResponse::Allow
        } else {
            NewWindowResponse::Deny
        }
    })
    .disable_drag_drop_handler()
    .devtools(false)
    .data_store_identifier(*profile.as_bytes())
    .position(LogicalPosition::new(x, 0.0))
    .size(LogicalSize::new(width, height));
    Ok(window.add_child(builder)?)
}

fn is_web_url(url: &Url) -> bool {
    matches!(url.scheme(), "http" | "https")
        && url.username().is_empty()
        && url.password().is_none()
}

fn hub_width(width: f64) -> f64 {
    width * 2.0 / 3.0
}

fn child_bounds(x: f64, width: f64, height: f64) -> Rect {
    Rect {
        position: LogicalPosition::new(x, 0.0).into(),
        size: LogicalSize::new(width, height).into(),
    }
}

fn open_shell(app: &tauri::AppHandle, hub: Url, profile: Uuid) -> Result<(Webview, Webview)> {
    let window = Window::builder(app, "desktop")
        .title("Harnessly")
        .inner_size(1200.0, 800.0)
        .min_inner_size(800.0, 500.0)
        .build()?;
    let ui = hub_view(&window, "hub-ui", hub, profile, 800.0, 800.0)?;
    let panel = panel_view(&window, Uuid::new_v4(), 800.0, 400.0, 800.0)?;
    window.on_window_event({
        let window = window.clone();
        let ui = ui.clone();
        let panel = panel.clone();
        move |event| {
            if let WindowEvent::Resized(size) = event
                && let Ok(scale) = window.scale_factor()
            {
                let size = size.to_logical::<f64>(scale);
                let ui_width = hub_width(size.width);
                let _ = ui.set_bounds(child_bounds(0.0, ui_width, size.height));
                let _ =
                    panel.set_bounds(child_bounds(ui_width, size.width - ui_width, size.height));
            }
        }
    });
    Ok((ui, panel))
}

#[cfg(all(feature = "smoke", target_os = "macos"))]
pub(crate) use tauri_runtime_cef::startup_probe::mark as startup_mark;

#[cfg(all(feature = "smoke", not(target_os = "macos")))]
pub(crate) fn startup_mark(phase: &str) {
    use std::{sync::OnceLock, time::Instant};

    static START: OnceLock<Instant> = OnceLock::new();
    if std::env::var_os("HARNESSLY_CEF_STARTUP_PROOF").is_some() {
        let start = START.get_or_init(Instant::now);
        eprintln!(
            "desktop-startup {phase} {:.2}",
            start.elapsed().as_secs_f64() * 1000.0
        );
    }
}

fn entry() -> Result<()> {
    #[cfg(feature = "smoke")]
    startup_mark("entry");
    #[cfg(feature = "smoke")]
    let legacy_smoke = std::env::var_os("HARNESSLY_CEF_SMOKE");
    #[cfg(not(feature = "smoke"))]
    let legacy_smoke: Option<std::ffi::OsString> = None;

    let mut args = std::env::args().skip(1);
    let first = args.next();
    let background = first.as_deref() == Some("--agent-background");
    let pending_url = match first.as_deref() {
        Some("--hub") => Some(hub_url(&args.next().ok_or("--hub requires a URL")?)?),
        Some("--agent-background") | None => None,
        Some(url) if !url.starts_with('-') => Some(hub_url(url)?),
        // Finder can pass a process serial number on older macOS releases.
        Some(index) if index.starts_with("-psn_") => None,
        Some(_) => return Err("Usage: harnessly-cef [--hub <URL> | --agent-background]".into()),
    };

    let root = std::env::var_os("HARNESSLY_CEF_HOME")
        .map(PathBuf::from)
        .or_else(|| dirs::data_dir().map(|directory| directory.join("ru.harnessly.desktop")))
        .ok_or("Could not locate application data")?;
    let cache = if legacy_smoke.is_some() {
        std::env::var_os("HARNESSLY_CEF_CACHE")
            .map(PathBuf::from)
            .unwrap_or_else(|| root.join("cef-smoke"))
    } else {
        root.join("cef")
    };
    #[cfg(feature = "smoke")]
    startup_mark("registry_load_enter");
    let (registry, _instance) = if legacy_smoke.is_none() {
        std::fs::create_dir_all(&root)?;
        let instance = std::fs::OpenOptions::new()
            .write(true)
            .create(true)
            .truncate(false)
            .open(root.join("desktop.lock"))?;
        instance
            .try_lock()
            .map_err(|error| format!("The desktop app is already running: {error}"))?;
        let mut registry = spaces::Registry::load(&root)?;
        registry.wipe_closed_profiles(&cache)?;
        (Some(registry), Some(instance))
    } else {
        (None, None)
    };
    #[cfg(feature = "smoke")]
    startup_mark("registry_loaded");
    let runtime = Cef::default()
        .sandbox(SandboxPolicy::Required)
        .root_cache_path(cache)
        .deep_link_schemes(["harnessly"])
        // Cast discovery requests macOS Local Network access as soon as the picker opens.
        .disable_features(["MediaRouter", "DialMediaRouteProvider", "CastMediaRouteProvider"])
        // Keep Chromium's own service requests out of the webview startup path.
        .disable_features([
            "AimEnabled",
            "NetworkTimeServiceQuerying",
            "OptimizationHints",
            "PreconnectToSearch",
            "SearchEnginePreconnect2",
        ])
        .enable_features([
            "EnableIPv6ReachabilityOverride",
            "SkipListAccountsWithoutGaiaCookies",
        ])
        .command_line_args([
            ("--site-per-process", None::<String>),
            ("--disable-background-networking", None),
            ("--disable-component-update", None),
            ("--disable-field-trial-config", None),
            ("--disable-sync", None),
        ]);
    #[cfg(feature = "smoke")]
    let runtime = if let Ok(path) = std::env::var("HARNESSLY_CEF_BENCH_NETLOG") {
        runtime
            .command_line_arg("--log-net-log", Some(path))
            .command_line_arg("--net-log-duration", Some("12"))
    } else {
        runtime
    };
    #[cfg(feature = "smoke")]
    let runtime = if let Ok(path) = std::env::var("HARNESSLY_CEF_BENCH_CHROMIUM_TRACE") {
        runtime.command_line_args([
            ("--trace-startup", Some("navigation,loading,ServiceWorker,renderer_host,startup,content,ipc,toplevel,sequence_manager,blink.user_timing,disabled-by-default-navigation".to_owned())),
            ("--trace-startup-format", Some("json".to_owned())),
            ("--trace-startup-duration", Some("7".to_owned())),
            ("--trace-startup-file", Some(path)),
        ])
    } else {
        runtime
    };
    #[cfg(all(feature = "smoke", target_os = "macos"))]
    let runtime = if let Some(recording) = microphone::fake_recording() {
        // The loopback peers in Apple's CI VM cannot resolve each other's mDNS
        // candidates. Keep this override with the fake device, out of release.
        let runtime = runtime.disable_features(["WebRtcHideLocalIpsWithMdns"]);
        let runtime = if std::env::var("HARNESSLY_CEF_TEST_AUDIO_SERVICE").as_deref()
            == Ok("out-of-process")
        {
            runtime.enable_features(["AudioServiceOutOfProcess"])
        } else {
            runtime.disable_features(["AudioServiceOutOfProcess"])
        };
        runtime
            .command_line_arg("--use-fake-device-for-media-stream", None::<String>)
            .command_line_arg("--disable-audio-input", None::<String>)
            .command_line_arg("--use-file-for-fake-audio-capture", Some(recording))
    } else {
        runtime
    };
    #[cfg(target_os = "macos")]
    let runtime = if let Some(registry) = registry.as_ref().filter(|_| !background) {
        startup_window::prepare(runtime, registry, pending_url.is_some())?
    } else {
        runtime
    };
    let app = tauri::Builder::default()
        .runtime(runtime)
        .invoke_handler(tauri::generate_handler![
            bridge::bridge_ready,
            bridge::bridge_call,
            desktop::desktop_bootstrap,
            desktop::desktop_add_workspace,
            desktop::desktop_sign_in,
            desktop::desktop_open_workspace,
            desktop::desktop_remove_workspace,
            desktop::desktop_request_permission
        ])
        .on_menu_event(|app, event| desktop::menu(app, event.id().as_ref()))
        .setup(move |app| {
            #[cfg(feature = "smoke")]
            startup_mark("app_setup_enter");
            #[cfg(feature = "smoke")]
            if let Some(proof) = legacy_smoke {
                desktop::install_menu(app.handle(), false)?;
                let hub = pending_url.ok_or("CEF smoke requires a test hub URL")?;
                let (ui, panel) = open_shell(app.handle(), hub.clone(), Uuid::new_v4())?;
                let owner = cdp::InputOwner::default();
                takeover::install(&panel.window(), owner.clone())?;
                let cdp = cdp::Cdp::new(panel.clone())?;
                smoke::start(app.handle(), hub, ui, panel, cdp, owner, proof.into())?;
                return Ok(());
            }
            desktop::setup(
                app,
                registry.ok_or("Workspace registry is unavailable")?,
                pending_url,
                background,
            )?;
            #[cfg(feature = "smoke")]
            if let Some(proof) = std::env::var_os("HARNESSLY_CEF_LOCAL_SMOKE") {
                smoke::start_local_picker(app.handle(), proof.into())?;
            }
            #[cfg(feature = "smoke")]
            if let Some(proof) = std::env::var_os("HARNESSLY_CEF_ONBOARDING_SMOKE") {
                onboarding_smoke::start(app.handle(), proof.into())?;
            }
            #[cfg(feature = "smoke")]
            if let Some(proof) = std::env::var_os("HARNESSLY_CEF_STARTUP_PROOF") {
                onboarding_smoke::start_relaunch(app.handle(), proof.into())?;
            }
            Ok(())
        })
        .build(tauri::generate_context!())?;
    app.run(desktop::events);
    Ok(())
}

#[tauri_runtime_cef::cef_entry_point]
fn main() {
    #[cfg(feature = "smoke")]
    startup_mark("main_enter");
    if let Err(error) = entry() {
        eprintln!("{error}");
        std::process::exit(1);
    }
}
