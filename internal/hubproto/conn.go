package hubproto

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"time"
)

// The calls of an agent to the connections the hub keeps (stage 2, docs/hub/sources.md): an agent on any
// machine of the owner finds the tools of a managed connection and calls them. The runtime asks its machine agent, the
// agent signs the request with the machine's key and posts it to ConnPath; the hub checks the caller's right, passes the
// call to the machine that holds the connection (conn.call over its link) and gives the answer back.
const (
	// ConnDomain is the first line of the message signed for a request to ConnPath.
	ConnDomain = "harnessly-agent-conn-v1"
	// ConnPath is where the hub answers it.
	ConnPath = "/agent/conn"
	// MaxConnBody bounds the request: the arguments of a tool.
	MaxConnBody = 4 << 20
)

// Operations of ConnPath.
const (
	// ConnOpTools lists the managed connections the machine's owner may call, with their tools.
	ConnOpTools = "tools"
	// ConnOpCall calls a tool of one of them.
	ConnOpCall = "call"
	// ConnOpCallPinned cannot be sent to an older hub as an unpinned call.
	ConnOpCallPinned = "call_pinned"
	// ConnOpOAuthStart begins the owner's sign-in into an OAuth connection the hub keeps: the answer's URL is the
	// provider's page to open; the provider sends the person back to the hub's callback.
	ConnOpOAuthStart = "oauth_start"
)

// ConnRequest is one request to ConnPath.
type ConnRequest struct {
	Op   string    `json:"op"`
	Call *ConnCall `json:"call,omitempty"`
	// Connection is the connection of oauth_start, release and oauth_set.
	Connection string `json:"connection,omitempty"`
	// Cutover is the connection of cutover; OAuth the settings of oauth_set.
	Cutover *Cutover       `json:"cutover,omitempty"`
	OAuth   *OAuthSettings `json:"oauth,omitempty"`
}

// RemoteConn is a managed connection as an agent sees it: its name, its tools as the holder published them, and
// whether this very machine holds it (older callers dispatch locally in that case).
type RemoteConn struct {
	ID     string     `json:"id"`
	Name   string     `json:"name"`
	Kind   string     `json:"kind"`
	Held   bool       `json:"held,omitempty"`
	Online bool       `json:"online"`
	Tools  []ConnTool `json:"tools"`
	// Where it runs, for the page (stage 3): the holder and its name ("" while it waits, Waiting says for what), the
	// epoch, the last good read of its sources (Unix ms), the state of its OAuth ("" without), and the machine and id
	// it came over from.
	Machine       string `json:"machine,omitempty"`
	MachineName   string `json:"machineName,omitempty"`
	Epoch         int64  `json:"epoch,omitempty"`
	Version       int64  `json:"version,omitempty"`
	LastOK        int64  `json:"lastOk,omitempty"`
	Waiting       string `json:"waiting,omitempty"`
	Auth          string `json:"auth,omitempty"`
	OriginMachine string `json:"originMachine,omitempty"`
	OriginID      string `json:"originId,omitempty"`
	// Class is the connection's source class; Mine says the caller owns it (only the owner moves it by hand, stage 5).
	Class string `json:"class,omitempty"`
	Mine  bool   `json:"mine,omitempty"`
}

// ConnAnswer is the hub's answer: the connections (tools) or the call's result (call).
type ConnAnswer struct {
	Connections []RemoteConn    `json:"connections,omitempty"`
	Call        *ConnCallResult `json:"call,omitempty"`
	// URL is the provider's page of oauth_start.
	URL string `json:"url,omitempty"`
	// Cutover and Release answer those operations.
	Cutover *CutoverAnswer `json:"cutover,omitempty"`
	Release *Release       `json:"release,omitempty"`
	// Moved is the binding a move made.
	Moved *Binding `json:"moved,omitempty"`
}

// Refusals of a call, as the error code of the hub's answer.
const (
	ConnNoConnection = "conn_not_found"   // no such connection, or not one the caller may call
	ConnLocal        = "conn_local"       // the caller's own machine holds it: call it there
	ConnOffline      = "conn_offline"     // its holder is offline
	ConnMoving       = "conn_moving"      // its holder is offline and the hub binds it to the caller's machine now
	ConnUnknown      = "conn_unknown"     // the call went out and no answer came: it may have been made
	ConnChanged      = "conn_changed"     // the selected configuration revision changed before dispatch
	ConnNoHolder     = "conn_no_executor" // no machine holds it
)

func connHost(host string, body []byte) string {
	sum := sha256.Sum256(body)
	return host + "\n" + hex.EncodeToString(sum[:])
}

// SignConn makes the Authorization header value of a request to ConnPath with this body.
func SignConn(priv ed25519.PrivateKey, machineID string, now time.Time, host string, body []byte) (string, error) {
	return signHeader(ConnDomain, priv, machineID, now, connHost(host, body))
}

// VerifyConn is VerifyDial for the header SignConn made over body.
func VerifyConn(pub ed25519.PublicKey, a DialAuth, host string, now time.Time, body []byte) error {
	return verifyHeader(ConnDomain, pub, a, connHost(host, body), now)
}
