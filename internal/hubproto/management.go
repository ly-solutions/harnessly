package hubproto

import (
	"crypto/ed25519"
	"encoding/json"
	"time"
)

const ManagementPath = "/agent/management"
const managementDomain = "harnessly-management-v1"

type ManagementRequest struct {
	ID    string          `json:"id,omitempty"`
	Calls json.RawMessage `json:"calls,omitempty"`
}
type ManagementReply struct {
	State  string     `json:"state"`
	ID     string     `json:"id,omitempty"`
	URL    string     `json:"url,omitempty"`
	Sealed []Envelope `json:"sealed,omitempty"`
}

func SignManagement(priv ed25519.PrivateKey, id string, now time.Time, host string, body []byte) (string, error) {
	return signHeader(managementDomain, priv, id, now, secretsHost(host, body))
}
func VerifyManagement(pub ed25519.PublicKey, a DialAuth, host string, now time.Time, body []byte) error {
	return verifyHeader(managementDomain, pub, a, secretsHost(host, body), now)
}
