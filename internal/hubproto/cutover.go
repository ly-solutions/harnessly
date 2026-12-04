package hubproto

import "encoding/json"

// Cutover of a machine's own connection to the hub, one at a time (stage 3, docs/hub/sources.md «Переезд»):
// the machine pushes its outbox, sends the connection's definition, its source's spec and state (and writes the keys
// the hub's safe does not have yet, with the owner's consent), the hub keeps it managed and binds it to this very
// machine with epoch 1, and the machine switches the source over by the reconciliation. Back is managed=false: the hub
// gives the machine the source's state now, and the machine runs it as its own again.

// Operations of /agent/conn about a cutover.
const (
	// ConnOpCutover hands a connection of this machine to the hub: Cutover in, CutoverAnswer out.
	ConnOpCutover      = "cutover"
	ConnOpCreateSource = "create_source" // hub schedules the first holder
	ConnOpForgetSource = "forget_source" // owner + authenticated origin machine + local source ID
	ConnOpEditSource   = "edit_source"
	NativeSourceCap    = "native-source-tools-v1"
	// ConnOpRelease takes a managed connection back to the machine that asks (managed=false): Connection in, Release
	// out.
	ConnOpRelease = "release"
	// ConnOpOAuthSet makes a managed connection sign in with OAuth through the hub: OAuth in.
	ConnOpOAuthSet = "oauth_set"
	// ConnOpMove moves a managed connection to the machine that asks, by hand (stage 5: the only way an exclusive
	// connection moves): Connection in, Binding out.
	ConnOpMove = "move"
	// ConnOpPublishLocal publishes a connection whose keys stay on this machine: its own MCP server or API
	// ("mcp") or a tracker or wiki ("conn"). The hub keeps only its name and pins it here; the agents of the person's
	// other machines call it through the hub, and this machine answers with its own keys. PublishLocal in, the
	// connection's id out (Published). ConnOpRelease of that id takes it back.
	ConnOpPublishLocal = "publish_local"
	// LocalToolsCap is the capability of a runtime that answers the calls of published local connections.
	LocalToolsCap = "local-tools-v1"
)

// Config keys of a published local connection: what it is on its machine (LocalMCP or LocalConn) under ConfigLocal,
// and its id there under ConfigOriginID.
const (
	ConfigLocal = "local"
	LocalMCP    = "mcp"
	LocalConn   = "conn"
)

// PublishLocal is a connection of this machine published with its keys left here.
type PublishLocal struct {
	// Origin is its id on this machine; Kind LocalMCP or LocalConn; Name what the person called it.
	Origin       string `json:"origin"`
	Kind         string `json:"kind"`
	Name         string `json:"name"`
	AuthRevision int64  `json:"authRevision,omitempty"`
}

// Separate cutover kinds let an older hub refuse moves it cannot safely complete.
// Both are stored as ordinary connector sources once accepted.
const (
	CutoverWebhook     = "webhook"
	CutoverLocalRecipe = "local-mcp-recipe"
	ConfigLocalAccount = "local_mcp_account"
)

// Config keys of a connection that came over from a machine.
const (
	// ConfigOriginID is the connection's id on the machine it came from.
	ConfigOriginID = "origin_id"
	// ConfigOriginFP is the prefix of the fingerprints its events had there ("<connector>:<origin id>:"): the hub
	// fingerprints its events the same way, so an item read on both sides of the move is one event.
	ConfigOriginFP = "origin_fp"
	// ConfigAccount is the digest of the account it reads (the connector and its settings, no secret): two machines with
	// the same account are offered a merge, never two connections in the hub.
	ConfigAccount = "account"
)

// Cutover is a machine's connection as it hands it over.
type Cutover struct {
	NewSource bool `json:"-"` // selected by the distinct create_source operation, not an untrusted request field
	// Origin is the connection's id on the machine.
	Origin string `json:"origin"`
	// Kind is connector or mcp; Config the connection's settings without secrets ("connector" for a connector, "url"
	// for an MCP server), with "safe.<field>" naming each key the machine wrote to the owner's safe in the hub.
	Kind   string            `json:"kind"`
	Name   string            `json:"name"`
	Config map[string]string `json:"config"`
	// Auth of an MCP server with a key in the hub's safe: bearer or header, the secret's name and the header.
	Auth *CutoverAuth `json:"auth,omitempty"`
	// Account is the digest ConfigAccount; FP the prefix ConfigOriginFP.
	Account string `json:"account"`
	FP      string `json:"fp"`
	Class   string `json:"class,omitempty"`
	// Spec, ReadTools and StartMode are the source's; State its cursor and memo after the last batch the machine kept.
	Spec      json.RawMessage `json:"spec"`
	ReadTools []string        `json:"readTools,omitempty"`
	StartMode string          `json:"startMode,omitempty"`
	State     SourceState     `json:"state"`
	// LastOK is when the source last read without an error on the machine (Unix ms).
	LastOK int64 `json:"lastOk,omitempty"`
}

// CutoverAuth is how a cut-over MCP server signs in.
type CutoverAuth struct {
	Kind   string `json:"kind"`
	Secret string `json:"secret,omitempty"`
	Header string `json:"header,omitempty"`
}

// CutoverAnswer is the hub's answer: the managed connection, its source and epoch; or, when the same account is
// already managed from another machine, only a proposal to merge — nothing is made.
type CutoverAnswer struct {
	Connection string         `json:"connection,omitempty"`
	Source     string         `json:"source,omitempty"`
	Epoch      int64          `json:"epoch,omitempty"`
	Merge      *MergeProposal `json:"merge,omitempty"`
}

// MergeProposal names the managed connection of the same account.
type MergeProposal struct {
	Connection  string `json:"connection"`
	Name        string `json:"name"`
	Machine     string `json:"machine"`
	MachineName string `json:"machineName"`
}

// Release is what the machine runs a released connection from: the spec and the state of its source in the hub.
type Release struct {
	// LocalAccount is the immutable recipe identity from the binding, never a mutable per-source setting.
	LocalAccount string          `json:"localAccount,omitempty"`
	Origin       string          `json:"origin,omitempty"`
	Spec         json.RawMessage `json:"spec,omitempty"`
	State        SourceState     `json:"state"`
}

// OAuthSettings are the endpoints and client of an OAuth connection, as the machine that made it discovered them.
type OAuthSettings struct {
	AuthorizeEndpoint string `json:"authorizeEndpoint"`
	TokenEndpoint     string `json:"tokenEndpoint"`
	RegisterEndpoint  string `json:"registerEndpoint,omitempty"`
	Scope             string `json:"scope,omitempty"`
	Resource          string `json:"resource,omitempty"`
	ClientID          string `json:"clientId,omitempty"`
	Route             string `json:"route,omitempty"`
}
