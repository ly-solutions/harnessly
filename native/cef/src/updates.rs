use std::ffi::c_void;

use tauri::{AppHandle, Manager, Window};

use crate::desktop::DesktopState;

unsafe extern "C" {
    fn hl_cef_start_updates() -> bool;
    fn hl_cef_check_for_updates();
    fn hl_cef_update_window(window: *mut c_void, requires_restart: bool);
    fn hl_cef_quit_when_closing() -> bool;
}

pub fn start(app: &AppHandle) -> bool {
    #[cfg(feature = "smoke")]
    if std::env::var_os("HARNESSLY_CEF_ONBOARDING_SMOKE").is_some()
        || std::env::var_os("HARNESSLY_CEF_LOCAL_SMOKE").is_some()
        || std::env::var_os("HARNESSLY_CEF_STARTUP_PROOF").is_some()
    {
        return false;
    }
    let _ = APP.set(app.clone());
    // Desktop setup runs on the main thread.
    unsafe { hl_cef_start_updates() }
}

pub fn check() {
    // The app menu dispatches this on the main thread.
    unsafe { hl_cef_check_for_updates() };
}

pub fn window(window: &Window, requires_restart: bool) {
    if let Ok(native) = window.ns_window() {
        // All callers run on the main thread with the Tauri window alive.
        unsafe { hl_cef_update_window(native, requires_restart) };
    }
}

pub fn quit_when_closing() -> bool {
    unsafe { hl_cef_quit_when_closing() }
}

static APP: std::sync::OnceLock<AppHandle> = std::sync::OnceLock::new();

#[unsafe(no_mangle)]
extern "C" fn hl_cef_prepare_update() {
    if let Some(app) = APP.get()
        && let Some(state) = app.try_state::<DesktopState>()
        && let Ok(desktop) = state.lock()
    {
        for window in desktop.windows.values() {
            if let Some(pane) = window.browser_pane() {
                pane.owner.human();
            }
        }
    }
}
