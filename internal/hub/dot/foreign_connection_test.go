package dot

import (
	"encoding/json"
	"strings"
	"testing"
)

// A run placed on another machine is told so before it tries the event's ref, whose id only the event's machine knows.
func TestRunOnAnotherMachineIsToldTheConnectionIsNotHere(t *testing.T) {
	s, _, now, _ := setupDot(t)
	for _, tc := range []struct {
		name, connection, runsOn string
		told                     bool
	}{
		{"another machine", "cxother", "m2", true},
		{"the same machine", "cxother", "m1", false},
		{"a connection of the hub", "conn_1", "m2", false},
		{"no connection", "", "m2", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(BusDeltaContext{EventID: "e1", Type: "chat.message", Source: "telegram-account", Connection: tc.connection,
				MachineID: "m1", Ref: "harnessly connector read cxother message chat=1 id=2", Actor: "Олег"})
			run := WorkerRun{UserID: "u1", TriggerKind: TriggerDelta, SafetyMode: SafetyReadOnlyDraft, MachineID: tc.runsOn, PromptContext: string(raw)}
			prompt := s.RenderWorkerPrompt(run, *now, "")
			told := strings.Contains(prompt, "подключения cxother на этой машине нет") && strings.Contains(prompt, "telegram-account")
			if told != tc.told {
				t.Fatalf("told %t:\n%s", told, s.eventLead(run, *now))
			}
		})
	}
}
