package dot

import (
	"strings"
	"testing"
)

func TestRoutinePromptSendsOnlyWhatTheTaskOrders(t *testing.T) {
	for _, autonomy := range []string{"", "read", "draft"} {
		p := RoutinePromptText(RoutineStart{Name: "QR", Autonomy: autonomy, Prompt: "перешли QR"})
		if !strings.Contains(p, draftOnlyRule) || strings.Contains(p, orderedSendRule) {
			t.Fatalf("autonomy %q may send", autonomy)
		}
	}
	p := RoutinePromptText(RoutineStart{Name: "QR", Autonomy: "act", Prompt: "перешли QR"})
	if !strings.Contains(p, orderedSendRule) || strings.Contains(p, draftOnlyRule) || strings.Contains(p, "%!") {
		t.Fatal("an act routine must send what its task orders")
	}
}
