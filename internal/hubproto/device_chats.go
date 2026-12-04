package hubproto

// OpDeviceChatFeed replaces a desktop's view of the same chat headers served
// by the hub's client and history APIs. It travels over the signed device link.
const OpDeviceChatFeed = "device.chat_feed"

type DesktopChat struct {
	ConversationID string            `json:"conversationId"`
	MachineID      string            `json:"machineId"`
	Title          string            `json:"title"`
	State          string            `json:"state"`
	StartedAt      int64             `json:"startedAt,omitempty"`
	UpdatedAt      int64             `json:"updatedAt"`
	CompletedAt    int64             `json:"completedAt,omitempty"`
	Progress       *float64          `json:"progress,omitempty"`
	Unread         bool              `json:"unread"`
	Online         bool              `json:"online"`
	Provider       string            `json:"provider,omitempty"`
	Model          string            `json:"model,omitempty"`
	Steps          []DesktopChatStep `json:"steps,omitempty"`
}

// DesktopChatStep is a display label and timestamp. It carries no transcript or tool arguments.
type DesktopChatStep struct {
	Label string `json:"label"`
	At    int64  `json:"at"`
}

type DesktopMeeting struct {
	Title string `json:"title"`
	Start int64  `json:"start"`
	End   int64  `json:"end"`
	URL   string `json:"url,omitempty"`
}

type DeviceChatFeed struct {
	Chats   []DesktopChat   `json:"chats"`
	Meeting *DesktopMeeting `json:"meeting,omitempty"`
}
