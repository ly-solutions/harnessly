// The app's commands go through the ACL, so a remote page reaches only the ones its capability names.
const COMMANDS: &[&str] = &[
    "startup",
    "connect",
    "recent_servers",
    "forget_server",
    "use_local",
    "dropped_files",
    "get_system_resources",
    "check_for_updates",
    "install_update",
    "set_tray_status",
    "device_token_set",
    "device_token_get",
    "device_token_clear",
    "open_external",
    "show_notification",
    "open_new_window",
    "close_window",
    "set_dock_badge",
    "set_locale",
    "set_native_theme",
    "pane_browser_open",
    "pane_browser_bounds",
    "pane_browser_go",
    "pane_browser_history",
    "pane_browser_close",
    "device_begin",
    "device_finish",
    "device_status",
    "device_set_grants",
    "device_choose_folder",
    "device_forget",
    "device_reconnect",
];

fn main() {
    tauri_build::try_build(
        tauri_build::Attributes::new().app_manifest(tauri_build::AppManifest::new().commands(COMMANDS)),
    )
    .expect("tauri build");
}
