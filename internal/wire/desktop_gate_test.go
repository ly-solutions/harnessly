package wire

import (
	"slices"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestDesktopGateSelectsExactOpenQuestion(t *testing.T) {
	snapshot := ConvSnapshot{Questions: []Question{
		{ID: "q:one", ConversationID: "tab-other", State: GateState{K: GateStateOpen}},
		{ID: "q:closed", ConversationID: "tab-own", State: GateState{K: GateStateClosed}},
		{ID: "q:one", ConversationID: "tab-own", State: GateState{K: GateStateOpen}, Items: []QuestionItem{
			{Question: "Как продолжить?", Options: []QuestionOption{{Label: "Первый"}, {Label: "Второй"}}},
		}},
	}}
	gate := projectDesktopGate(snapshot, "tab-own", "q:one")
	if gate == nil || gate.Items[0].Text != "Как продолжить?" ||
		!slices.Equal(gate.Items[0].Options, []hubproto.DesktopGateOption{
			{ID: "0", Label: "Первый"}, {ID: "1", Label: "Второй"},
		}) {
		t.Fatalf("unexpected desktop gate: %+v", gate)
	}
	if projectDesktopGate(snapshot, "tab-own", "q:closed") != nil {
		t.Fatal("returned a closed gate")
	}
}
