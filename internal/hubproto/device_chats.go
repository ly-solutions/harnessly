package hubproto

// OpDeviceChatFeed replaces a desktop's view of the same chat headers served
// by the hub's client and history APIs. It travels over the signed device link.
const OpDeviceChatFeed = "device.chat_feed"

type DesktopChat struct {
	ConversationID string   `json:"conversationId"`
	MachineID      string   `json:"machineId"`
	Title          string   `json:"title"`
	State          string   `json:"state"`
	StartedAt      int64    `json:"startedAt,omitempty"`
	UpdatedAt      int64    `json:"updatedAt"`
	CompletedAt    int64    `json:"completedAt,omitempty"`
	Progress       *float64 `json:"progress,omitempty"`
	Unread         bool     `json:"unread"`
	Online         bool     `json:"online"`
}

type DeviceChatFeed struct {
	Chats []DesktopChat `json:"chats"`
}
