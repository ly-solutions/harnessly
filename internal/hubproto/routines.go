package hubproto

import (
	"crypto/ed25519"
	"encoding/json"
	"time"
)

// A person's routines (recurring tasks, HRN-1653, docs/hub/routines.md) from their machine: the runtime asks its agent,
// the agent signs the call with the machine's key under RoutinesDomain, and the hub acts for the machine's owner. Nothing
// in the call names a person.

// RoutinesDomain is the first line of the message signed for a routines call.
const RoutinesDomain = "harnessly-agent-routines-v1"

// RoutinesPath is where the hub answers it.
const RoutinesPath = "/agent/routines"

// RoutinesCall is one call: op is list, get, create, update, run, fire, firekey, delete, runs or chat; id names the routine for all but
// list and create, and for chat a conversation (the routine whose run it is); body is the rule (create, update) as the
// hub's automations API takes it.
type RoutinesCall struct {
	Op    string          `json:"op"`
	ID    string          `json:"id,omitempty"`
	Body  json.RawMessage `json:"body,omitempty"`
	Limit int             `json:"limit,omitempty"`
}

// SignRoutines makes the Authorization header value of a routines call.
func SignRoutines(priv ed25519.PrivateKey, machineID string, now time.Time, host string) (string, error) {
	return signHeader(RoutinesDomain, priv, machineID, now, host)
}

// VerifyRoutines is VerifyDial for the header SignRoutines made.
func VerifyRoutines(pub ed25519.PublicKey, a DialAuth, host string, now time.Time) error {
	return verifyHeader(RoutinesDomain, pub, a, host, now)
}

// OpRoutineGate asks the machine to run a routine's precondition (docs/hub/routines.md#the-gate) before its
// run starts: a command of the person's, read-only by contract, under a timeout. The machine serves it under the same
// policy as conversations.start; a machine that does not know it answers an unknown operation, and the run starts.
const OpRoutineGate = "routines.gate"

// GateCall is the request of OpRoutineGate. State is the routine's memory, given to the command as HARNESS_ROUTINE_STATE.
type GateCall struct {
	RunID      string `json:"runId"`
	Command    string `json:"command"`
	TimeoutSec int    `json:"timeoutSec"`
	State      string `json:"state,omitempty"`
}

// GateAnswer is what the command did: its exit code (-1 when it did not end in time or did not start), its output
// (clipped) and whether it ran out of time.
type GateAnswer struct {
	ExitCode int    `json:"exitCode"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr,omitempty"`
	TimedOut bool   `json:"timedOut,omitempty"`
}

// Gate limits.
const (
	GateMaxTimeout = 120
	GateMaxOutput  = 64 << 10
)

// A routine that continues a chat is put into it by OpConversationsSend {conversationId, prompt, runId,
// resultToken, env, from}; the chat's agent started long before the run, so the run's variables reach it in a file
// whose path the machine puts where the prompt says RunEnvMark. The machine answers not_found "chat-gone" when the chat
// is no more.
const (
	OpConversationsSend = "conversations.send"
	RunEnvMark          = "{{run-env}}"
	SendChatGone        = "chat-gone"
	SendAgentGone       = "agent-gone"
)
