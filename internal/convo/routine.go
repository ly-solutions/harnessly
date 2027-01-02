package convo

import (
	"context"
	"strings"

	"github.com/ly-solutions/harnessly/internal/wire"
)

const (
	// RoutineClientPrefix starts the client id of every routine's run put into a chat.
	RoutineClientPrefix = "routine-"
	// RoutineDevice is the device such a message is sent from.
	RoutineDevice = "routine"
)

// IsRoutineClientID says whether a message of the outbox is a routine's run.
func IsRoutineClientID(id string) bool { return strings.HasPrefix(id, RoutineClientPrefix) }

// DeliverRoutine wakes a sleeping chat or steers a run into the active turn. Keep the
// original command stable for retries across upgrades: Runtime.Do hashes it before
// the conversation selects the delivery mode for the routine device.
func (r *Runtime) DeliverRoutine(ctx context.Context, convID, runID, text string) wire.CmdResult {
	runID = strings.TrimSpace(runID)
	if runID == "" || len(runID) > 100 || strings.TrimSpace(text) == "" {
		return wire.Refused(wire.RefuseBadRequest)
	}
	id := RoutineClientPrefix + runID
	return r.Do(ctx, RoutineDevice, wire.SendCmd{OpID: id, ClientID: id, ConversationID: convID, Text: text,
		Mode: wire.ModeQueue, Kind: wire.KindPrompt, AttachmentIDs: []string{}})
}
