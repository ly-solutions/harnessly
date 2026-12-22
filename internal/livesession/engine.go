package livesession

import (
	"context"
	"errors"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

// An Engine is the model side of one chat's live session: a warm Claude process with a spare, a Codex app-server, or
// a cold step of Antigravity. The manager makes one per chat when the chat first needs it and closes it after Idle.
type Engine interface {
	// Warm makes ready what the next task takes (a spare process, a started server) and checks that the model sees only
	// the live tools; cheap when it is ready. An error says the session cannot run here.
	Warm(ctx context.Context) error
	// Start begins a run: a fresh context that gets prompt as its first message. What the run does comes to sink until
	// it ends (Sink.Ended), and once more after each Send that starts a new turn.
	Start(ctx context.Context, spec RunSpec, sink Sink) (Run, error)
	// Payer is whose account the session runs on, known best after Warm.
	Payer() Payer
	// Close stops every process of the engine; a run still going ends with ErrClosed.
	Close()
}

// RunSpec is what a run starts with.
type RunSpec struct {
	// Prompt is the first message: the goal, and for a fresh process in the middle of a task what was done so far.
	Prompt string
	// Tools calls a live tool for the run; only an engine that drives the steps itself (the slow one) uses it, the
	// others reach the same tools over the runtime's MCP route.
	Tools func(ctx context.Context, name string, args *jsvalue.Object) *jsvalue.Object
	// ToolDefs are the live tools' definitions, for the engine that tells the model of them itself.
	ToolDefs []any
}

// A Run is one context of the model working on a task.
type Run interface {
	// Send gives the model a message: into the running turn when one runs (a correction), else as a new turn (the
	// answer to a question).
	Send(text string) error
	// Interrupt ends the running turn; the run stays and Sink.Ended follows.
	Interrupt() error
	// Close ends the run; nothing more comes to its sink.
	Close()
}

// Sink hears a run.
type Sink interface {
	// Usage is one model call's tokens.
	Usage(c Call)
	// Step is one step of the model (an answer with tool calls); the manager refreshes the process after RefreshAfter.
	Step()
	// Ended is the end of a turn: text is the model's last words; err says the turn failed (ErrCrashed, a *Failure).
	Ended(text string, err error)
}

var (
	// ErrCrashed: the process or its channel went away in the middle of a turn.
	ErrCrashed = errors.New("the live session's process ended")
	// ErrClosed: the engine was closed.
	ErrClosed = errors.New("the live session was closed")
)

// Failure is a run that could not go on, with the reason the task stops with (ReasonQuota, ReasonUnavailable, …).
type Failure struct {
	Reason  string
	Message string
}

func (f *Failure) Error() string { return f.Reason + ": " + f.Message }

// reasonOf is the stop reason of a run's error.
func reasonOf(err error) (string, string) {
	var f *Failure
	if errors.As(err, &f) {
		return f.Reason, f.Message
	}
	if errors.Is(err, ErrClosed) {
		return ReasonShutdown, err.Error()
	}
	return ReasonCrashed, err.Error()
}
