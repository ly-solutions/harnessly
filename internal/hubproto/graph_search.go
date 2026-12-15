package hubproto

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// GraphSearchProof binds just this read to a running worker. The report token never travels in a search request.
func GraphSearchProof(tokenHash, run, query, about, scope string, need []string) string {
	payload, _ := json.Marshal([]any{"dot-graph-search-v1", run, query, about, scope, need})
	mac := hmac.New(sha256.New, []byte(tokenHash))
	mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}
