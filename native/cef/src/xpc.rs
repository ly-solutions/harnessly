#[path = "../../bridge/agent_xpc.gen.rs"]
mod wire;

use std::{
    collections::HashMap,
    ffi::c_void,
    sync::{
        Mutex, OnceLock,
        mpsc::{Sender, channel},
    },
    time::{Duration, Instant, SystemTime, UNIX_EPOCH},
};

use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use tauri::{AppHandle, Manager};
use url::Url;
use uuid::Uuid;

use crate::{
    desktop::{self, DesktopState},
    spaces::Workspace,
};
use wire::{
    BrowserCall, Failure, QuestionAnswerRequest, Refusal, RefusalCode, Reply, Success, VERSION, WorkspaceAction,
    WorkspaceUpdate,
};

type Callback = unsafe extern "C" fn(*const c_void, isize, *mut c_void);
type StringResult<T> = std::result::Result<T, String>;

unsafe extern "C" {
    fn hl_cef_start_agent();
    fn hl_cef_agent_call(
        kind: i32,
        bytes: *const c_void,
        len: isize,
        callback: Callback,
        context: *mut c_void,
    );
    fn hl_cef_notify(bytes: *const c_void, len: isize) -> bool;
}

static APP: OnceLock<AppHandle> = OnceLock::new();
static SEEN: OnceLock<Mutex<HashMap<(Uuid, String), u64>>> = OnceLock::new();

pub fn start(app: AppHandle) -> StringResult<()> {
    APP.set(app)
        .map_err(|_| "The app's XPC client has already started".to_owned())?;
    // The global app handle is initialized before Swift registers the client.
    unsafe { hl_cef_start_agent() };
    Ok(())
}

unsafe extern "C" fn answer(bytes: *const c_void, len: isize, context: *mut c_void) {
    // ReplyOnce in Swift calls back once even if the request times out.
    let tx: Box<Sender<Vec<u8>>> = unsafe { Box::from_raw(context.cast()) };
    let data = if len > 0 && !bytes.is_null() {
        // Swift's Data remains borrowed through this callback.
        unsafe { std::slice::from_raw_parts(bytes.cast(), len as usize) }.to_vec()
    } else {
        Vec::new()
    };
    let _ = tx.send(data);
}

fn request(kind: i32, body: &impl Serialize) -> StringResult<serde_json::Map<String, Value>> {
    let bytes = serde_json::to_vec(body).map_err(desktop::err)?;
    let (tx, rx) = channel();
    let context = Box::into_raw(Box::new(tx)).cast();
    // Swift copies the bytes before it returns and owns the completion token.
    unsafe {
        hl_cef_agent_call(
            kind,
            bytes.as_ptr().cast(),
            bytes.len() as isize,
            answer,
            context,
        )
    };
    let timeout = if kind == 3 { 125 } else { 20 };
    let response: Vec<u8> = rx
        .recv_timeout(Duration::from_secs(timeout))
        .map_err(desktop::err)?;
    match serde_json::from_slice::<Reply>(&response).map_err(desktop::err)? {
        Reply::Success(reply) if reply.version == VERSION => Ok(reply.result),
        Reply::Failure(reply) if reply.version == VERSION => Err(reply.error.message),
        _ => Err("Harnessly Agent protocol mismatch".into()),
    }
}

#[derive(Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Permissions {
    pub files: bool,
    pub computer_use: bool,
    pub browser: bool,
    #[serde(default, skip_serializing)]
    pub handles_chat_notifications: bool,
}

pub fn permissions(workspace: Uuid) -> StringResult<Permissions> {
    let result = request(2, &json!({"version": VERSION, "workspaceId": workspace}))?;
    serde_json::from_value(Value::Object(result)).map_err(desktop::err)
}

pub fn request_permission(workspace: Uuid, kind: &str) -> StringResult<Permissions> {
    if !matches!(kind, "files" | "computerUse" | "browser") {
        return Err("Unknown desktop permission".into());
    }
    let result = request(
        3,
        &json!({"version": VERSION, "workspaceId": workspace, "kind": kind}),
    )?;
    serde_json::from_value(Value::Object(result)).map_err(desktop::err)
}

fn update(
    id: Uuid,
    action: WorkspaceAction,
    origin: Option<String>,
    device_id: Option<String>,
) -> StringResult<serde_json::Map<String, Value>> {
    request(
        1,
        &WorkspaceUpdate {
            version: VERSION,
            workspace_id: id.to_string(),
            action,
            origin,
            device_id,
        },
    )
}

pub fn pair(workspace: &Workspace, cookie: &tauri::webview::Cookie<'_>) -> StringResult<()> {
    let origin = workspace.url.origin().ascii_serialization();
    let data = update(
        workspace.id,
        WorkspaceAction::Upsert,
        Some(origin.clone()),
        None,
    )
    .map_err(|error| format!("Preparing the workspace in the Agent: {error}"))?;
    if data.get("deviceId").and_then(Value::as_str).is_some() {
        return Ok(());
    }
    let id = crate::signin::pair_device(workspace, cookie, &data)
        .map_err(|error| format!("Registering the device with the hub: {error}"))?;
    update(workspace.id, WorkspaceAction::Pair, Some(origin), Some(id))
        .map_err(|error| format!("Saving the hub device ID in the Agent: {error}"))?;
    Ok(())
}

pub fn activate(workspace: Uuid) {
    std::thread::spawn(move || {
        let _ = update(workspace, WorkspaceAction::Activate, None, None);
    });
}

pub fn remove(workspace: Uuid) -> StringResult<()> {
    // No Agent is installed in app-only bundles. There is no Agent registry
    // entry to remove in that case.
    if !std::env::current_exe()
        .ok()
        .and_then(|path| {
            path.parent()
                .map(|directory| directory.join("Harnessly Agent"))
        })
        .is_some_and(|path| path.is_file())
    {
        return Ok(());
    }
    update(workspace, WorkspaceAction::Remove, None, None)?;
    Ok(())
}

pub fn notify(
    workspace: Uuid,
    title: String,
    body: String,
    chat: String,
    target: Option<Url>,
) -> bool {
    let chat_notice = !chat.is_empty()
        && target.as_ref().is_none_or(|url| {
            let path = url.path().trim_end_matches('/');
            path.ends_with(&format!("/c/{chat}"))
                || url.query_pairs().any(|(key, value)| {
                    key == "c"
                        && value.starts_with("agent:")
                        && value.rsplit(':').next() == Some(chat.as_str())
                })
        });
    if chat_notice && permissions(workspace).is_ok_and(|flags| flags.handles_chat_notifications) {
        return false;
    }
    let request = json!({
        "workspaceId": workspace, "title": title, "body": body, "conversationId": chat,
        "url": target.map(|url| url.to_string()).unwrap_or_default(),
    });
    let Ok(data) = serde_json::to_vec(&request) else {
        return false;
    };
    // Swift copies these bytes before returning.
    unsafe { hl_cef_notify(data.as_ptr().cast(), data.len() as isize) }
}

#[unsafe(no_mangle)]
unsafe extern "C" fn hl_cef_notification_open(data: *const c_void, len: isize) {
    if data.is_null() || !(1..=16_384).contains(&len) {
        return;
    }
    // Swift retains the notification payload for the duration of this call.
    let bytes = unsafe { std::slice::from_raw_parts(data.cast::<u8>(), len as usize) };
    let Ok(target) = serde_json::from_slice::<desktop::NotificationTarget>(bytes) else {
        return;
    };
    if let Some(app) = APP.get() {
        let app = app.clone();
        let handle = app.clone();
        let _ = app.run_on_main_thread(move || {
            let _ = desktop::open_notification(&handle, target);
        });
    }
}

#[unsafe(no_mangle)]
unsafe extern "C" fn hl_cef_invoke_browser(
    data: *const c_void,
    len: isize,
    callback: Callback,
    context: *mut c_void,
) {
    let result = if data.is_null() || !(1..=262_144).contains(&len) {
        failure(RefusalCode::InvalidRequest, "Malformed browser call")
    } else {
        // The Agent's signed connection owns the NSData for this call.
        let bytes = unsafe { std::slice::from_raw_parts(data.cast::<u8>(), len as usize) };
        match std::panic::catch_unwind(|| serde_json::from_slice::<BrowserCall>(bytes).map(invoke))
        {
            Ok(Ok(reply)) => reply,
            Ok(Err(_)) => failure(RefusalCode::InvalidRequest, "Malformed browser call"),
            Err(_) => failure(RefusalCode::UiUnavailable, "Browser operation failed"),
        }
    };
    let bytes = serde_json::to_vec(&result).unwrap_or_default();
    // Swift copies the reply before returning.
    unsafe { callback(bytes.as_ptr().cast(), bytes.len() as isize, context) };
}

#[unsafe(no_mangle)]
unsafe extern "C" fn hl_cef_answer_question(
    data: *const c_void,
    len: isize,
    callback: Callback,
    context: *mut c_void,
) {
    let result = if data.is_null() || !(1..=65_536).contains(&len) {
        failure(RefusalCode::InvalidRequest, "Malformed question answer")
    } else {
        // The Agent's signed connection owns the NSData until this call returns.
        let bytes = unsafe { std::slice::from_raw_parts(data.cast::<u8>(), len as usize) };
        match std::panic::catch_unwind(|| serde_json::from_slice(bytes).map(answer_question)) {
            Ok(Ok(reply)) => reply,
            Ok(Err(_)) => failure(RefusalCode::InvalidRequest, "Malformed question answer"),
            Err(_) => failure(RefusalCode::UiUnavailable, "The question could not be answered"),
        }
    };
    let bytes = serde_json::to_vec(&result).unwrap_or_default();
    unsafe { callback(bytes.as_ptr().cast(), bytes.len() as isize, context) };
}

fn valid_question_answer(request: &QuestionAnswerRequest) -> bool {
    let valid_id = |id: &str| {
        (1..=128).contains(&id.len())
            && id.bytes().all(|c| c.is_ascii_alphanumeric() || matches!(c, b'_' | b'-'))
    };
    if request.version != VERSION
        || !valid_id(&request.machine_id)
        || !request.device_id.strip_prefix("dv_").is_some_and(valid_id)
        || !request.conversation_id.starts_with("tab-")
        || !valid_id(&request.conversation_id)
        || !request.question_id.strip_prefix("q:").is_some_and(|id| {
            (1..=254).contains(&id.len())
                && id.bytes().all(|c| c.is_ascii_alphanumeric() || matches!(c, b'_' | b'-' | b':' | b'.'))
        })
        || Uuid::parse_str(&request.op_id).is_err()
        || !(1..=4).contains(&request.answers.len())
    {
        return false;
    }
    request.answers.iter().enumerate().all(|(index, answer)| {
        answer.i == index as u64
            && match &answer.text {
                Some(text) => {
                    answer.choices.is_empty() && !text.trim().is_empty()
                        && text.chars().count() <= 2_000 && !text.contains('\0')
                }
                None => {
                    (1..=8).contains(&answer.choices.len())
                        && answer.choices.iter().all(|choice| *choice <= 7)
                        && answer.choices.windows(2).all(|pair| pair[0] < pair[1])
                }
            }
    })
}

fn answer_question(request: QuestionAnswerRequest) -> Reply {
    if !valid_question_answer(&request) {
        return failure(RefusalCode::InvalidRequest, "Invalid question answer");
    }
    let Ok(workspace_id) = Uuid::parse_str(&request.workspace_id) else {
        return failure(RefusalCode::InvalidRequest, "Invalid workspace ID");
    };
    let Some(app) = APP.get() else {
        return failure(RefusalCode::UiUnavailable, "The app is starting");
    };
    let Some(state) = app.try_state::<DesktopState>() else {
        return failure(RefusalCode::UiUnavailable, "The workspace registry is loading");
    };
    let (workspace, existing_window) = {
        let desktop = state.lock().unwrap();
        let Ok(workspace) = desktop.registry.get(workspace_id) else {
            return failure(RefusalCode::UiUnavailable, "This workspace is unavailable");
        };
        (workspace, desktop.windows.get(&workspace_id).cloned())
    };
    if !workspace.signed_in {
        return failure(RefusalCode::UiUnavailable, "Sign in to this workspace");
    }
    let window = match existing_window {
        Some(window) => window,
        None => {
            let Ok(window) = desktop::on_main(app.clone(), move |app| {
                desktop::open_workspace(app, workspace_id, false)
            }) else {
                return failure(RefusalCode::UiUnavailable, "This workspace could not be opened");
            };
            window
        }
    };
    let answers: Vec<_> = request.answers.iter().map(|answer| {
        let mut item = json!({"i": answer.i, "choices": answer.choices});
        if let Some(text) = &answer.text {
            item["text"] = json!(text);
        }
        item
    }).collect();
    let body = json!({
        "opId": request.op_id, "conversationId": request.conversation_id,
        "questionId": request.question_id, "answers": answers,
    });
    match crate::signin::post_as_workspace_owner(
        &window.ui_cdp, &workspace, "agents/api/v2/cmd/answer", Some(&request.machine_id), &request.device_id, &body,
    ) {
        Ok(reply) if reply["r"] == "accepted" => Reply::Success(Success {
            version: VERSION,
            result: serde_json::Map::new(),
        }),
        Ok(_) => failure(RefusalCode::InvalidRequest, "The runtime did not accept the answer"),
        Err(_) => failure(RefusalCode::OutcomeUnknown, "The runtime did not confirm the answer"),
    }
}

#[cfg(feature = "smoke")]
pub fn answer_question_for_smoke(body: Value) -> crate::Result<bool> {
    let request = serde_json::from_value::<QuestionAnswerRequest>(body)?;
    Ok(matches!(answer_question(request), Reply::Success(_)))
}

fn failure(code: RefusalCode, message: impl Into<String>) -> Reply {
    Reply::Failure(Failure {
        version: VERSION,
        error: Refusal {
            code,
            message: message.into(),
        },
    })
}

fn invoke(call: BrowserCall) -> Reply {
    let Ok(workspace) = Uuid::parse_str(&call.workspace_id) else {
        return failure(RefusalCode::InvalidRequest, "Invalid workspace ID");
    };
    let Ok(elapsed) = SystemTime::now().duration_since(UNIX_EPOCH) else {
        return failure(
            RefusalCode::UiUnavailable,
            "The system clock is unavailable",
        );
    };
    let now = elapsed.as_millis() as u64;
    let remaining = call.deadline_unix_ms.saturating_sub(now);
    let operation = call.name.as_str();
    if call.version != VERSION
        || call.conversation_id.is_empty()
        || call.conversation_id.len() > 256
        || call.idempotency_key.is_empty()
        || call.idempotency_key.len() > 256
        || remaining == 0
    {
        return failure(
            RefusalCode::InvalidRequest,
            "Invalid or expired browser call",
        );
    }
    let Some(app) = APP.get() else {
        return failure(RefusalCode::UiUnavailable, "The app is starting");
    };
    let Some(state) = app.try_state::<DesktopState>() else {
        return failure(
            RefusalCode::UiUnavailable,
            "The workspace registry is loading",
        );
    };
    let active = {
        let desktop = state.lock().unwrap();
        desktop.active == Some(workspace) && desktop.registry.get(workspace).is_ok()
    };
    if !active {
        return failure(RefusalCode::UiUnavailable, "This workspace is not active");
    }
    {
        let map = SEEN.get_or_init(|| Mutex::new(HashMap::new()));
        let mut keys = map.lock().unwrap();
        keys.retain(|_, expires| *expires > now);
        let id = (workspace, call.idempotency_key.clone());
        if keys.contains_key(&id) {
            return failure(
                RefusalCode::OutcomeUnknown,
                "This browser request already ran",
            );
        }
        if keys.len() >= 16_384 {
            return failure(
                RefusalCode::UiUnavailable,
                "Too many pending browser requests",
            );
        }
        keys.insert(id, call.deadline_unix_ms);
    }
    let mut args = call.arguments;
    if let Some(tab) = args.remove("tab")
        && tab.as_str() != Some(call.conversation_id.as_str())
    {
        return failure(
            RefusalCode::TargetClosed,
            "The tab belongs to a different conversation",
        );
    }
    let shell = state.lock().unwrap().windows.get(&workspace).cloned();
    let Some(shell) = shell else {
        return failure(
            RefusalCode::UiUnavailable,
            "The workspace window is unavailable",
        );
    };
    let pane = if matches!(operation, "chrome_open" | "chrome_navigate") {
        match shell.ensure_browser_pane() {
            Ok(pane) => pane,
            Err(error) => return failure(RefusalCode::UiUnavailable, desktop::err(error)),
        }
    } else {
        let Some(pane) = shell.browser_pane() else {
            return failure(
                RefusalCode::TargetClosed,
                "The conversation has no browser yet",
            );
        };
        pane
    };
    let deadline = Instant::now() + Duration::from_millis(remaining.min(30_000));
    match pane.tool(operation, &call.conversation_id, args, deadline) {
        Ok(result) => Reply::Success(Success {
            version: VERSION,
            result,
        }),
        Err(error) => {
            let code = match error.split(':').next() {
                Some("needs_permission") => RefusalCode::NeedsPermission,
                Some("ui_unavailable") => RefusalCode::UiUnavailable,
                Some("stale_document") => RefusalCode::StaleDocument,
                Some("target_closed") => RefusalCode::TargetClosed,
                Some("outcome_unknown") => RefusalCode::OutcomeUnknown,
                _ => RefusalCode::InvalidRequest,
            };
            failure(code, error)
        }
    }
}
