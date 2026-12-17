package hubproto

// A run of the hub's Dot fed by someone else's words (an outside letter, a chat; HRN-1915) is started with
// OpConversationsStartReadOnly: the same parameters as conversations.start, and the machine starts the chat able only
// to read (safetyMode SafetyReadOnlyDraft, the CLI's restricted mode). A machine that does not know the operation
// refuses it as unknown, so such a run never starts unrestricted on an old machine.
const (
	OpConversationsStartReadOnly = "conversations.start.readonly"
	SafetyReadOnlyDraft          = "read_only_draft"
)

// OpDotNotify: Metis's news for the person ({title, body, url, tag}), which the machine pushes to their phones and
// computers. A machine that does not know the operation refuses it as unknown.
const OpDotNotify = "dot.notify"

// DotReplayRunPrefix identifies isolated replays on the report path.
const DotReplayRunPrefix = "dr_replay_"
