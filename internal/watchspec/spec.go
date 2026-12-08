package watchspec

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Spec is a watcher as the agent describes it in the chat where it is made: what to listen to, when it counts, what
// to check with a cheap model, what to do, how long to live, and how to poll when no event comes.
type Spec struct {
	// Title is what the person reads on the watcher's card: «4 голоса в опросе баскетбола → бронирую зал».
	Title string `json:"title"`
	// Listen picks the events of the bus the watcher sees. Empty with a Poll: the watcher only polls.
	Listen *Select `json:"listen,omitempty"`
	// Steps run for each event that passed Listen and for each poll: they read connections (a deterministic call of a
	// read-only tool), set variables and state, and may decide on their own (fire, skip, done).
	Steps []Step `json:"steps,omitempty"`
	// When is the condition over the event and what the steps gave; empty is true.
	When string `json:"when,omitempty"`
	// Check is a cheap model's yes-or-no question asked after When holds: «это ответ на мой вопрос?».
	Check *Check `json:"check,omitempty"`
	// Dedupe is an expression whose value must differ from the one of the last firing: the watcher fires once per
	// value (the votes went from 3 to 4 once, not on every poll that still sees 4).
	Dedupe string `json:"dedupe,omitempty"`
	// Actions run when the watcher fires, in order.
	Actions []Action `json:"actions"`
	// Until is how long the watcher lives.
	Until Until `json:"until,omitempty"`
	// Poll runs Steps on a schedule: the fallback when the source sends no event, and the way to watch a state.
	Poll *Poll `json:"poll,omitempty"`
	// Pulse is how often the watcher expects an event that passes its keys (1h..30d): longer silence is told to the
	// person once («наблюдатель молчит»), so a dead source or a wrong key does not go unnoticed. Empty: no pulse.
	Pulse string `json:"pulse,omitempty"`
	// State is the watcher's memory at its start; steps change it with set.
	State map[string]any `json:"state,omitempty"`
}

// Select is a composite key of the events a watcher sees. Every non-empty part must hold; a list holds when any of its
// values does. Values are exact, except types ("chat.*") and threads ("tg:-100*"), which take a trailing *.
type Select struct {
	Types       []string `json:"types,omitempty"`
	Sources     []string `json:"sources,omitempty"`
	Connections []string `json:"connections,omitempty"`
	Threads     []string `json:"threads,omitempty"`
	Exts        []string `json:"exts,omitempty"`
	// Actors are who did it (the event's actor, case-insensitive).
	Actors []string `json:"actors,omitempty"`
	// Mine: true takes only what the person did themselves, false only what others did.
	Mine *bool `json:"mine,omitempty"`
	// Facts are equal facts; "*" takes any non-empty value, "a|b" either.
	Facts map[string]string `json:"facts,omitempty"`
	// Keys are the named keys of KeyNames (chat, message, poll, task, reply_to, person…): one value each, or "a|b".
	Keys map[string]string `json:"keys,omitempty"`
	// Where is an expression over the event that must hold too: the escape hatch for what the keys do not name.
	Where string `json:"where,omitempty"`
}

// Step is one step of a watcher's script. Exactly one of Call, Let, Set or If is its kind.
type Step struct {
	// ID names the step: its call's answer is steps.<id>, and Then/Else may jump to it.
	ID string `json:"id,omitempty"`
	// Call reads a connection: a read-only tool of an MCP connection, or a GET of an API connection.
	Call *Call `json:"call,omitempty"`
	// Let sets variables (vars.<name>) to expressions.
	Let map[string]string `json:"let,omitempty"`
	// Set changes the watcher's state (state.<name>), kept between events and polls.
	Set map[string]string `json:"set,omitempty"`
	// If is a condition; Then and Else say what follows: fire, skip, done, next (the default) or a step's id.
	If   string `json:"if,omitempty"`
	Then string `json:"then,omitempty"`
	Else string `json:"else,omitempty"`
	// Optional: a failed call does not fail the script: steps.<id> is {error: "…"}.
	Optional bool `json:"optional,omitempty"`
}

// Call is a deterministic read of a connection. Args are JSON; a string value may hold {{expressions}}.
type Call struct {
	Connection string         `json:"connection"`
	Tool       string         `json:"tool,omitempty"`
	Args       map[string]any `json:"args,omitempty"`
	// Method and Path read an API connection instead of a tool: GET only.
	Method string `json:"method,omitempty"`
	Path   string `json:"path,omitempty"`
}

// The outcomes a step can choose.
const (
	OutcomeFire = "fire" // the condition is met: run the actions (after the model check, when there is one)
	// OutcomeAccept fires without the model check: the deterministic proof is enough (a reply to the very message).
	OutcomeAccept = "accept"
	OutcomeSkip   = "skip" // not this time
	OutcomeDone   = "done" // the watcher has nothing left to wait for: stop it without firing
	OutcomeNext   = "next"
)

// Check is a cheap model's answer to a yes-or-no question about the event.
type Check struct {
	// Model is one of CheckModels (jev, deepseek, haiku, luna); jev by default.
	Model string `json:"model,omitempty"`
	// Question is what the model answers yes or no to: «Это ответ на вопрос владельца о бронировании зала?».
	Question string `json:"question"`
	// Text is a template of what the model reads; the event's content (with the message it replies to) by default.
	Text string `json:"text,omitempty"`
	// Threshold is the p from which the answer is yes; 0.5 by default.
	Threshold float64 `json:"threshold,omitempty"`
	// Confirm is a second cheap model asked when the first says yes: the watcher fires only when both do. For what
	// must not close by mistake («ответили на мой вопрос»).
	Confirm string `json:"confirm,omitempty"`
	// Maybe is the p from which an answer below Threshold is «возможно»: the watcher records it (outcome maybe, its
	// maybe actions run once) and goes on waiting instead of firing or skipping silently. 0: no such band.
	Maybe float64 `json:"maybe,omitempty"`
	// Context is how many earlier messages of the event's thread (0..8) the model sees before the new one: who answers
	// whom, what the talk is about. The hub reads them; without it the model sees the event alone.
	Context int `json:"context,omitempty"`
	// OnMaybe are the actions of a «возможно» (a note on the card: «возможно, ответили»); empty: only recorded.
	OnMaybe []Action `json:"onMaybe,omitempty"`
}

// CheckModels are the cheap models a check may use, by their short names. Only cheap ones: a smart model is never asked
// on every event.
var CheckModels = map[string]string{
	"jev":      "typesafe/jev-1.14",
	"deepseek": "deepseek/deepseek-v4.1-flash-1017",
	"haiku":    "anthropic/claude-haiku-5.5",
	"luna":     "openai/gpt-6-luna",
}

// DefaultCheckModel is the model of a check that names none: Jev, made for cheap yes-or-no decisions.
const DefaultCheckModel = "jev"

// Action is what a watcher does when it fires. Text, Title and string args are templates: {{expression}} is replaced
// by its value.
type Action struct {
	// Kind is one of ActionKinds.
	Kind string `json:"kind"`
	// Text is the message: of the card, the reminder, the prompt of the agent, the task's description, the draft.
	Text  string `json:"text,omitempty"`
	Title string `json:"title,omitempty"`
	// To is where an agent runs: "chat" (the chat the watcher was made in, the default) or "dot" (a hidden run of the
	// hub's assistant); for a draft, who it is for: a Telegram chat (tg:<id>) gets a «Отправить» button that sends the
	// text only when the person presses it, anyone else a draft to copy.
	To string `json:"to,omitempty"`
	// In delays a reminder: "2h", "30m"; empty is now.
	In string `json:"in,omitempty"`
}

// The kinds of actions.
const (
	ActionNotify = "notify" // a card in the feed (the watcher's own card, updated in place)
	ActionRemind = "remind" // a reminder: now, or after In
	ActionCase   = "case"   // update the case the watcher belongs to: a note and its card
	ActionAgent  = "agent"  // run an agent: the chat the watcher was made in, or the hub's assistant
	ActionTask   = "task"   // make a task of the person's (a reminder item of Dot)
	ActionDraft  = "draft"  // prepare a send on the person's behalf: it goes only after their «да»
)

// ActionKinds lists the kinds of actions.
var ActionKinds = []string{ActionNotify, ActionRemind, ActionCase, ActionAgent, ActionTask, ActionDraft}

// Until is a watcher's lifetime: it ends at the first of these.
type Until struct {
	// At is the deadline: RFC 3339 or YYYY-MM-DD (Moscow, end of the day) or Unix milliseconds; after it the watcher
	// expires, and OnExpire runs.
	At string `json:"at,omitempty"`
	// Fires ends the watcher after so many firings; 1 by default (wait for the condition, act, end).
	Fires int `json:"fires,omitempty"`
	// Forever keeps the watcher after any number of firings (a standing rule: every error spike).
	Forever bool `json:"forever,omitempty"`
	// When ends the watcher without firing when it holds on an event or a poll (the poll was closed).
	When string `json:"when,omitempty"`
	// OnExpire are the actions when the deadline comes without the condition: «никто не ответил за 3 дня».
	OnExpire []Action `json:"onExpire,omitempty"`
}

// Poll runs the steps on a schedule.
type Poll struct {
	// Every is the period: from 5m to 24h ("15m", "1h").
	Every string `json:"every"`
	// OnlyIfQuiet polls only when no event of Listen came during the period: the fallback for a source whose events
	// may not come (a poll in Telegram is not always sent as an event).
	OnlyIfQuiet bool `json:"onlyIfQuiet,omitempty"`
}

// Limits of a spec: a watcher stays small however an agent fills it.
const (
	MaxSteps        = 24
	MaxActions      = 6
	MaxTitle        = 200
	MaxText         = 4000
	MinPoll         = 5 * time.Minute
	MaxPoll         = 24 * time.Hour
	MaxFires        = 1000
	MaxListValues   = 32
	MaxStateBytes   = 16 << 10
	MaxCallArgBytes = 8 << 10
)

// ErrSpec is wrapped by every refusal of a spec.
var ErrSpec = errors.New("watchspec: invalid spec")

func specErr(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrSpec, fmt.Sprintf(format, a...))
}

var (
	idRe       = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	typeRe     = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z0-9_*-]+)+$`)
	templateRe = regexp.MustCompile(`\{\{(.*?)\}\}`)
	durationRe = regexp.MustCompile(`^([0-9]+)(m|h|d)$`)
)

// Compiled is a validated spec with its expressions parsed.
type Compiled struct {
	Spec     Spec
	Where    *Expr
	When     *Expr
	Dedupe   *Expr
	UntilIf  *Expr
	Deadline time.Time // zero: none
	Every    time.Duration
	Pulse    time.Duration
	steps    []compiledStep
	tmpl     map[string]*Expr // every {{template}} of actions and args, by its source
}

type compiledStep struct {
	Step
	cond *Expr
	let  map[string]*Expr
	set  map[string]*Expr
}

// ParseDuration reads "15m", "2h", "3d" or a Go duration.
func ParseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if m := durationRe.FindStringSubmatch(s); m != nil {
		var n int
		_, _ = fmt.Sscan(m[1], &n)
		switch m[2] {
		case "m":
			return time.Duration(n) * time.Minute, nil
		case "h":
			return time.Duration(n) * time.Hour, nil
		default:
			return time.Duration(n) * 24 * time.Hour, nil
		}
	}
	return time.ParseDuration(s)
}

// Moscow is the zone of a deadline given as a date.
var Moscow = func() *time.Location {
	if l, err := time.LoadLocation("Europe/Moscow"); err == nil {
		return l
	}
	return time.FixedZone("MSK", 3*3600)
}()

// ParseDeadline reads a deadline: RFC 3339, a date (the end of that day in Moscow), or Unix milliseconds.
func ParseDeadline(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04", s, Moscow); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04", s, Moscow); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, Moscow); err == nil {
		return t.Add(24*time.Hour - time.Second), nil
	}
	var ms int64
	if _, err := fmt.Sscan(s, &ms); err == nil && ms > 1e12 {
		return time.UnixMilli(ms), nil
	}
	return time.Time{}, specErr("until.at %q: RFC 3339, YYYY-MM-DD or Unix milliseconds", s)
}

// Compile validates a spec and parses its expressions. now is when it is made: a deadline in the past is refused.
func Compile(s Spec, now time.Time) (*Compiled, error) {
	c := &Compiled{Spec: s, tmpl: map[string]*Expr{}}
	s.Title = strings.TrimSpace(s.Title)
	if s.Title == "" || len([]rune(s.Title)) > MaxTitle {
		return nil, specErr("title: 1–%d characters", MaxTitle)
	}
	if s.Listen == nil && s.Poll == nil {
		return nil, specErr("a watcher needs listen (events of the bus) or poll (a script on a schedule), or both")
	}
	if s.Listen != nil {
		if err := s.Listen.valid(); err != nil {
			return nil, err
		}
		if s.Listen.Where != "" {
			e, err := Parse(s.Listen.Where)
			if err != nil {
				return nil, specErr("listen.where: %v", err)
			}
			c.Where = e
		}
	}
	if len(s.Steps) > MaxSteps {
		return nil, specErr("at most %d steps", MaxSteps)
	}
	if s.Poll != nil {
		if len(s.Steps) == 0 && s.When == "" {
			return nil, specErr("poll needs steps that read something, or a when")
		}
		d, err := ParseDuration(s.Poll.Every)
		if err != nil || d < MinPoll || d > MaxPoll {
			return nil, specErr("poll.every %q: from %s to %s", s.Poll.Every, MinPoll, MaxPoll)
		}
		if s.Poll.OnlyIfQuiet && s.Listen == nil {
			return nil, specErr("poll.onlyIfQuiet needs listen: quiet of what?")
		}
		c.Every = d
	}
	if s.Pulse != "" {
		d, err := ParseDuration(s.Pulse)
		if err != nil || d < time.Hour || d > 30*24*time.Hour {
			return nil, specErr("pulse %q: from 1h to 30d", s.Pulse)
		}
		if s.Listen == nil {
			return nil, specErr("pulse needs listen: the silence of what?")
		}
		c.Pulse = d
	}
	ids := map[string]bool{}
	for i, st := range s.Steps {
		if st.ID != "" {
			if !idRe.MatchString(st.ID) || slices.Contains([]string{OutcomeFire, OutcomeAccept, OutcomeSkip, OutcomeDone, OutcomeNext}, st.ID) {
				return nil, specErr("step %d: id %q: lowercase letters, digits, _; not an outcome", i+1, st.ID)
			}
			if ids[st.ID] {
				return nil, specErr("step %d: id %q twice", i+1, st.ID)
			}
			ids[st.ID] = true
		}
	}
	for i, st := range s.Steps {
		cs := compiledStep{Step: st}
		kinds := 0
		if st.Call != nil {
			kinds++
			if st.ID == "" {
				return nil, specErr("step %d: a call needs an id: its answer is steps.<id>", i+1)
			}
			if err := c.checkCall(st.Call, fmt.Sprintf("step %d", i+1)); err != nil {
				return nil, err
			}
		}
		if len(st.Let) > 0 {
			kinds++
			cs.let = map[string]*Expr{}
			for k, v := range st.Let {
				if !idRe.MatchString(k) {
					return nil, specErr("step %d: let %q: a lowercase name", i+1, k)
				}
				e, err := Parse(v)
				if err != nil {
					return nil, specErr("step %d: let %s: %v", i+1, k, err)
				}
				cs.let[k] = e
			}
		}
		if len(st.Set) > 0 {
			kinds++
			cs.set = map[string]*Expr{}
			for k, v := range st.Set {
				if !idRe.MatchString(k) {
					return nil, specErr("step %d: set %q: a lowercase name", i+1, k)
				}
				e, err := Parse(v)
				if err != nil {
					return nil, specErr("step %d: set %s: %v", i+1, k, err)
				}
				cs.set[k] = e
			}
		}
		if st.If != "" {
			kinds++
			e, err := Parse(st.If)
			if err != nil {
				return nil, specErr("step %d: if: %v", i+1, err)
			}
			cs.cond = e
			for _, to := range []string{st.Then, st.Else} {
				if to == "" || slices.Contains([]string{OutcomeFire, OutcomeAccept, OutcomeSkip, OutcomeDone, OutcomeNext}, to) {
					continue
				}
				j := slices.IndexFunc(s.Steps, func(x Step) bool { return x.ID == to })
				if j < 0 {
					return nil, specErr("step %d: goes to %q: no such step", i+1, to)
				}
				if j <= i {
					return nil, specErr("step %d: goes back to %q: a script only goes forward", i+1, to)
				}
			}
		} else if st.Then != "" || st.Else != "" {
			return nil, specErr("step %d: then/else without if", i+1)
		}
		if kinds != 1 {
			return nil, specErr("step %d: exactly one of call, let, set, if", i+1)
		}
		c.steps = append(c.steps, cs)
	}
	var err error
	if c.When, err = parseOpt(s.When, "when"); err != nil {
		return nil, err
	}
	if c.Dedupe, err = parseOpt(s.Dedupe, "dedupe"); err != nil {
		return nil, err
	}
	if c.UntilIf, err = parseOpt(s.Until.When, "until.when"); err != nil {
		return nil, err
	}
	if s.Check != nil {
		chk := *s.Check
		c.Spec.Check = &chk
		if strings.TrimSpace(chk.Question) == "" || len(chk.Question) > 1000 {
			return nil, specErr("check.question: 1–1000 bytes")
		}
		chk.Model = strings.ToLower(strings.TrimSpace(chk.Model))
		if chk.Model == "" {
			chk.Model = DefaultCheckModel
		} else if _, ok := CheckModels[chk.Model]; !ok {
			return nil, specErr("check.model %q: only cheap models: jev, deepseek, haiku, luna", s.Check.Model)
		}
		if chk.Threshold < 0 || chk.Threshold >= 1 {
			return nil, specErr("check.threshold: from 0 to 1")
		}
		if chk.Threshold == 0 {
			chk.Threshold = 0.5
		}
		chk.Confirm = strings.ToLower(strings.TrimSpace(chk.Confirm))
		if _, ok := CheckModels[chk.Confirm]; chk.Confirm != "" && !ok {
			return nil, specErr("check.confirm %q: only cheap models: jev, deepseek, haiku, luna", s.Check.Confirm)
		}
		if chk.Maybe < 0 || (chk.Maybe > 0 && chk.Maybe >= chk.Threshold) {
			return nil, specErr("check.maybe: from 0 to below the threshold")
		}
		if chk.Context < 0 || chk.Context > 8 {
			return nil, specErr("check.context: 0 to 8 earlier messages")
		}
		if len(chk.OnMaybe) > MaxActions {
			return nil, specErr("check.onMaybe: at most %d", MaxActions)
		}
		for i, a := range chk.OnMaybe {
			if a.Kind == ActionDraft || a.Kind == ActionAgent {
				return nil, specErr("check.onMaybe %d: a «возможно» only notes (notify, remind, case, task)", i+1)
			}
			if err := c.checkAction(a, fmt.Sprintf("check.onMaybe %d", i+1)); err != nil {
				return nil, err
			}
		}
		if err := c.templates(s.Check.Text, "check.text"); err != nil {
			return nil, err
		}
	}
	if len(s.Actions) == 0 || len(s.Actions) > MaxActions {
		return nil, specErr("actions: 1–%d", MaxActions)
	}
	for i, a := range s.Actions {
		if err := c.checkAction(a, fmt.Sprintf("action %d", i+1)); err != nil {
			return nil, err
		}
	}
	if len(s.Until.OnExpire) > MaxActions {
		return nil, specErr("until.onExpire: at most %d", MaxActions)
	}
	for i, a := range s.Until.OnExpire {
		if err := c.checkAction(a, fmt.Sprintf("until.onExpire %d", i+1)); err != nil {
			return nil, err
		}
	}
	if s.Until.Fires < 0 || s.Until.Fires > MaxFires {
		return nil, specErr("until.fires: 0–%d", MaxFires)
	}
	if s.Until.Forever && s.Until.Fires > 0 {
		return nil, specErr("until: forever or fires, not both")
	}
	if !s.Until.Forever && s.Until.Fires == 0 {
		c.Spec.Until.Fires = 1
	}
	if c.Deadline, err = ParseDeadline(s.Until.At); err != nil {
		return nil, err
	}
	if !c.Deadline.IsZero() && !c.Deadline.After(now) {
		return nil, specErr("until.at %s has passed", s.Until.At)
	}
	if len(s.Until.OnExpire) > 0 && c.Deadline.IsZero() {
		return nil, specErr("until.onExpire needs until.at")
	}
	if s.Until.Forever && c.Deadline.IsZero() && s.Poll != nil && c.Every < 15*time.Minute {
		return nil, specErr("a poll more often than every 15m needs until.at: it should not run forever")
	}
	if raw, _ := json.Marshal(s.State); len(raw) > MaxStateBytes {
		return nil, specErr("state: at most %d bytes", MaxStateBytes)
	}
	c.Spec.Title = s.Title
	return c, nil
}

func parseOpt(src, what string) (*Expr, error) {
	if strings.TrimSpace(src) == "" {
		return nil, nil
	}
	e, err := Parse(src)
	if err != nil {
		return nil, specErr("%s: %v", what, err)
	}
	return e, nil
}

func (c *Compiled) checkCall(call *Call, where string) error {
	if strings.TrimSpace(call.Connection) == "" {
		return specErr("%s: call.connection: the connection's id", where)
	}
	if (call.Tool == "") == (call.Path == "") {
		return specErr("%s: call: a tool or an API path, one of them", where)
	}
	if call.Path != "" {
		if call.Method != "" && !strings.EqualFold(call.Method, "GET") {
			return specErr("%s: call.method: GET only; a watcher reads", where)
		}
		if !strings.HasPrefix(call.Path, "/") {
			return specErr("%s: call.path starts with /", where)
		}
		if err := c.templates(call.Path, where+" path"); err != nil {
			return err
		}
	}
	raw, _ := json.Marshal(call.Args)
	if len(raw) > MaxCallArgBytes {
		return specErr("%s: call.args: at most %d bytes", where, MaxCallArgBytes)
	}
	return c.argTemplates(call.Args, where)
}

func (c *Compiled) argTemplates(v any, where string) error {
	switch x := v.(type) {
	case string:
		return c.templates(x, where+" args")
	case map[string]any:
		for _, y := range x {
			if err := c.argTemplates(y, where); err != nil {
				return err
			}
		}
	case []any:
		for _, y := range x {
			if err := c.argTemplates(y, where); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *Compiled) checkAction(a Action, where string) error {
	if !slices.Contains(ActionKinds, a.Kind) {
		return specErr("%s: kind %q: one of %s", where, a.Kind, strings.Join(ActionKinds, ", "))
	}
	if len(a.Text) > MaxText || len(a.Title) > MaxTitle {
		return specErr("%s: text up to %d bytes, title up to %d", where, MaxText, MaxTitle)
	}
	switch a.Kind {
	case ActionNotify, ActionRemind, ActionCase, ActionTask:
		if strings.TrimSpace(a.Text) == "" && strings.TrimSpace(a.Title) == "" {
			return specErr("%s: %s needs text", where, a.Kind)
		}
	case ActionAgent:
		if strings.TrimSpace(a.Text) == "" {
			return specErr("%s: agent needs text: the prompt", where)
		}
		if a.To != "" && a.To != "chat" && a.To != "dot" {
			return specErr("%s: agent.to: chat or dot", where)
		}
	case ActionDraft:
		if strings.TrimSpace(a.Text) == "" {
			return specErr("%s: draft needs text", where)
		}
	}
	if a.In != "" {
		if a.Kind != ActionRemind {
			return specErr("%s: in is for remind", where)
		}
		if d, err := ParseDuration(a.In); err != nil || d <= 0 || d > 90*24*time.Hour {
			return specErr("%s: in %q: from 1m to 90d", where, a.In)
		}
	}
	for _, t := range []string{a.Text, a.Title, a.To} {
		if err := c.templates(t, where); err != nil {
			return err
		}
	}
	return nil
}

// templates parses the {{expressions}} of a text.
func (c *Compiled) templates(text, where string) error {
	for _, m := range templateRe.FindAllStringSubmatch(text, -1) {
		if _, ok := c.tmpl[m[1]]; ok {
			continue
		}
		e, err := Parse(m[1])
		if err != nil {
			return specErr("%s: {{%s}}: %v", where, m[1], err)
		}
		c.tmpl[m[1]] = e
	}
	return nil
}

// Render fills the {{expressions}} of a text from env; an expression that fails reads as an empty string.
func (c *Compiled) Render(text string, env map[string]any) string {
	return templateRe.ReplaceAllStringFunc(text, func(m string) string {
		src := m[2 : len(m)-2]
		e := c.tmpl[src]
		if e == nil {
			var err error
			if e, err = Parse(src); err != nil {
				return ""
			}
		}
		v, err := e.Eval(env)
		if err != nil {
			return ""
		}
		return Str(v)
	})
}

func (s Select) valid() error {
	n := len(s.Types) + len(s.Sources) + len(s.Connections) + len(s.Threads) + len(s.Exts) + len(s.Actors) + len(s.Facts) + len(s.Keys)
	if n == 0 && s.Mine == nil && s.Where == "" {
		return specErr("listen is empty: name at least a type, a source, a key or where")
	}
	for _, l := range [][]string{s.Types, s.Sources, s.Connections, s.Threads, s.Exts, s.Actors} {
		if len(l) > MaxListValues {
			return specErr("listen: at most %d values in a list", MaxListValues)
		}
	}
	for _, t := range s.Types {
		if !typeRe.MatchString(t) {
			return specErr("listen.types %q: <domain>.<what>, chat.* for every type of a domain", t)
		}
	}
	for k := range s.Keys {
		if !idRe.MatchString(k) {
			return specErr("listen.keys %q: a lowercase name", k)
		}
	}
	return nil
}
