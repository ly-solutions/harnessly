package wire

import (
	"net/http/httptest"
	"slices"
	"testing"
)

func TestModelSwitchCommandScope(t *testing.T) {
	const base = `{"opId":"ask","id":"tab-current","model":"small","effort":"high"`
	for _, test := range []struct {
		opts  string
		valid bool
	}{
		{"", true},
		{`,"provider":"codex"`, true},
		{`,"provider":"codex","profile":"example"`, true},
		{`,"profile":"example"`, false},
		{`,"provider":"codex","profile":"../outside"`, false},
		{`,"provider":"unknown"`, false},
		{`,"provider":"codex","permission":"bypass"`, false},
		{`,"provider":"codex","carry":"link","now":true`, true},
		{`,"provider":"antigravity","carry":"history"`, true},
		{`,"provider":"codex","carry":"excerpt"`, false},
		{`,"carry":"link"`, false},
		{`,"now":true`, false},
	} {
		c, err := DecodeCommand(OpModel, []byte(base+test.opts+"}"))
		if (err == nil) != test.valid {
			t.Errorf("%q %+v %v", test.opts, c, err)
		}
	}
}

func TestModelSwitchCap(t *testing.T) {
	old := AllCaps
	old.ModelSwitch = false
	if !CapsOf(httptest.NewRequest("GET", "/api/v2/socket?caps=profiles,modelswitch", nil)).ModelSwitch {
		t.Fatal("missing capability")
	}
	fs := []Feature{FeatureModel, FeatureModelSwitch, FeatureMachine}
	rt := &RuntimeInfo{Features: fs}
	want := []Feature{FeatureModel, FeatureMachine}
	if !slices.Equal(featuresFor(fs, old), want) || !slices.Equal(featuresFor(fs, AllCaps), fs) {
		t.Fatal(fs)
	}
	st, cut := eventFor(MachineStatusEv{Runtime: rt}, old)
	if !cut || !slices.Equal(st.(MachineStatusEv).Runtime.Features, want) || !slices.Equal(MachineFor(Machine{Runtime: rt}, old).Runtime.Features, want) {
		t.Fatal("legacy hello would be rejected")
	}
	cv := Conversation{ID: "tab-current", Provider: ProviderClaude, PendingModel: &PendingModel{ID: "small", Provider: ProviderCodex, Profile: "team"}, ModelLog: []ModelSwitch{{ToProvider: ProviderCodex}}}
	ev, cut := eventFor(ConversationUpsertEv{Conv: cv}, old)
	if !cut || ev.(ConversationUpsertEv).Conv.PendingModel.Profile != "" || ev.(ConversationUpsertEv).Conv.ModelLog[0].ToProvider != "" {
		t.Fatal(ev)
	}
	snap := SnapshotFrame{Convs: &ConvsSnapshot{Conversations: []Conversation{cv}}, Machine: &MachineSnapshot{Machine: Machine{Runtime: rt}}}
	got := snapshotFor(snap, old)
	if got.Convs.Conversations[0].PendingModel.Provider != "" || !slices.Equal(got.Machine.Machine.Runtime.Features, want) {
		t.Fatal(got)
	}
	live := snapshotFor(snap, AllCaps)
	if live.Convs != snap.Convs || live.Machine != snap.Machine || cv.PendingModel.Profile != "team" || cv.ModelLog[0].ToProvider != ProviderCodex || len(rt.Features) != 3 {
		t.Fatal("shared snapshot mutated")
	}
}

// A page of a build that knows the switch of the agent and not where a move is gets the switch as it always was; one that
// does not know Antigravity hears nothing of a move to it.
func TestModelTransferCap(t *testing.T) {
	if !CapsOf(httptest.NewRequest("GET", "/api/v2/socket?caps=modelswitch,modeltransfer", nil)).ModelTransfer {
		t.Fatal("missing capability")
	}
	old := AllCaps
	old.ModelTransfer = false
	fs := []Feature{FeatureModelSwitch, FeatureModelTransfer, FeatureMachine}
	rt := &RuntimeInfo{Features: fs}
	want := []Feature{FeatureModelSwitch, FeatureMachine}
	ev, cut := eventFor(MachineStatusEv{Runtime: rt}, old)
	if !cut || !slices.Equal(ev.(MachineStatusEv).Runtime.Features, want) || !slices.Equal(featuresFor(fs, old), want) ||
		!slices.Equal(MachineFor(Machine{Runtime: rt}, old).Runtime.Features, want) || len(rt.Features) != 3 {
		t.Fatal(ev)
	}
	cv := Conversation{ID: "tab-current", Provider: ProviderClaude, ModelLog: []ModelSwitch{{ToProvider: ProviderAntigravity}, {ToProvider: ProviderCodex}},
		PendingModel: &PendingModel{ID: "gemini", Provider: ProviderAntigravity, Phase: TransferWaiting, Wait: TransferWaitTurn, Carry: CarryLink}}
	ev, cut = eventFor(ConversationUpsertEv{Conv: cv}, old)
	p := ev.(ConversationUpsertEv).Conv.PendingModel
	if !cut || p.Phase != "" || p.Wait != "" || p.Carry != "" || p.Provider != ProviderAntigravity {
		t.Fatalf("%+v", p)
	}
	snap := SnapshotFrame{Convs: &ConvsSnapshot{Conversations: []Conversation{cv}}, Machine: &MachineSnapshot{Machine: Machine{Runtime: rt}}}
	got := snapshotFor(snap, old)
	if got.Convs.Conversations[0].PendingModel.Phase != "" || !slices.Equal(got.Machine.Machine.Runtime.Features, want) || cv.PendingModel.Phase == "" {
		t.Fatal(got)
	}
	noAg := AllCaps
	noAg.Antigravity = false
	ev, cut = eventFor(ConversationUpsertEv{Conv: cv}, noAg)
	if c := ev.(ConversationUpsertEv).Conv; !cut || c.PendingModel != nil || len(c.ModelLog) != 1 || len(cv.ModelLog) != 2 {
		t.Fatalf("%+v", c)
	}
}
