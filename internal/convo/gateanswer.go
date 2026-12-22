package convo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// A chat may answer a gate of a chat it delegated (internal/delegation decides whether it may). It goes the way of the
// page's card — the agent's hook or channel where one waits, the menu on the screen else — with three differences: it
// names what the gate asked as well as its id, it can only allow once, and the refusal carries its reason.

// ClaudePermissionWait is how long Claude lets its permission hook wait (claude.PermissionHookTimeout).
const ClaudePermissionWait = 24 * time.Hour

// GateAsk is a gate as the one who may answer it is told.
type GateAsk struct {
	ID string
	// Print changes whenever what the gate asks changes: an answer names it, so it lands on nothing else.
	Print string
	State wire.GateState
	// Permission is set for a permission, a plan or a menu; Question for a question.
	Permission *wire.Permission
	Question   *wire.Question
	// Input is the whole call as the agent gave it, nil when only its screen told of it. Why is the reason that came
	// with the ask, "" for none.
	Input json.RawMessage
	Why   string
	// Deadline is when the agent's CLI stops waiting, 0 when it is not known (Unix ms).
	Deadline wire.Ms
	// CanAllow, CanDeny: the menu has a plain «yes, this once» and a «no».
	CanAllow, CanDeny bool
}

// Open says the gate still waits for an answer.
func (g GateAsk) Open() bool { return g.State.K == wire.GateStateOpen }

// GateReply is another chat's answer to a gate.
type GateReply struct {
	GateID, Print string
	Decision      wire.GateDecision
	// Reason goes to the agent with a refusal.
	Reason string
	// Answers are the picks, one for each item of the question.
	Answers []wire.QuestionAnswer
	// By, ByTitle: the chat that answers.
	By, ByTitle string
	OpID        string
}

// GateResult is what came of a GateReply. ReasonTold: the agent got the reason with the refusal itself.
type GateResult struct {
	wire.CmdResult
	ReasonTold bool
}

// Gate is a gate of the conversation: the one with the id, or the one it waits on for "". false when there is none.
func (r *Runtime) Gate(ctx context.Context, chat, id string) (GateAsk, bool) {
	a := r.actor(chat)
	if a == nil {
		return GateAsk{}, false
	}
	type found struct {
		g  GateAsk
		ok bool
	}
	out := make(chan found, 1)
	if r.on(a, func(c *conv, _ time.Time) {
		want := id
		if want == "" && c.rec.Gate != nil {
			want = c.rec.Gate.ID
		}
		if g := c.gates[want]; g != nil {
			out <- found{c.gateAsk(g), true}
			return
		}
		out <- found{}
	}) != nil {
		return GateAsk{}, false
	}
	select {
	case f := <-out:
		return f.g, f.ok
	case <-ctx.Done():
		return GateAsk{}, false
	}
}

// AnswerGate answers a gate for another chat.
func (r *Runtime) AnswerGate(ctx context.Context, chat string, m GateReply) GateResult {
	a := r.actor(chat)
	if a == nil {
		return GateResult{CmdResult: wire.Refused(wire.RefuseNotFound)}
	}
	out := make(chan GateResult, 1)
	if r.on(a, func(c *conv, now time.Time) { out <- c.answerFor(m, now) }) != nil {
		return GateResult{CmdResult: wire.Refused(wire.RefuseInternal)}
	}
	select {
	case res := <-out:
		return res
	case <-ctx.Done():
		return GateResult{CmdResult: wire.Refused(wire.RefuseInternal)}
	}
}

func (c *conv) gateAsk(g *gate) GateAsk {
	out := GateAsk{ID: g.id(), State: *g.state()}
	if g.q != nil {
		q := *g.q
		q.Items = slices.Clone(q.Items)
		out.Question = &q
		out.Print = printOf("question", q.Items)
		return out
	}
	p := *g.p
	p.Options = slices.Clone(p.Options)
	out.Permission = &p
	if g.ask.Tool != "" {
		out.Input = slices.Clone(g.ask.Input)
		var f struct {
			Description string `json:"description"`
		}
		_ = json.Unmarshal(g.ask.Input, &f)
		out.Why = strings.TrimSpace(f.Description)
	}
	out.CanAllow, out.CanDeny = c.onceOption(g) != "", denyOption(g) != ""
	switch {
	case p.State.AutoDenyAt != nil:
		out.Deadline = *p.State.AutoDenyAt
	case g.reply != nil && c.rec.Provider == wire.ProviderClaude:
		out.Deadline = p.AskedAt + wire.Ms(ClaudePermissionWait/time.Millisecond)
	}
	out.Print = printOf(string(p.Kind), p.Tool, p.Command, p.PlanMD, p.Cwd, string(g.ask.Input))
	return out
}

func printOf(parts ...any) string {
	raw, _ := json.Marshal(parts)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:6])
}

// plainYes are the labels of a menu's option that allows the one call and nothing else. A «yes» with more words after it
// («and allow all edits during this session») grants more than was asked, whatever it is.
var plainYes = map[string]bool{"yes": true, "да": true, "allow": true, "allow once": true, "approve": true, "approve once": true,
	"yes, proceed": true, "yes, just this once": true, "yes, allow once": true}

// onceOption is the id of the one option that allows this call only, "" when the menu has none or it cannot be told.
func (c *conv) onceOption(g *gate) string {
	if g.p == nil || g.p.Kind != wire.PermTool {
		return ""
	}
	id := ""
	for _, o := range g.p.Options {
		if o.Scope != wire.ScopeOnce {
			continue
		}
		if g.reply == nil {
			label, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(o.Label)), " (")
			if !plainYes[strings.TrimRight(label, ".")] {
				continue
			}
		}
		if id != "" {
			return ""
		}
		id = o.ID
	}
	return id
}

func denyOption(g *gate) string {
	if g.p == nil || g.p.Kind != wire.PermTool {
		return ""
	}
	for _, o := range g.p.Options {
		if o.Scope == wire.ScopeDeny {
			return o.ID
		}
	}
	return ""
}

func (c *conv) answerFor(m GateReply, now time.Time) GateResult {
	refused := func(code wire.RefuseCode) GateResult { return GateResult{CmdResult: wire.Refused(code)} }
	g, code := c.gateFor(m.GateID)
	if code != "" {
		return refused(code)
	}
	ask := c.gateAsk(g)
	if m.Print == "" || m.Print != ask.Print {
		return refused(wire.RefuseConflict)
	}
	log := &wire.GateAnswer{GateID: g.id(), By: m.By, ByTitle: m.ByTitle, Decision: m.Decision, Reason: clipRunes(m.Reason, wire.GateLogText)}
	if g.q != nil {
		if m.Decision != wire.GatePicked {
			return refused(wire.RefuseUnsupported)
		}
		log.What = clipRunes(questionLine(g.q.Items), wire.GateLogText)
		log.Reason = clipRunes(formatQuestionAnswers(g.q.Items, m.Answers), wire.GateLogText)
		g.by = log
		res := c.answer(m.By, wire.AnswerCmd{OpID: m.OpID, ConversationID: c.rec.ID, QuestionID: g.id(), Answers: m.Answers}, now)
		if res.R == wire.ResultRefused {
			g.by = nil
		}
		return GateResult{CmdResult: res}
	}
	option := ""
	switch m.Decision {
	case wire.GateAllowed:
		option = c.onceOption(g)
	case wire.GateDenied:
		option = denyOption(g)
	}
	if option == "" || g.p.State.Refused != nil {
		return refused(wire.RefuseUnsupported)
	}
	if g.p.Tool != nil {
		log.Tool = *g.p.Tool
	}
	if g.p.Command != nil {
		log.What = clipRunes(*g.p.Command, wire.GateLogText)
	}
	// Only Claude's hook hands the words of a refusal to the agent; the other channels carry a bare «no».
	told := m.Decision == wire.GateDenied && g.reply != nil && c.rec.Provider == wire.ProviderClaude
	g.by = log
	res := c.decide(m.By, wire.DecideCmd{OpID: m.OpID, ConversationID: c.rec.ID, PermissionID: g.id(), OptionID: option}, now)
	if res.R == wire.ResultRefused {
		g.by = nil
	}
	return GateResult{CmdResult: res, ReasonTold: told && res.R != wire.ResultRefused}
}

// declinedBy is the refusal of a parent chat: unlike the person's it does not stop the turn, the agent goes on with
// the reason.
func declinedBy(a wire.GateAnswer) PermissionReply {
	msg := "The chat that delegated this task to you declined this call."
	if a.Reason != "" {
		msg += " Its reason: " + a.Reason
	}
	return PermissionReply{Behavior: "deny", Message: msg + "\nDo not try the same thing another way; go on with the task without it, or ask that chat."}
}

// answeredBy marks a gate's state with the chat that answered it and puts the answer in the log the feed draws; an
// answer that did not take is forgotten.
func (c *conv) answeredBy(g *gate, st *wire.GateState, now time.Time) {
	if g.by == nil || st.K == wire.GateStateAnswering {
		return
	}
	a := *g.by
	g.by = nil
	// A «no» typed into the agent's menu ends its turn, which closes the gate: the answer took all the same.
	ended := st.K == wire.GateStateClosed && g.state().K == wire.GateStateAnswering && st.Reason != wire.ClosedAgentMovedOn
	if st.K != wire.GateStateAnswered && !ended {
		return
	}
	title := a.ByTitle
	if title == "" {
		title = a.By
	}
	if !ended {
		st.ByChat = &title
	}
	a.At = ms(now)
	c.rec.GateLog = append(slices.Clone(c.rec.GateLog), a)
	if n := len(c.rec.GateLog); n > wire.GateLogMax {
		c.rec.GateLog = slices.Clone(c.rec.GateLog[n-wire.GateLogMax:])
	}
	c.touch()
}

func questionLine(items []wire.QuestionItem) string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Question
	}
	return strings.Join(out, " / ")
}

func clipRunes(s string, max int) string {
	rs := []rune(strings.TrimSpace(s))
	if len(rs) <= max {
		return string(rs)
	}
	return string(rs[:max-1]) + "…"
}
