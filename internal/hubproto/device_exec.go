package hubproto

import "encoding/json"

const (
	// DeviceExecTransport is a machine-to-machine transport. It is not an MCP tool offered to the model.
	DeviceExecTransport = "device_exec"
	DeviceExecMethod    = "harnessly/executor"
)

type DeviceExecRequest struct {
	Action       string          `json:"action"`
	Provider     string          `json:"provider,omitempty"`
	Session      string          `json:"session,omitempty"`
	Conversation string          `json:"conversation"`
	Message      json.RawMessage `json:"message,omitempty"`
	Segment      string          `json:"segment,omitempty"`
	Final        bool            `json:"final,omitempty"`
}

type DeviceExecReply struct {
	Session   string            `json:"session,omitempty"`
	Directory string            `json:"directory,omitempty"`
	Messages  []json.RawMessage `json:"messages,omitempty"`
	Closed    bool              `json:"closed,omitempty"`
}
