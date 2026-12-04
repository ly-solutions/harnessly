use tauri::{AppHandle, Manager};

use crate::desktop::DesktopState;

unsafe extern "C" {
    fn hl_cef_start_updates() -> bool;
    fn hl_cef_check_for_updates();
}

pub fn start(app: &AppHandle) -> bool {
    let _ = APP.set(app.clone());
    // Desktop setup runs on the main thread.
    unsafe { hl_cef_start_updates() }
}

pub fn check() {
    // The app menu dispatches this on the main thread.
    unsafe { hl_cef_check_for_updates() };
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
