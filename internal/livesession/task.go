// Package livesession is the live session of a chat: a warm session of a model that the runtime of the chat's machine
// keeps, that the chat's agent hands a goal to (computer_task) and that steps on the person's computer in a loop with
// the device's tools (computer_snapshot, computer_act, …) until the goal is reached, a question needs the person, or
// it is stopped. The steps never go through the chat agent's context: the agent gets a task id at once and is woken
// with the outcome, as a delegated chat wakes its parent.
//
// The runtime owns the session (not the hub, not a tmux chat). One session per chat, one task at a time in it; one
// task acts on a device at a time; at most MaxWarm sessions are warm on the machine. A session stops after Idle
// without a task. The model process sees only the live tools of this package (the device tools of the task's device
// and task_note, task_ask, task_finish): the CLI's own tools are off, and that is checked when it starts.
//
// What a task did is kept as text for its card in the chat (goal, batches, actions with their status, the question,
// the outcome, the time, the spend). No picture of the screen is ever kept and the model's transcript is not saved:
// the spend is counted from the usage events of the stream.
package livesession

import (
	"strings"
	"time"
)

// States of a task. A task that ended is completed or stopped; needs_input waits for computer_task_reply.
const (
	StateRunning    = "running"
	StateNeedsInput = "needs_input"
	StateCompleted  = "completed"
	StateStopped    = "stopped"
)

// Reasons a task stopped.
const (
	ReasonCancelled   = "cancelled"   // computer_stop, or «Стоп» on the card
	ReasonCrashed     = "crashed"     // the model process or its channel failed in the middle; nothing is repeated
	ReasonQuota       = "quota"       // the subscription's limit or the person's budget
	ReasonIdle        = "idle"        // a question nobody answered within the idle time
	ReasonFailed      = "failed"      // the session said the goal cannot be reached
	ReasonUnavailable = "unavailable" // no model can run the session on this machine, or its tools are not the live ones
	ReasonDevice      = "device"      // the device went away or refused
	ReasonShutdown    = "shutdown"    // the runtime stopped
)

// Journal entry kinds.
const (
	EntryGoal     = "goal"
	EntryLook     = "look"     // computer_snapshot: what was looked at, never the picture
	EntryBatch    = "batch"    // computer_act: a batch of actions and how each went
	EntryNote     = "note"     // task_note
	EntryAsk      = "ask"      // task_ask
	EntryAnswer   = "answer"   // computer_task_reply
	EntrySteer    = "steer"    // a correction from the card or the agent into the running turn
	EntryCancel   = "cancel"   // computer_cancel on the device
	EntryApproval = "approval" // the device asks the person to allow an action, on that computer
	EntryRefresh  = "refresh"  // a fresh process after RefreshAfter steps
	EntryError    = "error"    // a tool call that failed
	EntryOutcome  = "outcome"
)

// Action is one action of a batch as the card shows it.
type Action struct {
	Op        string `json:"op"`
	Target    string `json:"target,omitempty"`
	Execution string `json:"execution,omitempty"` // dispatched, not_dispatched, unknown, refused, failed, not_run
	Effect    string `json:"effect,omitempty"`    // confirmed, unverifiable, none
	Error     string `json:"error,omitempty"`
}

// Entry is one line of a task's journal.
type Entry struct {
	At      int64    `json:"at"` // epoch ms
	Kind    string   `json:"kind"`
	Text    string   `json:"text,omitempty"`
	Status  string   `json:"status,omitempty"` // a batch's state (running, done, stopped) and stopped_by
	Batch   string   `json:"batch,omitempty"`  // a batch's id
	Actions []Action `json:"actions,omitempty"`
}

// Payer is whose account runs the session: the chat's own, or another one on this machine when the chat's provider
// cannot (an Antigravity chat takes Claude, else Codex).
type Payer struct {
	Provider string `json:"provider"` // claude, codex, antigravity
	Model    string `json:"model,omitempty"`
	Profile  string `json:"profile,omitempty"`
	// Account names the sign-in (an email or a plan) when the CLI says it; "" unknown.
	Account string `json:"account,omitempty"`
	// Fallback: not the chat's own provider.
	Fallback bool `json:"fallback,omitempty"`
	// Slow: a step is a cold call of the model (Antigravity), not a warm session.
	Slow bool `json:"slow,omitempty"`
}

// Usage is the tokens a task spent.
type Usage struct {
	Calls      int   `json:"calls"`
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cacheRead"`
	CacheWrite int64 `json:"cacheWrite"`
}

func (u *Usage) add(c Call) {
	u.Calls++
	u.Input += c.Input
	u.Output += c.Output
	u.CacheRead += c.CacheRead
	u.CacheWrite += c.CacheWrite5m + c.CacheWrite1h
}

// Call is one model call of a session as its stream reported it.
type Call struct {
	// Key is the provider's id of the call (a message id, a thread's turn and number): the same call is counted once.
	Key          string
	Model        string
	Input        int64
	Output       int64
	CacheRead    int64
	CacheWrite5m int64
	CacheWrite1h int64
}

// Task is one goal given to a chat's live session, as the card and computer_task_status show it.
type Task struct {
	ID       string  `json:"id"`
	Conv     string  `json:"conversationId"`
	Device   string  `json:"device"`
	Goal     string  `json:"goal"`
	App      string  `json:"app,omitempty"`
	State    string  `json:"state"`
	Reason   string  `json:"reason,omitempty"`
	Summary  string  `json:"summary,omitempty"`
	Question string  `json:"question,omitempty"`
	Steps    int     `json:"steps"`
	Payer    Payer   `json:"payer"`
	Usage    Usage   `json:"usage"`
	Entries  []Entry `json:"entries"`
	Started  int64   `json:"startedAt"`
	Ended    int64   `json:"endedAt,omitempty"`
}

// Ended says the task has an outcome.
func (t *Task) done() bool { return t.State == StateCompleted || t.State == StateStopped }

// maxEntries bounds a task's journal; the oldest lines after the goal go first.
const maxEntries = 400

func (t *Task) log(e Entry) {
	t.Entries = append(t.Entries, e)
	if len(t.Entries) > maxEntries {
		t.Entries = append(t.Entries[:1], t.Entries[len(t.Entries)-maxEntries+1:]...)
	}
}

// notes are the task's notes and its last batches, for the outcome the chat's agent hears and for a fresh process.
func (t *Task) notes(max int) []string {
	var out []string
	for _, e := range t.Entries {
		switch e.Kind {
		case EntryNote, EntryAnswer, EntrySteer:
			prefix := map[string]string{EntryNote: "", EntryAnswer: "answer: ", EntrySteer: "correction: "}[e.Kind]
			out = append(out, prefix+e.Text)
		case EntryBatch:
			if e.Text != "" {
				out = append(out, "did: "+e.Text)
			}
		}
	}
	if len(out) > max {
		out = out[len(out)-max:]
	}
	return out
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func ms(t time.Time) int64 { return t.UnixMilli() }
