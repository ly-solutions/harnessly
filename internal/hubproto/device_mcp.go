package hubproto

import "encoding/json"

const (
	OpDeviceMCP           = "device.mcp"
	EventDeviceMCP        = "device.mcp"
	DeviceMCPVersion      = "2025-11-25"
	DeviceMCPToolsChanged = "notifications/tools/list_changed"
	DeviceNeedsPermission = "needs_permission"
	DeviceUIUnavailable   = "ui_unavailable"
	DeviceStaleDocument   = "stale_document"
	DeviceTargetClosed    = "target_closed"
	DeviceOutcomeUnknown  = "outcome_unknown"
	DeviceInvalidRequest  = "invalid_request"
	// The computer_* contract of Harnessly Desktop (Cua Driver behind its adapter, ARKLUAL-8).
	DeviceIdempotencyConflict   = "idempotency_conflict"
	DeviceBackgroundUnavailable = "background_unavailable"
	DeviceLeaseHeld             = "lease_held"
	DeviceHumanActive           = "human_active"
	DeviceStaleTarget           = "stale_target"
	DeviceProtected             = "protected"
)

func SupportsDeviceMCPVersion(version string) bool {
	switch version {
	case DeviceMCPVersion, "2025-06-18", "2025-03-26", "2024-11-05":
		return true
	}
	return false
}

// DeviceMCP is a JSON-RPC message inside a signed device link request or event.
// The outer request ID belongs to link framing, while the message has its own ID.
type DeviceMCP struct {
	Message DeviceMCPMessage `json:"message"`
}

type DeviceMCPMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      string          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  any             `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *DeviceMCPError `json:"error,omitempty"`
}

type DeviceMCPError struct {
	Code    int                 `json:"code"`
	Message string              `json:"message"`
	Data    *DeviceMCPErrorData `json:"data,omitempty"`
}

type DeviceMCPErrorData struct {
	Code              string                   `json:"code"`
	PermissionRequest *DevicePermissionRequest `json:"permissionRequest,omitempty"`
}

type DevicePermissionRequest struct {
	DeviceID    string                `json:"deviceId,omitempty"`
	RequestID   string                `json:"requestId"`
	WorkspaceID string                `json:"workspaceId"`
	Kind        string                `json:"kind"`
	Tool        string                `json:"tool"`
	Target      string                `json:"target"`
	Reason      string                `json:"reason"`
	Agent       DevicePermissionAgent `json:"agent"`
	StartedAt   int64                 `json:"startedAt"`
	ExpiresAt   int64                 `json:"expiresAt"`
}

type DevicePermissionAgent struct {
	MachineID      string `json:"machineId"`
	ConversationID string `json:"conversationId"`
}

type DeviceMCPCall struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
	Meta      DeviceMCPMeta   `json:"_meta"`
}

type DeviceMCPMeta struct {
	Conversation   string `json:"harnessly/conversationId,omitempty"`
	MachineID      string `json:"harnessly/machineId,omitempty"`
	DeadlineUnixMS int64  `json:"harnessly/deadlineUnixMs"`
	IdempotencyKey string `json:"harnessly/idempotencyKey"`
	// ApprovalID repeats a call the person approved on the computer (needs_permission's requestId); one use.
	ApprovalID string `json:"harnessly/approvalId,omitempty"`
}

// DeviceMCPGrant is the hub's allowlist, independent of tools advertised by a peer.
func DeviceMCPGrant(name string) string {
	switch name {
	case "chrome_open", "chrome_tabs", "chrome_navigate", "chrome_close_tab", "chrome_snapshot",
		"chrome_click", "chrome_type", "chrome_screenshot", "chrome_console", "chrome_network",
		"chrome_scroll", "chrome_request_login":
		return GrantBrowser
	case "files_list", "files_read", "files_write":
		return GrantFiles
	case "computer_list_apps", "computer_snapshot", "computer_act_status", "computer_cancel", "computer_release":
		// Observe the apps, follow and stop the agent's own batches.
		return GrantScreen
	case "computer_act", "computer_act_append", "computer_click", "computer_type", "computer_acquire":
		// Act in them: needs input beside the screen (allowedMCPTool).
		return GrantInput
	}
	return ""
}

// AnyOSDeviceTool says whether a tool is served by Harnessly Desktop on any system, not only by the Mac's agent: the
// computer_* tools of its executor (Cua Driver) run on macOS, Linux and Windows alike.
func AnyOSDeviceTool(name string) bool {
	switch DeviceMCPGrant(name) {
	case GrantScreen, GrantInput:
		return true
	}
	return false
}

// ComputerApprovalID is the approval_id argument of a computer_* call: it rides in _meta, never in the arguments the
// executor checks against the approved action.
func ComputerApprovalID(args json.RawMessage) (json.RawMessage, string) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(args, &fields) != nil {
		return args, ""
	}
	raw, ok := fields["approval_id"]
	if !ok {
		return args, ""
	}
	var id string
	_ = json.Unmarshal(raw, &id)
	delete(fields, "approval_id")
	out, err := json.Marshal(fields)
	if err != nil {
		return args, ""
	}
	return out, id
}
