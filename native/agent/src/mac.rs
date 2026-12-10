use crate::protocol::Group;
use crate::runtime::{self, LocalRuntime, RuntimeSettings};
use crate::wire::{BrowserCall, Failure, Refusal, RefusalCode, Reply, WorkspaceUpdate, VERSION};
use crate::workspace::Registry;
use serde_json::{json, Value};
use std::collections::{BTreeMap, BTreeSet};
use std::ffi::{c_char, CStr, CString};
use std::path::PathBuf;
use std::sync::{Arc, Mutex, OnceLock};
use tokio::runtime::Runtime;

struct Process {
    _runtime: Runtime,
    registry: Arc<Registry>,
    local: Mutex<LocalRuns>,
}

#[derive(Default)]
struct LocalRuns {
    children: BTreeMap<String, LocalRuntime>,
    starting: BTreeSet<String>,
    stop_epoch: u64,
    revisions: BTreeMap<String, u64>,
}

static PROCESS: OnceLock<Process> = OnceLock::new();

#[no_mangle]
extern "C" fn hl_agent_start(root: *const c_char) -> bool {
    if PROCESS.get().is_some() {
        return true;
    }
    let Ok(root) = read_string(root) else {
        return false;
    };
    let Ok(runtime) = tokio::runtime::Builder::new_multi_thread()
        .worker_threads(2)
        .enable_all()
        .build()
    else {
        return false;
    };
    let root = PathBuf::from(root);
    if std::fs::create_dir_all(&root).is_err() {
        return false;
    }
    let Ok(listener) = crate::local_mcp::bind(&root) else {
        return false;
    };
    let Ok(registry) = Registry::open(root, runtime.handle().clone()) else {
        return false;
    };
    let local = registry.clone();
    runtime.spawn(async move {
        let _ = crate::local_mcp::serve(listener, local).await;
    });
    PROCESS
        .set(Process {
            _runtime: runtime,
            registry,
            local: Mutex::new(LocalRuns::default()),
        })
        .is_ok()
}

#[no_mangle]
extern "C" fn hl_agent_stdio(root: *const c_char, workspace: *const c_char) -> bool {
    let Ok(root) = read_string(root) else {
        return false;
    };
    let Ok(workspace) = read_string(workspace) else {
        return false;
    };
    crate::local_mcp::stdio(
        std::path::Path::new(&root),
        std::ffi::OsStr::new(&workspace),
    )
    .is_ok()
}

#[no_mangle]
extern "C" fn hl_agent_update(request: *const c_char) -> *mut c_char {
    let reply: Value = match read_string(request)
        .ok()
        .and_then(|raw| serde_json::from_str::<WorkspaceUpdate>(&raw).ok())
    {
        Some(update) => match PROCESS
            .get()
            .ok_or(RefusalCode::UiUnavailable)
            .and_then(|process| {
                let removing = update.action == crate::wire::WorkspaceAction::Remove;
                let id = update.workspace_id.clone();
                let scope = removing
                    .then(|| process.registry.runtime_access(&id))
                    .flatten();
                let result = process.registry.update(update)?;
                if removing {
                    stop_runtime(&id);
                    if let Some((_, _, dir)) = scope {
                        if let Err(err) = std::fs::remove_dir_all(dir) {
                            if err.kind() != std::io::ErrorKind::NotFound {
                                return Err(RefusalCode::UiUnavailable);
                            }
                        }
                    }
                }
                Ok(result)
            }) {
            Ok(result) => json!({"version": VERSION, "result": result}),
            Err(code) => {
                json!({"version": VERSION, "error": {"code": code, "message": "Workspace update refused"}})
            }
        },
        None => {
            json!({"version": VERSION, "error": {"code": "invalid_request", "message": "Malformed workspace update"}})
        }
    };
    CString::new(reply.to_string()).unwrap().into_raw()
}

#[no_mangle]
extern "C" fn hl_agent_access(request: *const c_char) -> *mut c_char {
    let outcome = read_string(request)
        .ok()
        .and_then(|raw| serde_json::from_str::<Value>(&raw).ok())
        .filter(|value| value["version"] == VERSION)
        .ok_or(RefusalCode::InvalidRequest)
        .and_then(|value| {
            let workspace = value["workspaceId"]
                .as_str()
                .ok_or(RefusalCode::InvalidRequest)?;
            PROCESS
                .get()
                .ok_or(RefusalCode::UiUnavailable)?
                .registry
                .access_command(workspace, &value)
        });
    let wire = match outcome {
        Ok(result) => json!({"version": VERSION, "result": result}),
        Err(code) => {
            json!({"version": VERSION, "error": {"code": code, "message": "Access request unavailable"}})
        }
    };
    CString::new(wire.to_string()).unwrap().into_raw()
}

extern "C" {
    fn hl_app_create_folder_bookmark(path: *const c_char) -> *mut c_char;
    fn hl_app_resolve_folder_bookmark(bookmark: *const c_char) -> *mut c_char;
}

fn read_bookmark(
    value: &str,
    action: unsafe extern "C" fn(*const c_char) -> *mut c_char,
) -> Option<String> {
    let value = CString::new(value).ok()?;
    let output = unsafe { action(value.as_ptr()) };
    let decoded = read_string(output).ok();
    if !output.is_null() {
        unsafe { hl_app_free(output) };
    }
    decoded
}

pub fn create_folder_bookmark(path: &str) -> Option<String> {
    read_bookmark(path, hl_app_create_folder_bookmark)
}

pub fn resolve_folder_bookmark(bookmark: &str) -> Option<String> {
    read_bookmark(bookmark, hl_app_resolve_folder_bookmark)
}

#[no_mangle]
extern "C" fn hl_agent_free(response: *mut c_char) {
    if !response.is_null() {
        // The Swift caller returns the exact pointer once, after copying the response.
        unsafe { drop(CString::from_raw(response)) };
    }
}

fn read_string(value: *const c_char) -> Result<String, ()> {
    if value.is_null() {
        return Err(());
    }
    // Swift passes a nul-terminated string valid for the duration of this call.
    unsafe { CStr::from_ptr(value) }
        .to_str()
        .map(str::to_owned)
        .map_err(|_| ())
}

#[no_mangle]
extern "C" fn hl_agent_spaces() -> *mut c_char {
    let mut value = PROCESS
        .get()
        .map(|process| process.registry.display())
        .unwrap_or_default();
    if let Some(process) = PROCESS.get() {
        let local = process.local.lock().unwrap();
        if let Some(spaces) = value["spaces"].as_array_mut() {
            for space in spaces {
                let active = space["id"]
                    .as_str()
                    .is_some_and(|id| local.children.contains_key(id));
                space["runtime"] = json!(active);
            }
        }
        value["localCLIs"] = json!(runtime::installed());
    }
    CString::new(value.to_string()).unwrap().into_raw()
}

#[no_mangle]
extern "C" fn hl_agent_pause(paused: bool) {
    if let Some(process) = PROCESS.get() {
        process.registry.pause(paused);
        if paused {
            let mut local = process.local.lock().unwrap();
            local.stop_epoch += 1;
            let children = std::mem::take(&mut local.children);
            drop(local);
            std::thread::spawn(move || drop(children));
        }
    }
}

#[no_mangle]
extern "C" fn hl_agent_reconnect(space: *const c_char) -> bool {
    let Some(process) = PROCESS.get() else {
        return false;
    };
    if space.is_null() {
        process.registry.reconnect_all();
        return true;
    }
    match read_string(space) {
        Ok(id) if !id.is_empty() => process.registry.reconnect(&id),
        Ok(_) => {
            process.registry.reconnect_all();
            true
        }
        Err(_) => false,
    }
}

#[no_mangle]
extern "C" fn hl_agent_grant(request: *const c_char) -> bool {
    let Some(process) = PROCESS.get() else {
        return false;
    };
    let Ok(input) = read_string(request) else {
        return false;
    };
    let Ok(value) = serde_json::from_str::<Value>(&input) else {
        return false;
    };
    let Some(id) = value["id"].as_str() else {
        return false;
    };
    let Some(enabled) = value["enabled"].as_bool() else {
        return false;
    };
    let group = match value["kind"].as_str() {
        Some("browser") => Group::Browser,
        Some("computer") => Group::Computer,
        Some("files") => Group::Files,
        _ => return false,
    };
    let folders: Vec<String> = serde_json::from_value(value["folders"].clone()).unwrap_or_default();
    if process
        .registry
        .local_grant(id, group, enabled, folders.clone())
        .is_err()
    {
        return false;
    }
    if enabled && group == Group::Files {
        process.registry.remember_folders(id, &folders);
    }
    true
}

#[no_mangle]
extern "C" fn hl_agent_tools_mode(space: *const c_char, folder: *const c_char) -> bool {
    let Some(process) = PROCESS.get() else {
        return false;
    };
    let Ok(space) = read_string(space) else {
        return false;
    };
    let folder = read_string(folder).ok();
    let folder = folder
        .as_deref()
        .filter(|path| !path.is_empty())
        .map(std::path::Path::new);
    process.registry.configure_tools(&space, folder).is_ok()
}

#[no_mangle]
extern "C" fn hl_agent_local_runtime(request: *const c_char) -> *mut c_char {
    let result = read_string(request)
        .map_err(|_| "Invalid local runtime request".to_owned())
        .and_then(|raw| {
            serde_json::from_str::<Value>(&raw)
                .map_err(|_| "Invalid local runtime request".to_owned())
        })
        .and_then(local_runtime_request);
    let response = match result {
        Ok(()) => {
            state_changed();
            json!({"started": true})
        }
        Err(error) => json!({"error": error}),
    };
    CString::new(response.to_string()).unwrap().into_raw()
}

pub fn stop_runtime(id: &str) {
    if let Some(process) = PROCESS.get() {
        let mut local = process.local.lock().unwrap();
        *local.revisions.entry(id.into()).or_default() += 1;
        let running = local.children.remove(id);
        drop(local);
        drop(running);
    }
}

#[no_mangle]
extern "C" fn hl_agent_will_sleep() {
    let Some(process) = PROCESS.get() else { return };
    let sockets: Vec<_> = process
        .local
        .lock()
        .unwrap()
        .children
        .values()
        .map(LocalRuntime::socket)
        .collect();
    let moves: Vec<_> = sockets
        .into_iter()
        .filter_map(|socket| {
            std::thread::Builder::new()
                .spawn(move || runtime::prepare_for_sleep(&socket))
                .ok()
        })
        .collect();
    for moving in moves {
        let _ = moving.join();
    }
}

fn local_runtime_request(value: Value) -> Result<(), String> {
    let process = PROCESS.get().ok_or("Agent unavailable")?;
    let id = value["id"].as_str().ok_or("Missing workspace ID")?;
    let (origin, grants, dir) = process
        .registry
        .runtime_access(id)
        .ok_or("Pair this workspace before starting a local runtime")?;
    let mut local = process.local.lock().unwrap();
    if value["stop"] == true {
        drop(local);
        stop_runtime(id);
        return Ok(());
    }
    if local.children.contains_key(id) || !local.starting.insert(id.into()) {
        return Err("The local runtime is already running or starting".into());
    }
    let epoch = local.stop_epoch;
    let revision = local.revisions.get(id).copied().unwrap_or_default();
    drop(local);
    let settings = serde_json::from_value::<RuntimeSettings>(value["settings"].clone())
        .map_err(|_| "Choose a working folder for this workspace".to_owned());
    let result = settings.and_then(|settings| {
        runtime::register(&dir, &origin, value["code"].as_str())?;
        runtime::start(&dir, &settings, &grants)
    });
    let mut local = process.local.lock().unwrap();
    local.starting.remove(id);
    let runtime = result?;
    if epoch != local.stop_epoch || revision != local.revisions.get(id).copied().unwrap_or_default()
    {
        drop(local);
        return Err("The workspace was stopped before the runtime could start".into());
    }
    local.children.insert(id.into(), runtime);
    Ok(())
}

#[no_mangle]
extern "C" fn hl_agent_can_dispatch(
    space: *const c_char,
    is_browser: bool,
    generation: u64,
) -> bool {
    let Ok(space) = read_string(space) else {
        return false;
    };
    let group = if is_browser {
        Group::Browser
    } else {
        Group::Computer
    };
    PROCESS
        .get()
        .is_some_and(|process| process.registry.may_dispatch(&space, group, generation))
}

extern "C" {
    fn hl_app_browser(
        input: *const c_char,
        workspace: *const c_char,
        deadline_ms: u64,
        generation: u64,
    ) -> *mut c_char;
    fn hl_app_computer(input: *const c_char, deadline_ms: u64, generation: u64) -> *mut c_char;
    fn hl_app_free(output: *mut c_char);
}

pub fn invoke(
    request: BrowserCall,
    group: Group,
    generation: u64,
    machine_id: &str,
) -> Option<Reply> {
    let mut value = serde_json::to_value(&request).ok()?;
    if group == Group::Computer && !machine_id.is_empty() {
        value["machineId"] = json!(machine_id);
    }
    let input = CString::new(value.to_string()).ok()?;
    let workspace = CString::new(request.workspace_id).ok()?;
    // The Swift adapters copy the input and give ownership of the response to Rust.
    let output = unsafe {
        match group {
            Group::Browser => hl_app_browser(
                input.as_ptr(),
                workspace.as_ptr(),
                request.deadline_unix_ms,
                generation,
            ),
            Group::Computer => {
                hl_app_computer(input.as_ptr(), request.deadline_unix_ms, generation)
            }
            Group::Files => return None,
        }
    };
    if output.is_null() {
        return Some(Reply::Failure(Failure {
            version: VERSION,
            error: Refusal {
                code: RefusalCode::OutcomeUnknown,
                message: "No reply from the desktop backend".into(),
            },
        }));
    }
    let reply = read_string(output)
        .ok()
        .and_then(|raw| serde_json::from_str(&raw).ok());
    unsafe { hl_app_free(output) };
    reply
}

extern "C" {
    fn hl_app_state_changed();
}

pub fn state_changed() {
    // The Swift entry schedules work on the AppKit thread.
    unsafe { hl_app_state_changed() };
}
