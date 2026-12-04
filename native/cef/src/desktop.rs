use std::{
    collections::HashMap,
    sync::{Arc, Mutex, mpsc::channel},
    time::Duration,
};

use serde::Serialize;
use serde_json::{Value, json};
use tauri::{
    App, AppHandle, LogicalPosition, LogicalSize, Manager, RunEvent, State, Webview, WebviewUrl,
    Window, WindowEvent,
    ipc::CapabilityBuilder,
    webview::{NewWindowResponse, WebviewBuilder},
};
use tauri_runtime_cef::AsCefWebviewAttributes;
use url::Url;
use uuid::Uuid;

use crate::{
    Result,
    cdp::{Cdp, InputOwner},
    pane::{self, Pane},
    signin,
    spaces::{Registry, Workspace},
    xpc,
};

pub(crate) const PICKER: &str = "workspace-picker";
const WORKSPACE_MENU: &str = "workspace-shortcuts";
const WORKSPACE_SELECT: &str = "workspace-select:";
const LOCAL_COMMANDS: &[&str] = &[
    "desktop-bootstrap",
    "desktop-add-workspace",
    "desktop-sign-in",
    "desktop-sign-in-action",
    "desktop-open-workspace",
    "desktop-remove-workspace",
    "desktop-access",
    "desktop-install-app",
];

pub type DesktopState = Mutex<Desktop>;

pub struct Desktop {
    pub registry: Registry,
    pub windows: HashMap<Uuid, ShellWindow>,
    pub active: Option<Uuid>,
    pending_url: Option<Url>,
    pending_picker: Option<PickerDestination>,
    sign_ins: HashMap<Uuid, Arc<signin::SignInControls>>,
}

#[derive(Clone)]
pub struct ShellWindow {
    pub ui: Webview,
    pub ui_cdp: Arc<Cdp>,
    workspace: Uuid,
    browser_profile: Uuid,
    pane: Arc<Mutex<Option<Arc<Pane>>>>,
}

impl ShellWindow {
    fn window(&self) -> Window {
        self.ui.window()
    }

    pub(crate) fn browser_pane(&self) -> Option<Arc<Pane>> {
        self.pane.lock().unwrap().clone()
    }

    pub(crate) fn ensure_browser_pane(&self) -> Result<Arc<Pane>> {
        if let Some(pane) = self.browser_pane() {
            return Ok(pane);
        }
        let shell = self.clone();
        Ok(on_main(self.ui.app_handle().clone(), move |app| {
            if app.state::<DesktopState>().lock().unwrap().active != Some(shell.workspace) {
                return Err("ui_unavailable: the workspace is no longer active".into());
            }
            if let Some(pane) = shell.browser_pane() {
                return Ok(pane);
            }
            // Creation is serialized on the AppKit thread. Don't hold a mutex
            // across CEF calls, which can run callbacks while creating the view.
            let pane = Pane::new(
                &shell.window(),
                shell.ui.clone(),
                shell.browser_profile,
                shell.workspace,
            )?;
            pane.install_takeover()?;
            *shell.pane.lock().unwrap() = Some(pane.clone());
            Ok(pane)
        })?)
    }
}

pub fn setup(
    app: &App,
    registry: Registry,
    pending_url: Option<Url>,
    background: bool,
) -> Result<()> {
    let prefer_picker = pending_url.is_some();
    let active = registry.active();
    app.manage(DesktopState::new(Desktop {
        registry,
        windows: HashMap::new(),
        active: None,
        pending_url,
        pending_picker: None,
        sign_ins: HashMap::new(),
    }));
    let _ = xpc::start(app.handle().clone());
    #[cfg(feature = "smoke")]
    crate::startup_mark("agent_registration_scheduled");
    crate::hotkey::install(app.handle());
    if background {
        if let Some(id) = active {
            open_workspace(app.handle(), id, false)?;
            app.state::<DesktopState>().lock().unwrap().active = Some(id);
            xpc::activate(id);
        }
    } else {
        if let Some(id) = active.filter(|_| !prefer_picker) {
            open_workspace(app.handle(), id, true)?;
        } else {
            show_picker(app.handle())?;
        }
    }
    let updates = crate::updates::start(app.handle());
    install_menu(app.handle(), updates)?;
    Ok(())
}

pub(crate) fn install_menu(app: &AppHandle, updates: bool) -> Result<()> {
    use tauri::menu::{MenuBuilder, MenuItemBuilder, SubmenuBuilder};

    let settings = MenuItemBuilder::with_id("settings", "Настройки…")
        .accelerator("Cmd+,")
        .build(app)?;
    let update = MenuItemBuilder::with_id("check-for-updates", "Проверить обновления…")
        .enabled(updates)
        .build(app)?;
    let app_menu = SubmenuBuilder::new(app, "Harnessly")
        .about_with_text("О программе Harnessly", None)
        .item(&update)
        .separator()
        .item(&settings)
        .separator()
        .services()
        .separator()
        .hide()
        .hide_others()
        .show_all()
        .separator()
        .quit()
        .build()?;
    // The AppKit responder chain routes these selectors to the focused CEF
    // child view. Handling them as desktop bridge commands would lose focus.
    let edit = SubmenuBuilder::new(app, "Правка")
        .undo_with_text("Отменить")
        .redo_with_text("Повторить")
        .separator()
        .cut_with_text("Вырезать")
        .copy_with_text("Скопировать")
        .paste_with_text("Вставить")
        .select_all_with_text("Выбрать всё")
        .build()?;
    let add_workspace = MenuItemBuilder::with_id("add-workspace", "Добавить пространство…")
        .accelerator("Cmd+Shift+N")
        .build(app)?;
    let file = SubmenuBuilder::new(app, "Файл")
        .item(&add_workspace)
        .build()?;
    let view = SubmenuBuilder::new(app, "Вид")
        .fullscreen_with_text("Полноэкранный режим")
        .build()?;
    let switch = MenuItemBuilder::with_id("switch-workspace", "Сменить пространство…")
        .accelerator("Cmd+Ctrl+S")
        .build(app)?;
    let shortcuts = SubmenuBuilder::with_id(app, WORKSPACE_MENU, "Пространства").build()?;
    let windows = SubmenuBuilder::with_id(app, "desktop-windows", "Окно")
        .item(&switch)
        .item(&shortcuts)
        .separator()
        .minimize()
        .maximize()
        .close_window()
        .separator()
        .bring_all_to_front()
        .build()?;
    let browser = SubmenuBuilder::new(app, "Браузер")
        .text("take-browser", "Взять управление")
        .text("return-browser", "Вернуть управление агенту")
        .build()?;
    let help = SubmenuBuilder::new(app, "Справка")
        .text("desktop-help", "Справка Harnessly")
        .text("copy-diagnostics", "Скопировать диагностику")
        .build()?;
    app.set_menu(
        MenuBuilder::new(app)
            .items(&[&app_menu, &file, &edit, &view, &windows, &browser, &help])
            .build()?,
    )?;
    #[cfg(target_os = "macos")]
    {
        windows.set_as_windows_menu_for_nsapp()?;
        help.set_as_help_menu_for_nsapp()?;
    }
    refresh_workspace_shortcuts(app)?;
    Ok(())
}

fn workspace_label(workspace: &Workspace, workspaces: &[Workspace]) -> String {
    if workspaces
        .iter()
        .any(|other| other.id != workspace.id && other.name == workspace.name)
    {
        let host = workspace.url.host_str().unwrap_or_default();
        let identity = workspace
            .account_email
            .as_ref()
            .map_or_else(|| host.to_owned(), |email| format!("{email} · {host}"));
        return format!("{} · {identity}", workspace.name);
    }
    workspace.name.clone()
}

fn refresh_workspace_shortcuts(app: &AppHandle) -> Result<()> {
    use tauri::menu::{MenuItemBuilder, MenuItemKind};
    let Some(state) = app.try_state::<DesktopState>() else {
        return Ok(());
    };
    let Some(MenuItemKind::Submenu(windows)) =
        app.menu().and_then(|menu| menu.get("desktop-windows"))
    else {
        return Ok(());
    };
    let Some(MenuItemKind::Submenu(shortcuts)) = windows.get(WORKSPACE_MENU) else {
        return Ok(());
    };
    let workspaces = state.lock().unwrap().registry.views();
    for item in shortcuts.items()? {
        shortcuts.remove(&item)?;
    }
    for (index, workspace) in workspaces.iter().enumerate().take(9) {
        let item = MenuItemBuilder::with_id(
            format!("{WORKSPACE_SELECT}{}", workspace.id),
            workspace_label(workspace, &workspaces),
        )
        .accelerator(format!("Cmd+{}", index + 1))
        .build(app)?;
        shortcuts.append(&item)?;
    }
    shortcuts.set_enabled(!workspaces.is_empty())?;
    Ok(())
}

pub fn show_workspace_menu(app: &AppHandle, id: Uuid, x: f64, y: f64) -> Result<()> {
    use tauri::menu::{CheckMenuItemBuilder, MenuBuilder};
    let (window, workspaces) = {
        let state = app.state::<DesktopState>();
        let desktop = state.lock().unwrap();
        let Some(shell) = desktop
            .windows
            .get(&id)
            .filter(|_| desktop.active == Some(id))
        else {
            return Ok(());
        };
        (shell.window(), desktop.registry.views())
    };
    let size = window
        .inner_size()?
        .to_logical::<f64>(window.scale_factor()?);
    let y = y.clamp(0.0, size.height);
    #[cfg(target_os = "macos")]
    let y = {
        // Muda converts the supplied top-left coordinate to a bottom-left NSView coordinate.
        // The CEF window's flipped content view already uses a top-left origin.
        let view = unsafe { &*window.ns_view()?.cast::<objc2_app_kit::NSView>() };
        if view.isFlipped() {
            let height = view.frame().size.height;
            height - y.min(height)
        } else {
            y
        }
    };
    let position = LogicalPosition::new(x.clamp(0.0, size.width), y);
    let mut popup = MenuBuilder::new(app);
    for (index, workspace) in workspaces.iter().enumerate() {
        let mut item = CheckMenuItemBuilder::with_id(
            format!("{WORKSPACE_SELECT}{}", workspace.id),
            workspace_label(workspace, &workspaces),
        )
        .checked(workspace.id == id);
        if index < 9 {
            item = item.accelerator(format!("Cmd+{}", index + 1));
        }
        popup = popup.item(&item.build(app)?);
    }
    let menu = popup
        .separator()
        .text("add-workspace", "Добавить пространство…")
        .text("configure-workspace", "Настройки пространства…")
        .build()?;
    window.popup_menu_at(&menu, position)?;
    Ok(())
}

pub fn events(app: &AppHandle, event: RunEvent) {
    match event {
        RunEvent::Opened { urls } => {
            for url in urls {
                if signin::is_return_to_sign_in(&url) {
                    if let Some(picker) = app.get_webview(PICKER) {
                        let _ = picker.window().show();
                        let _ = picker.window().set_focus();
                        let _ = picker.set_focus();
                    }
                } else if let Some(target) = parse_notification_link(&url) {
                    let _ = open_notification(app, target);
                } else if let Some(hub) = parse_add_link(&url) {
                    let _ = present_picker(app, PickerDestination::Add, Some(hub));
                }
            }
        }
        #[cfg(target_os = "macos")]
        RunEvent::Reopen {
            has_visible_windows: false,
            ..
        } => {
            if let Some(state) = app.try_state::<DesktopState>() {
                let active = state.lock().unwrap().active;
                if let Some(id) = active {
                    let _ = open_workspace(app, id, true);
                } else {
                    let _ = show_picker(app);
                }
            }
        }
        _ => {}
    }
}

pub fn menu(app: &AppHandle, id: &str) {
    if id == "add-workspace" {
        if let Err(error) = present_picker(app, PickerDestination::Add, None) {
            eprintln!("Could not open workspace creation: {error}");
        }
        return;
    }
    if id == "configure-workspace" {
        let active = app
            .try_state::<DesktopState>()
            .and_then(|state| state.lock().unwrap().active);
        if let Some(workspace_id) = active
            && let Err(error) =
                present_picker(app, PickerDestination::Workspace { workspace_id }, None)
        {
            eprintln!("Could not open workspace settings: {error}");
        }
        return;
    }
    if let Some(workspace_id) = id
        .strip_prefix(WORKSPACE_SELECT)
        .and_then(|id| Uuid::parse_str(id).ok())
    {
        let workspace = app
            .try_state::<DesktopState>()
            .and_then(|state| state.lock().unwrap().registry.get(workspace_id).ok());
        if let Some(workspace) = workspace {
            let result = if workspace.signed_in {
                open_workspace(app, workspace_id, true).map(|_| ())
            } else {
                present_picker(app, PickerDestination::Workspace { workspace_id }, None)
            };
            if let Err(error) = result {
                eprintln!("Could not switch workspace: {error}");
            }
        }
        return;
    }
    if id == "settings" {
        if let Err(error) = open_workspace_section(app, "settings") {
            eprintln!("Could not open settings: {error}");
        }
        return;
    }
    if id == "desktop-help" {
        if let Err(error) = open_workspace_section(app, "help") {
            eprintln!("Could not open help: {error}");
        }
        return;
    }
    if id == "copy-diagnostics" {
        crate::diagnostics::copy(app);
        return;
    }
    if id == "check-for-updates" {
        crate::updates::check();
        return;
    }

    if id == "quick-prompt" {
        if let Some(state) = app.try_state::<DesktopState>() {
            let active = state.lock().unwrap().active;
            if let Some(workspace) = active
                && let Ok(shell) = open_workspace(app, workspace, true)
            {
                let _ = shell.ui.eval(
                    "window.dispatchEvent(new CustomEvent('harnessly:quick-prompt', {detail: {}}))",
                );
            } else {
                let _ = show_picker(app);
            }
        }
        return;
    }
    if id == "switch-workspace" {
        if let Err(error) = show_picker(app) {
            eprintln!("Could not open the workspace picker: {error}");
        }
        return;
    }
    if let Some(state) = app.try_state::<DesktopState>() {
        let desktop = state.lock().unwrap();
        if let Some(pane) = desktop
            .active
            .and_then(|id| desktop.windows.get(&id))
            .and_then(ShellWindow::browser_pane)
        {
            match id {
                "take-browser" => pane.owner.human(),
                "return-browser" => pane.release(),
                _ => {}
            }
        }
    }
}

fn open_workspace_section(app: &AppHandle, section: &str) -> Result<()> {
    let active = {
        let state = app.state::<DesktopState>();
        let desktop = state.lock().unwrap();
        desktop
            .active
            .map(|id| desktop.registry.get(id))
            .transpose()?
    };
    if let Some(workspace) = active {
        let shell = open_workspace(app, workspace.id, true)?;
        let mut address = workspace.url;
        address.set_path(&format!(
            "{}/agents/{section}",
            address.path().trim_end_matches('/')
        ));
        address.set_query(None);
        address.set_fragment(None);
        shell.ui.navigate(address)?;
    } else {
        show_picker(app)?;
    }
    Ok(())
}

fn parse_add_link(url: &Url) -> Option<Url> {
    if url.scheme() != "harnessly"
        || !matches!(url.path(), "" | "/")
        || !url.username().is_empty()
        || url.password().is_some()
        || url.port().is_some()
        || url.fragment().is_some()
    {
        return None;
    }
    let key = match url.host_str()? {
        "add" => "hub",
        "add-workspace" => "url",
        _ => return None,
    };
    let mut args = url.query_pairs();
    let (param, value) = args.next()?;
    if param != key || args.next().is_some() {
        return None;
    }
    crate::hub_url(&value).ok()
}

#[derive(Debug, PartialEq, Eq)]
struct GateDraft {
    id: String,
    item: u8,
    option: String,
}

#[derive(serde::Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct NotificationTarget {
    workspace_id: Uuid,
    #[serde(default)]
    machine_id: String,
    #[serde(default)]
    conversation_id: String,
    #[serde(default)]
    url: String,
    #[serde(skip)]
    gate_draft: Option<GateDraft>,
}

fn parse_notification_link(url: &Url) -> Option<NotificationTarget> {
    if url.scheme() != "harnessly"
        || url.host_str() != Some("open-workspace")
        || !matches!(url.path(), "" | "/")
    {
        return None;
    }
    let fields = url.query_pairs().collect::<Vec<_>>();
    if !matches!(fields.len(), 3 | 6) {
        return None;
    }
    let value = |key| {
        fields
            .iter()
            .find(|(name, _)| name == key)
            .map(|(_, value)| value.as_ref())
    };
    let workspace_id = Uuid::parse_str(value("workspaceId")?).ok()?;
    let machine_id = value("machineId")?;
    let conversation_id = value("conversationId")?;
    let valid_id = |id: &str| {
        !id.is_empty()
            && id.len() <= 256
            && id
                .bytes()
                .all(|byte| byte.is_ascii_alphanumeric() || matches!(byte, b'-' | b'_'))
    };
    if !valid_id(machine_id) || !valid_id(conversation_id) {
        return None;
    }
    let gate_draft = if fields.len() == 6 {
        let id = value("gateId")?;
        let item = value("gateItem")?.parse::<u8>().ok()?;
        let option = value("gateOption")?;
        let valid_token = |value: &str, max| {
            !value.is_empty()
                && value.len() <= max
                && value.bytes().all(|byte| {
                    byte.is_ascii_alphanumeric() || matches!(byte, b'-' | b'_' | b':' | b'.')
                })
        };
        if !(id.starts_with("q:") || id.starts_with("p:"))
            || id.len() <= 2
            || !valid_token(id, 256)
            || item > 3
            || !valid_token(option, 128)
        {
            return None;
        }
        Some(GateDraft {
            id: id.into(),
            item,
            option: option.into(),
        })
    } else {
        None
    };
    Some(NotificationTarget {
        workspace_id,
        machine_id: machine_id.to_owned(),
        conversation_id: conversation_id.to_owned(),
        url: String::new(),
        gate_draft,
    })
}

fn is_current_notification_chat(current: &Url, address: &Url, conversation_id: &str) -> bool {
    if current.origin() != address.origin() {
        return false;
    }
    let current_path = current.path().trim_end_matches('/');
    if let Some((_, key)) = current.query_pairs().find(|(name, _)| name == "c") {
        return current_path == address.path().trim_end_matches('/')
            && address.query_pairs().any(|(name, value)| name == "c" && value == key);
    }
    let mut canonical = address.clone();
    {
        let Ok(mut segments) = canonical.path_segments_mut() else {
            return false;
        };
        segments.pop_if_empty().push("c").push(conversation_id);
    }
    current_path == canonical.path()
}

pub fn open_notification(app: &AppHandle, target: NotificationTarget) -> Result<()> {
    let Some(state) = app.try_state::<DesktopState>() else {
        return Ok(());
    };
    let workspace = state.lock().unwrap().registry.get(target.workspace_id)?;
    let shell = open_workspace(app, workspace.id, true)?;
    let mut address = workspace.url.clone();
    let opens_chat = !target.machine_id.is_empty() && !target.conversation_id.is_empty();
    if opens_chat {
        address.set_path(&format!("{}/agents/", address.path().trim_end_matches('/')));
        address.set_query(None);
        address.set_fragment(None);
        address.query_pairs_mut().append_pair(
            "c",
            &format!("agent:{}:{}", target.machine_id, target.conversation_id),
        );
        if let Some(draft) = &target.gate_draft {
            let hash = url::form_urlencoded::Serializer::new(String::new())
                .append_pair("hlGateDraft", &draft.id)
                .append_pair("hlGateItem", &draft.item.to_string())
                .append_pair("hlGateOption", &draft.option)
                .finish();
            address.set_fragment(Some(&hash));
        }
    } else if let Ok(url) = address.join(&target.url)
        && crate::is_web_url(&url)
        && url.origin() == address.origin()
    {
        address = url;
    }
    let current = shell.ui.url()?;
    // The hub replaces its incoming link with the canonical chat route.
    if opens_chat
        && target.gate_draft.is_none()
        && is_current_notification_chat(&current, &address, &target.conversation_id)
    {
        return Ok(());
    }
    let payload = json!({"chat": target.conversation_id, "url": address.as_str()});
    shell.ui.eval(format!("window.dispatchEvent(new CustomEvent('harnessly:notification-click', {{detail: {payload}}}))"))?;
    if current != address {
        shell.ui.navigate(address)?;
    }
    Ok(())
}

fn show_picker(app: &AppHandle) -> Result<Webview> {
    if let Some(picker) = app.get_webview(PICKER) {
        picker.window().show()?;
        picker.window().set_focus()?;
        return Ok(picker);
    }
    let mut capability = CapabilityBuilder::new(PICKER).webview(PICKER);
    for command in LOCAL_COMMANDS {
        capability = capability.permission(format!("allow-{command}"));
    }
    app.add_capability(capability)?;
    let local_origin = Url::parse("http://tauri.localhost")?.origin();
    let navigation_origin = local_origin.clone();
    let window = Window::builder(app, PICKER)
        .title("Harnessly")
        .inner_size(640.0, 620.0)
        .min_inner_size(470.0, 440.0)
        .build()?;
    hide_on_close(&window);
    #[cfg(target_os = "macos")]
    crate::startup_window::restore_geometry(&window)?;
    let mut builder =
        WebviewBuilder::<tauri::DynRuntime>::new(PICKER, WebviewUrl::App("index.html".into()))
            .on_navigation(move |url| url.origin() == navigation_origin)
            .on_new_window(|_, _| NewWindowResponse::Deny)
            .disable_drag_drop_handler()
            .position(LogicalPosition::new(0.0, 0.0))
            .size(LogicalSize::new(640.0, 620.0))
            .auto_resize();
    builder
        .runtime_specific_attributes_mut()
        .as_cef_webview_attributes_mut()
        .ok_or("Expected the CEF runtime")?
        .ipc_origin = Some(local_origin.clone());
    let view = window.add_child(builder)?;
    #[cfg(target_os = "macos")]
    crate::startup_window::reveal_on_paint(&view, &local_origin)?;
    Ok(view)
}

#[derive(Clone, Copy, Serialize)]
#[serde(
    tag = "kind",
    rename_all = "camelCase",
    rename_all_fields = "camelCase"
)]
enum PickerDestination {
    Add,
    Workspace { workspace_id: Uuid },
}

fn present_picker(app: &AppHandle, destination: PickerDestination, hub: Option<Url>) -> Result<()> {
    let Some(state) = app.try_state::<DesktopState>() else {
        return Ok(());
    };
    {
        let mut desktop = state.lock().unwrap();
        desktop.pending_picker = Some(destination);
        desktop.pending_url = hub;
    }
    let picker = show_picker(app)?;
    picker.eval("window.dispatchEvent(new Event('harnessly:desktop-link'))")?;
    Ok(())
}

fn hide_on_close(window: &Window) {
    crate::updates::window(window, false);
    let owned = window.clone();
    window.on_window_event(move |event| {
        if let WindowEvent::CloseRequested { api, .. } = event {
            api.prevent_close();
            let _ = owned.hide();
            if crate::updates::quit_when_closing()
                && !owned
                    .app_handle()
                    .windows()
                    .into_values()
                    .any(|window| window.is_visible().unwrap_or(true))
            {
                owned.app_handle().exit(0);
            }
        }
    });
}

fn create_window(app: &AppHandle, workspace: &Workspace, visible: bool) -> Result<ShellWindow> {
    let id = workspace.id;
    let window = Window::builder(app, format!("space-{id}"))
        .title(&workspace.name)
        .inner_size(1200.0, 800.0)
        .min_inner_size(720.0, 500.0)
        .visible(visible)
        .build()?;
    hide_on_close(&window);
    #[cfg(feature = "smoke")]
    crate::startup_mark("window_adopted");
    #[cfg(target_os = "macos")]
    crate::startup_window::restore_geometry(&window)?;
    let size = window
        .inner_size()?
        .to_logical::<f64>(window.scale_factor()?);
    let ui = crate::hub_view(
        &window,
        &format!("ui-{id}"),
        workspace.url.clone(),
        id,
        size.width,
        size.height,
    )?;
    #[cfg(target_os = "macos")]
    crate::startup_window::reveal_on_paint(&ui, &workspace.url.origin())?;
    #[cfg(feature = "smoke")]
    crate::startup_mark("hub_view_created");
    let ui_cdp = Arc::new(Cdp::new(ui.clone())?);
    let target = ui.clone();
    let parent = window.clone();
    window.on_window_event(move |event| {
        if let WindowEvent::Resized(size) = event
            && let Ok(scale) = parent.scale_factor()
        {
            let _ = target.set_size(size.to_logical::<f64>(scale));
        }
    });
    Ok(ShellWindow {
        ui,
        ui_cdp,
        workspace: id,
        browser_profile: workspace.browser_profile,
        pane: Arc::new(Mutex::new(None)),
    })
}

pub fn open_workspace(app: &AppHandle, id: Uuid, show: bool) -> Result<ShellWindow> {
    let state = app.state::<DesktopState>();
    let (workspace, existing, old) = {
        let desktop = state.lock().unwrap();
        (
            desktop.registry.get(id)?,
            desktop.windows.get(&id).cloned(),
            desktop
                .active
                .filter(|old| *old != id)
                .and_then(|old| desktop.windows.get(&old))
                .cloned(),
        )
    };
    let shell = if let Some(existing) = existing {
        existing
    } else {
        // On launch let AppKit show the workspace surface while Chromium
        // creates the hosted hub and its companion browser profile.
        let first_window = show && app.get_webview(PICKER).is_none() && old.is_none();
        let shell = create_window(app, &workspace, first_window)?;
        state.lock().unwrap().windows.insert(id, shell.clone());
        shell
    };
    if show {
        if let Some(old) = old {
            if let Some(pane) = old.browser_pane() {
                pane.owner.human();
            }
            old.window().hide()?;
        }
        {
            let mut desktop = state.lock().unwrap();
            desktop.registry.select(id)?;
            desktop.active = Some(id);
            if let Some(picker) = app.get_webview(PICKER) {
                picker.window().hide()?;
            }
        }
        shell.window().show()?;
        #[cfg(feature = "smoke")]
        crate::startup_mark("workspace_ready_to_show");
        shell.window().set_focus()?;
        shell.ui.set_focus()?;
        xpc::activate(id);
    }
    Ok(shell)
}

fn picker_only(view: &Webview) -> std::result::Result<(), String> {
    if view.label() == PICKER {
        Ok(())
    } else {
        Err("Only the native workspace picker can perform this operation".into())
    }
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Bootstrap {
    workspaces: Vec<Workspace>,
    active_workspace_id: Option<Uuid>,
    pending_url: Option<Url>,
    destination: Option<PickerDestination>,
    permissions: xpc::Permissions,
}

#[tauri::command]
pub async fn desktop_bootstrap(
    view: Webview,
    workspace_id: Option<Uuid>,
    take_destination: Option<bool>,
) -> std::result::Result<Bootstrap, String> {
    picker_only(&view)?;
    let (workspaces, selected, pending_url, destination) = {
        let state = view.state::<DesktopState>();
        let mut desktop = state.lock().unwrap();
        let destination = if workspace_id.is_none() && take_destination.unwrap_or(false) {
            desktop.pending_picker.take()
        } else {
            None
        };
        let pending_url = if destination.is_some() {
            desktop.pending_url.take()
        } else {
            desktop.pending_url.clone()
        };
        (
            desktop.registry.views(),
            desktop.registry.active(),
            pending_url,
            destination,
        )
    };
    let id = match destination {
        Some(PickerDestination::Add) => None,
        Some(PickerDestination::Workspace { workspace_id }) => Some(workspace_id),
        None => workspace_id,
    }
    .filter(|id| workspaces.iter().any(|workspace| workspace.id == *id));
    let permissions = if let Some(id) = id {
        tauri::async_runtime::spawn_blocking(move || xpc::permissions(id).unwrap_or_default())
            .await
            .map_err(err)?
    } else {
        xpc::Permissions::default()
    };
    Ok(Bootstrap {
        workspaces,
        active_workspace_id: selected,
        pending_url,
        destination,
        permissions,
    })
}

#[tauri::command]
pub async fn desktop_add_workspace(
    view: Webview,
    url: String,
) -> std::result::Result<Value, String> {
    picker_only(&view)?;
    let workspace = tauri::async_runtime::spawn_blocking(move || {
        let link = Url::parse(&url).ok().and_then(|url| parse_add_link(&url));
        signin::discover(link.as_ref().map_or(url.as_str(), Url::as_str)).map_err(err)
    })
    .await
    .map_err(err)??;
    {
        let state = view.state::<DesktopState>();
        let mut desktop = state.lock().unwrap();
        desktop.registry.add(workspace.clone()).map_err(err)?;
        if desktop.pending_picker.is_none() {
            desktop.pending_url = None;
        }
    }
    let app = view.app_handle().clone();
    let handle = app.clone();
    let _ = app.run_on_main_thread(move || {
        if let Err(error) = refresh_workspace_shortcuts(&handle) {
            eprintln!("Could not refresh workspace shortcuts: {error}");
        }
    });
    Ok(json!({"workspace": workspace}))
}

pub fn on_main<T: Send + 'static>(
    app: AppHandle,
    work: impl FnOnce(&AppHandle) -> Result<T> + Send + 'static,
) -> std::result::Result<T, String> {
    let (tx, rx) = channel();
    let handle = app.clone();
    app.run_on_main_thread(move || {
        let _ = tx.send(work(&handle).map_err(err));
    })
    .map_err(err)?;
    rx.recv_timeout(Duration::from_secs(15)).map_err(err)?
}

#[tauri::command]
pub async fn desktop_sign_in(view: Webview, workspace_id: Uuid) -> std::result::Result<(), String> {
    picker_only(&view)?;
    let app = view.app_handle().clone();
    let (workspace, attempt) = {
        let state = view.state::<DesktopState>();
        let mut desktop = state.lock().unwrap();
        if desktop.sign_ins.contains_key(&workspace_id) {
            return Err("Вход уже начат. Откройте ту же ссылку или отмените вход.".into());
        }
        let workspace = desktop.registry.get(workspace_id).map_err(err)?;
        let attempt = signin::SignInAttempt::new(&workspace).map_err(err)?;
        desktop
            .sign_ins
            .insert(workspace_id, attempt.controls.clone());
        (workspace, attempt)
    };
    let handle = app.clone();
    let result = tauri::async_runtime::spawn_blocking(move || {
        let app = handle;
        let cookie = attempt.complete(&workspace).map_err(err)?;
        let account = signin::account_email(&workspace, &cookie);
        let shell = on_main(app.clone(), move |app| {
            open_workspace(app, workspace_id, false)
        })?;
        signin::install_session(&shell.ui_cdp, &workspace, cookie.clone()).map_err(err)?;
        shell.ui.navigate(workspace.url.clone()).map_err(err)?;
        app.state::<DesktopState>()
            .lock()
            .unwrap()
            .registry
            .signed_in(workspace_id, account)
            .map_err(err)?;
        if let Err(error) = xpc::pair(&workspace, &cookie) {
            eprintln!("Harnessly Agent pairing failed: {error}");
        }
        Ok(())
    })
    .await;
    app.state::<DesktopState>()
        .lock()
        .unwrap()
        .sign_ins
        .remove(&workspace_id);
    result.map_err(err)?
}

#[tauri::command]
pub async fn desktop_sign_in_action(
    view: Webview,
    workspace_id: Uuid,
    action: String,
) -> std::result::Result<&'static str, String> {
    picker_only(&view)?;
    let controls = view
        .state::<DesktopState>()
        .lock()
        .unwrap()
        .sign_ins
        .get(&workspace_id)
        .cloned();
    let Some(controls) = controls else {
        return if action == "status" {
            Ok("idle")
        } else {
            Err("Активной ссылки для входа нет. Начните вход заново.".into())
        };
    };
    tauri::async_runtime::spawn_blocking(move || controls.action(&action).map_err(err))
        .await
        .map_err(err)?
}

#[tauri::command]
pub async fn desktop_open_workspace(
    view: Webview,
    workspace_id: Uuid,
) -> std::result::Result<(), String> {
    picker_only(&view)?;
    let app = view.app_handle().clone();
    tauri::async_runtime::spawn_blocking(move || {
        on_main(app, move |app| {
            open_workspace(app, workspace_id, true)?;
            Ok(())
        })
    })
    .await
    .map_err(err)?
}

#[tauri::command]
pub async fn desktop_remove_workspace(
    view: Webview,
    workspace_id: Uuid,
) -> std::result::Result<(), String> {
    picker_only(&view)?;
    let app = view.app_handle().clone();
    tauri::async_runtime::spawn_blocking(move || {
        let state = app.state::<DesktopState>();
        let workspace = state
            .lock()
            .unwrap()
            .registry
            .get(workspace_id)
            .map_err(err)?;
        xpc::remove(workspace_id)?;
        #[cfg(target_os = "macos")]
        crate::keychain::clear(
            std::path::Path::new(""),
            &format!("workspace:{workspace_id}"),
        )?;
        on_main(app.clone(), move |app| {
            let state = app.state::<DesktopState>();
            let shell = {
                let mut desktop = state.lock().unwrap();
                desktop.registry.remove(workspace.id)?;
                if desktop.active == Some(workspace.id) {
                    desktop.active = None;
                }
                desktop.windows.remove(&workspace.id)
            };
            if let Some(shell) = shell {
                if let Some(pane) = shell.browser_pane() {
                    pane.owner.human();
                }
                shell.window().destroy()?;
            }
            if let Err(error) = refresh_workspace_shortcuts(app) {
                eprintln!("Could not refresh workspace shortcuts: {error}");
            }
            Ok(())
        })
    })
    .await
    .map_err(err)?
}

#[tauri::command]
pub fn desktop_install_app(view: Webview) -> std::result::Result<(), String> {
    picker_only(&view)?;
    xpc::install_app();
    Ok(())
}

#[tauri::command]
pub async fn desktop_access(
    view: Webview,
    workspace_id: Uuid,
    request: xpc::AccessRequest,
) -> std::result::Result<serde_json::Value, String> {
    picker_only(&view)?;
    let workspace = view
        .state::<DesktopState>()
        .lock()
        .unwrap()
        .registry
        .get(workspace_id)
        .map_err(err)?;
    if !workspace.signed_in {
        return Err("Войдите в это пространство, чтобы управлять доступом.".into());
    }
    let result = tauri::async_runtime::spawn_blocking(move || xpc::access(workspace_id, request))
        .await
        .map_err(err)?;
    #[cfg(feature = "smoke")]
    if std::env::var_os("HARNESSLY_CEF_ONBOARDING_SMOKE").is_some()
        && let Err(error) = &result
    {
        eprintln!("Harnessly Agent access query failed: {error}");
    }
    result
}

pub fn err(error: impl std::fmt::Display) -> String {
    error.to_string()
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn recognizes_the_same_chat_in_the_current_workspace() {
        let incoming = Url::parse("https://hub.example.com/team/agents/?c=agent%3Amac%3Atab-a")
            .unwrap();
        let is_current = |page| {
            is_current_notification_chat(&Url::parse(page).unwrap(), &incoming, "tab-a")
        };
        assert!(is_current("https://hub.example.com/team/agents/c/tab-a"));
        assert!(is_current("https://hub.example.com/team/agents/?c=agent:mac:tab-a"));
        assert!(!is_current("https://hub.example.com/team/agents/c/tab-b"));
        assert!(!is_current("https://hub.example.com/team/agents/?c=agent:other:tab-a"));
        assert!(!is_current("https://hub.example.com/other/agents/c/tab-a"));
        assert!(!is_current("https://other.example.com/team/agents/c/tab-a"));
    }

    #[test]
    fn gate_draft_link_is_scoped_to_one_conversation_and_option() {
        let base = "harnessly://open-workspace?workspaceId=2016a191-f973-472a-bc40-86595c8df27a&machineId=mac&conversationId=tab-a";
        let parse = |suffix: &str| {
            parse_notification_link(&Url::parse(&format!("{base}{suffix}")).unwrap())
        };
        assert!(parse("").unwrap().gate_draft.is_none());
        assert_eq!(
            parse("&gateId=q%3Acursor&gateItem=1&gateOption=2")
                .unwrap()
                .gate_draft,
            Some(GateDraft {
                id: "q:cursor".into(),
                item: 1,
                option: "2".into()
            })
        );
        assert!(parse("&gateId=q%3Acursor&gateItem=1").is_none());
        assert!(parse("&gateId=q%3Acursor&gateItem=5&gateOption=2").is_none());
        assert!(parse("&gateId=unknown&gateItem=1&gateOption=2").is_none());
    }

    #[test]
    fn deep_link_only_prefills_a_hub() {
        let parsed = |value: &str| parse_add_link(&Url::parse(value).unwrap());
        assert_eq!(
            parsed("harnessly://add-workspace?url=https%3A%2F%2Fhub.example.com")
                .unwrap()
                .host_str(),
            Some("hub.example.com")
        );
        assert!(parsed("harnessly://add-workspace?url=file%3A%2F%2F%2Fetc%2Fhosts").is_none());
        assert!(parsed("harnessly://add-workspace?url=https%3A%2F%2Fhub.example.com&url=https%3A%2F%2Fother.example.com").is_none());
        assert_eq!(
            parsed("harnessly://add?hub=https%3A%2F%2Fhub.example.com%2Fspaces")
                .unwrap()
                .as_str(),
            "https://hub.example.com/spaces"
        );
        assert!(parsed("harnessly://add?url=https%3A%2F%2Fhub.example.com").is_none());
        assert!(parsed("harnessly://add?hub=https%3A%2F%2Fhub.example.com&hub=https%3A%2F%2Fother.example.com").is_none());
    }
}
