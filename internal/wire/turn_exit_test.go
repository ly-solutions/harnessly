package wire

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestTurnExitCauseIsOptionalAndScoped(t *testing.T) {
	sc := mustSchema(t)
	for _, cause := range []TurnExitCause{"", ExitTerminalLost, ExitMemoryPressure} {
		f := TurnFailure{Code: TurnFailedAgentExited, ExitCause: cause}
		turn := Turn{ID: OffsetEntryID(1, 0), Author: TurnAuthor{Provider: ProviderCodex}, Status: TurnFailed, Failure: &f}
		if err := turn.Validate(); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("exitCause")) != (cause != "") {
			t.Fatalf("wire shape %s", data)
		}
		value, err := decodeNumbers(data)
		if err != nil {
			t.Fatal(err)
		}
		if err := sc.check(sc.defs["TurnFailure"].(map[string]any), value, "$"); err != nil {
			t.Fatal(err)
		}
		var got TurnFailure
		if err := json.Unmarshal(data, &got); err != nil || got != f {
			t.Fatalf("round trip: %s %v", data, err)
		}
	}
	turn := Turn{ID: OffsetEntryID(1, 0), Author: TurnAuthor{Provider: ProviderCodex}, Status: TurnFailed, Failure: &TurnFailure{Code: TurnFailedRateLimit, ExitCause: ExitMemoryPressure}}
	if err := turn.Validate(); err == nil {
		t.Fatal("memory pressure accepted on a plan limit")
	}
	turn.Failure.Code = TurnFailedAgentExited
	turn.Failure.ExitCause = "unverified"
	if err := turn.Validate(); err == nil {
		t.Fatal("unknown cause accepted")
	}
}
