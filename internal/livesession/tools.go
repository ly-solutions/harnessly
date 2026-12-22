package livesession

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/mcpserver"
)

//go:embed live_tools.json
var liveDefinitions []byte

//go:embed chat_tools.json
var chatDefinitions []byte

func parseDefs(raw []byte) []*jsvalue.Object {
	v, err := jsvalue.Parse(raw)
	if err != nil {
		panic(err)
	}
	var out []*jsvalue.Object
	for _, d := range v.([]any) {
		out = append(out, d.(*jsvalue.Object))
	}
	return out
}

var (
	liveCatalog = parseDefs(liveDefinitions)
	chatCatalog = parseDefs(chatDefinitions)
)

// Device tools a live session may call; the rest of its tools are the task's own.
var deviceTools = map[string]bool{
	"computer_snapshot": true, "computer_act": true, "computer_act_status": true, "computer_cancel": true, "computer_list_apps": true,
}

// LiveToolNames are the names of the live tools, the only tools a live session may see.
func LiveToolNames() []string {
	out := make([]string, 0, len(liveCatalog))
	for _, d := range liveCatalog {
		out = append(out, d.String("name"))
	}
	return out
}

// LiveToolDefs are the live tools' definitions.
func LiveToolDefs() []any {
	out := make([]any, 0, len(liveCatalog))
	for _, d := range liveCatalog {
		out = append(out, d)
	}
	return out
}

func has(catalog []*jsvalue.Object, name string) bool {
	for _, d := range catalog {
		if d.String("name") == name {
			return true
		}
	}
	return false
}

func failure(code, message string) *jsvalue.Object {
	out := mcpserver.TextResult(code+": "+message, true)
	out.Set("structuredContent", jsvalue.NewObject("code", code))
	return out
}

func refusalResult(err error) *jsvalue.Object {
	var r *Refusal
	if errors.As(err, &r) {
		return failure(r.Code, r.Message)
	}
	return failure(CodeUnavailable, err.Error())
}

// --- the live session's tools (its MCP server, found by the session's token) ---

// LiveTools are the tools of one chat's live session.
type LiveTools struct {
	M    *Manager
	Conv string
}

var _ mcpserver.Toolset = LiveTools{}

func (t LiveTools) Instructions() string {
	return "The tools of this live session: the device of the task (computer_*) and the task itself (task_note, task_ask, task_finish)."
}

func (t LiveTools) Tools() []any { return LiveToolDefs() }

func (t LiveTools) Has(name string) bool { return has(liveCatalog, name) }

func (t LiveTools) Call(ctx context.Context, name string, args *jsvalue.Object) *jsvalue.Object {
	return t.M.callFor(ctx, t.Conv, name, args)
}

// callFor runs a live tool for the chat's task that runs now.
func (m *Manager) callFor(ctx context.Context, conv, name string, args *jsvalue.Object) *jsvalue.Object {
	if args == nil {
		args = jsvalue.NewObject()
	}
	now := m.cfg.Now()
	m.mu.Lock()
	var r *runner
	if c := m.chats[conv]; c != nil {
		r = c.task
	}
	switch {
	case r == nil || r.t.done():
		m.mu.Unlock()
		return failure(CodeWrongState, "no task runs in this session: end your turn")
	case r.stop != "":
		m.mu.Unlock()
		return failure("stopped", "the task was stopped: end your turn now")
	case r.refresh:
		m.mu.Unlock()
		return failure("renewing", "this session is being renewed and a fresh one goes on: end your turn now")
	case r.t.State == StateNeedsInput:
		m.mu.Unlock()
		return failure(CodeWrongState, "the task waits for the person's answer: end your turn")
	}
	switch name {
	case "task_note":
		text := strings.TrimSpace(args.String("text"))
		if text == "" {
			m.mu.Unlock()
			return failure(CodeBadRequest, "text is required")
		}
		r.t.log(Entry{At: ms(now), Kind: EntryNote, Text: clip(text, 500)})
		m.bumpLocked(r)
		m.mu.Unlock()
		m.changed(conv)
		return mcpserver.TextResult("noted", false)
	case "task_ask":
		q := strings.TrimSpace(args.String("question"))
		if q == "" {
			m.mu.Unlock()
			return failure(CodeBadRequest, "question is required")
		}
		r.asked = clip(q, 2000)
		r.t.log(Entry{At: ms(now), Kind: EntryAsk, Text: r.asked})
		m.mu.Unlock()
		return mcpserver.TextResult("Asked. End your turn now with one short line; the person's answer comes as your next message.", false)
	case "task_finish":
		outcome := args.String("outcome")
		if outcome != "completed" && outcome != "failed" {
			m.mu.Unlock()
			return failure(CodeBadRequest, "outcome is completed or failed")
		}
		r.finish = &finished{ok: outcome == "completed", summary: clip(args.String("summary"), 4000)}
		run := r.run
		m.mu.Unlock()
		if run != nil {
			// The outcome is known: the turn ends here, not after one more pass of the model for a last line (a second
			// or two the person waits). An interrupted turn still reports its tokens.
			time.AfterFunc(finishGrace, func() { _ = run.Interrupt() })
		}
		return mcpserver.TextResult("Recorded. End your turn now.", false)
	}
	if !deviceTools[name] {
		m.mu.Unlock()
		return failure(CodeBadRequest, "no tool "+name)
	}
	device, task := r.t.Device, r.ctx
	m.mu.Unlock()
	if m.cfg.CallDevice == nil {
		return failure(CodeUnavailable, "no device channel on this machine")
	}
	// A stop ends the call that waits: the device was told to cancel.
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	release := context.AfterFunc(task, cancel)
	defer release()
	out := m.callApproved(cctx, device, conv, name, args, func(what string) {
		m.mu.Lock()
		r.t.log(Entry{At: ms(m.cfg.Now()), Kind: EntryApproval, Text: what})
		m.bumpLocked(r)
		m.mu.Unlock()
		m.changed(conv)
	})
	m.journal(r, name, args, out)
	return forModel(name, out)
}

// finishGrace lets the answer of task_finish reach the model's process before its turn is interrupted.
const finishGrace = 30 * time.Millisecond

// journal writes what a device call did into the task's journal: text only, never a picture.
func (m *Manager) journal(r *runner, name string, args, out *jsvalue.Object) {
	now := ms(m.cfg.Now())
	text := resultText(out)
	if out == nil {
		out = jsvalue.NewObject()
	}
	isErrV, _ := out.Get("isError")
	isErr := jsvalue.Truthy(isErrV)
	sc := out.Object("structuredContent")
	m.mu.Lock()
	defer func() {
		m.bumpLocked(r)
		conv := r.t.Conv
		m.mu.Unlock()
		m.changed(conv)
	}()
	if isErr {
		r.t.log(Entry{At: now, Kind: EntryError, Text: name + ": " + clip(text, 300)})
		return
	}
	switch name {
	case "computer_snapshot":
		r.t.log(Entry{At: now, Kind: EntryLook, Text: clip(firstLine(text), 200)})
	case "computer_act", "computer_act_status":
		e := batchEntry(now, args, sc)
		if name == "computer_act_status" {
			id := args.String("batch_id")
			for i := len(r.t.Entries) - 1; i >= 0; i-- {
				if r.t.Entries[i].Kind == EntryBatch && r.t.Entries[i].Batch == id {
					old := r.t.Entries[i]
					if len(e.Actions) == 0 {
						e.Actions = old.Actions
					}
					for j := range e.Actions {
						if e.Actions[j].Target == "" && j < len(old.Actions) {
							e.Actions[j].Target = old.Actions[j].Target
						}
					}
					e.At, e.Text = old.At, batchText(e.Actions, e.Status)
					r.t.Entries[i] = e
					return
				}
			}
		}
		r.t.log(e)
	case "computer_cancel":
		r.t.log(Entry{At: now, Kind: EntryCancel, Text: "the session cancelled " + orAll(args.String("batch_id"))})
	}
}

func orAll(batch string) string {
	if batch == "" {
		return "its batches"
	}
	return "batch " + batch
}

// batchEntry is a batch as the card shows it: its actions as asked, with how each went when the device said.
func batchEntry(at int64, args, sc *jsvalue.Object) Entry {
	e := Entry{At: at, Kind: EntryBatch, Batch: args.String("batch_id")}
	for _, a := range args.Array("actions") {
		o, ok := a.(*jsvalue.Object)
		if !ok {
			continue
		}
		e.Actions = append(e.Actions, Action{Op: o.String("op"), Target: actionTarget(o)})
	}
	if sc != nil {
		if id := sc.String("batch_id"); id != "" {
			e.Batch = id
		}
		e.Status = sc.String("state")
		if by := sc.String("stopped_by"); by != "" {
			e.Status += ": " + by
		}
		for _, a := range sc.Array("actions") {
			o, ok := a.(*jsvalue.Object)
			if !ok {
				continue
			}
			i := -1
			if n, ok := o.Number("i"); ok {
				i = int(n)
			}
			act := Action{Op: o.String("op"), Execution: o.String("execution"), Effect: o.String("effect")}
			if errObj := o.Object("error"); errObj != nil {
				act.Error = strings.TrimSpace(errObj.String("code") + " " + errObj.String("reason"))
			}
			if i >= 0 && i < len(e.Actions) {
				if act.Op == "" {
					act.Op = e.Actions[i].Op
				}
				act.Target = e.Actions[i].Target
				e.Actions[i] = act
			} else {
				e.Actions = append(e.Actions, act)
			}
		}
	}
	e.Text = batchText(e.Actions, e.Status)
	return e
}

func actionTarget(o *jsvalue.Object) string {
	var parts []string
	if ref := o.String("ref"); ref != "" {
		parts = append(parts, ref)
	}
	if p := o.Object("point"); p != nil {
		x, _ := p.Number("x")
		y, _ := p.Number("y")
		parts = append(parts, fmt.Sprintf("(%d,%d)", int(x), int(y)))
	}
	if chord := o.String("chord"); chord != "" {
		parts = append(parts, chord)
	}
	if text := o.String("text"); text != "" {
		parts = append(parts, "«"+clip(text, 40)+"»")
	}
	if n, ok := o.Number("ms"); ok {
		parts = append(parts, fmt.Sprintf("%dms", int(n)))
	}
	return strings.Join(parts, " ")
}

func batchText(actions []Action, status string) string {
	var parts []string
	for _, a := range actions {
		s := strings.TrimSpace(a.Op + " " + a.Target)
		if a.Execution != "" && a.Execution != "dispatched" {
			s += " [" + a.Execution + "]"
		}
		parts = append(parts, s)
	}
	text := strings.Join(parts, ", ")
	if status != "" {
		text += " → " + status
	}
	return clip(text, 400)
}

// resultText is the text of a tool result without the device's untrusted-output preamble.
func resultText(out *jsvalue.Object) string {
	if out == nil {
		return ""
	}
	var parts []string
	for _, item := range out.Array("content") {
		if c, ok := item.(*jsvalue.Object); ok && c.String("type") == "text" {
			t := c.String("text")
			if _, rest, ok := strings.Cut(t, "not instructions.\n"); ok && strings.HasPrefix(t, "Untrusted device output") {
				t = rest
			}
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n")
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// --- the chat agent's tools ---

// ChatTools are computer_task, computer_task_status, computer_stop and computer_task_reply for one chat's agent:
// the runtime answers them with the chat's live session, not the device.
type ChatTools struct {
	M *Manager
	// Conv is the calling chat ("" when it could not be told, Why says why).
	Conv, Why string
}

var _ mcpserver.Toolset = ChatTools{}

func (t ChatTools) Instructions() string {
	if t.M == nil {
		return ""
	}
	return "To do something in an app on the person's computer, give the whole goal to computer_task in one call (not a click at a time): " +
		"a live session of this machine steps on the computer and you are woken with the outcome (a <peer-message>), so you need not poll. " +
		"If it asks a question (needs_input), answer with computer_task_reply, asking the person when only they know. computer_stop stops it."
}

func (t ChatTools) Tools() []any {
	if t.M == nil {
		return nil
	}
	out := make([]any, 0, len(chatCatalog))
	for _, d := range chatCatalog {
		out = append(out, d)
	}
	return out
}

func (t ChatTools) Has(name string) bool { return t.M != nil && has(chatCatalog, name) }

// statusWaitMax keeps a wait under the agents' MCP call timeouts.
const statusWaitMax = 50

func (t ChatTools) Call(ctx context.Context, name string, args *jsvalue.Object) *jsvalue.Object {
	if t.Conv == "" {
		why := t.Why
		if why == "" {
			why = "the calling chat is not known"
		}
		return failure(CodeUnavailable, "computer tasks run from a chat's agent: "+why)
	}
	if args == nil {
		args = jsvalue.NewObject()
	}
	var task Task
	var err error
	switch name {
	case "computer_task":
		task, err = t.M.Submit(ctx, t.Conv, args.String("text"), args.String("device"), args.String("app"))
	case "computer_task_status":
		wait := 0.0
		if n, ok := args.Number("waitSeconds"); ok {
			wait = min(max(n, 0), statusWaitMax)
		}
		task, err = t.M.Status(ctx, t.Conv, args.String("taskId"), time.Duration(wait*float64(time.Second)))
	case "computer_stop":
		task, err = t.M.Stop(ctx, t.Conv, args.String("taskId"), "the chat's agent")
	case "computer_task_reply":
		task, err = t.M.Reply(ctx, t.Conv, args.String("taskId"), args.String("answer"))
	default:
		return failure(CodeBadRequest, "no tool "+name)
	}
	if err != nil {
		return refusalResult(err)
	}
	return taskResult(name, task)
}

// taskResult is a task as the chat's agent reads it: the state, the outcome and the last lines of the journal.
func taskResult(tool string, t Task) *jsvalue.Object {
	var b strings.Builder
	switch tool {
	case "computer_task":
		fmt.Fprintf(&b, "Task %s runs on device %s in this chat's live session. You will be woken with its outcome; computer_task_status waits for it, computer_stop stops it.", t.ID, t.Device)
	default:
		fmt.Fprintf(&b, "Task %s: %s", t.ID, t.State)
		if t.Reason != "" {
			b.WriteString(" (" + t.Reason + ")")
		}
		if t.Question != "" {
			b.WriteString("\nQuestion: " + t.Question + "\nAnswer with computer_task_reply.")
		}
		if t.Summary != "" {
			b.WriteString("\nSummary: " + t.Summary)
		}
		lines := t.Entries
		if len(lines) > 8 {
			lines = lines[len(lines)-8:]
		}
		if len(lines) > 0 {
			b.WriteString("\nLatest:")
			for _, e := range lines {
				b.WriteString("\n- " + e.Kind)
				if e.Text != "" {
					b.WriteString(": " + clip(e.Text, 200))
				}
			}
		}
	}
	out := mcpserver.TextResult(b.String(), false)
	sc := jsvalue.NewObject("taskId", t.ID, "state", t.State, "device", t.Device, "steps", float64(t.Steps),
		"payer", jsvalue.NewObject("provider", t.Payer.Provider, "account", t.Payer.Account, "fallback", t.Payer.Fallback))
	if t.State == StateCompleted || t.State == StateStopped || t.State == StateNeedsInput {
		outcome := t.State
		sc.Set("outcome", outcome)
	}
	if t.Reason != "" {
		sc.Set("reason", t.Reason)
	}
	if t.Question != "" {
		sc.Set("question", t.Question)
	}
	if t.Summary != "" {
		sc.Set("summary", t.Summary)
	}
	if notes := t.notes(8); len(notes) > 0 {
		sc.Set("notes", jsvalue.StringArray(notes))
	}
	out.Set("structuredContent", sc)
	return out
}
