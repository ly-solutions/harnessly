package watchspec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"
)

// Input is one evaluation of a watcher: an event that came, or a poll that is due.
type Input struct {
	// Event is the bus event; nil for a poll.
	Event Event
	// Content is the event's text as the hub could read it (the message, the edit with what it was, the poll with its
	// votes, or what the connection's card expanded): content in expressions.
	Content string
	// State is the watcher's memory (state.*), Fires how many times it fired, LastDedupe the dedupe value of its last
	// firing.
	State      map[string]any
	Fires      int
	LastDedupe string
	Now        time.Time
	// Recent are the earlier messages of the event's thread, oldest first, as «author: text» (recent in expressions):
	// the context of a model check. The hub reads them only for a check with context.
	Recent []string
}

// Caller reads a connection for a step: the hub calls a read-only tool or a GET, a test answers from a table. The
// answer is decoded JSON (or a string).
type Caller func(ctx context.Context, call Call) (any, error)

// Checker asks a cheap model a yes-or-no question about a text and gives p, the probability of yes.
type Checker func(ctx context.Context, model, question, text string) (p float64, err error)

// Deps are what an evaluation may reach outside.
type Deps struct {
	Call  Caller
	Check Checker
}

// Result is what came of an evaluation.
type Result struct {
	// Outcome is fire, skip, done (the watcher ends without firing), expired (the deadline came) or error.
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	// Ends: after this the watcher is over (it fired as many times as it should, it is done, or it expired).
	Ends bool `json:"ends,omitempty"`
	// State is the watcher's memory after the evaluation (saved even when it did not fire).
	State map[string]any `json:"state,omitempty"`
	// Dedupe is the dedupe value of this firing.
	Dedupe string `json:"dedupe,omitempty"`
	// Actions are the actions to run, their templates filled.
	Actions []Action `json:"actions,omitempty"`
	// P is the model check's p when one was asked.
	P     *float64 `json:"p,omitempty"`
	P2    *float64 `json:"p2,omitempty"` // the confirming model's p
	Model string   `json:"model,omitempty"`
	// Err is why the script failed: the watcher goes to the chat that made it, to be fixed.
	Err   *ScriptError `json:"error,omitempty"`
	Trace []string     `json:"trace,omitempty"`
}

// The outcomes of an evaluation besides a step's.
const (
	OutcomeExpired = "expired"
	OutcomeError   = "error"
	// OutcomeMaybe: the model was not sure enough to fire and not sure it is no: recorded, the watcher waits on.
	OutcomeMaybe = "maybe"
	// OutcomeOutage: the machine a watcher reads through has not answered for long; it is tried again by itself.
	OutcomeOutage = "outage"
)

// The causes of a failed call or check that are not the script's: the same script may work in a minute.
var (
	ErrOffline  = errors.New("the machine is offline")
	ErrNoAnswer = errors.New("the machine did not answer")
)

// MaybeNoted is the key of a watcher's state that says its «возможно» was already noted.
const MaybeNoted = "_maybe_noted"

// ScriptError is a failure of a watcher's script: which step, what kind, and what it said.
type ScriptError struct {
	Step    int    `json:"step,omitempty"` // 1-based; 0 is not a step (when, check, dedupe)
	StepID  string `json:"stepId,omitempty"`
	Kind    string `json:"kind"` // call, expr, check
	Message string `json:"message"`
	// Cause is what the caller or the checker returned, for errors.Is.
	Cause error `json:"-"`
}

func (e *ScriptError) Unwrap() error { return e.Cause }

func (e *ScriptError) Error() string {
	where := e.Kind
	if e.Step > 0 {
		where = fmt.Sprintf("step %d", e.Step)
		if e.StepID != "" {
			where += " (" + e.StepID + ")"
		}
		where += " " + e.Kind
	}
	return where + ": " + e.Message
}

// maxStepRuns bounds the steps one evaluation runs (a script only goes forward, so this is its length).
const maxStepRuns = 64

// Env is the environment of expressions for an input: event (and its fields by their bare names), content, facts,
// state, vars, steps, now (Unix ms), fires.
func Env(in Input) map[string]any {
	env := map[string]any{
		"content": in.Content,
		"recent":  toAnyList(in.Recent),
		"state":   cloneMap(in.State),
		"vars":    map[string]any{},
		"steps":   map[string]any{},
		"now":     float64(in.Now.UnixMilli()),
		"fires":   float64(in.Fires),
		"poll":    in.Event == nil,
	}
	if in.Event != nil {
		env["event"] = in.Event
		f := map[string]any{}
		for k, v := range factsOf(in.Event) {
			f[k] = v
		}
		env["facts"] = f
	} else {
		env["event"] = map[string]any{}
		env["facts"] = map[string]any{}
	}
	return env
}

func cloneMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return maps.Clone(m)
	}
	var out map[string]any
	if json.Unmarshal(raw, &out) != nil {
		return maps.Clone(m)
	}
	return out
}

// Run evaluates a compiled watcher for one input. It never panics on what the spec or the event hold: a failure of the
// script is the error outcome with Err.
func Run(ctx context.Context, c *Compiled, in Input, d Deps) Result {
	env := Env(in)
	res := Result{State: env["state"].(map[string]any)}
	if !c.Deadline.IsZero() && !in.Now.Before(c.Deadline) {
		res.Outcome, res.Ends, res.Reason = OutcomeExpired, true, "срок вышел "+c.Deadline.In(Moscow).Format("02.01 15:04")
		res.Actions = c.render(c.Spec.Until.OnExpire, env)
		return res
	}
	if in.Event != nil {
		if c.Spec.Listen == nil {
			res.Outcome, res.Reason = OutcomeSkip, "наблюдатель только опрашивает"
			return res
		}
		if !c.Spec.Listen.Match(in.Event, c.Where, env) {
			res.Outcome, res.Reason = OutcomeSkip, "событие не подходит под ключи"
			return res
		}
	}
	decided := ""
	runs := 0
	for i := 0; i < len(c.steps); i++ {
		if err := ctx.Err(); err != nil {
			return res.fail(&ScriptError{Step: i + 1, Kind: "call", Message: err.Error(), Cause: err})
		}
		runs++
		if runs > maxStepRuns {
			return res.fail(&ScriptError{Step: i + 1, Kind: "expr", Message: "too many steps"})
		}
		st := c.steps[i]
		steps := env["steps"].(map[string]any)
		switch {
		case st.Call != nil:
			call, err := c.renderCall(*st.Call, env)
			if err != nil {
				return res.fail(&ScriptError{Step: i + 1, StepID: st.ID, Kind: "expr", Message: err.Error()})
			}
			if d.Call == nil {
				return res.fail(&ScriptError{Step: i + 1, StepID: st.ID, Kind: "call", Message: "connections are not reachable here"})
			}
			out, err := d.Call(ctx, call)
			if err != nil {
				if !st.Optional {
					return res.fail(&ScriptError{Step: i + 1, StepID: st.ID, Kind: "call", Message: clipText(err.Error(), 500), Cause: err})
				}
				out = map[string]any{"error": clipText(err.Error(), 500)}
			}
			steps[st.ID] = normalize(out)
			res.Trace = append(res.Trace, fmt.Sprintf("%d %s: %s", i+1, st.ID, callName(call)))
		case st.let != nil:
			vars := env["vars"].(map[string]any)
			for _, k := range sortedKeys(st.let) {
				v, err := st.let[k].Eval(env)
				if err != nil {
					return res.fail(&ScriptError{Step: i + 1, StepID: st.ID, Kind: "expr", Message: "let " + k + ": " + err.Error()})
				}
				vars[k] = v
			}
		case st.set != nil:
			state := env["state"].(map[string]any)
			next := map[string]any{}
			for _, k := range sortedKeys(st.set) {
				v, err := st.set[k].Eval(env)
				if err != nil {
					return res.fail(&ScriptError{Step: i + 1, StepID: st.ID, Kind: "expr", Message: "set " + k + ": " + err.Error()})
				}
				next[k] = v
			}
			maps.Copy(state, next)
			if raw, _ := json.Marshal(state); len(raw) > MaxStateBytes {
				return res.fail(&ScriptError{Step: i + 1, StepID: st.ID, Kind: "expr", Message: "state is too big"})
			}
		case st.cond != nil:
			ok, err := st.cond.Bool(env)
			if err != nil {
				return res.fail(&ScriptError{Step: i + 1, StepID: st.ID, Kind: "expr", Message: "if: " + err.Error()})
			}
			to := st.Else
			if ok {
				to = st.Then
			}
			res.Trace = append(res.Trace, fmt.Sprintf("%d if %v → %s", i+1, ok, orNext(to)))
			switch to {
			case "", OutcomeNext:
			case OutcomeFire, OutcomeAccept, OutcomeSkip, OutcomeDone:
				decided = to
			default:
				j := c.stepIndex(to)
				i = j - 1 // the loop's i++ lands on it
			}
		}
		if decided != "" {
			break
		}
	}
	switch decided {
	case OutcomeSkip:
		res.Outcome, res.Reason = OutcomeSkip, "скрипт: не сейчас"
		return res
	case OutcomeDone:
		res.Outcome, res.Ends, res.Reason = OutcomeDone, true, "скрипт: ждать больше нечего"
		return res
	}
	if c.UntilIf != nil {
		ok, err := c.UntilIf.Bool(env)
		if err != nil {
			return res.fail(&ScriptError{Kind: "expr", Message: "until.when: " + err.Error()})
		}
		if ok {
			res.Outcome, res.Ends, res.Reason = OutcomeDone, true, "until.when: "+c.UntilIf.String()
			return res
		}
	}
	if decided != OutcomeFire && decided != OutcomeAccept && c.When != nil {
		ok, err := c.When.Bool(env)
		if err != nil {
			return res.fail(&ScriptError{Kind: "expr", Message: "when: " + err.Error()})
		}
		if !ok {
			res.Outcome, res.Reason = OutcomeSkip, "условие не выполнено: "+clipText(c.When.String(), 200)
			return res
		}
	}
	if c.Dedupe != nil {
		v, err := c.Dedupe.Eval(env)
		if err != nil {
			return res.fail(&ScriptError{Kind: "expr", Message: "dedupe: " + err.Error()})
		}
		res.Dedupe = clipText(Str(v), 200)
		if res.Dedupe == in.LastDedupe && in.Fires > 0 {
			res.Outcome, res.Reason = OutcomeSkip, "уже срабатывал на «"+res.Dedupe+"»"
			return res
		}
	}
	if chk := c.Spec.Check; chk != nil && decided != OutcomeAccept {
		text := in.Content
		if chk.Text != "" {
			text = c.Render(chk.Text, env)
		}
		if strings.TrimSpace(text) == "" {
			raw, _ := json.Marshal(in.Event)
			text = string(raw)
		}
		if d.Check == nil {
			return res.fail(&ScriptError{Kind: "check", Message: "models are not reachable here"})
		}
		question := c.Render(chk.Question, env)
		if chk.Context > 0 && len(in.Recent) > 0 {
			recent := in.Recent
			if len(recent) > chk.Context {
				recent = recent[len(recent)-chk.Context:]
			}
			text = "Сообщения чата перед этим (контекст):\n- " + strings.Join(recent, "\n- ") + "\n\nНовое сообщение: " + text
		}
		text = clipText(text, 6000)
		p, err := d.Check(ctx, CheckModels[chk.Model], question, text)
		if err != nil {
			return res.fail(&ScriptError{Kind: "check", Message: clipText(err.Error(), 300), Cause: err})
		}
		p1 := p
		res.P, res.Model = &p1, chk.Model
		disagree := false
		env["check"] = map[string]any{"p": p, "model": chk.Model}
		if p >= chk.Threshold && chk.Confirm != "" {
			p2, err := d.Check(ctx, CheckModels[chk.Confirm], question, text)
			if err != nil {
				return res.fail(&ScriptError{Kind: "check", Message: "confirm: " + clipText(err.Error(), 300), Cause: err})
			}
			res.P2 = &p2
			env["check"] = map[string]any{"p": p, "model": chk.Model, "p2": p2, "confirm": chk.Confirm}
			if p2 < chk.Threshold {
				// The two disagree: not a firing; a «возможно» when the watcher has that band.
				disagree = true
				p = min(p, p2)
			}
		}
		if p < chk.Threshold {
			if chk.Maybe > 0 && (p >= chk.Maybe || disagree) {
				res.Outcome, res.Reason = OutcomeMaybe, fmt.Sprintf("модель %s: возможно (p=%.2f)", chk.Model, p)
				// Its notes once: a «возможно» is not repeated on every next message; the watcher waits on.
				if noted, _ := res.State[MaybeNoted].(bool); !noted {
					res.Actions = c.render(chk.OnMaybe, env)
					if res.State == nil {
						res.State = map[string]any{}
					}
					res.State[MaybeNoted] = true
				}
				return res
			}
			res.Outcome, res.Reason = OutcomeSkip, fmt.Sprintf("модель %s: нет (p=%.2f)", chk.Model, p)
			return res
		}
	}
	res.Outcome = OutcomeFire
	res.Reason = "условие выполнено"
	if decided == OutcomeFire || decided == OutcomeAccept {
		res.Reason = "скрипт: сработал"
	}
	if res.P != nil {
		res.Reason += fmt.Sprintf(" · модель %s: да (p=%.2f)", res.Model, *res.P)
	}
	fires := in.Fires + 1
	res.Ends = !c.Spec.Until.Forever && fires >= c.Spec.Until.Fires
	env["fires"] = float64(fires)
	res.Actions = c.render(c.Spec.Actions, env)
	return res
}

func (r Result) fail(err *ScriptError) Result {
	r.Outcome, r.Err, r.Reason = OutcomeError, err, err.Error()
	return r
}

func orNext(s string) string {
	if s == "" {
		return OutcomeNext
	}
	return s
}

func (c *Compiled) stepIndex(id string) int {
	for i, s := range c.steps {
		if s.ID == id {
			return i
		}
	}
	return len(c.steps)
}

func (c *Compiled) render(actions []Action, env map[string]any) []Action {
	out := make([]Action, 0, len(actions))
	for _, a := range actions {
		r := a
		r.Text = clipText(c.Render(a.Text, env), MaxText)
		r.Title = clipText(c.Render(a.Title, env), MaxTitle)
		r.To = c.Render(a.To, env)
		out = append(out, r)
	}
	return out
}

// renderCall fills a call's templates. A string that is only {{expr}} takes the expression's value with its type
// (a number stays a number).
func (c *Compiled) renderCall(call Call, env map[string]any) (Call, error) {
	out := call
	out.Path = c.Render(call.Path, env)
	if call.Args != nil {
		v, err := c.renderArg(call.Args, env)
		if err != nil {
			return out, err
		}
		out.Args = v.(map[string]any)
	}
	return out, nil
}

func (c *Compiled) renderArg(v any, env map[string]any) (any, error) {
	switch x := v.(type) {
	case string:
		if m := templateRe.FindStringSubmatch(x); m != nil && m[0] == x {
			e := c.tmpl[m[1]]
			if e == nil {
				var err error
				if e, err = Parse(m[1]); err != nil {
					return nil, err
				}
			}
			return e.Eval(env)
		}
		return c.Render(x, env), nil
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, y := range x {
			r, err := c.renderArg(y, env)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", k, err)
			}
			out[k] = r
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, y := range x {
			r, err := c.renderArg(y, env)
			if err != nil {
				return nil, err
			}
			out[i] = r
		}
		return out, nil
	}
	return v, nil
}

func callName(c Call) string {
	if c.Tool != "" {
		return c.Connection + "." + c.Tool
	}
	return c.Connection + " GET " + c.Path
}

// Normalize is normalize for the hub's expansions of events.
func Normalize(v any) any { return normalize(v) }

// RenderText fills the {{expressions}} of a text from env, without a compiled spec.
func RenderText(text string, env map[string]any) string { return (&Compiled{}).Render(text, env) }

// normalize makes a call's answer the values expressions read: JSON's numbers as float64, maps and lists as they
// are; a JSON text inside an MCP answer ({content: [{type: text, text: "{…}"}]}) is decoded too, and
// structuredContent is preferred.
func normalize(v any) any {
	switch x := v.(type) {
	case json.RawMessage:
		var out any
		if json.Unmarshal(x, &out) != nil {
			return string(x)
		}
		return normalize(out)
	case []byte:
		return normalize(json.RawMessage(x))
	case map[string]any:
		if sc, ok := x["structuredContent"]; ok && sc != nil {
			return sc
		}
		if content, ok := x["content"].([]any); ok && len(content) == 1 {
			if part, ok := content[0].(map[string]any); ok && part["type"] == "text" {
				text := Str(part["text"])
				var out any
				if json.Unmarshal([]byte(text), &out) == nil {
					return out
				}
				return text
			}
		}
		return x
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if json.Unmarshal(raw, &out) != nil {
		return v
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func clipText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// IsSpecError says whether err is a refusal of a spec or an expression.
func IsSpecError(err error) bool { return errors.Is(err, ErrSpec) || errors.Is(err, ErrExpr) }

// Summary is a one-line description of a compiled watcher for its card: what it listens to and what it does.
func (c *Compiled) Summary() string {
	var parts []string
	if l := c.Spec.Listen; l != nil {
		var keys []string
		keys = append(keys, l.Types...)
		keys = append(keys, l.Sources...)
		keys = append(keys, l.Threads...)
		for _, k := range sortedKeys(l.Keys) {
			keys = append(keys, k+"="+l.Keys[k])
		}
		parts = append(parts, "слушаю "+strings.Join(keys, " "))
	}
	if c.Every > 0 {
		parts = append(parts, "опрос раз в "+c.Spec.Poll.Every)
	}
	if c.When != nil {
		parts = append(parts, "когда "+clipText(c.When.String(), 120))
	}
	if c.Spec.Check != nil {
		parts = append(parts, "проверка "+c.Spec.Check.Model)
	}
	if !c.Deadline.IsZero() {
		parts = append(parts, "до "+c.Deadline.In(Moscow).Format("02.01 15:04"))
	}
	return strings.Join(parts, " · ")
}

func toAnyList(xs []string) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}
