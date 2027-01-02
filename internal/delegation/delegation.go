// Package delegation lets an agent hand work to another agent the person sees: a new conversation of the machine — any
// provider, any model — nested under the one that delegated it. The delegating agent reads it, writes to it and waits
// for it through the runtime's MCP server (tools.go); the conversation is an ordinary chat the person can open, watch
// and take over at any moment.
//
// Who calls is never taken from the call: the runtime finds the conversation whose agent holds the connection
// (cmd/runtime). What an agent may touch is the chats it delegated and theirs, unless the person let agents write to
// any chat. A delegated chat may delegate in turn, MaxDepth levels down, and each conversation at most the person's
// number of chats at a time.
package delegation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/chatrole"
	"github.com/ly-solutions/harnessly/internal/convo"
	"github.com/ly-solutions/harnessly/internal/peers"
	"github.com/ly-solutions/harnessly/internal/timescale"
	"github.com/ly-solutions/harnessly/internal/wire"
)

const (
	// MaxDepth is how deep delegation goes: a chat the person started (0) delegates (1), which delegates (2), no more.
	MaxDepth = 2
	// MaxWakes is how many times a delegated chat wakes its parent: a pair of agents that keep handing each other
	// work stops waking at last, and the person sees why.
	MaxWakes = 20
	// Device is the device the delegated chats' commands come from.
	Device = "agent"
	// MaxNudges is how many times a delegated chat that ended a turn on a pause (or was cut short) is told to go on
	// before its parent is told it stopped without an answer.
	MaxNudges = 3
	// HoldMax is how long a chat that ended a turn with background work still running keeps its parent from being
	// woken: the work wakes the agent itself when it ends.
	HoldMax = 30 * time.Minute
	// EndedGrace is how long a delegated chat must have been gone in the middle of a turn before the platform tells it
	// to go on: the runtime's own continue after a restart (RestartResumeAfter) comes first.
	EndedGrace = 90 * time.Second
	// PromptMax is the longest task or message, in characters.
	PromptMax = 100_000
)

// Conversations is what the service needs of the machine's conversations (convo.Runtime).
type Conversations interface {
	Record(id string) (wire.Conversation, bool)
	Conversations(ctx context.Context) (wire.ConvsSnapshot, error)
	Conversation(ctx context.Context, id string) (wire.ConvSnapshot, error)
	// EntriesBefore is a page of the chat: at most limit entries before one ("" from its end), every step of a turn among
	// them, and whether there are more before those. convo.ErrNotFound when the chat has no such entry.
	EntriesBefore(ctx context.Context, id, beforeEntryID string, limit int) (entries []wire.Entry, more bool, err error)
	Do(ctx context.Context, device string, cmd wire.Command) wire.CmdResult
	DeliverPeer(ctx context.Context, convID, clientID, text string, steer bool) wire.CmdResult
	DeliverPeerAtOnce(ctx context.Context, convID, clientID, text string) wire.CmdResult
	PeerOutcome(ctx context.Context, convID, clientID string, wait time.Duration) convo.PeerOutcome
	Gate(ctx context.Context, convID, gateID string) (convo.GateAsk, bool)
	AnswerGate(ctx context.Context, convID string, m convo.GateReply) convo.GateResult
}

// Deliver is when the sender of a message wants the other agent to have it.
type Deliver string

const (
	// DeliverDefault: as the person's setting says (wire.DelegationSettings.Delivery): into the running turn at the
	// agent's next step, unless they chose «after the turn».
	DeliverDefault Deliver = ""
	// DeliverNow: at once — into the running turn, and the tool that runs is handed to the background for it.
	DeliverNow Deliver = "now"
	// DeliverQueue: when the turn ends, as the head of the queue.
	DeliverQueue Deliver = "queue"
	// DeliverInterrupt: the running turn is cut (Escape: the command the agent runs is stopped, not handed to the
	// background) and the message starts the next turn. For a stop that must hold at once.
	DeliverInterrupt Deliver = "interrupt"
	// deliverStep: into the running turn whatever the setting says. Not a value of the tools: the runtime uses it for
	// a child's question, which nobody answers while it waits for the parent's turn to end.
	deliverStep Deliver = "step"
)

// SentWait is how long a send waits to learn where its message went (it is typed a moment after it is queued).
const SentWait = 6 * time.Second

// Sent is a message that was taken and where it stands.
type Sent struct {
	To wire.Conversation
	// How is what the sender asked for.
	How Deliver
	convo.PeerOutcome
}

// Service is the delegation of one runtime.
type Service struct {
	fullMu      sync.Mutex
	fullPending map[string]int // parent → delegations with full_context starting now

	Convs Conversations
	// CentralRead reads the owner's synchronised history from the hub. It is only used when the id is not a local chat.
	CentralRead func(ctx context.Context, id, before string, limit int) (string, error)
	// Settings are the person's limits, read at every call.
	Settings func() wire.DelegationSettings
	// Models are the models an agent CLI takes here; nil trusts any id.
	Models func(p wire.Provider) []wire.AgentModel
	// Profiles are the backend profiles of an agent CLI (Kimi, GLM, a provider the person added) with their models, those
	// that cannot be used now included (Profile.Blocked); nil knows none (GitHub #109).
	Profiles func(p wire.Provider) []Profile
	// Account is why a chat cannot start on the CLI's own account now (not installed, signed out), or with profile on one
	// of its profiles, which need the CLI and not its sign-in; "" when it can, nil always can.
	Account func(p wire.Provider, profile bool) string
	// LimitReset is when the used-up limit of the CLI's own account resets; the zero time when it is not used up.
	LimitReset func(p wire.Provider) time.Time
	// Reach asks the provider behind a profile whether it takes requests, without a paid one: why not, or "". nil asks
	// nobody.
	Reach func(ctx context.Context, profile string) string
	// DefaultMix is the person's standing mix for a chat at the top that has none of its own; nil for none. SetDefaultMix
	// asks the person to make mix (nil: none) that default and answers what became of it, in words for the agent.
	DefaultMix    func(top wire.Conversation) Mix
	SetDefaultMix func(ctx context.Context, conv string, mix Mix) (string, error)
	// AnsweredBy is the model a chat's agent last answered with, as its transcript names it; "" when it does not say.
	AnsweredBy func(ctx context.Context, conv string) string
	// Self is this machine and its owner, as the envelopes of the messages between the agents name them.
	Self peers.Sender
	Book *Book
	Now  func() time.Time
	// Poll is how often a wait looks at the chat; 0 is half a second.
	Poll time.Duration
	// Log hears the wake-ups that could not go; nil hears nothing.
	Log func(msg string, kv ...any)
	// Check runs a task's check command (tasks.go); nil runs it with sh in the folder.
	Check CheckRunner
	// Roles marks a chat's agent with its role (roles.go); nil marks nothing (the roles are then words only).
	Roles RoleMarker
	// Permission is the permission mode a chat runs in, its own or the machine's default. A task's check is a command
	// the runtime runs, so only chats that run without asking may set or trigger one; nil takes every chat for asking.
	Permission func(conv string) wire.PermissionMode
	// MCPRead tells an MCP call that only reads by its name and arguments (mcpconn.ReadOnlyNamedCall): any other waits
	// for the person when its card stands in a delegated chat (gates.go). nil knows none.
	MCPRead func(tool string, args json.RawMessage) bool

	pace   pace
	boards boards
}

// Refusal is a call the service did not do, in words for the agent.
type Refusal struct {
	Code string
	Msg  string
}

func (r *Refusal) Error() string { return r.Code + ": " + r.Msg }

// asRefusal is err as a refusal of the service; false for any other error.
func asRefusal(err error) (*Refusal, bool) {
	var r *Refusal
	ok := errors.As(err, &r)
	return r, ok
}

func refuse(code, format string, a ...any) error {
	return &Refusal{Code: code, Msg: fmt.Sprintf(format, a...)}
}

// isRefusal says err is a refusal with the code.
func isRefusal(err error, code string) bool {
	var r *Refusal
	return errors.As(err, &r) && r.Code == code
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) settings() wire.DelegationSettings {
	if s.Settings == nil {
		return wire.DefaultDelegation
	}
	return s.Settings()
}

func (s *Service) caller(id string) (wire.Conversation, error) {
	if id == "" {
		return wire.Conversation{}, refuse("unknown-caller", "this agent does not run in a chat of the machine, so it cannot delegate")
	}
	rec, ok := s.Convs.Record(id)
	if !ok {
		return wire.Conversation{}, refuse("unknown-caller", "the chat of this agent is not known to the machine")
	}
	return rec, nil
}

// depth is how many parents the chat has (0 for one the person started); a broken chain ends where the parent is gone.
func (s *Service) depth(rec wire.Conversation) int {
	d := 0
	for rec.ParentID != nil && d <= MaxDepth {
		parent, ok := s.Convs.Record(*rec.ParentID)
		if !ok {
			break
		}
		rec, d = parent, d+1
	}
	return d
}

// Lean tells whether the chat id starts with less context (claude.LeanSettings): a delegated chat does, unless its
// parent asked for the whole one (full_context). A chat that is not delegated starts as ever.
func (s *Service) Lean(id string) bool {
	rec, ok := s.Convs.Record(id)
	if !ok || rec.ParentID == nil {
		return false
	}
	if p, ok := s.Book.Get(id); ok && p.Full {
		return false
	}
	s.fullMu.Lock()
	defer s.fullMu.Unlock()
	return s.fullPending[*rec.ParentID] == 0
}

func (s *Service) fullStarts(parent string, d int) {
	s.fullMu.Lock()
	defer s.fullMu.Unlock()
	if s.fullPending == nil {
		s.fullPending = map[string]int{}
	}
	if s.fullPending[parent] += d; s.fullPending[parent] <= 0 {
		delete(s.fullPending, parent)
	}
}

// descends tells whether id is a chat the caller delegated, or one of theirs.
func (s *Service) descends(id, caller string) bool {
	for range MaxDepth + 1 {
		rec, ok := s.Convs.Record(id)
		if !ok || rec.ParentID == nil {
			return false
		}
		if *rec.ParentID == caller {
			return true
		}
		id = *rec.ParentID
	}
	return false
}

// target is a chat the caller may read, write to and wait for.
func (s *Service) target(caller wire.Conversation, id string) (wire.Conversation, error) {
	rec, ok := s.Convs.Record(id)
	if !ok && id == ParentAlias {
		return wire.Conversation{}, refuse("not-allowed", "this chat was not delegated, so it has no parent")
	}
	if !ok {
		return wire.Conversation{}, refuse("not-found", "no chat %s on this machine", id)
	}
	if id == caller.ID {
		return wire.Conversation{}, refuse("not-allowed", "that is this agent's own chat")
	}
	if !s.descends(id, caller.ID) && !s.settings().AnyChat {
		return wire.Conversation{}, refuse("not-allowed", "chat %s was not delegated by this agent, nor is it this chat's parent or a chat delegated beside it; the person has not let agents write to other chats", id)
	}
	return rec, nil
}

// readable is a chat the caller may read: any chat of this machine (GitHub #86), its own included, for one that another
// agent worked in before it is told to read what was done there. Reading needs no delegation: the person sees every
// chat of the machine in the sidebar, and the agent runs as the same user as the transcripts on its disk, so a read
// gives the agent nothing the person has not. Writing and waiting stay with target.
func (s *Service) readable(caller wire.Conversation, id string) (wire.Conversation, error) {
	if id == ParentAlias {
		if caller.ParentID == nil {
			return wire.Conversation{}, refuse("not-allowed", "this chat was not delegated, so it has no parent")
		}
		id = *caller.ParentID
	}
	rec, ok := s.Convs.Record(id)
	if !ok {
		return wire.Conversation{}, refuse("not-found", "no chat %s on this machine", id)
	}
	return rec, nil
}

// children are the chats the caller delegated that are still there, oldest first.
func (s *Service) children(ctx context.Context, caller string) ([]wire.Conversation, error) {
	snap, err := s.Convs.Conversations(ctx)
	if err != nil {
		return nil, err
	}
	var out []wire.Conversation
	for _, c := range snap.Conversations {
		if c.ParentID != nil && *c.ParentID == caller {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b wire.Conversation) int { return int(a.CreatedAt - b.CreatedAt) })
	return out, nil
}

// Task is a piece of work to delegate.
type Task struct {
	// Provider is the agent CLI; "" is the one of the model or the profile named, else of the chat's standing choice, else
	// the caller's own.
	Provider wire.Provider
	// Entry picks an entry of the chat's standing mix (mix.go) by its number or its words; For is, in a task that sets one,
	// what the person wants the model for.
	Entry, For string
	// Model is a model by its id or the way a person says it (models.go); "" is the chat's standing choice, else the
	// machine's default. Effort is "" for the model's own.
	Model string
	// Profile is a backend profile of the provider (Kimi, GLM, …) the chat runs on, Model being one of its models (""
	// is its first); OwnAccount keeps to the CLI's own account; "" is wherever the model is (GitHub #109).
	Profile string
	Effort  wire.Effort
	Prompt  string
	// Cwd is the folder the agent starts in; "" is the caller's.
	Cwd   string
	Title string
	// Notify wakes the caller with the result when the chat finishes a turn.
	Notify bool
	// Test makes the chat a test chat: the sidebar leaves it out.
	Test bool
	// PlanFirst holds the chat to planning until its parent approves the plan.
	PlanFirst bool
	// FullContext starts the chat with the person's whole context instead of a lean start (Service.Lean).
	FullContext bool
}

// Delegate starts a chat with the task, under the caller.
func (s *Service) Delegate(ctx context.Context, callerID string, t Task) (wire.Conversation, error) {
	rec, _, err := s.DelegateNoted(ctx, callerID, t)
	return rec, err
}

// DelegateNoted is Delegate with what the caller should hear about the model the chat got: how a loose name was read,
// that the chat's standing choice was used, that its plan's limit is used up.
func (s *Service) DelegateNoted(ctx context.Context, callerID string, t Task) (wire.Conversation, []string, error) {
	caller, err := s.caller(callerID)
	if err != nil {
		return wire.Conversation{}, nil, err
	}
	prompt := strings.TrimSpace(t.Prompt)
	if prompt == "" || len([]rune(prompt)) > PromptMax {
		return wire.Conversation{}, nil, refuse("bad-request", "prompt: 1 to %d characters", PromptMax)
	}
	if s.depth(caller)+1 > MaxDepth {
		return wire.Conversation{}, nil, refuse("too-deep", "this chat was itself delegated %d levels down; a delegated chat cannot delegate further", MaxDepth)
	}
	kids, err := s.children(ctx, caller.ID)
	if err != nil {
		return wire.Conversation{}, nil, refuse("unavailable", "the machine's chats did not answer: %v", err)
	}
	if limit := s.settings().MaxChildren; len(kids) >= limit {
		return wire.Conversation{}, nil, refuse("too-many", "this chat already has %d delegated chats (the person's limit is %d); finish with one and delete it (harnessly chat delete ID), or ask the person", len(kids), limit)
	}
	choice, note, err := s.choose(t, caller)
	if err != nil {
		return wire.Conversation{}, nil, err
	}
	var notes []string
	if note != "" {
		notes = append(notes, note)
	}
	if note := s.limitNote(choice); note != "" {
		notes = append(notes, note)
	}
	model := choice.wire()
	// Delegated subchats always run autonomously (bypass/auto permission mode) so they do not stall on prompts.
	// When model is nil, the runtime's defaultPermissionOf already yields PermissionBypass for every provider.
	if model != nil && model.Permission == "" {
		m := *model
		m.Permission = wire.PermissionBypass
		model = &m
	}
	key := peers.NewID()
	rules := Rules + TeamRules
	if t.PlanFirst {
		rules += PlanRules
	}
	cmd := wire.ConversationCreateCmd{OpID: "delegate-" + key, Provider: choice.Provider, Model: model, Profile: choice.Profile, ParentID: caller.ID,
		Title: strings.TrimSpace(t.Title), Test: t.Test, First: &wire.FirstMessage{ClientID: "delegate-" + key, Text: prompt + rules, AttachmentIDs: []string{}}}
	if title := []rune(cmd.Title); len(title) > wire.RefTitleMax {
		cmd.Title = string(title[:wire.RefTitleMax])
	}
	cwd := strings.TrimSpace(t.Cwd)
	if cwd != "" && cwd != caller.Cwd {
		if cwd, err = s.folder(ctx, caller, cwd); err != nil {
			return wire.Conversation{}, nil, err
		}
	}
	switch {
	case cwd != "" && cwd != caller.Cwd:
		cmd.Cwd = cwd
	case caller.ProjectID != nil:
		cmd.ProjectID = *caller.ProjectID
	default:
		cmd.Cwd = caller.Cwd
	}
	if note, err = s.reach(ctx, choice); err != nil {
		if mix, i, ok, _ := s.fromMix(t, caller); ok {
			err = s.entryRefused(mix, i, err)
		}
		return wire.Conversation{}, nil, err
	} else if note != "" {
		notes = append(notes, note)
	}
	asked := s.now().UnixMilli()
	if t.FullContext {
		// The agent may start before the book has the chat: until then, a start under this parent is a full one.
		s.fullStarts(caller.ID, 1)
		defer s.fullStarts(caller.ID, -1)
	}
	res := s.Convs.Do(ctx, Device, cmd)
	if res.R != wire.ResultAccepted || res.ID == nil {
		return wire.Conversation{}, nil, refuse(string(res.Code), "the machine did not start a chat on %s", choice)
	}
	id := *res.ID
	s.Book.Update(id, func(p *Page) {
		p.Notify, p.Contract, p.Full = t.Notify, true, t.FullContext
		p.asked(asked)
		if t.PlanFirst {
			p.Plan, p.Role = PlanDrafting, string(chatrole.Plan)
		}
	})
	if t.PlanFirst && s.Roles != nil {
		s.Roles(id, chatrole.Plan)
	}
	rec, ok := s.Convs.Record(id)
	if !ok {
		return wire.Conversation{}, nil, refuse("not-found", "the chat went right after it started")
	}
	if rec.State.K == wire.StateLaunchFailed {
		return wire.Conversation{}, nil, refuse("launch-failed", "chat %s was made on %s, but its agent did not start (%s). Tell the person; do not start the work on another model by yourself", id, choice, rec.State.Reason)
	}
	return rec, notes, nil
}

// folder is the folder a task names for its chat, as it is on disk: an absolute path to a directory inside the
// caller's folder or project, or inside a project the machine knows. Anywhere else only when the person let agents
// write to any chat.
func (s *Service) folder(ctx context.Context, caller wire.Conversation, cwd string) (string, error) {
	if !filepath.IsAbs(cwd) {
		return "", refuse("bad-cwd", "cwd must be an absolute path")
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(cwd))
	if err != nil {
		return "", refuse("bad-cwd", "cwd %s does not exist", cwd)
	}
	if info, err := os.Stat(real); err != nil || !info.IsDir() {
		return "", refuse("bad-cwd", "cwd %s is not a folder", cwd)
	}
	if s.settings().AnyChat {
		return real, nil
	}
	roots := []string{caller.Cwd}
	snap, err := s.Convs.Conversations(ctx)
	if err != nil {
		return "", refuse("unavailable", "the machine's chats did not answer: %v", err)
	}
	for _, p := range snap.Projects {
		roots = append(roots, p.Path)
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		if r, err := filepath.EvalSymlinks(root); err == nil && inside(r, real) {
			return real, nil
		}
	}
	return "", refuse("bad-cwd", "cwd %s is outside this chat's folder and the machine's projects; the person can allow it in the settings", cwd)
}

// inside tells whether path is root or below it; both are clean absolute paths.
func inside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// Read is the chat's feed as text: the last limit entries, of the ones after the entry since when it is given.
func (s *Service) Read(ctx context.Context, callerID, id, since string, limit int) (string, error) {
	return s.ReadPage(ctx, callerID, id, since, "", limit)
}

// ReadPage is Read of what comes before an entry: a chat is read whole from its end back, each page naming the entry to
// pass as before for the one ahead of it. A chat that is not here is read from the hub's history, whose cursor before is
// then. callerID is "" for `harnessly chat read` run in a plain terminal of the machine, which is no chat's.
func (s *Service) ReadPage(ctx context.Context, callerID, id, since, before string, limit int) (string, error) {
	var caller wire.Conversation
	if callerID != "" {
		var err error
		if caller, err = s.caller(callerID); err != nil {
			return "", err
		}
	}
	rec, err := s.readable(caller, id)
	if err != nil {
		if s.CentralRead != nil && isRefusal(err, "not-found") {
			if since != "" {
				return "", refuse("bad-request", "since only reads a local chat; use before for a hub history page")
			}
			text, centralErr := s.CentralRead(ctx, id, before, limit)
			if centralErr == nil {
				return text, nil
			}
			return "", refuse("hub-unavailable", "no chat %s on this machine, and the hub's history did not give it: %v", id, centralErr)
		}
		return "", err
	}
	if limit <= 0 {
		limit = ReadDefault
	}
	p := page{since: since}
	if p.entries, p.more, err = s.Convs.EntriesBefore(ctx, rec.ID, before, min(limit, ReadMax)); err != nil {
		if before != "" && errors.Is(err, convo.ErrNotFound) {
			return "", refuse("bad-request", "chat %s has no entry %s: pass as before what an earlier read of this chat gave", rec.ID, before)
		}
		return "", refuse("unavailable", "the chat did not answer: %v", err)
	}
	if before == "" {
		snap, err := s.Convs.Conversation(ctx, rec.ID)
		if err != nil {
			return "", refuse("unavailable", "the chat did not answer: %v", err)
		}
		p.queued = queuedIn(snap)
	}
	return p.text(rec), nil
}

// Send gives the chat a message as another agent's message (never as the person's words): into its running turn or
// into its queue, as how says, and the answer tells which it was. A message that could not go into the turn stays in
// the queue and goes in when the agent can take it; it is never typed twice.
func (s *Service) Send(ctx context.Context, callerID, id, text string, how Deliver) (Sent, error) {
	if how == DeliverInterrupt {
		return Sent{}, refuse("bad-request", "deliver: now or queue")
	}
	return s.send(ctx, callerID, id, text, how)
}

// send is Send with DeliverInterrupt allowed, which only a parent's broadcast to the chats it delegated uses: a chat
// never cuts the turn of its parent, of a sibling or of a chat that is not under it.
func (s *Service) send(ctx context.Context, callerID, id, text string, how Deliver) (Sent, error) {
	caller, err := s.caller(callerID)
	if err != nil {
		return Sent{}, err
	}
	text = strings.TrimSpace(text)
	if text == "" || len([]rune(text)) > PromptMax {
		return Sent{}, refuse("bad-request", "text: 1 to %d characters", PromptMax)
	}
	if how != DeliverDefault && how != DeliverNow && how != DeliverQueue && how != DeliverInterrupt {
		return Sent{}, refuse("bad-request", "deliver: now, interrupt or queue")
	}
	rec, err := s.target(caller, id)
	if err != nil {
		// A delegated chat writes to its parent and to the chats beside it, at a pace.
		mate, ok := s.teammate(caller, id)
		if !ok {
			return Sent{}, err
		}
		if how == DeliverInterrupt {
			how = DeliverNow
		}
		if err := s.pace.take(caller.ID, mate.ID, s.now()); err != nil {
			return Sent{}, err
		}
		return s.sendTeam(ctx, caller, mate, text+replyHint(caller), how)
	}
	asked := s.now().UnixMilli()
	// Queued is delivered too: the chat takes it when it can. Calling that a refusal made an agent send the message again.
	clientID, res := s.deliver(ctx, caller, id, text, how)
	if res.R == wire.ResultRefused {
		return Sent{}, refuse(string(res.Code), "the message was not queued")
	}
	if _, ok := s.Book.Get(id); ok {
		s.Book.Update(id, func(p *Page) { p.asked(asked) })
	}
	sent := Sent{To: rec, How: how, PeerOutcome: convo.PeerOutcome{Where: convo.PeerQueued, Reason: wire.QueuedAgentBusy}}
	if s.steers(how) || how == DeliverInterrupt {
		sent.PeerOutcome = s.Convs.PeerOutcome(ctx, id, clientID, SentWait)
	}
	if now, ok := s.Convs.Record(id); ok {
		sent.To = now
	}
	return sent, nil
}

// steers says whether a message sent so goes into the running turn.
func (s *Service) steers(how Deliver) bool {
	return how == DeliverNow || how == deliverStep || how == DeliverDefault && s.settings().Steers()
}

// deliver is a message of from's agent for to, in the envelope another agent's message has (internal/peers); it
// answers with the message's client id in to's queue.
func (s *Service) deliver(ctx context.Context, from wire.Conversation, to, text string, how Deliver) (string, wire.CmdResult) {
	id := peers.NewID()
	env := peers.Envelope{ID: id, Person: s.Self.Name(), Machine: s.Self.MachineLabel(), Chat: from.Title, Via: "agent", Text: text}
	if s.Self.Machine != "" {
		env.Ref = s.Self.Machine + "/" + from.ID
	}
	clientID := convo.PeerClientPrefix + id
	if how == DeliverInterrupt && !s.descends(to, from.ID) {
		how = DeliverNow // only a chat's own delegated chats are cut
	}
	if how == DeliverInterrupt {
		if rec, ok := s.Convs.Record(to); ok && !free(rec) && live(rec) {
			keep := false
			if res := s.Convs.Do(ctx, Device, wire.InterruptCmd{OpID: "delegate-stop-" + id, ConversationID: to, PauseQueue: &keep}); res.R == wire.ResultRefused && s.Log != nil {
				s.Log("delegation: the running turn was not interrupted", "chat", to, "code", string(res.Code))
			}
		}
		env.Text = "[Your running turn was interrupted for this message: anything you ran in the foreground was stopped.]\n\n" + env.Text
		return clientID, s.Convs.DeliverPeer(ctx, to, clientID, peers.Wrap(env), false)
	}
	if how == DeliverNow {
		return clientID, s.Convs.DeliverPeerAtOnce(ctx, to, clientID, peers.Wrap(env))
	}
	return clientID, s.Convs.DeliverPeer(ctx, to, clientID, peers.Wrap(env), s.steers(how))
}

// Outcome is how a wait ended.
type Outcome string

const (
	// Done: the agent finished its turn and nothing waits in its queue.
	Done Outcome = "done"
	// NeedsPerson: the agent asks the person a question or for a permission; it goes on once they answer.
	NeedsPerson Outcome = "needs-person"
	// Ended: the agent is not running (stopped, gone, never started).
	Ended Outcome = "ended"
	// Timeout: the agent still works.
	Timeout Outcome = "timeout"
	// Limited: the agent stands on its plan's usage limit until it resets.
	Limited Outcome = "limited"
	// Failed: the last turn failed for a reason that asking again does not change (a refused key, no such model, a plan
	// that ran out): no reminder is sent, the parent hears the reason.
	Failed Outcome = "failed"
)

// outcome is where the chat stands for the one waiting on it: "" while it works on what it was given at asked.
func outcome(rec wire.Conversation, asked int64) Outcome {
	if rec.Limited != nil && rec.State.K != wire.StateWorking {
		// Its queue is paused too, but nobody is asked anything: it goes on by itself at the reset.
		return Limited
	}
	if f := rec.TerminalFailure; f != nil && f.NeedsTarget && rec.State.K != wire.StateWorking && rec.State.K != wire.StateStarting {
		return Failed
	}
	switch rec.State.K {
	case wire.StateWaitingQuestion, wire.StateWaitingPermission:
		return NeedsPerson
	case wire.StateStopped, wire.StateGone, wire.StateLaunchFailed:
		return Ended
	case wire.StateIdle, wire.StateReady:
		t := rec.LastTurn
		if rec.Queue.Count == 0 && rec.Queue.Paused == nil && t != nil && t.EndedAt != nil && int64(*t.EndedAt) >= asked {
			return Done
		}
		if rec.Queue.Paused != nil {
			return NeedsPerson
		}
	}
	return ""
}

// Result is a chat as a wait or a wake-up reports it.
type Result struct {
	Conv    wire.Conversation
	Outcome Outcome
	// Answer is the agent's last answer without its marker, "" when it gave none.
	Answer string
	// Marker is the marker the answer ended with (MarkDone, MarkQuestion), "" for none. GaveUp: the reminders to go on
	// ran out; Held: background work still ran when the parent was told.
	Marker       string
	GaveUp, Held bool
	// Gate is the permission or the question the chat stands on, in words for the one who is told, with what that chat
	// may do about it (gateText); "" when it stands on none. Again: it was told before and nobody answered.
	Gate  string
	Again bool
	// Failure is what the last turn failed with, "" when it did not fail; AnsweredBy the model the agent really answered
	// with when it is not the one the chat was started on.
	Failure    string
	AnsweredBy string
}

// Wait blocks until the chat finishes what it was last given, needs the person, ends, or the timeout passes.
func (s *Service) Wait(ctx context.Context, callerID, id string, timeout time.Duration) (Result, error) {
	caller, err := s.caller(callerID)
	if err != nil {
		return Result{}, err
	}
	rec, err := s.target(caller, id)
	if err != nil {
		return Result{}, err
	}
	var asked int64
	if p, ok := s.Book.Get(id); ok {
		asked = p.AskedAt
	}
	poll := s.Poll
	if poll <= 0 {
		poll = 500 * time.Millisecond
	}
	deadline := time.NewTimer(timescale.Real(timeout))
	defer deadline.Stop()
	tick := time.NewTicker(poll)
	defer tick.Stop()
	for {
		if o := outcome(rec, asked); o != "" {
			if r, ok := s.waited(ctx, rec, o); ok {
				if o == NeedsPerson && s.descends(rec.ID, caller.ID) {
					r.Gate = s.gateText(ctx, caller, rec)
				}
				return r, nil
			}
		}
		select {
		case <-ctx.Done():
			return Result{Conv: rec, Outcome: Timeout}, nil
		case <-deadline.C:
			return Result{Conv: rec, Outcome: Timeout}, nil
		case <-tick.C:
		}
		next, ok := s.Convs.Record(id)
		if !ok {
			return Result{}, refuse("not-found", "chat %s was deleted", id)
		}
		rec = next
	}
}

// waited is the result of a wait that the chat's state ended, false when it did not end it: a pause is no answer, the chat
// is told to go on (once, whoever sees it first) and the wait goes on.
func (s *Service) waited(ctx context.Context, rec wire.Conversation, o Outcome) (Result, bool) {
	r := Result{}
	if o == Done && rec.LastTurn != nil {
		page, _ := s.Book.Get(rec.ID)
		held, proceed := s.judge(rec, page)
		if !proceed {
			return r, false
		}
		page, _ = s.Book.Get(rec.ID)
		r = s.result(ctx, rec, o)
		r.GaveUp, r.Held = page.GaveUp, held
		return r, true
	}
	return s.result(ctx, rec, o), true
}

func (s *Service) result(ctx context.Context, rec wire.Conversation, o Outcome) Result {
	r := Result{Conv: rec, Outcome: o}
	if snap, err := s.Convs.Conversation(ctx, rec.ID); err == nil {
		r.Marker, _ = markerOf(fullAnswer(snap))
		r.Answer = lastAnswer(snap)
		r.Failure = failureOf(snap)
		if o == Done && lastingFailure(snap) {
			r.Outcome, r.Marker = Failed, "" // the marker is an earlier turn's
		}
	}
	if f := rec.TerminalFailure; o == Failed && r.Failure == "" && f != nil {
		r.Failure = clip(f.Detail, 300)
	}
	if s.AnsweredBy != nil && rec.Model != nil && !switchedSince(rec) {
		if by := s.AnsweredBy(ctx, rec.ID); by != "" && !sameModel(rec.Model.ID, by) {
			r.AnsweredBy = by
		}
	}
	return r
}

// Children are the chats the caller delegated.
func (s *Service) Children(ctx context.Context, callerID string) ([]wire.Conversation, error) {
	caller, err := s.caller(callerID)
	if err != nil {
		return nil, err
	}
	kids, err := s.children(ctx, caller.ID)
	if err != nil {
		return nil, refuse("unavailable", "the machine's chats did not answer: %v", err)
	}
	return kids, nil
}

// Sweep looks at every delegated chat that is watched (see Observe): what the runtime runs every few seconds.
func (s *Service) Sweep() {
	s.applyRoles()
	for _, id := range s.Book.watched() {
		if rec, ok := s.Convs.Record(id); ok {
			s.Observe(rec)
		}
	}
}

// Observe hears a conversation's record as it changes. A delegated chat that ended a turn on a pause, not on an
// answer, is told to go on (at most MaxNudges times) and its parent hears nothing; one cut short in the middle of a turn
// is told to go on once it has been gone EndedGrace. A chat whose parent asked to be woken and that has really finished
// (answered, asked, or ran out of reminders) or ended wakes the parent with its answer, once per turn and at most
// MaxWakes times. It may block on the conversations' actors: the caller runs it off them.
func (s *Service) Observe(rec wire.Conversation) {
	if rec.ParentID == nil {
		return
	}
	page, ok := s.Book.Get(rec.ID)
	if !ok {
		return
	}
	s.deliverHeld(rec, page)
	o := outcome(rec, page.AskedAt)
	// A chat held on its usage limit stands still until the reset, days for a weekly one: its parent hears it once, so
	// it can give the work to another chat instead of waiting in silence.
	if rec.Limited != nil && page.Notify {
		at := rec.Limited.At
		s.wake(rec, page, fmt.Sprintf("limit:%d", int64(at)), Result{Conv: rec, Outcome: Limited})
	}
	// A chat two levels down that waits reaches the root too: the person sits there, and the chat in between may be one
	// that cannot answer.
	if rec.Limited != nil {
		s.tellRoot(rec, page, fmt.Sprintf("limit:%d", int64(rec.Limited.At)), Limited)
	} else if o == Failed {
		if s.now().UnixMilli()-rec.TerminalFailure.At < failSettle.Milliseconds() {
			return
		}
		s.tellRoot(rec, page, failKey(rec), Failed)
	} else if o == NeedsPerson {
		s.tellRoot(rec, page, s.gateKey(rec, needKey(rec), page.RootTold), NeedsPerson)
	}
	var held bool
	if o == Done && rec.LastTurn != nil {
		var proceed bool
		if held, proceed = s.judge(rec, page); !proceed {
			return
		}
		page, _ = s.Book.Get(rec.ID)
	} else if s.resumeCut(rec, page) {
		return
	}
	// A chat that took part in its team's list and finished empty-handed gets the next free task and works on.
	if o == Done && page.Failed != "turn:"+rec.LastTurn.ID && s.assignNext(rec) {
		return
	}
	if !page.Notify {
		return
	}
	// A plan sent for approval reached the parent already (submit_plan); the turn that ends on it is no news.
	if o == Done && page.Plan == PlanSubmitted {
		return
	}
	var key string
	switch o {
	case Done:
		key = "turn:" + rec.LastTurn.ID
	case NeedsPerson:
		if rec.Limited != nil {
			return // the queue waits for the limit's reset, which the parent was told of above
		}
		// A question, a permission or a paused queue: the chat stands still until someone answers. Its parent may answer
		// the gate when the person has set it so (gates.go), or tell the person.
		key = s.gateKey(rec, needKey(rec), page.Woken)
	case Failed:
		key = failKey(rec)
	case Ended:
		// A terminal stopped on purpose (by the person, or for standing idle) is no news; an agent that died, never
		// started or stopped on its own (its terminal fell off) is, unless its last turn was already reported.
		if rec.State.K == wire.StateStopped && rec.TerminalStop != nil || rec.LastTurn != nil && page.Woken == "turn:"+rec.LastTurn.ID {
			return
		}
		key = "end:" + string(rec.State.K)
	default:
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	r := s.result(ctx, rec, o)
	r.GaveUp, r.Held = page.GaveUp, held
	s.wake(rec, page, key, r)
}

// needKey names what a chat that needs the person waits for: its state, the gate (or the paused queue) and the turn.
func needKey(rec wire.Conversation) string {
	key := "need:" + string(rec.State.K)
	if rec.Gate != nil {
		key += ":" + rec.Gate.ID
	} else if rec.Queue.Paused != nil {
		key += ":paused"
	}
	if rec.LastTurn != nil {
		key += ":" + rec.LastTurn.ID
	}
	return key
}

// rootOf is the chat at the top of rec's delegation and the chat right below it that rec came through; ok is false
// for a chat whose parent is the root itself (its parent hears it already) or whose chain cannot be read.
func (s *Service) rootOf(rec wire.Conversation) (root, via wire.Conversation, ok bool) {
	if rec.ParentID == nil {
		return root, via, false
	}
	at, ok := s.Convs.Record(*rec.ParentID)
	if !ok || at.ParentID == nil {
		return root, via, false
	}
	seen := map[string]bool{rec.ID: true}
	for range MaxDepth + 8 {
		seen[at.ID] = true
		up, ok := s.Convs.Record(*at.ParentID)
		if !ok || seen[up.ID] {
			return root, via, false
		}
		if up.ParentID == nil {
			return up, at, true
		}
		at = up
	}
	return root, via, false
}

// failSettle is how long a failure that stopped a chat is left before anybody hears it: the runtime turns one that is the
// plan's limit into a hold until the reset within a moment, and that is another piece of news.
const failSettle = 3 * time.Second

func failKey(rec wire.Conversation) string {
	return "fail:" + strconv.FormatInt(rec.TerminalFailure.At, 10)
}

// tellRoot tells the root chat above a chat two or more levels down that it waits for the person (a question, a
// permission, a paused queue) or stands on its usage limit, once for key and at most MaxWakes times.
func (s *Service) tellRoot(rec wire.Conversation, page Page, key string, o Outcome) {
	root, via, ok := s.rootOf(rec)
	if !ok || !s.Book.claimRoot(rec.ID, key, MaxWakes) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	r := Result{Conv: rec, Outcome: o}
	if o == NeedsPerson || o == Failed {
		r = s.result(ctx, rec, o)
		r.Gate, r.Again = s.gateText(ctx, root, rec), isAgain(key)
	}
	if _, res := s.deliver(ctx, rec, root.ID, rootText(r, via), deliverStep); res.R == wire.ResultRefused {
		s.Book.unclaimRoot(rec.ID, key, page.RootTold)
		if s.Log != nil {
			s.Log("delegation: the root was not told", "root", root.ID, "chat", rec.ID, "code", string(res.Code))
		}
	}
}

// wake tells the parent of a delegated chat what r says, once for key and at most MaxWakes times. A message the parent
// did not take gives the claim back, so the next sweep tries again instead of losing the news.
func (s *Service) wake(rec wire.Conversation, page Page, key string, r Result) {
	parent, ok := s.Convs.Record(*rec.ParentID)
	if !ok || !s.Book.claim(rec.ID, key, MaxWakes) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if r.Outcome == NeedsPerson {
		r.Gate, r.Again = s.gateText(ctx, parent, rec), isAgain(key)
	}
	text := wakeText(r)
	if p, _ := s.Book.Get(rec.ID); p.Wakes >= MaxWakes {
		text += fmt.Sprintf("\n\nThis chat has woken you %d times, the most it may: it will not wake you again. Use wait_conversation from now on.", MaxWakes)
	}
	// The news goes into the parent's running turn (unless the person chose «after the turn»): a parent in the middle
	// of an hour of work reads it at its next step, not when that hour ends. A question goes there whatever was chosen:
	// the child stands still until it is answered.
	how := DeliverDefault
	if r.Marker == MarkQuestion || r.Outcome == NeedsPerson {
		how = deliverStep
	}
	if _, res := s.deliver(ctx, rec, parent.ID, text, how); res.R == wire.ResultRefused {
		s.Book.unclaim(rec.ID, key, page.Woken)
		if s.Log != nil {
			s.Log("delegation: the parent was not woken", "parent", parent.ID, "child", rec.ID, "code", string(res.Code))
		}
	}
}

// judge decides what a finished turn of a delegated chat is. proceed: it is an answer (or as much of one as the chat
// will give), the parent may be told; held then says background work still ran when the wait for it ran out. Not
// proceed: the turn was a pause, and either the chat was told to go on or the parent keeps waiting for the work to end.
func (s *Service) judge(rec wire.Conversation, page Page) (held, proceed bool) {
	key := "turn:" + rec.LastTurn.ID
	if page.Judged == key {
		return page.HeldAt != 0, true
	}
	now := s.now().UnixMilli()
	if rec.BgAgents > 0 {
		// Background work of its own runs: the agent goes on when it ends, so this is not an answer yet.
		if page.HeldAt == 0 {
			s.Book.Update(rec.ID, func(p *Page) { p.HeldAt = now })
			return false, false
		}
		if time.Duration(now-page.HeldAt)*time.Millisecond < HoldMax {
			return false, false
		}
		s.Book.Update(rec.ID, func(p *Page) { p.Judged = key })
		return true, true
	}
	if rec.Limited != nil {
		// Held on its usage limit: the chat goes on by itself at the reset; a reminder now is one more
		// refusal, and the turn is judged once the chat ends one after the reset.
		return false, false
	}
	if !page.Contract || rec.LastTurn.Status == wire.TurnInterrupted {
		// Chats from before the rules, and a turn the person cut with Esc, are taken as they end.
		s.Book.Update(rec.ID, func(p *Page) { p.Judged, p.HeldAt = key, 0 })
		return false, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	snap, err := s.Convs.Conversation(ctx, rec.ID)
	if err != nil {
		return false, false // the next sweep looks again
	}
	if lastingFailure(snap) {
		// Another try would fail the same way: the parent hears the reason instead. An answer with a
		// marker there may be is an earlier turn's.
		s.Book.Update(rec.ID, func(p *Page) { p.Judged, p.Failed, p.HeldAt = key, key, 0 })
		return false, true
	}
	if marker, _ := markerOf(fullAnswer(snap)); marker != "" {
		s.Book.Update(rec.ID, func(p *Page) { p.Judged, p.HeldAt = key, 0 })
		return false, true
	}
	if page.Nudged == key {
		return false, false // this turn's reminder is on its way
	}
	n, claimed := s.Book.nudge(rec.ID, key, MaxNudges)
	if !claimed {
		s.Book.Update(rec.ID, func(p *Page) { p.Judged, p.GaveUp, p.HeldAt = key, true, 0 })
		return false, true
	}
	if !s.sendTo(ctx, rec.ID, NudgeText(n, MaxNudges)) {
		s.Book.Update(rec.ID, func(p *Page) { p.Nudges--; p.Nudged = "" })
	}
	return false, false
}

// resumeCut tells a delegated chat that is gone in the middle of a turn to go on, once it has been gone EndedGrace and
// at most MaxNudges times (the queue brings a stopped or lost agent back). It reports whether it did.
func (s *Service) resumeCut(rec wire.Conversation, page Page) bool {
	cut := page.Contract && (rec.State.K == wire.StateGone || rec.State.K == wire.StateStopped && rec.TerminalStop == nil) &&
		rec.LastTurn != nil && rec.LastTurn.EndedAt == nil && rec.Queue.Count == 0
	if !cut {
		if page.EndedAt != 0 {
			s.Book.Update(rec.ID, func(p *Page) { p.EndedAt = 0 })
		}
		return false
	}
	now := s.now().UnixMilli()
	if page.EndedAt == 0 {
		s.Book.Update(rec.ID, func(p *Page) { p.EndedAt = now })
		return true
	}
	if time.Duration(now-page.EndedAt)*time.Millisecond < EndedGrace {
		return true
	}
	if _, claimed := s.Book.nudge(rec.ID, "cut:"+rec.LastTurn.ID, MaxNudges); !claimed {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s.sendTo(ctx, rec.ID, RestartText)
	s.Book.Update(rec.ID, func(p *Page) { p.EndedAt = 0 })
	return true
}

// sendTo queues a message of the platform's own in a delegated chat; true when it was taken.
func (s *Service) sendTo(ctx context.Context, id, text string) bool {
	cid := "delegate-nudge-" + peers.NewID()
	res := s.Convs.Do(ctx, Device, wire.SendCmd{OpID: cid, ClientID: cid, ConversationID: id, Text: text, AttachmentIDs: []string{},
		Mode: wire.ModeQueue, Kind: wire.KindPrompt})
	if res.R == wire.ResultRefused {
		if s.Log != nil {
			s.Log("delegation: the chat was not told to go on", "child", id, "code", string(res.Code))
		}
		return false
	}
	return true
}
