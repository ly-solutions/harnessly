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
}

// DeviceMCPGrant is the hub's allowlist, independent of tools advertised by a peer.
func DeviceMCPGrant(name string) string {
	switch name {
	case "chrome_open", "chrome_tabs", "chrome_navigate", "chrome_close_tab", "chrome_snapshot",
		"chrome_click", "chrome_type", "chrome_screenshot", "chrome_console", "chrome_network":
		return GrantBrowser
	case "files_list", "files_read", "files_write":
		return GrantFiles
	case "computer_list_apps", "computer_snapshot", "computer_click", "computer_type", "computer_zoom",
		"computer_acquire", "computer_release", "computer_ground", "computer_batch", "computer_shortcuts":
		return GrantScreen
	}
	return ""
}
