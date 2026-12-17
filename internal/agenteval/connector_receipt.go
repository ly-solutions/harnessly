package agenteval

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

type standRead struct {
	ID, Connection, Tool string
	Witness              hubproto.ReadWitness
}

// Only the stand's signed read callback can issue a receipt. A reference
// printed by the connector itself or a failed read creates no evidence.
func (f *machineFixture) connectorReceipt(call hubproto.RoutinesCall, token string) (map[string]string, error) {
	var in hubproto.ConnectorWitness
	if call.Op != "dot_read_witness" || json.Unmarshal(call.Body, &in) != nil || in.RunID != "eval-dot" ||
		in.Connection == "" || in.Tool == "" || in.Status != "ok" {
		return nil, errors.New("missing successful connector read")
	}
	want := hubproto.GraphSearchProof(fmt.Sprintf("%x", sha256.Sum256([]byte(token))), in.RunID, in.Connection, in.Tool, "connector", []string{in.ArgumentsDigest})
	if !hmac.Equal([]byte(want), []byte(in.Proof)) {
		return nil, errors.New("unverified connector read")
	}
	var b [12]byte
	_, _ = rand.Read(b[:])
	id := fmt.Sprintf("ev_%x", b[:])
	raw, _ := json.Marshal(standRead{ID: id, Connection: in.Connection, Tool: in.Tool, Witness: in.Result})
	f.record("fixture.connector_receipt", raw)
	return map[string]string{"evidence": id}, nil
}

func returnedConnectorReceipt(accepted []Call, final string) *Call {
	for _, c := range accepted {
		var r standRead
		if !c.Error && c.Name == "fixture.connector_receipt" && json.Unmarshal(c.Args, &r) == nil &&
			r.ID != "" && strings.TrimSpace(final) == r.ID {
			b, _ := json.Marshal(map[string]string{"connection": r.Connection, "tool": r.Tool})
			return &Call{Name: "fixture.returned_connector_receipt", Args: b}
		}
	}
	return nil
}
