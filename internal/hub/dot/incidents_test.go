package dot

import (
	"strings"
	"testing"
)

// Metis is told to take up a breakage of production only for a person with the switch, and only when it may start work
// for them at all.
func TestIncidentRuleIsForTheSwitchedPerson(t *testing.T) {
	const who = "|alice@example.com"
	run := WorkerRun{ID: "r1", UserID: "u1", TriggerKind: TriggerDelta, SafetyMode: SafetyReadOnlyDraft, PromptContext: `{"eventId":"e1","stage":"work"}`}
	for _, c := range []struct {
		name string
		gate mapGate
		told bool
	}{
		{"both", mapGate{SwitchIncidents + who: true, SwitchCodeWork + who: true}, true},
		{"no switch", mapGate{SwitchCodeWork + who: true}, false},
		{"no work of its own", mapGate{SwitchIncidents + who: true}, false},
	} {
		s, _, _, _ := setupDot(t)
		s.d.Gate = c.gate
		prompt := s.RenderWorkerPrompt(run, mskAt(2026, 12, 10, 12, 0), "")
		if got := strings.Contains(prompt, "[Поломка прода"); got != c.told {
			t.Errorf("%s: told %v", c.name, got)
		}
	}
}
