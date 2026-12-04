use crate::device_link::Grants;
use crate::wire::{BrowserCall, RefusalCode, Reply, VERSION};
use crate::workspace::Registry;
use serde::{Deserialize, Serialize};
use serde_json::{json, Map, Value};
use std::sync::atomic::{AtomicU8, Ordering};
use std::sync::{Arc, OnceLock, Weak};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

const MCP_VERSION: &str = "2025-11-25";
const MCP_VERSIONS: &[&str] = &[MCP_VERSION, "2025-06-18", "2025-03-26", "2024-11-05"];
const BROWSER_NAMES: &[&str] = &[
    "chrome_open",
    "chrome_tabs",
    "chrome_navigate",
    "chrome_close_tab",
    "chrome_snapshot",
    "chrome_click",
    "chrome_type",
    "chrome_screenshot",
    "chrome_console",
    "chrome_network",
];
const COMPUTER_NAMES: &[&str] = &[
    "computer_list_apps",
    "computer_snapshot",
    "computer_click",
    "computer_type",
    "computer_zoom",
    "computer_ground",
    "computer_batch",
    "computer_shortcuts",
    "computer_acquire",
    "computer_release",
];
const FILE_NAMES: &[&str] = &["files_list", "files_read", "files_write"];

#[derive(Clone, Copy, Debug, Deserialize, Eq, Ord, PartialEq, PartialOrd, Serialize)]
#[serde(rename_all = "camelCase")]
pub enum Group {
    Browser,
    #[serde(rename = "computerUse")]
    Computer,
    Files,
}

impl Group {
    pub fn of(tool: &str) -> Option<Self> {
        if BROWSER_NAMES.contains(&tool) {
            Some(Self::Browser)
        } else if COMPUTER_NAMES.contains(&tool) {
            Some(Self::Computer)
        } else if FILE_NAMES.contains(&tool) {
            Some(Self::Files)
        } else {
            None
        }
    }

    pub fn granted(self, grants: &Grants) -> bool {
        match self {
            Self::Browser => grants.browser,
            Self::Computer => grants.screen && grants.apps,
            Self::Files => !grants.files.is_empty(),
        }
    }
}

const MAX_CALL_MS: u64 = 60_000;

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct ToolCall {
    pub name: String,
    #[serde(default)]
    pub arguments: Map<String, Value>,
    #[serde(rename = "_meta")]
    pub meta: CallMeta,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct CallMeta {
    #[serde(rename = "harnessly/conversationId")]
    #[serde(default)]
    pub conversation: String,
    #[serde(default, rename = "harnessly/machineId")]
    pub machine_id: String,
    #[serde(rename = "harnessly/deadlineUnixMs")]
    pub deadline: u64,
    #[serde(rename = "harnessly/idempotencyKey")]
    pub key: String,
}

pub fn now_ms() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default()
        .as_millis() as u64
}

pub async fn handle(
    registry: Weak<Registry>,
    workspace: &str,
    session: Arc<AtomicU8>,
    request: Value,
    from_hub: bool,
) -> Value {
    let id = request.get("id").cloned().unwrap_or(Value::Null);
    if request["jsonrpc"] != "2.0" {
        return error(id, -32600, "Invalid JSON-RPC request", None);
    }
    let method = request["method"].as_str().unwrap_or_default();
    if method == "notifications/initialized" && id.is_null() {
        let _ = session.compare_exchange(1, 2, Ordering::AcqRel, Ordering::Acquire);
        return Value::Null;
    }
    if !id.is_string() && !id.is_u64() {
        return error(id, -32600, "A request ID is required", None);
    }
    if method == "initialize" {
        let Some(asked) = request["params"]["protocolVersion"].as_str() else {
            return error(id, -32602, "Initialize requires protocolVersion", None);
        };
        if session
            .compare_exchange(0, 1, Ordering::AcqRel, Ordering::Acquire)
            .is_err()
        {
            return error(id, -32600, "This link is already initialized", None);
        }
        let version = if MCP_VERSIONS.contains(&asked) {
            asked
        } else {
            MCP_VERSION
        };
        return result(
            id,
            json!({
                "protocolVersion": version,
                "capabilities": {"tools": {"listChanged": true}},
                "serverInfo": {"name": "harnessly-agent", "version": env!("CARGO_PKG_VERSION")}
            }),
        );
    }
    if session.load(Ordering::Acquire) != 2 {
        return error(
            id,
            -32002,
            "Initialize this link before calling tools",
            None,
        );
    }
    let Some(registry) = registry.upgrade() else {
        return refusal(id, RefusalCode::UiUnavailable, "Agent is stopping");
    };
    match method {
        #[cfg(all(target_os = "macos", not(test)))]
        "harnessly/executor" => {
            let Ok(command) = serde_json::from_value(request["params"].clone()) else {
                return refusal(
                    id,
                    RefusalCode::InvalidRequest,
                    "Malformed executor message",
                );
            };
            match registry.executor_request(workspace, command).await {
                Ok(reply) => result(id, reply),
                Err((code, message)) => refusal(id, code, &message),
            }
        }
        "tools/list" => {
            let ask = registry.asking(workspace);
            result(
                id,
                json!({
                    "tools": catalog(&registry.grants(workspace), &ask),
                    "_meta": {"harnessly/executorAvailable": registry.executor_available(workspace),
                              "harnessly/permissionPrompts": ask},
                }),
            )
        }
        "harnessly/access/list" if from_hub => result(
            id,
            json!({
                "requests": registry.permission_requests(workspace)
            }),
        ),
        "harnessly/access/decide" if from_hub => {
            let params = &request["params"];
            let Some(request_id) = params["requestId"].as_str() else {
                return refusal(
                    id,
                    RefusalCode::InvalidRequest,
                    "A permission request ID is required",
                );
            };
            let allow = match params["decision"].as_str() {
                Some("allow") => true,
                Some("deny") => false,
                _ => {
                    return refusal(
                        id,
                        RefusalCode::InvalidRequest,
                        "A permission decision is required",
                    )
                }
            };
            match registry.decide_access(workspace, request_id, allow) {
                Ok(value) => result(id, value),
                Err(code) => refusal(id, code, "Permission request unavailable"),
            }
        }
        "tools/call" => {
            let Ok(call) = serde_json::from_value::<ToolCall>(request["params"].clone()) else {
                return refusal(
                    id,
                    RefusalCode::InvalidRequest,
                    "Invalid tool call envelope",
                );
            };
            let Some(group) = Group::of(&call.name) else {
                return refusal(id, RefusalCode::InvalidRequest, "Unknown device tool");
            };
            let now = now_ms();
            let prefix = format!("{}:", call.meta.deadline);
            if (group != Group::Files && call.meta.conversation.is_empty())
                || call.meta.conversation.len() > 128
                || call.meta.machine_id.len() > 128
                || call.meta.key.len() > 128
                || call.meta.key.len() <= prefix.len()
                || !call.meta.key.starts_with(&prefix)
                || call.meta.deadline > now.saturating_add(MAX_CALL_MS)
            {
                return refusal(
                    id,
                    RefusalCode::InvalidRequest,
                    "Invalid tool, metadata or deadline",
                );
            }
            let (generation, grants) = match registry.authorize(workspace, group, &call) {
                Ok(permit) => permit,
                Err(code) => {
                    let message = match code {
                        RefusalCode::NeedsPermission => {
                            "This workspace has not granted access to this tool"
                        }
                        RefusalCode::OutcomeUnknown => {
                            "This call key was already used. Check state before issuing more input."
                        }
                        _ => "This workspace cannot run the tool now",
                    };
                    if code == RefusalCode::NeedsPermission {
                        if let Some(pending) = registry.queue_permission(workspace, group, &call) {
                            return error(
                                id,
                                -32001,
                                message,
                                Some(json!({
                                    "code": code, "permissionRequest": pending,
                                })),
                            );
                        }
                    }
                    return refusal(id, code, message);
                }
            };
            registry.audit(workspace, &call.name, "dispatch");
            if group == Group::Files {
                let workspace = workspace.to_owned();
                let registry = registry.clone();
                let work = tokio::task::spawn_blocking(move || {
                    let allowed = || {
                        registry.may_dispatch(&workspace, group, generation)
                            && call.meta.deadline > now_ms()
                    };
                    if !allowed() {
                        return Err((
                            RefusalCode::UiUnavailable,
                            "File access paused before dispatch".into(),
                        ));
                    }
                    let out =
                        crate::files::call(&call.name, &call.arguments, &grants.files, allowed)?;
                    registry.remember_file_root(
                        &workspace,
                        crate::workspace::file_path(&call.arguments),
                        &grants,
                    );
                    if !allowed() {
                        return Err((
                            RefusalCode::OutcomeUnknown,
                            "File operation interrupted".into(),
                        ));
                    }
                    Ok(out)
                });
                return match work.await {
                    Ok(Ok(out)) => result(id, out),
                    Ok(Err((code, message))) => refusal(id, code, &message),
                    Err(_) => refusal(
                        id,
                        RefusalCode::OutcomeUnknown,
                        "File operation interrupted",
                    ),
                };
            }
            let deadline = call.meta.deadline;
            let browser = BrowserCall {
                version: VERSION,
                workspace_id: workspace.into(),
                conversation_id: call.meta.conversation,
                name: call.name,
                arguments: call.arguments,
                deadline_unix_ms: deadline,
                idempotency_key: call.meta.key,
            };
            let Some(remaining) = deadline.checked_sub(now_ms()) else {
                return refusal(
                    id,
                    RefusalCode::UiUnavailable,
                    "Browser deadline expired before dispatch",
                );
            };
            let outcome = tokio::time::timeout(
                Duration::from_millis(remaining),
                native_call(browser, group, generation, call.meta.machine_id),
            )
            .await;
            match outcome {
                Ok(Some(Reply::Success(ok))) if ok.version == VERSION => {
                    result(id, Value::Object(ok.result))
                }
                Ok(Some(Reply::Failure(failure))) if failure.version == VERSION => {
                    refusal(id, failure.error.code, &failure.error.message)
                }
                _ => refusal(
                    id,
                    RefusalCode::OutcomeUnknown,
                    "Browser response missing. Check state before sending input.",
                ),
            }
        }
        _ => error(id, -32601, "Method not found", None),
    }
}

fn catalog(grants: &Grants, ask: &[Group]) -> Vec<Value> {
    static CATALOG: OnceLock<Vec<Value>> = OnceLock::new();
    CATALOG
        .get_or_init(|| {
            let mut all: Vec<Value> = serde_json::from_str(include_str!(
                "../../../internal/agentbrowser/tools/tools.json"
            ))
            .unwrap();
            let local: Vec<Value> =
                serde_json::from_str(include_str!("../../../internal/desktoptools/tools.json"))
                    .unwrap();
            all.extend(local);
            all
        })
        .iter()
        .filter(|tool| {
            tool["name"]
                .as_str()
                .and_then(Group::of)
                .is_some_and(|group| group.granted(grants) || ask.contains(&group))
        })
        .cloned()
        .collect()
}

async fn native_call(
    call: BrowserCall,
    group: Group,
    generation: u64,
    machine_id: String,
) -> Option<Reply> {
    #[cfg(all(target_os = "macos", not(test)))]
    {
        tokio::task::spawn_blocking(move || {
            crate::mac::invoke(call, group, generation, &machine_id)
        })
        .await
        .ok()
        .flatten()
    }
    #[cfg(any(not(target_os = "macos"), test))]
    {
        let _ = (call, group, generation, machine_id);
        None
    }
}

fn result(id: Value, result: Value) -> Value {
    json!({"jsonrpc": "2.0", "id": id, "result": result})
}

fn error(id: Value, code: i32, message: &str, data: Option<Value>) -> Value {
    let mut error = json!({"code": code, "message": message});
    if let Some(data) = data {
        error["data"] = data;
    }
    json!({"jsonrpc": "2.0", "id": id, "error": error})
}

fn refusal(id: Value, code: RefusalCode, message: &str) -> Value {
    error(id, -32001, message, Some(json!({"code": code})))
}

#[cfg(test)]
mod tests {
    use super::*;
    #[cfg(not(target_os = "macos"))]
    use crate::wire::WorkspaceUpdate;

    #[tokio::test]
    async fn handshake_and_exact_vm_schemas_for_the_browser_tools() {
        let root = std::env::temp_dir().join(format!("agent-test-{}", std::process::id()));
        let registry = Registry::open(root.clone(), tokio::runtime::Handle::current()).unwrap();
        let weak = Arc::downgrade(&registry);
        let session = Arc::new(AtomicU8::new(0));
        let unknown = "00ed5a3b-b82d-48e1-b6f1-debc8d3c598a";
        let list = json!({"jsonrpc": "2.0", "id": "l", "method": "tools/list"});
        assert_eq!(
            handle(weak.clone(), unknown, session.clone(), list.clone(), true).await["error"]
                ["code"],
            -32002
        );
        let init = json!({"jsonrpc": "2.0", "id": "i", "method": "initialize", "params": {"protocolVersion": MCP_VERSION}});
        let hello = handle(weak.clone(), unknown, session.clone(), init, true).await;
        assert_eq!(
            hello["result"]["capabilities"]["tools"]["listChanged"],
            true
        );
        let ready = json!({"jsonrpc": "2.0", "method": "notifications/initialized"});
        assert!(handle(weak.clone(), unknown, session.clone(), ready, true)
            .await
            .is_null());
        assert_eq!(
            handle(weak, unknown, session, list, true).await["result"]["tools"],
            json!([])
        );
        assert_eq!(
            catalog(
                &Grants {
                    browser: true,
                    ..Default::default()
                },
                &[]
            )
            .len(),
            BROWSER_NAMES.len()
        );

        #[cfg(not(target_os = "macos"))]
        {
            // The same space cannot be rebound to a different hub.
            let mut first: WorkspaceUpdate = serde_json::from_value(json!({
            "version": 1, "workspaceId": unknown, "action": "upsert", "origin": "https://first.example.com"
        })).unwrap();
            let key = registry.update(first.clone()).unwrap();
            assert_eq!(registry.update(first.clone()).unwrap(), key);
            first.origin = Some("https://second.example.com".into());
            assert_eq!(
                registry.update(first).unwrap_err(),
                RefusalCode::InvalidRequest
            );
            let removal = serde_json::from_value(
                json!({"version": 1, "workspaceId": unknown, "action": "remove"}),
            )
            .unwrap();
            registry.update(removal).unwrap();
        }
        std::fs::remove_dir_all(root).unwrap();
    }
}
