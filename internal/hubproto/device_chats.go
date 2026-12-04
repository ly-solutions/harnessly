package hubproto

// OpDeviceChatFeed replaces a desktop's view of the same chat headers served
// by the hub's client and history APIs. It travels over the signed device link.
const OpDeviceChatFeed = "device.chat_feed"

type DesktopChat struct {
	ConversationID string         `json:"conversationId"`
	MachineID      string         `json:"machineId"`
	Title          string         `json:"title"`
	State          string         `json:"state"`
	StartedAt      int64          `json:"startedAt,omitempty"`
	UpdatedAt      int64          `json:"updatedAt"`
	CompletedAt    int64          `json:"completedAt,omitempty"`
	Progress       *float64       `json:"progress,omitempty"`
	Unread         bool           `json:"unread"`
	Online         bool           `json:"online"`
	Provider       string         `json:"provider,omitempty"`
	Model          string         `json:"model,omitempty"`
	QuestionID     string         `json:"questionId,omitempty"`
	PermissionID   string         `json:"permissionId,omitempty"`
	Result         *DesktopResult `json:"result,omitempty"`
	Gate           *DesktopGate   `json:"gate,omitempty"`
}

type DesktopGate struct {
	ID    string            `json:"id"`
	Items []DesktopGateItem `json:"items"`
}

type DesktopGateItem struct {
	Text    string              `json:"text"`
	Multi   bool                `json:"multi,omitempty"`
	Options []DesktopGateOption `json:"options"`
}

type DesktopGateOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Scope string `json:"scope,omitempty"`
}

type DesktopResult struct {
	Answer    string            `json:"answer,omitempty"`
	Artifacts []DesktopArtifact `json:"artifacts,omitempty"`
}

type DesktopArtifact struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	URL   string `json:"url,omitempty"`
}

type DesktopMeeting struct {
	Title string `json:"title"`
	Start int64  `json:"start"`
	End   int64  `json:"end"`
	URL   string `json:"url,omitempty"`
}

type DesktopLimit struct {
	MachineID string  `json:"machineId"`
	Provider  string  `json:"provider"`
	Model     string  `json:"model,omitempty"`
	Window    string  `json:"window"`
	UsedPct   float64 `json:"usedPct"`
	ResetsAt  int64   `json:"resetsAt"`
}

type DesktopInboxItem struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Text  string `json:"text,omitempty"`
	URL   string `json:"url,omitempty"`
	At    int64  `json:"at"`
}

type DeviceChatFeed struct {
	Chats   []DesktopChat      `json:"chats"`
	Meeting *DesktopMeeting    `json:"meeting,omitempty"`
	Limits  []DesktopLimit     `json:"limits,omitempty"`
	Inbox   []DesktopInboxItem `json:"inbox,omitempty"`
}
