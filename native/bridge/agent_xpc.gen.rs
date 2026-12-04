// Generated from native/bridge/agent-xpc.schema.json by tools/native-agent-xpc.mjs.

use serde::{Deserialize, Serialize};

pub const VERSION: u32 = 1;

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum RefusalCode {
    NeedsPermission,
    UiUnavailable,
    StaleDocument,
    TargetClosed,
    OutcomeUnknown,
    InvalidRequest,
    AgentInstallRequired,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct Refusal {
    pub code: RefusalCode,
    pub message: String,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct BrowserCall {
    pub version: u32,
    pub workspace_id: String,
    pub conversation_id: String,
    pub name: String,
    pub arguments: serde_json::Map<String, serde_json::Value>,
    pub deadline_unix_ms: u64,
    pub idempotency_key: String,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum WorkspaceAction {
    Upsert,
    Pair,
    Activate,
    Remove,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct WorkspaceUpdate {
    pub version: u32,
    pub workspace_id: String,
    pub action: WorkspaceAction,
    pub origin: Option<String>,
    pub device_id: Option<String>,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct PermissionsRequest {
    pub version: u32,
    pub workspace_id: String,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum PermissionKind {
    Files,
    #[serde(rename = "computerUse")]
    ComputerUse,
    Browser,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct PermissionPrompt {
    pub version: u32,
    pub workspace_id: String,
    pub kind: PermissionKind,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct UpdateNotice {
    pub version: String,
    pub note: String,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct DesktopUpdate {
    pub version: u32,
    pub update: Option<UpdateNotice>,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum UpdateChoice {
    Restart,
    #[serde(rename = "onQuit")]
    OnQuit,
    Dismiss,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct UpdateAction {
    pub version: u32,
    pub update_version: String,
    pub action: UpdateChoice,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct DevicePermissionDecision {
    pub version: u32,
    pub workspace_id: String,
    pub device_id: String,
    pub request_id: String,
    pub decision: DesktopDecision,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct QuestionItemAnswer {
    pub i: u64,
    pub choices: Vec<u64>,
    pub text: Option<String>,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct QuestionAnswerRequest {
    pub version: u32,
    pub workspace_id: String,
    pub device_id: String,
    pub machine_id: String,
    pub conversation_id: String,
    pub question_id: String,
    pub op_id: String,
    pub answers: Vec<QuestionItemAnswer>,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct NotchFileAttachment {
    pub version: u32,
    pub workspace_id: String,
    pub device_id: String,
    pub machine_id: String,
    pub conversation_id: String,
    pub drop_id: String,
    pub name: String,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum DesktopDecision {
    Allow,
    Deny,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct DesktopRequestDecision {
    pub version: u32,
    pub workspace_id: String,
    pub request_id: String,
    pub decision: DesktopDecision,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct Success {
    pub version: u32,
    pub result: serde_json::Map<String, serde_json::Value>,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct Failure {
    pub version: u32,
    pub error: Refusal,
}

#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]
#[serde(untagged)]
pub enum Reply {
    Success(Success),
    Failure(Failure),
}
