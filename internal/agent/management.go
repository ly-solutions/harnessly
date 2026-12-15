package agent

import (
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

const ManagementRoute = "/management/call"

func (a *Agent) managementRoute(w http.ResponseWriter, r *http.Request) {
	if !tokenMatches(r.Header.Get(a.cfg.LocalTokenHeader), a.localToken) {
		reply(w, 403, map[string]string{"error": "local token required"})
		return
	}
	h := a.hub
	// Like jobsRoute this is outbound only. An observe link may submit a
	// proposal, but never accepts a runtime tunnel or grants approval.
	if h == nil || h.policy.Disabled() {
		reply(w, 503, map[string]string{"error": "requires an linked machine"})
		return
	}
	var in hubproto.ManagementRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&in) != nil {
		reply(w, 400, map[string]string{"error": "invalid management request"})
		return
	}
	raw, err := json.Marshal(in)
	if err != nil {
		reply(w, 400, map[string]string{"error": "invalid JSON"})
		return
	}
	sign := func(priv ed25519.PrivateKey, id string, now time.Time, host string) (string, error) {
		return hubproto.SignManagement(priv, id, now, host, raw)
	}
	status, data, err := h.signedPost(r.Context(), 20*time.Second, sign, hubproto.ManagementPath, in)
	if err != nil {
		reply(w, 502, map[string]string{"error": err.Error()})
		return
	}
	if status != 200 && json.Valid(data) {
		reply(w, status, json.RawMessage(data))
		return
	}
	var out hubproto.ManagementReply
	if status != 200 || json.Unmarshal(data, &out) != nil || out.State == "" {
		reply(w, 502, map[string]string{"error": "hub management unavailable"})
		return
	}
	if out.State == "done" {
		m := h.machine
		plain, err := hubproto.OpenSecret(m.SealingKey(), m.MachineID, "management:"+in.ID, out.Sealed)
		if err != nil || !json.Valid(plain) {
			reply(w, 502, map[string]string{"error": "invalid management result"})
			return
		}
		reply(w, 200, json.RawMessage(plain))
		return
	}
	reply(w, 200, out)
}
