package convo

import (
	"context"
	"strings"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// A run of a routine that continues a chat (docs/hub/routines.md) enters the chat here: the hub's prompt
// goes into the chat's outbox like a message of the person — it waits for the turn that runs to end, it wakes a chat
// whose terminal was stopped or did not outlive a restart — under a client id of its own, from a device of its own.
// The run's id makes the client id, so a start the hub asks for twice is queued once.
const (
	// RoutineClientPrefix starts the client id of every routine's run put into a chat.
	RoutineClientPrefix = "routine-"
	// RoutineDevice is the device such a message is sent from.
	RoutineDevice = "routine"
)

// IsRoutineClientID says whether a message of the outbox is a routine's run.
func IsRoutineClientID(id string) bool { return strings.HasPrefix(id, RoutineClientPrefix) }

// DeliverRoutine puts a routine's run into the line of convID. It never goes into a running turn: it waits behind
// what the person queued, and the agent takes it as a turn of its own. Like another agent's message, it never answers
// a question the agent asked the person.
func (r *Runtime) DeliverRoutine(ctx context.Context, convID, runID, text string) wire.CmdResult {
	runID = strings.TrimSpace(runID)
	if runID == "" || len(runID) > 100 || strings.TrimSpace(text) == "" {
		return wire.Refused(wire.RefuseBadRequest)
	}
	id := RoutineClientPrefix + runID
	return r.Do(ctx, RoutineDevice, wire.SendCmd{OpID: id, ClientID: id, ConversationID: convID, Text: text,
		Mode: wire.ModeQueue, Kind: wire.KindPrompt, AttachmentIDs: []string{}})
}
