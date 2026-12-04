use std::cell::RefCell;

use global_hotkey::{
    GlobalHotKeyEvent, GlobalHotKeyManager, HotKeyState,
    hotkey::{Code, HotKey, Modifiers},
};
use tauri::{AppHandle, Manager};

thread_local! {
    static REGISTRATION: RefCell<Option<GlobalHotKeyManager>> = const { RefCell::new(None) };
}

pub fn install(app: &AppHandle) {
    let Ok(manager) = GlobalHotKeyManager::new() else {
        eprintln!("Could not initialize global keyboard shortcuts");
        return;
    };
    let choose_workspace = HotKey::new(Some(Modifiers::CONTROL | Modifiers::SUPER), Code::KeyS);
    let picker = manager
        .register(choose_workspace)
        .is_ok()
        .then_some(choose_workspace.id());
    let prompt = [
        HotKey::new(Some(Modifiers::ALT), Code::Space),
        HotKey::new(Some(Modifiers::SUPER | Modifiers::SHIFT), Code::Space),
    ]
    .into_iter()
    .find(|shortcut| manager.register(*shortcut).is_ok())
    .map(|shortcut| shortcut.id());
    let handle = app.clone();
    GlobalHotKeyEvent::set_event_handler(Some(move |event: GlobalHotKeyEvent| {
        if event.state != HotKeyState::Pressed {
            return;
        }
        let menu = if Some(event.id) == picker {
            "switch-workspace"
        } else if Some(event.id) == prompt {
            "quick-prompt"
        } else {
            return;
        };
        let app = handle.clone();
        let _ = handle.run_on_main_thread(move || crate::desktop::menu(&app, menu));
    }));
    REGISTRATION.with_borrow_mut(|current| *current = Some(manager));
}
