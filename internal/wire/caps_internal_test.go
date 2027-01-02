package wire

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCapsAreReadFromTheAddress(t *testing.T) {
	for addr, want := range map[string]bool{
		"/api/v2/socket?machine=local&caps=delegation":        true,
		"/api/v2/socket?caps=voice,delegation":                true,
		"/api/v2/socket?caps=voice&caps=delegation&machine=x": true,
		"/api/v2/runtime-settings?caps=delegationx":           false,
		"/api/v2/socket?machine=local":                        false,
	} {
		if got := CapsOf(httptest.NewRequest("GET", addr, nil)).Delegation; got != want {
			t.Errorf("%s: %v", addr, got)
		}
	}
}

func TestAnOlderPageGetsNoDelegation(t *testing.T) {
	parent := "tab-parent01"
	kid := Conversation{ID: "tab-kid00001", ParentID: &parent}
	e, changed := eventFor(ConversationUpsertEv{Conv: kid}, Caps{})
	if !changed || e.(ConversationUpsertEv).Conv.ParentID != nil {
		t.Fatalf("older form: %v %#v", changed, e)
	}
	if _, changed := eventFor(ConversationUpsertEv{Conv: kid}, AllCaps); changed {
		t.Fatal("a page with the cap gets the event as it is")
	}
	if _, changed := eventFor(ConversationUpsertEv{Conv: Conversation{ID: "tab-plain0001"}}, Caps{}); changed {
		t.Fatal("a chat without a parent is the same for every page")
	}

	snap := SnapshotFrame{Ch: ChannelConvs, Convs: &ConvsSnapshot{Conversations: []Conversation{kid}}}
	if got := snapshotFor(snap, Caps{}); got.Convs.Conversations[0].ParentID != nil {
		t.Fatal("snapshot keeps the parent for an older page")
	}
	if snap.Convs.Conversations[0].ParentID == nil {
		t.Fatal("the snapshot itself is never changed")
	}

	set := RuntimeSettings{IdleStop: IdleStopOff, Delegation: &DelegationSettings{MaxChildren: 3}}
	if settingsFor(set, Caps{}).Delegation != nil || settingsFor(set, AllCaps).Delegation == nil {
		t.Fatal("settings: delegation only with the cap")
	}

	// The ring hands each page its form.
	it := ringItem{seq: 1, at: time.Now(), frame: []byte("new"), older: map[Caps][]byte{{}: []byte("old")}}
	if string(it.forCaps(AllCaps)) != "new" || string(it.forCaps(Caps{})) != "old" {
		t.Fatal("ring item forms")
	}
}

func TestASnapshotKeepsWorkflowsFromAPageThatDoesNotReadThem(t *testing.T) {
	wait := &BgWait{Agents: 1, Workflows: 2}
	conv := &ConvSnapshot{Background: []BackgroundTask{
		{ID: "a1", Kind: BgSubagent},
		{ID: "w1", Kind: BgWorkflow, Workflow: &WorkflowRun{Name: "checkout-review"}},
	}}
	convs := &ConvsSnapshot{Conversations: []Conversation{
		{ID: "tab-a", BgAgents: 3, BgWait: wait},
		{ID: "tab-b", BgAgents: 2, BgWait: &BgWait{Workflows: 2}},
	}}
	snap := SnapshotFrame{Conv: conv, Convs: convs}

	old := snapshotFor(snap, Caps{Delegation: true})
	if len(old.Conv.Background) != 1 || old.Conv.Background[0].ID != "a1" {
		t.Fatalf("background %+v", old.Conv.Background)
	}
	if a, b := old.Convs.Conversations[0], old.Convs.Conversations[1]; a.BgAgents != 1 || a.BgWait.Workflows != 0 ||
		b.BgAgents != 0 || b.BgWait != nil {
		t.Fatalf("conversations %+v %+v", a, b)
	}
	if len(conv.Background) != 2 || wait.Workflows != 2 || convs.Conversations[0].BgAgents != 3 {
		t.Fatal("the snapshot itself changed")
	}
	if got := snapshotFor(snap, AllCaps); got.Conv != conv || got.Convs != convs {
		t.Fatal("a page that reads workflows gets the snapshot as it is")
	}
}

func TestTheWorkflowsCapIsReadFromTheAddress(t *testing.T) {
	for addr, want := range map[string]bool{
		"/api/v2/socket?machine=local&caps=delegation,workflows": true,
		"/api/v2/socket?caps=delegation":                         false,
		"/api/v2/socket?caps=workflowsx":                         false,
	} {
		if got := CapsOf(httptest.NewRequest("GET", addr, nil)).Workflows; got != want {
			t.Errorf("%s: %v", addr, got)
		}
	}
}

func TestTheProfilesCapIsReadFromTheAddress(t *testing.T) {
	for addr, want := range map[string]bool{
		"/api/v2/socket?machine=local&caps=delegation,workflows,profiles": true,
		"/api/v2/machines?caps=profiles":                                  true,
		"/api/v2/socket?caps=delegation,workflows":                        false,
		"/api/v2/socket?caps=profilesx":                                   false,
	} {
		if got := CapsOf(httptest.NewRequest("GET", addr, nil)).Profiles; got != want {
			t.Errorf("%s: %v", addr, got)
		}
	}
}

func TestASnapshotKeepsProfilesFromAPageThatDoesNotReadThem(t *testing.T) {
	prof := &Model{ID: "kimi-k3.1-pro", Profile: "kimi"}
	from := &Origin{K: OriginHandoff, FromModel: &Model{ID: "grok-build-0.1", Profile: "xai"}}
	log := []ModelSwitch{{From: &Model{ID: "a", Profile: "kimi"}, To: Model{ID: "b", Profile: "kimi"}}}
	convs := &ConvsSnapshot{Conversations: []Conversation{{ID: "tab-a", Model: prof, Origin: from, ModelLog: log}, {ID: "tab-b", Model: &Model{ID: "opus"}}}}
	machine := &MachineSnapshot{Machine: Machine{Agents: []MachineAgent{{Provider: ProviderClaude, Profiles: []ProfileOffer{{ID: "kimi"}}}}}}
	snap := SnapshotFrame{Ch: ChannelConvs, Convs: convs, Machine: machine}

	old := snapshotFor(snap, Caps{Delegation: true, Workflows: true})
	a := old.Convs.Conversations[0]
	if a.Model.Profile != "" || a.Origin.FromModel.Profile != "" || a.ModelLog[0].To.Profile != "" || a.ModelLog[0].From.Profile != "" ||
		a.Model.ID != prof.ID || old.Machine.Machine.Agents[0].Profiles != nil {
		t.Fatalf("snapshot for an older page: %+v %+v", a, old.Machine.Machine.Agents)
	}
	if prof.Profile != "kimi" || from.FromModel.Profile != "xai" || log[0].To.Profile != "kimi" || machine.Machine.Agents[0].Profiles == nil {
		t.Fatal("the snapshot itself changed")
	}
	if got := snapshotFor(snap, AllCaps); got.Convs != convs || got.Machine != machine {
		t.Fatal("a page that reads profiles gets the snapshot as it is")
	}
	if _, changed := eventFor(ConversationUpsertEv{Conv: Conversation{ID: "tab-b", Model: &Model{ID: "opus"}}}, Caps{Delegation: true, Workflows: true}); changed {
		t.Fatal("a chat without a profile is the same for every page")
	}
	if got := MachineFor(machine.Machine, Caps{}); got.Agents[0].Profiles != nil || machine.Machine.Agents[0].Profiles == nil {
		t.Fatal("MachineFor")
	}
}

// A stalled message is failed{unconfirmed} for a page that does not read a stall, with the same rev, and its queue does
// not list it; a page with the cap gets it as it is. The status answer is cut the same way.
func TestAnOlderPageGetsAStallAsAnUnconfirmedFailure(t *testing.T) {
	stalled := MessageState{K: MsgQueued, Position: 1, Reason: QueuedStalled, At: 1700}
	older := Caps{Delegation: true, Workflows: true, Profiles: true}
	e, changed := eventFor(PromptStateEv{ClientID: "m1", State: stalled, Rev: 4}, older)
	ps, _ := e.(PromptStateEv)
	if !changed || ps.Rev != 4 || ps.State.K != MsgFailed || ps.State.Code != MsgFailedUnconfirmed || !ps.State.Retryable || ps.State.At != 1700 {
		t.Fatalf("prompt_state: %v %#v", changed, e)
	}
	if _, changed := eventFor(PromptStateEv{ClientID: "m1", State: stalled, Rev: 4}, AllCaps); changed {
		t.Fatal("a page with the cap gets the stall")
	}
	msg := Message{ClientID: "m1", ConversationID: "tab-a0000001", State: stalled, Rev: 4}
	if e, changed := eventFor(MessageUpsertEv{Message: msg}, older); !changed || e.(MessageUpsertEv).Message.State.K != MsgFailed {
		t.Fatalf("message_upsert: %#v", e)
	}
	q := Queue{ConversationID: "tab-a0000001", Items: []string{"m1", "m2"}, Rev: 3, Stalled: []string{"m1"}}
	e, changed = eventFor(QueueChangedEv{Queue: q}, older)
	if items := e.(QueueChangedEv).Queue.Items; !changed || len(items) != 1 || items[0] != "m2" || len(q.Items) != 2 {
		t.Fatalf("queue: %v %v", changed, items)
	}
	if _, changed := eventFor(MessageUpsertEv{Message: Message{State: MessageState{K: MsgQueued, Reason: QueuedBehind}}}, Caps{}); changed {
		t.Fatal("a message that is not stalled is the same for every page")
	}

	snap := SnapshotFrame{Ch: "conv:tab-a0000001", Conv: &ConvSnapshot{Queue: q, Messages: []Message{msg}}}
	got := snapshotFor(snap, older)
	if got.Conv.Messages[0].State.K != MsgFailed || len(got.Conv.Queue.Items) != 1 {
		t.Fatalf("snapshot: %#v", got.Conv)
	}
	if snap.Conv.Messages[0].State.K != MsgQueued || len(snap.Conv.Queue.Items) != 2 {
		t.Fatal("the snapshot itself is never changed")
	}
	if got := snapshotFor(snap, AllCaps); got.Conv != snap.Conv {
		t.Fatal("a page with the cap gets the snapshot as it is")
	}
	if !CapsOf(httptest.NewRequest("GET", "/api/v2/socket?caps=delegation,workflows,profiles,msgstatus", nil)).MsgStatus {
		t.Fatal("the cap is read")
	}
}

// the push of a change of the machine's apps is a machine_status that carries appsAt; a page that does not name
// the cap (appssync) gets the same status without it, so an open tab of an older build neither fails to decode it nor
// reads again.
func TestAppsAtGoesOnlyToAPageThatReadsIt(t *testing.T) {
	ev := MachineStatusEv{Reach: ReachOnline, Agents: []MachineAgent{}, AppsAt: 1_792_656_000_000}
	old, changed := eventFor(ev, Caps{Delegation: true, Workflows: true, Profiles: true, MsgStatus: true, Links: true, MachineInfo: true})
	if !changed || old.(MachineStatusEv).AppsAt != 0 || old.(MachineStatusEv).Reach != ReachOnline {
		t.Fatalf("a page without the cap: %+v changed=%v", old, changed)
	}
	if _, changed := eventFor(ev, AllCaps); changed {
		t.Fatal("a page with the cap is given the event as it is")
	}
	if _, changed := eventFor(MachineStatusEv{Reach: ReachOnline}, Caps{}); changed {
		t.Fatal("a status that tells no change of the apps is left alone")
	}
	// Every older form of the page that has the caps before this one is in the hub's list.
	last := olderCaps[len(olderCaps)-1]
	if !last.MachineInfo || !last.Antigravity || !last.RunsIn || !last.DesignKey || !last.ProjectRemoved || !last.NextPrompt || !last.GateReasons || !last.ModelSwitch || !last.HistoryGone || last.ModelTransfer {
		t.Fatalf("the newest older form: %+v", last)
	}
	b, err := Marshal(EvFrame{Ch: ChannelMachine, Seq: 1, E: old})
	if err != nil || strings.Contains(string(b), "appsAt") {
		t.Fatalf("%s %v", b, err)
	}
}

// GitHub #122, #124: why dictation is off and where the models came from reach only a page that reads them; an open tab
// of an older build gets the same machine without them instead of a frame it refuses.
func TestMachineInfoCap(t *testing.T) {
	at := "2026-11-20T10:00:00Z"
	rt := &RuntimeInfo{Version: "1", Proto: Proto, Features: []Feature{}, VoiceOff: VoiceOffFFmpeg}
	agents := []MachineAgent{{Provider: "codex", ModelCatalog: &ModelCatalog{Source: "models-cache", FetchedAt: &at, Warnings: []string{}}}}
	ev := MachineStatusEv{Reach: ReachOnline, Runtime: rt, Agents: agents}
	older := AllCaps
	older.MachineInfo = false
	old, changed := eventFor(ev, older)
	st := old.(MachineStatusEv)
	if !changed || st.Runtime.VoiceOff != "" || st.Agents[0].ModelCatalog != nil {
		t.Fatalf("a page without the cap: %+v changed=%v", st, changed)
	}
	if rt.VoiceOff == "" || agents[0].ModelCatalog == nil {
		t.Fatal("the event's own values were changed")
	}
	if _, changed := eventFor(ev, AllCaps); changed {
		t.Fatal("a page with the cap is given the event as it is")
	}
	m := MachineFor(Machine{Runtime: rt, Agents: agents}, older)
	if m.Runtime.VoiceOff != "" || m.Agents[0].ModelCatalog != nil {
		t.Fatalf("machine for an older page: %+v", m)
	}
	snap := snapshotFor(SnapshotFrame{Machine: &MachineSnapshot{Machine: Machine{Runtime: rt, Agents: agents}}}, older)
	if snap.Machine.Machine.Runtime.VoiceOff != "" || snap.Machine.Machine.Agents[0].ModelCatalog != nil {
		t.Fatalf("snapshot for an older page: %+v", snap.Machine.Machine)
	}
}

// GitHub #115: the provider antigravity reaches only a page that names the cap; an older page never meets the value.
func TestAntigravityCap(t *testing.T) {
	older := AllCaps
	older.Antigravity = false
	up := ConversationUpsertEv{Conv: Conversation{ID: "c1", Provider: ProviderAntigravity}}
	old, changed := eventFor(up, older)
	if rm, ok := old.(ConversationRemovedEv); !changed || !ok || rm.ID != "c1" {
		t.Fatalf("an upsert for an older page: %+v changed=%v", old, changed)
	}
	if _, changed := eventFor(up, AllCaps); changed {
		t.Fatal("a page with the cap is given the event as it is")
	}
	st := MachineStatusEv{Reach: ReachOnline, Agents: []MachineAgent{{Provider: ProviderClaude}, {Provider: ProviderAntigravity}}}
	old, changed = eventFor(st, older)
	if got := old.(MachineStatusEv).Agents; !changed || len(got) != 1 || got[0].Provider != ProviderClaude || len(st.Agents) != 2 {
		t.Fatalf("a status for an older page: %+v", got)
	}
	m := MachineFor(Machine{Agents: st.Agents}, older)
	if len(m.Agents) != 1 {
		t.Fatalf("machine for an older page: %+v", m.Agents)
	}
	snap := snapshotFor(SnapshotFrame{Convs: &ConvsSnapshot{Conversations: []Conversation{{ID: "a", Provider: ProviderAntigravity}, {ID: "b", Provider: ProviderCodex}}}}, older)
	if len(snap.Convs.Conversations) != 1 || snap.Convs.Conversations[0].ID != "b" {
		t.Fatalf("snapshot for an older page: %+v", snap.Convs.Conversations)
	}
	ss := SessionsFor([]AgentSession{{Provider: ProviderAntigravity}, {Provider: ProviderClaude}}, older)
	if len(ss) != 1 || ss[0].Provider != ProviderClaude {
		t.Fatalf("sessions for an older page: %+v", ss)
	}
}

// GitHub #124: the mode a chat's agent runs in reaches only a page that reads it; an older page gets the chat without it.
func TestRunsInCap(t *testing.T) {
	older := AllCaps
	older.RunsIn = false
	up := ConversationUpsertEv{Conv: Conversation{ID: "c1", Provider: ProviderCodex, RunsIn: PermissionBypass}}
	old, changed := eventFor(up, older)
	if got, ok := old.(ConversationUpsertEv); !changed || !ok || got.Conv.RunsIn != "" || got.Conv.ID != "c1" || up.Conv.RunsIn != PermissionBypass {
		t.Fatalf("an upsert for an older page: %+v changed=%v", old, changed)
	}
	if _, changed := eventFor(up, AllCaps); changed {
		t.Fatal("a page with the cap is given the event as it is")
	}
	convs := &ConvsSnapshot{Conversations: []Conversation{up.Conv}}
	snap := snapshotFor(SnapshotFrame{Convs: convs}, older)
	if snap.Convs.Conversations[0].RunsIn != "" || convs.Conversations[0].RunsIn != PermissionBypass {
		t.Fatalf("snapshot for an older page: %+v", snap.Convs.Conversations)
	}
	if got := snapshotFor(SnapshotFrame{Convs: convs}, AllCaps); got.Convs != convs {
		t.Fatal("a page with the cap gets the snapshot as it is")
	}
}

// The hint of the next message and the settings that came with it reach only a page that reads them.
func TestNextPromptCap(t *testing.T) {
	older := AllCaps
	older.NextPrompt = false
	hint := &NextPrompt{Text: "run the tests", TurnID: "c:1#0", By: NextPromptByModel}
	up := ConversationUpsertEv{Conv: Conversation{ID: "c1", Provider: ProviderClaude, NextPrompt: hint}}
	old, changed := eventFor(up, older)
	if got, ok := old.(ConversationUpsertEv); !changed || !ok || got.Conv.NextPrompt != nil || up.Conv.NextPrompt != hint {
		t.Fatalf("an upsert for an older page: %+v changed=%v", old, changed)
	}
	if _, changed := eventFor(up, AllCaps); changed {
		t.Fatal("a page with the cap is given the event as it is")
	}
	convs := &ConvsSnapshot{Conversations: []Conversation{up.Conv}}
	if snap := snapshotFor(SnapshotFrame{Convs: convs}, older); snap.Convs.Conversations[0].NextPrompt != nil || convs.Conversations[0].NextPrompt != hint {
		t.Fatalf("snapshot for an older page: %+v", snap.Convs.Conversations)
	}
	set := DefaultRuntimeSettings()
	if got := settingsFor(set, older); got.AutoTitles != "" || got.NextPrompt != "" {
		t.Fatalf("settings for an older page: %+v", got)
	}
	if got := settingsFor(set, AllCaps); got.AutoTitles != On || got.NextPrompt != NextPromptEverywhere {
		t.Fatalf("settings nobody set: %+v", got)
	}
}

// A page that does not read project_removed gets the removal of a conversation it does not hold, at the same seq.
func TestAPageWithoutProjectRemovedGetsAnEventItReads(t *testing.T) {
	ev := ProjectRemovedEv{ID: "prj-1"}
	older := AllCaps
	older.ProjectRemoved = false
	old, changed := eventFor(ev, older)
	if gone, ok := old.(ConversationRemovedEv); !changed || !ok || gone.ID != "tab-prj-1" {
		t.Fatalf("an older page got %+v (%v)", old, changed)
	}
	if _, changed := eventFor(ev, AllCaps); changed {
		t.Fatal("a page that reads the event got another one")
	}
}

// A page that does not read how a gate ended without it is told what it was told before: the agent went on.
func TestGateReasonsCap(t *testing.T) {
	// Exercise the last client before gate reasons, even as later capabilities are added.
	var older Caps
	for _, caps := range olderCaps {
		if caps.GateReasons {
			break
		}
		older = caps
	}
	if !older.NextPrompt || older.GateReasons {
		t.Fatalf("missing client immediately before gate reasons: %+v", older)
	}
	for _, reason := range []GateCloseReason{ClosedInTerminal, ClosedExpired} {
		ev := GateUpdatedEv{ID: "q:toolu_1", State: GateState{K: GateStateClosed, Reason: reason}}
		old, changed := eventFor(ev, older)
		if got := old.(GateUpdatedEv); !changed || got.State.Reason != ClosedAgentMovedOn || got.ID != ev.ID {
			t.Fatalf("%s for an older page: %+v changed=%v", reason, old, changed)
		}
		if _, changed := eventFor(ev, AllCaps); changed {
			t.Fatal("a page with the cap is given the event as it is")
		}
		cv := &ConvSnapshot{Questions: []Question{{ID: "q:toolu_1", State: ev.State}}, Permissions: []Permission{{ID: "p:toolu_2", State: ev.State}}}
		snap := snapshotFor(SnapshotFrame{Conv: cv}, older)
		if snap.Conv.Questions[0].State.Reason != ClosedAgentMovedOn || snap.Conv.Permissions[0].State.Reason != ClosedAgentMovedOn ||
			cv.Questions[0].State.Reason != reason || cv.Permissions[0].State.Reason != reason {
			t.Fatalf("%s in a snapshot for an older page: %+v", reason, snap.Conv)
		}
		if got := snapshotFor(SnapshotFrame{Conv: cv}, AllCaps); got.Conv != cv {
			t.Fatal("a page with the cap gets the snapshot as it is")
		}
	}
	turnEnded := GateUpdatedEv{ID: "q:toolu_1", State: GateState{K: GateStateClosed, Reason: ClosedTurnEnded}}
	if _, changed := eventFor(turnEnded, older); changed {
		t.Fatal("a reason the page reads was changed")
	}
}
