package hubproto

import "encoding/json"

// Shared Telegram notification bot calls: the runtime asks the hub through the machine agent with the event
// notify.call {requestId, action, ...} and the hub answers with the op notify.result {requestId, status, body}.
// A hub without a shared bot answers status with {enabled: false} and mutating/send actions with 404 {error: "no-shared"}
// so callers never stall waiting for a timeout.

const (
	// EventNotifyCall carries {"event":"notify.call","requestId":...,"action":...}; the hub answers with OpNotifyResult.
	EventNotifyCall = "notify.call"
	// OpNotifyResult is the hub's answer: a NotifyResult.
	OpNotifyResult = "notify.result"
)

// NotifyResult is the hub's answer to a machine's notify.call event.
type NotifyResult struct {
	RequestID string          `json:"requestId"`
	Status    int             `json:"status"`
	Body      json.RawMessage `json:"body"`
}
