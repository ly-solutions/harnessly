package wire

import (
	"net/http"
	"slices"
	"strings"
)

// Cap is an optional part of the frames that a page says it reads. The page decodes strictly and an open tab keeps
// its build after a new runtime ships, so the runtime sends a newer field or value only to a page that asked for it.
// A page asks in the socket's address (?caps=delegation,...), not in hello: a runtime older than the page refuses any
// field of hello it does not know, and ignores a query it does not read. Its HTTP calls that carry such a part name
// the caps the same way.
type Cap string

const (
	// CapDelegation: the page reads Conversation.ParentID and RuntimeSettings.Delegation (README 63).
	CapDelegation Cap = "delegation"
	// CapWorkflows: the page reads the workflow kind of a background task, its run (BackgroundTask.Workflow) and
	// BgWait.Workflows (README 52).
	CapWorkflows Cap = "workflows"
	// CapProfiles: the page reads the backend profiles (README 64): MachineAgent.Profiles and Model.Profile.
	CapProfiles Cap = "profiles"
	// CapMsgStatus: the page reads a message queued stalled (QueuedStalled) and lists it in the queue (README 65).
	CapMsgStatus Cap = "msgstatus"
	// CapLinks: the page reads the output kinds task and commit (README 72).
	CapLinks Cap = "links"
	// CapAppsSync: the page reads MachineStatusEv.AppsAt, the push of a change of the machine's installed apps.
	CapAppsSync Cap = "appssync"
	// CapMachineInfo: the page reads why a machine has no dictation (RuntimeInfo.VoiceOff) and where an agent's model
	// list came from (MachineAgent.ModelCatalog), GitHub #122 and #124.
	CapMachineInfo Cap = "machineinfo"
	// CapAntigravity: the page knows the provider antigravity (GitHub #115): a conversation, an agent of the machine,
	// a session or the origin of a handoff may name it. Any other page gets the machine and the lists without it.
	CapAntigravity Cap = "antigravity"
	// CapRunsIn: the page reads the permission mode a chat's agent runs in (Conversation.RunsIn), GitHub #124
	// (README 77).
	CapRunsIn Cap = "runsin"
	// CapDesignKey: the page reads the card key of a shared Sinopia project (the cardKey of the hub's store-library
	// answer), GitHub #179. Without it the hub lists one card per slug, as before.
	CapDesignKey Cap = "designkey"
	// CapProjectRemoved: the page reads the event project_removed (README 80).
	CapProjectRemoved Cap = "projectremoved"
	// CapNextPrompt: the page reads the hint of the next message (Conversation.NextPrompt) and the two settings that came
	// with it, RuntimeSettings.NextPrompt and RuntimeSettings.AutoTitles (README 81).
	CapNextPrompt Cap = "nextprompt"
	// CapGateReasons: the page reads that a gate was answered in the terminal (ClosedInTerminal) and that its time ran
	// out (ClosedExpired). Without it both are ClosedAgentMovedOn, as before (README 82).
	CapGateReasons Cap = "gatereasons"
	// CapModelSwitch: this build recognizes the model-switch feature and the
	// destination fields on pending changes and their final log entry.
	CapModelSwitch Cap = "modelswitch"
	// CapHistoryGone: the page reads that a chat's agent has nothing left to go on from (Conversation.HistoryGone,
	// README 83).
	CapHistoryGone Cap = "historygone"
	// CapModelTransfer: the page reads the feature model-transfer and where a chat's move to another agent is
	// (PendingModel.Phase, Wait and Carry).
	CapModelTransfer Cap = "modeltransfer"
)

// Caps is what a page reads.
type Caps struct {
	Delegation     bool
	Workflows      bool
	Profiles       bool
	MsgStatus      bool
	Links          bool
	AppsSync       bool
	MachineInfo    bool
	Antigravity    bool
	RunsIn         bool
	DesignKey      bool
	ProjectRemoved bool
	NextPrompt     bool
	GateReasons    bool
	ModelSwitch    bool
	HistoryGone    bool
	ModelTransfer  bool
}

// CapsOf reads the caps a page named in its request's address; an unknown one is ignored.
func CapsOf(r *http.Request) Caps {
	var names []string
	for _, v := range r.URL.Query()["caps"] {
		names = append(names, strings.Split(v, ",")...)
	}
	return Caps{Delegation: slices.Contains(names, string(CapDelegation)), Workflows: slices.Contains(names, string(CapWorkflows)),
		Profiles: slices.Contains(names, string(CapProfiles)), MsgStatus: slices.Contains(names, string(CapMsgStatus)),
		Links: slices.Contains(names, string(CapLinks)), AppsSync: slices.Contains(names, string(CapAppsSync)),
		MachineInfo: slices.Contains(names, string(CapMachineInfo)), Antigravity: slices.Contains(names, string(CapAntigravity)),
		RunsIn: slices.Contains(names, string(CapRunsIn)), DesignKey: slices.Contains(names, string(CapDesignKey)),
		ProjectRemoved: slices.Contains(names, string(CapProjectRemoved)), NextPrompt: slices.Contains(names, string(CapNextPrompt)),
		GateReasons: slices.Contains(names, string(CapGateReasons)), ModelSwitch: slices.Contains(names, string(CapModelSwitch)),
		HistoryGone: slices.Contains(names, string(CapHistoryGone)), ModelTransfer: slices.Contains(names, string(CapModelTransfer))}
}

// AllCaps reads every optional part.
var AllCaps = Caps{Delegation: true, Workflows: true, Profiles: true, MsgStatus: true, Links: true, AppsSync: true, MachineInfo: true, Antigravity: true,
	RunsIn: true, DesignKey: true, ProjectRemoved: true, NextPrompt: true, GateReasons: true, ModelSwitch: true, HistoryGone: true, ModelTransfer: true}

// olderCaps is every Caps short of AllCaps that a page may have: the forms an event can go out in besides its own.
// Each cap came with a build of the page that read the ones before it.
var olderCaps = []Caps{{}, {Delegation: true}, {Delegation: true, Workflows: true}, {Delegation: true, Workflows: true, Profiles: true},
	{Delegation: true, Workflows: true, Profiles: true, MsgStatus: true}, {Delegation: true, Workflows: true, Profiles: true, MsgStatus: true, Links: true},
	{Delegation: true, Workflows: true, Profiles: true, MsgStatus: true, Links: true, AppsSync: true},
	{Delegation: true, Workflows: true, Profiles: true, MsgStatus: true, Links: true, AppsSync: true, MachineInfo: true},
	{Delegation: true, Workflows: true, Profiles: true, MsgStatus: true, Links: true, AppsSync: true, MachineInfo: true, Antigravity: true},
	{Delegation: true, Workflows: true, Profiles: true, MsgStatus: true, Links: true, AppsSync: true, MachineInfo: true, Antigravity: true, RunsIn: true},
	{Delegation: true, Workflows: true, Profiles: true, MsgStatus: true, Links: true, AppsSync: true, MachineInfo: true, Antigravity: true, RunsIn: true, DesignKey: true},
	{Delegation: true, Workflows: true, Profiles: true, MsgStatus: true, Links: true, AppsSync: true, MachineInfo: true, Antigravity: true, RunsIn: true, DesignKey: true, ProjectRemoved: true},
	{Delegation: true, Workflows: true, Profiles: true, MsgStatus: true, Links: true, AppsSync: true, MachineInfo: true, Antigravity: true, RunsIn: true, DesignKey: true, ProjectRemoved: true, NextPrompt: true},
	{Delegation: true, Workflows: true, Profiles: true, MsgStatus: true, Links: true, AppsSync: true, MachineInfo: true, Antigravity: true, RunsIn: true, DesignKey: true, ProjectRemoved: true, NextPrompt: true, GateReasons: true},
	{Delegation: true, Workflows: true, Profiles: true, MsgStatus: true, Links: true, AppsSync: true, MachineInfo: true, Antigravity: true, RunsIn: true, DesignKey: true, ProjectRemoved: true, NextPrompt: true, GateReasons: true, ModelSwitch: true},
	{Delegation: true, Workflows: true, Profiles: true, MsgStatus: true, Links: true, AppsSync: true, MachineInfo: true, Antigravity: true, RunsIn: true, DesignKey: true, ProjectRemoved: true, NextPrompt: true, GateReasons: true, ModelSwitch: true, HistoryGone: true}}

// eventFor is e as a page with caps gets it, and whether it differs from e.
func eventFor(e Event, caps Caps) (Event, bool) {
	changed := false
	if !caps.Delegation {
		if up, ok := e.(ConversationUpsertEv); ok && up.Conv.ParentID != nil {
			up.Conv.ParentID = nil
			e, changed = up, true
		}
	}
	if !caps.Workflows {
		if old, ok := withoutWorkflows(e); ok {
			e, changed = old, true
		}
	}
	if !caps.Profiles {
		if old, ok := withoutProfiles(e); ok {
			e, changed = old, true
		}
	}
	if !caps.MsgStatus {
		if old, ok := withoutStall(e); ok {
			e, changed = old, true
		}
	}
	if !caps.Links {
		if old, ok := withoutLinks(e); ok {
			e, changed = old, true
		}
	}
	if !caps.AppsSync {
		if st, ok := e.(MachineStatusEv); ok && st.AppsAt != 0 {
			st.AppsAt = 0
			e, changed = st, true
		}
	}
	if !caps.MachineInfo {
		if st, ok := e.(MachineStatusEv); ok {
			rt, rtCut := runtimeWithoutInfo(st.Runtime)
			agents, agentsCut := agentsWithoutInfo(st.Agents)
			if rtCut || agentsCut {
				st.Runtime, st.Agents = rt, agents
				e, changed = st, true
			}
		}
	}
	if !caps.Antigravity {
		if old, ok := withoutAntigravity(e); ok {
			e, changed = old, true
		}
	}
	if !caps.RunsIn {
		if up, ok := e.(ConversationUpsertEv); ok && up.Conv.RunsIn != "" {
			up.Conv.RunsIn = ""
			e, changed = up, true
		}
	}
	if !caps.NextPrompt {
		if up, ok := e.(ConversationUpsertEv); ok && up.Conv.NextPrompt != nil {
			up.Conv.NextPrompt = nil
			e, changed = up, true
		}
	}
	if !caps.HistoryGone {
		if up, ok := e.(ConversationUpsertEv); ok && up.Conv.HistoryGone {
			up.Conv.HistoryGone = false
			e, changed = up, true
		}
	}
	if !caps.ProjectRemoved {
		// The removal of a conversation the page does not hold (it reads only an id of the form tab-…): it changes nothing there, and the seq stays without a gap.
		// The page shows the project, empty, until it is loaded again.
		if gone, ok := e.(ProjectRemovedEv); ok {
			e, changed = ConversationRemovedEv{ID: "tab-" + gone.ID}, true
		}
	}
	if !caps.GateReasons {
		if up, ok := e.(GateUpdatedEv); ok {
			if st, cut := stateWithoutReasons(up.State); cut {
				up.State = st
				e, changed = up, true
			}
		}
	}
	if !caps.ModelSwitch || !caps.ModelTransfer {
		switch ev := e.(type) {
		case MachineStatusEv:
			if rt, cut := runtimeWithoutSwitch(ev.Runtime, caps); cut {
				ev.Runtime = rt
				return ev, true
			}
		case ConversationUpsertEv:
			if cv, cut := convWithoutSwitch(ev.Conv, caps); cut {
				ev.Conv = cv
				return ev, true
			}
		}
	}
	return e, changed
}

// Older builds decode feature names as a closed list. One unknown entry
// invalidates the entire welcome frame, even when optional fields are ignored.
func featuresFor(fs []Feature, caps Caps) []Feature {
	unread := func(f Feature) bool {
		return f == FeatureModelSwitch && !caps.ModelSwitch || f == FeatureModelTransfer && !caps.ModelTransfer
	}
	if !slices.ContainsFunc(fs, unread) {
		return fs
	}
	return slices.DeleteFunc(slices.Clone(fs), unread)
}

func runtimeWithoutSwitch(rt *RuntimeInfo, caps Caps) (*RuntimeInfo, bool) {
	if rt == nil {
		return rt, false
	}
	fs := featuresFor(rt.Features, caps)
	if len(fs) == len(rt.Features) {
		return rt, false
	}
	cp := *rt
	cp.Features = fs
	return &cp, true
}

func convWithoutSwitch(cv Conversation, caps Caps) (Conversation, bool) {
	changed := false
	if p := cv.PendingModel; p != nil && !caps.ModelTransfer && (p.Phase != "" || p.Wait != "" || p.Carry != "") {
		cp := *p
		cp.Phase, cp.Wait, cp.Carry = "", "", ""
		cv.PendingModel = &cp
		changed = true
	}
	if caps.ModelSwitch {
		return cv, changed
	}
	if p := cv.PendingModel; p != nil && (p.Provider != "" || p.Profile != "") {
		cp := *p
		cp.Provider, cp.Profile = "", ""
		cv.PendingModel = &cp
		changed = true
	}
	if slices.ContainsFunc(cv.ModelLog, func(m ModelSwitch) bool { return m.ToProvider != "" }) {
		cv.ModelLog = slices.Clone(cv.ModelLog)
		for i := range cv.ModelLog {
			cv.ModelLog[i].ToProvider = ""
		}
		changed = true
	}
	return cv, changed
}

// stateWithoutReasons is st as a page without CapGateReasons reads it: the agent went on past the gate.
func stateWithoutReasons(st GateState) (GateState, bool) {
	if st.K != GateStateClosed || st.Reason != ClosedInTerminal && st.Reason != ClosedExpired {
		return st, false
	}
	st.Reason = ClosedAgentMovedOn
	return st, true
}

// convWithoutReasons is cv with the gates a page without CapGateReasons reads; cv itself is not changed.
func convWithoutReasons(cv ConvSnapshot) (ConvSnapshot, bool) {
	newer := func(st GateState) bool { _, cut := stateWithoutReasons(st); return cut }
	changed := false
	if slices.ContainsFunc(cv.Questions, func(q Question) bool { return newer(q.State) }) {
		cv.Questions, changed = slices.Clone(cv.Questions), true
		for i := range cv.Questions {
			cv.Questions[i].State, _ = stateWithoutReasons(cv.Questions[i].State)
		}
	}
	if slices.ContainsFunc(cv.Permissions, func(p Permission) bool { return newer(p.State) }) {
		cv.Permissions, changed = slices.Clone(cv.Permissions), true
		for i := range cv.Permissions {
			cv.Permissions[i].State, _ = stateWithoutReasons(cv.Permissions[i].State)
		}
	}
	return cv, changed
}

// withoutAntigravity is e as a page that does not know the provider antigravity gets it. Such a page never learned of
// an antigravity conversation: its upsert is a removal of an id it does not hold (the seq stays without a gap).
func withoutAntigravity(e Event) (Event, bool) {
	switch e := e.(type) {
	case ConversationUpsertEv:
		if e.Conv.Provider == ProviderAntigravity {
			return ConversationRemovedEv{ID: e.Conv.ID}, true
		}
		if conv, changed := convWithoutAntigravity(e.Conv); changed {
			return ConversationUpsertEv{Conv: conv}, true
		}
	case MachineStatusEv:
		if agents, cut := agentsWithoutAntigravity(e.Agents); cut {
			e.Agents = agents
			return e, true
		}
	}
	return e, false
}

// convWithoutAntigravity is c without what names antigravity in it: where it came from, a move to it that waits, the
// moves to it and to the agents after it.
func convWithoutAntigravity(c Conversation) (Conversation, bool) {
	changed := false
	if c.Origin != nil && c.Origin.FromProvider == ProviderAntigravity {
		c.Origin, changed = nil, true
	}
	if c.PendingModel != nil && c.PendingModel.Provider == ProviderAntigravity {
		c.PendingModel, changed = nil, true
	}
	isAg := func(s ModelSwitch) bool { return s.ToProvider == ProviderAntigravity }
	if slices.ContainsFunc(c.ModelLog, isAg) {
		c.ModelLog, changed = slices.DeleteFunc(slices.Clone(c.ModelLog), isAg), true
	}
	return c, changed
}

func agentsWithoutAntigravity(as []MachineAgent) ([]MachineAgent, bool) {
	isAg := func(a MachineAgent) bool { return a.Provider == ProviderAntigravity }
	if !slices.ContainsFunc(as, isAg) {
		return as, false
	}
	return slices.DeleteFunc(slices.Clone(as), isAg), true
}

// SessionsFor is the agent sessions as a page with caps reads them.
func SessionsFor(list []AgentSession, caps Caps) []AgentSession {
	if caps.Antigravity {
		return list
	}
	return slices.DeleteFunc(slices.Clone(list), func(s AgentSession) bool { return s.Provider == ProviderAntigravity })
}

// runtimeWithoutInfo is r as a page without CapMachineInfo reads it; r itself is never changed.
func runtimeWithoutInfo(r *RuntimeInfo) (*RuntimeInfo, bool) {
	if r == nil || r.VoiceOff == "" {
		return r, false
	}
	c := *r
	c.VoiceOff = ""
	return &c, true
}

// agentsWithoutInfo is as as a page without CapMachineInfo reads them; as itself is never changed.
func agentsWithoutInfo(as []MachineAgent) ([]MachineAgent, bool) {
	if !slices.ContainsFunc(as, func(a MachineAgent) bool { return a.ModelCatalog != nil }) {
		return as, false
	}
	out := slices.Clone(as)
	for i := range out {
		out[i].ModelCatalog = nil
	}
	return out, true
}

// machineWithoutInfo is m as a page without CapMachineInfo reads it.
func machineWithoutInfo(m Machine) (Machine, bool) {
	rt, rtCut := runtimeWithoutInfo(m.Runtime)
	agents, agentsCut := agentsWithoutInfo(m.Agents)
	m.Runtime, m.Agents = rt, agents
	return m, rtCut || agentsCut
}

// turnWithoutLinks is t without the outputs a page without CapLinks does not read; t's own slice is not changed.
func turnWithoutLinks(t Turn) (Turn, bool) {
	if !slices.ContainsFunc(t.Outputs, linkOutput) {
		return t, false
	}
	t.Outputs = slices.DeleteFunc(slices.Clone(t.Outputs), linkOutput)
	if len(t.Outputs) == 0 {
		t.Outputs = nil
	}
	return t, true
}

// turnsWithoutLinks is ts with every turn as turnWithoutLinks makes it; ts itself is not changed.
func turnsWithoutLinks(ts []Turn) ([]Turn, bool) {
	if !slices.ContainsFunc(ts, func(t Turn) bool { return slices.ContainsFunc(t.Outputs, linkOutput) }) {
		return ts, false
	}
	out := slices.Clone(ts)
	for i := range out {
		out[i], _ = turnWithoutLinks(out[i])
	}
	return out, true
}

// withoutLinks is e as a page that does not read the task and commit outputs gets it, and whether it differs from e.
func withoutLinks(e Event) (Event, bool) {
	switch e := e.(type) {
	case TurnStartedEv:
		if t, ok := turnWithoutLinks(e.Turn); ok {
			e.Turn = t
			return e, true
		}
	case TurnFinishedEv:
		if t, ok := turnWithoutLinks(e.Turn); ok {
			e.Turn = t
			return e, true
		}
	case TurnFailedEv:
		if t, ok := turnWithoutLinks(e.Turn); ok {
			e.Turn = t
			return e, true
		}
	case FeedResetEv:
		if ts, ok := turnsWithoutLinks(e.Turns); ok {
			e.Turns = ts
			return e, true
		}
	}
	return e, false
}

// TurnsPageFor is p as a page with caps reads it.
func TurnsPageFor(p TurnsPage, caps Caps) TurnsPage {
	if !caps.Links {
		p.Turns, _ = turnsWithoutLinks(p.Turns)
	}
	return p
}

// stalledAsFailed is the state a page without CapMsgStatus holds a stalled message in: the unconfirmed failure it
// got before there was a stall, which its Retry and Delete answer the same way. A stalled state keeps the moment of the
// stall in At (not on the wire for queued).
func stalledAsFailed(s MessageState) (MessageState, bool) {
	if s.K != MsgQueued || s.Reason != QueuedStalled {
		return s, false
	}
	return MessageState{K: MsgFailed, Code: MsgFailedUnconfirmed, Retryable: true, At: s.At}, true
}

// messageWithoutStall is m as a page without CapMsgStatus reads it.
func messageWithoutStall(m Message) Message {
	if st, ok := stalledAsFailed(m.State); ok {
		m.State = st
	}
	return m
}

// queueWithoutStall is q without its stalled items; q's own slice is not changed.
func queueWithoutStall(q Queue) (Queue, bool) {
	if len(q.Stalled) == 0 {
		return q, false
	}
	q.Items = slices.DeleteFunc(slices.Clone(q.Items), func(id string) bool { return slices.Contains(q.Stalled, id) })
	return q, true
}

// withoutStall is e as a page that does not read a stall gets it, and whether it differs from e: a stalled message is
// failed{unconfirmed} there (same rev), and the queue does not list it.
func withoutStall(e Event) (Event, bool) {
	switch e := e.(type) {
	case PromptStateEv:
		if st, ok := stalledAsFailed(e.State); ok {
			e.State = st
			return e, true
		}
	case MessageUpsertEv:
		if _, ok := stalledAsFailed(e.Message.State); ok {
			return MessageUpsertEv{Message: messageWithoutStall(e.Message)}, true
		}
	case QueueChangedEv:
		if q, ok := queueWithoutStall(e.Queue); ok {
			e.Queue = q
			return e, true
		}
	}
	return e, false
}

// withoutProfiles is e as a page that does not read profiles gets it, and whether it differs from e: the profile of a
// conversation's model and the profiles a machine offers are left out (such a page draws a Kimi chat as a Claude one
// on a model it does not know, and offers no profile to start).
func withoutProfiles(e Event) (Event, bool) {
	switch e := e.(type) {
	case MachineStatusEv:
		if agents, changed := agentsWithoutProfiles(e.Agents); changed {
			e.Agents = agents
			return e, true
		}
	case ConversationUpsertEv:
		if conv, changed := convWithoutProfile(e.Conv); changed {
			return ConversationUpsertEv{Conv: conv}, true
		}
	}
	return e, false
}

// convWithoutProfile is c without the profile of any model it names; c's own slices are not changed.
func convWithoutProfile(c Conversation) (Conversation, bool) {
	changed := false
	if p := c.PendingModel; p != nil && p.Profile != "" {
		cp := *p
		cp.Profile, cp.Provider = "", ""
		c.PendingModel, changed = &cp, true
	}
	if m, ok := modelWithoutProfile(c.Model); ok {
		c.Model, changed = m, true
	}
	if o := c.Origin; o != nil {
		if m, ok := modelWithoutProfile(o.FromModel); ok {
			cp := *o
			cp.FromModel = m
			c.Origin, changed = &cp, true
		}
	}
	if slices.ContainsFunc(c.ModelLog, func(s ModelSwitch) bool { return s.To.Profile != "" || (s.From != nil && s.From.Profile != "") }) {
		log := slices.Clone(c.ModelLog)
		for i := range log {
			log[i].From, _ = modelWithoutProfile(log[i].From)
			log[i].To.Profile = ""
		}
		c.ModelLog, changed = log, true
	}
	return c, changed
}

// withoutWorkflows is e as a page that does not read workflows gets it, and whether it differs from e. Such a page
// never learned of a workflow: its upsert is a removal of an id it does not hold (the seq stays without a gap), and
// a conversation no longer counts the workflows it waits for.
func withoutWorkflows(e Event) (Event, bool) {
	switch e := e.(type) {
	case BackgroundUpsertEv:
		if e.Task.Kind == BgWorkflow {
			return BackgroundRemovedEv{ID: e.Task.ID}, true
		}
	case ConversationUpsertEv:
		if conv, changed := convWithoutWorkflows(e.Conv); changed {
			return ConversationUpsertEv{Conv: conv}, true
		}
	}
	return e, false
}

func convWithoutWorkflows(c Conversation) (Conversation, bool) {
	if c.BgWait == nil || c.BgWait.Workflows == 0 {
		return c, false
	}
	w := *c.BgWait
	c.BgAgents -= w.Workflows
	w.Workflows = 0
	c.BgWait = &w
	if w.Total() == 0 {
		c.BgWait = nil
	}
	return c, true
}

// snapshotFor is f as a page with caps gets it; f itself is never changed.
func snapshotFor(f SnapshotFrame, caps Caps) SnapshotFrame {
	if !caps.ModelSwitch || !caps.ModelTransfer {
		if f.Machine != nil {
			if rt, cut := runtimeWithoutSwitch(f.Machine.Machine.Runtime, caps); cut {
				m := *f.Machine
				m.Machine.Runtime = rt
				f.Machine = &m
			}
		}
		if f.Convs != nil {
			cs := *f.Convs
			cloned := false
			for i, cv := range cs.Conversations {
				if old, cut := convWithoutSwitch(cv, caps); cut {
					if !cloned {
						cs.Conversations = slices.Clone(cs.Conversations)
						cloned = true
					}
					cs.Conversations[i] = old
				}
			}
			if cloned {
				f.Convs = &cs
			}
		}
	}
	if !caps.Delegation && f.Convs != nil && slices.ContainsFunc(f.Convs.Conversations, delegated) {
		cs := *f.Convs
		cs.Conversations = slices.Clone(cs.Conversations)
		for i := range cs.Conversations {
			cs.Conversations[i].ParentID = nil
		}
		f.Convs = &cs
	}
	if !caps.Workflows {
		if f.Convs != nil {
			cs := *f.Convs
			cs.Conversations = slices.Clone(cs.Conversations)
			for i := range cs.Conversations {
				cs.Conversations[i], _ = convWithoutWorkflows(cs.Conversations[i])
			}
			f.Convs = &cs
		}
		if f.Conv != nil && slices.ContainsFunc(f.Conv.Background, isWorkflowTask) {
			cv := *f.Conv
			cv.Background = slices.DeleteFunc(slices.Clone(cv.Background), isWorkflowTask)
			f.Conv = &cv
		}
	}
	if !caps.Profiles {
		if f.Convs != nil && slices.ContainsFunc(f.Convs.Conversations, func(c Conversation) bool { _, changed := convWithoutProfile(c); return changed }) {
			cs := *f.Convs
			cs.Conversations = slices.Clone(cs.Conversations)
			for i := range cs.Conversations {
				cs.Conversations[i], _ = convWithoutProfile(cs.Conversations[i])
			}
			f.Convs = &cs
		}
		if f.Machine != nil {
			if agents, changed := agentsWithoutProfiles(f.Machine.Machine.Agents); changed {
				m := *f.Machine
				m.Machine.Agents = agents
				f.Machine = &m
			}
		}
	}
	if !caps.MachineInfo && f.Machine != nil {
		if mm, cut := machineWithoutInfo(f.Machine.Machine); cut {
			m := *f.Machine
			m.Machine = mm
			f.Machine = &m
		}
	}
	if !caps.Antigravity {
		if f.Convs != nil && slices.ContainsFunc(f.Convs.Conversations, func(c Conversation) bool {
			_, changed := convWithoutAntigravity(c)
			return changed || c.Provider == ProviderAntigravity
		}) {
			cs := *f.Convs
			cs.Conversations = slices.DeleteFunc(slices.Clone(cs.Conversations), func(c Conversation) bool { return c.Provider == ProviderAntigravity })
			for i := range cs.Conversations {
				cs.Conversations[i], _ = convWithoutAntigravity(cs.Conversations[i])
			}
			f.Convs = &cs
		}
		if f.Machine != nil {
			if agents, cut := agentsWithoutAntigravity(f.Machine.Machine.Agents); cut {
				m := *f.Machine
				m.Machine.Agents = agents
				f.Machine = &m
			}
		}
	}
	if !caps.RunsIn && f.Convs != nil && slices.ContainsFunc(f.Convs.Conversations, func(c Conversation) bool { return c.RunsIn != "" }) {
		cs := *f.Convs
		cs.Conversations = slices.Clone(cs.Conversations)
		for i := range cs.Conversations {
			cs.Conversations[i].RunsIn = ""
		}
		f.Convs = &cs
	}
	if !caps.NextPrompt && f.Convs != nil && slices.ContainsFunc(f.Convs.Conversations, func(c Conversation) bool { return c.NextPrompt != nil }) {
		cs := *f.Convs
		cs.Conversations = slices.Clone(cs.Conversations)
		for i := range cs.Conversations {
			cs.Conversations[i].NextPrompt = nil
		}
		f.Convs = &cs
	}
	if !caps.HistoryGone && f.Convs != nil && slices.ContainsFunc(f.Convs.Conversations, func(c Conversation) bool { return c.HistoryGone }) {
		cs := *f.Convs
		cs.Conversations = slices.Clone(cs.Conversations)
		for i := range cs.Conversations {
			cs.Conversations[i].HistoryGone = false
		}
		f.Convs = &cs
	}
	if !caps.Links && f.Conv != nil {
		if turns, cut := turnsWithoutLinks(f.Conv.Turns); cut {
			cv := *f.Conv
			cv.Turns = turns
			f.Conv = &cv
		}
	}
	if !caps.GateReasons && f.Conv != nil {
		if cv, cut := convWithoutReasons(*f.Conv); cut {
			f.Conv = &cv
		}
	}
	if !caps.MsgStatus && f.Conv != nil {
		q, cut := queueWithoutStall(f.Conv.Queue)
		stalled := slices.ContainsFunc(f.Conv.Messages, func(m Message) bool { _, ok := stalledAsFailed(m.State); return ok })
		if cut || stalled {
			cv := *f.Conv
			cv.Queue = q
			cv.Messages = slices.Clone(cv.Messages)
			for i := range cv.Messages {
				cv.Messages[i] = messageWithoutStall(cv.Messages[i])
			}
			f.Conv = &cv
		}
	}
	return f
}

// MachineFor is m as a page with caps gets it; m itself is never changed.
func MachineFor(m Machine, caps Caps) Machine {
	m.Runtime, _ = runtimeWithoutSwitch(m.Runtime, caps)
	if !caps.Profiles {
		m.Agents, _ = agentsWithoutProfiles(m.Agents)
	}
	if !caps.MachineInfo {
		m, _ = machineWithoutInfo(m)
	}
	if !caps.Antigravity {
		m.Agents, _ = agentsWithoutAntigravity(m.Agents)
	}
	return m
}

func isWorkflowTask(t BackgroundTask) bool { return t.Kind == BgWorkflow }

func delegated(c Conversation) bool { return c.ParentID != nil }

// settingsFor is s as a page with caps reads it.
func settingsFor(s RuntimeSettings, caps Caps) RuntimeSettings {
	if !caps.Delegation {
		s.Delegation = nil
	}
	if !caps.NextPrompt {
		s.AutoTitles, s.NextPrompt = "", ""
	}
	return s
}
