package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/agents/antigravity"
	"github.com/ly-solutions/harnessly/internal/agents/antigravity/acpbridge"
	"github.com/ly-solutions/harnessly/internal/convo"
	"github.com/ly-solutions/harnessly/internal/safego"
	"github.com/ly-solutions/harnessly/internal/status"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// agyInput is the structured channel of native Antigravity chats: each runs as `harnessly antigravity-acp`, a bridge
// to the CLI's Agent Client Protocol, which listens on a socket of its conversation. Messages (pictures and steering
// included), stops, model changes and approvals go over it; the bridge tells the session it runs and every turn's end.
type agyInput struct {
	mgr *acpbridge.Manager
	rt  atomic.Pointer[convo.Runtime]
	// bind names the session and transcript a tab's bridge runs; returns true once bound.
	bind func(tab string, st acpbridge.State) bool
	// tabOf is the tab a conversation runs in (its bridge's socket is named by it); convOf the conversation of a tab.
	tabOf  func(conv wire.Conversation) string
	convOf func(tab string) string

	mu    sync.Mutex
	bound map[string]agyBinding // socket name → identity from its last handshake
	usage map[string][2]int64   // sessionID → [used, window] from ACP usage_update
}

type agyBinding struct {
	session, transcript string
	bound               bool
}

// attached replays an early handshake once the launch has registered the tmux
// owner. A quiet bridge need not send another state until its first prompt.
func (a *agyInput) attached(tab string) {
	a.mu.Lock()
	b, ok := a.bound[tab]
	a.mu.Unlock()
	if ok && a.bind != nil {
		a.bind(tab, acpbridge.State{Session: b.session, Transcript: b.transcript})
	}
}

func newAgyInput(dataDir string) *agyInput {
	a := &agyInput{bound: map[string]agyBinding{}, usage: map[string][2]int64{}}
	dir := filepath.Join(dataDir, "antigravity-input")
	if len(dir) > 60 {
		// A socket's path must fit a unix address: a deep data folder keeps its sockets in a short one of the user's.
		dir = filepath.Join(os.TempDir(), "harnessly-"+strconv.Itoa(os.Getuid())+"-agy")
	}
	a.mgr = &acpbridge.Manager{Dir: dir, Sink: a}
	return a
}

// socket is where a new chat's bridge is to listen.
func (a *agyInput) socket(conv string) string {
	if a == nil {
		return ""
	}
	return a.mgr.Socket(conv)
}

func (a *agyInput) Send(ctx context.Context, conv wire.Conversation, m convo.InputMessage) error {
	msg := acpbridge.Message{ID: m.ClientID, Text: m.Text, Images: m.Images}
	var err error = acpbridge.ErrNoChannel
	for _, target := range a.targets(conv) {
		err = a.mgr.Send(ctx, target, msg)
		if !errors.Is(err, acpbridge.ErrNoChannel) {
			break
		}
	}
	if errors.Is(err, acpbridge.ErrUncertain) {
		return errors.Join(convo.ErrInputUncertain, err)
	}
	return err
}

func (a *agyInput) Interrupt(ctx context.Context, conv wire.Conversation) error {
	var err error = acpbridge.ErrNoChannel
	for _, target := range a.targets(conv) {
		err = a.mgr.Cancel(ctx, target)
		if !errors.Is(err, acpbridge.ErrNoChannel) {
			break
		}
	}
	return err
}

// bridgeMode is the bridge's name of a permission mode.
var bridgeMode = map[wire.PermissionMode]string{wire.PermissionAsk: acpbridge.ModeAsk, wire.PermissionPlan: acpbridge.ModePlan,
	wire.PermissionBypass: acpbridge.ModeBypass}

func (a *agyInput) Configure(ctx context.Context, conv wire.Conversation, model string, effort *wire.Effort, permission wire.PermissionMode) error {
	e, mode := "", ""
	if effort != nil {
		e = string(*effort)
	}
	if permission != "" {
		m, ok := bridgeMode[permission]
		if !ok {
			return errors.New("Antigravity has no such permission mode")
		}
		mode = m
	}
	var err error = acpbridge.ErrNoChannel
	for _, target := range a.targets(conv) {
		_, err = a.mgr.Configure(ctx, target, model, e, mode)
		if !errors.Is(err, acpbridge.ErrNoChannel) {
			break
		}
	}
	return err
}

// targets returns the candidate bridge socket names for a conversation, preferring whichever live
// socket exists on disk. Fresh launches name their socket after the tmux session's tab suffix,
// whereas resumed chats (via tabLaunch -> convOf) name it after conv.ID.
func (a *agyInput) targets(conv wire.Conversation) []string {
	var sessionTab string
	if a.tabOf != nil {
		sessionTab = a.tabOf(conv)
	}
	var all []string
	if conv.ID != "" {
		all = append(all, conv.ID)
	}
	if sessionTab != "" && sessionTab != conv.ID {
		all = append(all, sessionTab)
	}
	if a.mgr == nil || len(all) <= 1 {
		return all
	}
	var live, rest []string
	for _, id := range all {
		if a.mgr.Has(id) {
			live = append(live, id)
		} else {
			rest = append(rest, id)
		}
	}
	return append(live, rest...)
}

// conv is the conversation of a tab the bridges name, "" when none is known.
func (a *agyInput) conv(tab string) string {
	if a.convOf != nil {
		return a.convOf(tab)
	}
	return tab
}

// --- what the bridges tell (by tab) ---

func (a *agyInput) State(conv string, st acpbridge.State) {
	if st.Session != "" && (st.ContextWindow > 0 || st.ContextUsed > 0) {
		a.mu.Lock()
		a.usage[st.Session] = [2]int64{st.ContextUsed, st.ContextWindow}
		a.mu.Unlock()
	}
	if st.Session != "" && a.bind != nil {
		a.mu.Lock()
		b := a.bound[conv]
		if b.session != st.Session {
			b = agyBinding{session: st.Session, transcript: st.Transcript}
			a.bound[conv] = b
		}
		a.mu.Unlock()
		if !b.bound && a.bind(conv, st) {
			a.mu.Lock()
			if cur := a.bound[conv]; cur == b {
				cur.bound = true
				a.bound[conv] = cur
			}
			a.mu.Unlock()
		}
	}
	if rt, convID := a.rt.Load(), a.conv(conv); rt != nil && convID != "" {
		rt.InputReady(convID)
	}
	if st.Busy {
		a.TurnStarted(conv)
	}
}

func (a *agyInput) Window(sessionID string) (int64, int64) {
	if a == nil || sessionID == "" {
		return 0, 0
	}
	a.mu.Lock()
	u := a.usage[sessionID]
	a.mu.Unlock()
	return u[0], u[1]
}

func (a *agyInput) TurnStarted(tab string) {
	if rt, conv := a.rt.Load(), a.conv(tab); rt != nil && conv != "" {
		_ = rt.InputTurnStarted(conv)
	}
}

func (a *agyInput) LiveNow(tab string, n acpbridge.LiveNow) {
	rt, conv := a.rt.Load(), a.conv(tab)
	if rt == nil || conv == "" {
		return
	}
	var live wire.Now
	if n.Tool != "" || n.Summary != "" {
		act := &wire.NowAction{Tool: n.Tool, Summary: n.Summary}
		if n.Command != "" {
			cmd := n.Command
			act.Command = &cmd
		}
		live.Action = act
	}
	if n.Thought != "" {
		th := n.Thought
		live.Thought = &th
	}
	if n.Word != "" {
		w := n.Word
		live.Word = &w
	}
	_ = rt.InputNow(conv, live)
}

func (a *agyInput) TurnEnded(tab, stop, detail string) {
	rt, conv := a.rt.Load(), a.conv(tab)
	if rt == nil || conv == "" {
		return
	}
	// A stopped turn ends here too: Antigravity has no Stop hook, and its transcript does not mark a cancelled turn.
	failed := stop == "error" || stop == "refusal"
	if stop == "max_tokens" || stop == "max_turn_requests" {
		failed, detail = true, "Antigravity stopped: "+stop
	}
	_ = rt.InputTurnEnded(conv, failed, detail)
}

// Approval puts what Antigravity asks on the person's card and gives back the decision; false leaves it to the
// bridge's terminal.
func (a *agyInput) Approval(ctx context.Context, tab string, p acpbridge.Permission) (string, bool) {
	rt, conv := a.rt.Load(), a.conv(tab)
	if rt == nil || conv == "" {
		return "", false
	}
	ask := convo.PermissionAsk{Tool: p.Tool}
	var args map[string]any
	_ = json.Unmarshal(p.Input, &args)
	str := func(keys ...string) string {
		for _, k := range keys {
			if s, ok := args[k].(string); ok && s != "" {
				return s
			}
		}
		return ""
	}
	fields := map[string]any{}
	switch {
	case p.Kind == "execute" || str("CommandLine") != "":
		ask.Tool = "Bash"
		fields["command"] = firstNonEmpty(str("CommandLine", "command"), p.Title)
		if cwd := str("Cwd", "cwd"); cwd != "" {
			ask.Cwd = cwd
		}
	case p.Kind == "edit" || p.Kind == "delete" || p.Kind == "move":
		ask.Tool = "Edit"
		fields["file_path"] = firstNonEmpty(str("TargetFile", "AbsolutePath", "FilePath", "path"), p.Title)
	default:
		if ask.Tool == "" {
			ask.Tool = firstNonEmpty(p.Kind, "tool")
		}
		for k, v := range args {
			fields[k] = v
		}
		if url := str("Url", "url"); url != "" {
			fields["url"] = url
		} else if path := str("AbsolutePath", "TargetFile", "path"); path != "" {
			fields["path"] = path
		} else if p.Title != "" {
			fields["query"] = p.Title
		}
	}
	ask.Input, _ = json.Marshal(fields)
	if p.Always {
		// The card offers «don't ask again»; the bridge picks Antigravity's own always-option for it.
		ask.Suggestions = json.RawMessage(`[{"type":"antigravity-always"}]`)
	}
	reply, ok := rt.PermissionRequest(ctx, conv, ask)
	switch {
	case !ok:
		return "", false
	case reply.Behavior == "allow" && len(reply.UpdatedPermissions) > 0:
		return "always", true
	case reply.Behavior == "allow":
		return "allow", true
	case reply.Interrupt:
		return "cancel", true
	}
	return "deny", true
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}

func (a *agyInput) Lost(tab string) {
	a.mu.Lock()
	delete(a.bound, tab)
	a.mu.Unlock()
	if rt, conv := a.rt.Load(), a.conv(tab); rt != nil && conv != "" {
		rt.InputLost(conv)
	}
}

// bindAntigravity takes the session a bridge runs as the tab's: the transcript the chat follows and the session it
// resumes. Only a path inside the CLI's own folder for that very session is taken.
func (c *core) bindAntigravity(tab string, st acpbridge.State) bool {
	if c.agents == nil || c.store == nil || !agents.IsUUID(st.Session) {
		return false
	}
	found, ok := c.FindTab(tab)
	if !ok || found.Tab.PanelType.Value() != agents.AntigravityPanel {
		return false
	}
	path := st.Transcript
	if path == "" || !antigravity.ValidateTranscriptPath(c.cfg.Home, path, st.Session) {
		path = antigravity.TranscriptPath(c.cfg.Home, st.Session)
	}
	session := found.Tab.SessionName
	id := st.Session
	some := func(s string) *status.Opt[string] { o := status.Some(s); return &o }
	meta := status.HookMeta{SessionID: some(id), JSONLPath: some(path)}
	k := keeperRef{c}
	if _, _, ok := k.ApplyHookMeta(antigravity.ProviderID, session, meta); !ok {
		return false
	}
	c.agents.nativeStarts.bindBridge(tab, id)
	k.HandleProviderEvent(antigravity.ProviderID, session, agents.Event{Kind: agents.SessionStart, AgentSession: id}, nil)
	return true
}

// bindBridge records the session a bridge told: the bridge is the runtime's own launch, so its word binds the
// conversation without a hook.
func (s *nativeAntigravityStarts) bindBridge(conversation, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byConversation == nil {
		s.byConversation = map[string]nativeAntigravityStart{}
	}
	cur := s.byConversation[conversation]
	cur.bound, cur.expected = id, id
	s.byConversation[conversation] = cur
}

// providerInputs is the structured channel of the conversations, by their provider.
type providerInputs struct {
	codex *codexInput
	agy   *agyInput
}

func (p providerInputs) Send(ctx context.Context, conv wire.Conversation, m convo.InputMessage) error {
	switch {
	case conv.Provider == wire.ProviderAntigravity && p.agy != nil:
		return p.agy.Send(ctx, conv, m)
	case conv.Provider == wire.ProviderCodex && p.codex != nil:
		return p.codex.Send(ctx, conv, m)
	}
	return acpbridge.ErrNoChannel
}

func (p providerInputs) Interrupt(ctx context.Context, conv wire.Conversation) error {
	if conv.Provider == wire.ProviderAntigravity && p.agy != nil {
		return p.agy.Interrupt(ctx, conv)
	}
	return acpbridge.ErrNoChannel
}

func (p providerInputs) Configure(ctx context.Context, conv wire.Conversation, model string, effort *wire.Effort, permission wire.PermissionMode) error {
	if conv.Provider == wire.ProviderAntigravity && p.agy != nil {
		return p.agy.Configure(ctx, conv, model, effort, permission)
	}
	return acpbridge.ErrNoChannel
}

// agyInputOf is the channel of native Antigravity chats, nil when they are off or no CLI can run their bridge.
func agyInputOf(dataDir string) *agyInput {
	if !nativeAntigravityEnabled() || appCLIBin() == "" {
		return nil
	}
	return newAgyInput(dataDir)
}

// inputsOf is the structured channel the core's conversations take, nil when no provider has one.
func inputsOf(c *core) convo.Input {
	if c == nil || c.agents == nil || c.agents.codexInput == nil && c.agents.agyInput == nil {
		return nil
	}
	return providerInputs{codex: c.agents.codexInput, agy: c.agents.agyInput}
}

// wireAgyInput gives the channel the conversations it reports to, and keeps it connected to every bridge.
func (v *v2Live) wireAgyInput(a *agyInput) {
	v.configureAgyInput(a)
	safego.Go("antigravity bridges", func() { a.mgr.Watch(context.Background()) })
}

func (v *v2Live) configureAgyInput(a *agyInput) {
	parse := v.c.cfg.Tmux.ParseSessionName
	a.tabOf = func(conv wire.Conversation) string {
		if _, _, tab, ok := parse(conv.Session); ok {
			return tab
		}
		return ""
	}
	a.convOf = func(tab string) string {
		if v.rt.Has(tab) {
			return tab
		}
		if id, _ := v.rt.FindSession(func(s string) bool {
			_, _, t, ok := parse(s)
			return ok && t == tab
		}); id != "" {
			return id
		}
		if v.c.store != nil {
			if found, ok := v.c.FindTab(tab); ok && found.Tab.SessionName != "" {
				if id := v.rt.ConvOfSession(found.Tab.SessionName); id != "" {
					return id
				}
			}
		}
		return ""
	}
	a.bind = func(tab string, st acpbridge.State) bool {
		if !agents.IsUUID(st.Session) {
			return false
		}
		bound := false
		if convID := a.conv(tab); convID != "" {
			if rec, ok := v.rt.Record(convID); ok && rec.Provider == wire.ProviderAntigravity {
				path := st.Transcript
				if path == "" || !antigravity.ValidateTranscriptPath(v.c.cfg.Home, path, st.Session) {
					path = antigravity.TranscriptPath(v.c.cfg.Home, st.Session)
				}
				if v.rt.Attach(convID, rec.Session, path, st.Session) == nil {
					bound = true
				}
				if v.c.agents != nil {
					v.c.agents.nativeStarts.bindBridge(tab, st.Session)
				}
			}
		}
		if v.c.store != nil {
			target := tab
			if _, ok := v.c.FindTab(target); !ok {
				if rec, ok := v.rt.Record(tab); ok {
					if _, _, sessionTab, ok := parse(rec.Session); ok && sessionTab != "" {
						target = sessionTab
					}
				}
			}
			if v.c.bindAntigravity(target, st) {
				bound = true
			}
		}
		return bound
	}
	a.rt.Store(v.rt)
}

// agyBridged: new native Antigravity chats run beside their bridge, so their model changes as they run.
func agyBridged() bool { return nativeAntigravityEnabled() && appCLIBin() != "" }
