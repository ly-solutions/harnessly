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
