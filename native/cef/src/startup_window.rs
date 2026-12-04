use std::{
    ffi::{CString, c_char, c_void},
    thread,
    time::{Duration, Instant},
};

use serde_json::{Value, json};
use tauri::{Manager, Webview, Window};
use tauri_runtime_cef::Cef;
use url::Origin;

use crate::{Result, cdp::Cdp, desktop, spaces::Registry};

unsafe extern "C" {
    fn hl_cef_restore_window_geometry(window: *const c_void, label: *const c_char);
    fn hl_cef_startup_prepare(window: *const c_void, label: *const c_char, workspace: bool);
    fn hl_cef_startup_raise(window: *const c_void) -> bool;
    fn hl_cef_startup_finish(window: *const c_void);
    fn hl_cef_activate_workspace_window(window: *const c_void);
}

pub fn prepare(runtime: Cef, registry: &Registry, picker: bool) -> Result<Cef> {
    let workspace = if picker {
        None
    } else {
        registry.active().and_then(|id| registry.get(id).ok())
    };
    let (label, title, size, minimum) = match &workspace {
        Some(workspace) => (
            format!("space-{}", workspace.id),
            workspace.name.clone(),
            (1200.0, 800.0),
            (720.0, 500.0),
        ),
        None => (
            desktop::PICKER.to_owned(),
            "Harnessly".to_owned(),
            (640.0, 620.0),
            (470.0, 440.0),
        ),
    };
    let native_label = CString::new(label.clone())?;
    let workspace = workspace.is_some();
    Ok(
        runtime.with_macos_startup_window(label, title, size, minimum, move |window| {
            unsafe { hl_cef_startup_prepare(window, native_label.as_ptr(), workspace) };
            #[cfg(feature = "smoke")]
            crate::startup_mark("native_window_visible_requested");
        }),
    )
}

pub fn restore_geometry(window: &Window) -> Result<()> {
    let label = CString::new(window.label())?;
    unsafe { hl_cef_restore_window_geometry(window.ns_window()?, label.as_ptr()) };
    Ok(())
}

pub fn activate_workspace(window: &Window) -> Result<()> {
    unsafe { hl_cef_activate_workspace_window(window.ns_window()?) };
    Ok(())
}

pub fn reveal_on_paint(view: &Webview, origin: &Origin) -> Result<()> {
    let window = view.window();
    if !unsafe { hl_cef_startup_raise(window.ns_window()?) } {
        return Ok(());
    }

    let view = view.clone();
    let origin = serde_json::to_string(&origin.ascii_serialization())?;
    thread::spawn(move || {
        let start = Instant::now();
        if let Ok(cdp) = Cdp::new(view.clone()) {
            while start.elapsed() < Duration::from_secs(12) {
                let script = format!(
                    r"new Promise(resolve => {{
                        const content = document.querySelector('#root') ?? document.body;
                        if (location.origin !== {origin} || document.readyState === 'loading' ||
                            !content?.querySelector(':scope > :not(script):not(link):not(style)')) return resolve(false);
                        requestAnimationFrame(() => requestAnimationFrame(() => resolve(true)));
                    }})"
                );
                let painted = cdp.command(
                    None,
                    "Runtime.evaluate",
                    json!({
                        "expression": script, "awaitPromise": true, "returnByValue": true
                    }),
                );
                if painted.is_ok_and(|reply| reply["result"]["value"] == Value::Bool(true)) {
                    break;
                }
                thread::sleep(Duration::from_millis(100));
            }
        }
        let _ = desktop::on_main(view.app_handle().clone(), move |_| {
            unsafe { hl_cef_startup_finish(window.ns_window()?) };
            Ok(())
        });
    });
    Ok(())
}
