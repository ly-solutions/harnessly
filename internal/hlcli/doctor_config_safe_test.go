package hlcli

import (
	"strings"
	"testing"
)

// An older machine's safe is moved by its person: doctor says how, and speaks of a line only for the rest.
func TestAnOlderMachinesSafeSaysHowToMove(t *testing.T) {
	t.Setenv("RUNTIME_LOCALE", "en")
	var m machineConfig
	if got := m.why(machineConfOf{Key: "safe", Why: "existing_machine", Variable: "RUNTIME_SECRETS_MODE"}); !strings.Contains(got, "settings set safe.place hub") {
		t.Error(got)
	}
	for _, s := range []machineConfOf{
		{Key: "memory", Why: "existing_machine", Variable: "RUNTIME_MEMORY_SYNC"},
		{Key: "safe", Why: "existing_machine", Variable: "RUNTIME_SECRETS_MODE", NeedsLine: "AGENT_HUB_SAFE"},
	} {
		if got := m.why(s); !strings.Contains(got, "or set "+s.Variable+" here") {
			t.Error(got)
		}
	}
}
