package hubproto

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"time"
)

// Connections and their sources kept by the hub (docs/hub/sources.md): the hub owns the definition, the
// state and the placement of a managed connection; a machine only runs it. The wire of the two halves:
//
//   - hub → machine, over the link: conn.bind (a binding with its epoch, the approved versions of its sources and their
//     states), conn.unbind, conn.sync (the machine's whole versioned list of bindings, sent after hello);
//   - machine → hub, signed HTTP POST /agent/sources (SourcesDomain, signed over the body): one request carries the
//     beat, the acknowledgements of bindings and the commits of many sources. Its nonces are kept apart from every
//     other request of the machine, so a burst of commits never starves the beat. The answer carries the outcome of
//     each commit and, to a beat, the machine's list of bindings again.
//
// A machine without FeatureSources in hello works as before: nothing managed is ever bound to it.

// FeatureSources is in `hello` when the agent and its runtime speak this protocol.
const FeatureSources = "sources.v1"

const (
	// SourcesDomain is the first line of the message signed for a request to /agent/sources.
	SourcesDomain = "harnessly-agent-sources-v1"
	// SourcesPath is where the hub answers it.
	SourcesPath = "/agent/sources"
	// MaxSourcesBody bounds one request: the client splits a larger batch.
	MaxSourcesBody = 8 << 20
	// SourcesNonces is how many requests to /agent/sources one machine may sign within NonceMemory: its own limit,
	// apart from the dial's and the other kinds'.
	SourcesNonces = 2048
)

// Operations the hub asks of a machine's agent about managed connections.
const (
	// OpConnBind hands the machine a binding: Binding in, {ok} out. It takes effect when the machine acknowledges it in
	// its next /agent/sources request.
	OpConnBind = "conn.bind"
	// OpConnUnbind takes a binding away: ConnUnbind in, {ok} out. The machine stops it when the epoch is its own.
	OpConnUnbind = "conn.unbind"
	// OpConnSync is the machine's whole list of bindings: BindingList in, {ok} out. Sent after hello.
	OpConnSync = "conn.sync"
	// OpConnCall is an agent's call of a tool of a connection this machine holds, from an agent on another machine:
	// ConnCall in, ConnCallResult out (stage 2, docs/hub/sources.md «Вызовы агентов через держателя»).
	OpConnCall = "conn.call"
	// OpConnCallPinned requires a holder that enforces both the epoch and the configuration revision.
	OpConnCallPinned = "conn.call.pinned"
)

// Limits of a call through the holder.
const (
	// CallResultMax bounds the answer of a tool the holder sends back in one frame.
	CallResultMax = 8 << 20
	// CallStreamMax bounds a larger answer, which goes as a stream of the link's tunnel instead (CallStream).
	CallStreamMax = 128 << 20
	// CallTimeout bounds one call through the holder.
	CallTimeout = 120 * time.Second
	// CallMemory is how long the holder remembers the outcome of a call by its id, so a call sent again is not made twice.
	CallMemory = 10 * time.Minute
)

// Kinds of a connection's auth; AuthOAuth2Code (oauth.go) is the fourth.
const (
	AuthNone   = "none"
	AuthBearer = "bearer" // Authorization: Bearer <secret>
	AuthHeader = "header" // <Header>: <secret>
)

// ConnAuth is how a holder signs in to a connection's service: the kind and the header. The value is never here: the
// holder reads it from the hub's safe (SecretsConn), which gives it only to the machine that holds the binding now.
type ConnAuth struct {
	Kind   string `json:"kind"`
	Header string `json:"header,omitempty"`
}

// ConnTool is one tool of a connection, as its holder publishes it for the agents of every machine.
type ConnTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
	Annotations json.RawMessage `json:"annotations,omitempty"`
}

// ConnTools is the catalog of a connection's tools its holder publishes in a batch: taken only from the holder of the
// current epoch. Hash is the digest of Tools, so the same catalog is not written again.
type ConnTools struct {
	Connection string     `json:"connection"`
	Epoch      int64      `json:"epoch"`
	Hash       string     `json:"hash"`
	Tools      []ConnTool `json:"tools"`
}

// ToolsHash is the digest of a catalog.
func ToolsHash(tools []ConnTool) string {
	if tools == nil {
		tools = []ConnTool{}
	}
	raw, _ := json.Marshal(tools)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:12])
}

// ConnCall is one call of a tool of a connection. CallID is the caller's: the same call sent again carries the same id,
// and the holder answers it from memory (CallMemory) instead of calling the tool twice.
type ConnCall struct {
	CallID     string          `json:"callId"`
	Connection string          `json:"connection"`
	Epoch      int64           `json:"epoch,omitempty"`
	Version    int64           `json:"version,omitempty"`
	Tool       string          `json:"tool"`
	Args       json.RawMessage `json:"args,omitempty"`
	// ViaHolder also uses hub dispatch when the caller is the holder. Old runtimes still request local dispatch.
	ViaHolder bool `json:"viaHolder,omitempty"`
}

// Outcomes of a call through the holder.
const (
	CallOK        = "ok"
	CallFailed    = "failed"     // the tool or its server failed; Error says why
	CallNotHolder = "not_holder" // the machine does not hold this connection with this epoch
	CallChanged   = "changed"    // the holder does not have the selected revision
	CallTooLarge  = "too_large"  // the answer is larger than CallStreamMax
)

// CallStream is a holder's answer too large for a frame (over CallResultMax): the hub reads it from the holder's runtime
// through a tunnel of the link (CallStreamPath, with Token in CallStreamHeader), so the link's frames and pings are
// never held up behind it. Token is the holder's random one, given only in the answer of conn.call; the stream is
// kept CallMemory at most.
type CallStream struct {
	Token  string `json:"token"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Where a holder's runtime serves the stream of an answer: CallStreamPath + "/" + call id.
const (
	CallStreamPath   = "/api/platform/connectors-managed/result"
	CallStreamHeader = "X-Harnessly-Call-Token"
	// ConnStreamOutcome is the header of the hub's answer to /agent/conn whose body is a call's result itself, as a
	// stream (Content-Type application/octet-stream), not a ConnAnswer.
	ConnStreamOutcome = "X-Harnessly-Call-Outcome"
)

// ConnCallResult is the holder's answer: the tool's own result (an MCP tools/call result) or why there is none.
type ConnCallResult struct {
	Outcome string          `json:"outcome"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   string          `json:"error,omitempty"`
	// Stream comes in place of Result when the answer is larger than a frame.
	Stream *CallStream `json:"stream,omitempty"`
}

// The classes of a source: how it moves between machines.
const (
	ClassCursor    = "cursor"    // reading changes nothing at the source: moves by itself
	ClassAck       = "ack"       // reading acknowledges: acknowledged only after the hub took the commit
	ClassExclusive = "exclusive" // pinned to one machine, moved by hand
)

// Limits of the commit and of the chain of frames a machine keeps unacknowledged.
const (
	CommitEventsMax  = 50
	ChainEventsMax   = 1000
	ChainFramesMax   = 200
	ChainBytesMax    = 16 << 20
	ChainAgeMax      = 72 * time.Hour
	MemoMax          = 64 << 10
	EmptyCommitEvery = 5 * time.Minute
)

// Outcomes of a commit.
const (
	CommitOK        = "ok"
	CommitDuplicate = "duplicate"
	CommitConflict  = "conflict"
	CommitNotHolder = "not_holder"
	CommitChanged   = "connection_changed"
	CommitInvalid   = "invalid"
)

// Outcomes of one event of a commit.
const (
	EventOK      = "ok"
	EventDup     = "dup"     // the owner has it already
	EventOff     = "off"     // its trigger is off: taken and dropped
	EventInvalid = "invalid" // did not pass the envelope's checks: skipped
)

// Statuses of a source in the beat.
const (
	SourceRunning = "ok"
	SourcePaused  = "paused" // its chain of frames is at the ceiling: the poll stands, nothing is dropped
)

// SourceState is the state of a source as the hub keeps it: Seq counts the commits it applied, Cursor is the source's
// own semantic cursor (a since, a UID, a sync token), Memo the connector's small record.
type SourceState struct {
	Seq          int64  `json:"seq"`
	LastCommitID string `json:"lastCommitId,omitempty"`
	Cursor       string `json:"cursor"`
	Memo         []byte `json:"memo,omitempty"`
}

// FrameState is the state a commit leaves: the cursor and the memo after its events.
type FrameState struct {
	Cursor string `json:"cursor"`
	Memo   []byte `json:"memo,omitempty"`
}

// SourceEvent is one event of a commit: the envelope without text. Owner, Org, Space, Connection, Source and Machine
// may come in a frame but are never taken from it: the hub sets them from the binding.
type SourceEvent struct {
	Type   string            `json:"type"`
	Ext    string            `json:"ext"`
	At     time.Time         `json:"at"`
	Actor  string            `json:"actor,omitempty"`
	URL    string            `json:"url,omitempty"`
	Thread string            `json:"thread,omitempty"`
	Ref    string            `json:"ref,omitempty"`
	Mine   bool              `json:"mine,omitempty"`
	Facts  map[string]string `json:"facts,omitempty"`

	Owner      string `json:"owner,omitempty"`
	Org        string `json:"org,omitempty"`
	Space      string `json:"space,omitempty"`
	Connection string `json:"connection,omitempty"`
	Source     string `json:"source,omitempty"`
	Machine    string `json:"machine,omitempty"`
}

// Commit is one frame of a source: its events and the state after them, on top of the hub's BaseSeq.
type Commit struct {
	Connection string        `json:"connection"`
	Epoch      int64         `json:"epoch"`
	Source     string        `json:"source"`
	BaseSeq    int64         `json:"baseSeq"`
	CommitID   string        `json:"commitId"`
	Events     []SourceEvent `json:"events"`
	State      FrameState    `json:"state"`
	// ConnectionVersion is the sign-in revision under which a read-only MCP frame was prepared. Zero is legacy.
	ConnectionVersion int64 `json:"connectionVersion,omitempty"`
	// SpoolIDs are the webhook bodies of the hub's spool this frame consumes: the hub deletes them in the commit's
	// transaction. Unparsed are those of them the holder could not make events of (counted as skips).
	SpoolIDs []string `json:"spoolIds,omitempty"`
	Unparsed []string `json:"unparsed,omitempty"`
}

// CommitID is the id of a frame: the digest of its base and its content. The same frame sent again has the same id.
func CommitID(baseSeq int64, events []SourceEvent, state FrameState) string {
	return CommitIDSpool(baseSeq, events, state, nil, nil)
}

// CommitIDSpool is CommitID of a frame that consumes bodies of the spool; without them it is CommitID.
func CommitIDSpool(baseSeq int64, events []SourceEvent, state FrameState, spool, unparsed []string) string {
	if events == nil {
		events = []SourceEvent{}
	}
	raw, _ := json.Marshal(struct {
		E []SourceEvent `json:"e"`
		S FrameState    `json:"s"`
		P []string      `json:"p,omitempty"`
		U []string      `json:"u,omitempty"`
	}{events, state, spool, unparsed})
	h := sha256.New()
	h.Write([]byte(strconv.FormatInt(baseSeq, 10) + "\n"))
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// BeatSource is one source in the beat. Times are Unix milliseconds; 0 is never.
type BeatSource struct {
	Source      string `json:"source"`
	Connection  string `json:"connection"`
	Epoch       int64  `json:"epoch"`
	LastAttempt int64  `json:"lastAttempt"`
	LastOK      int64  `json:"lastOk"`
	LastError   string `json:"lastError,omitempty"`
	// Every is the source's interval between polls, in seconds.
	Every int64 `json:"every"`
	// Status is SourceRunning or SourcePaused; Chain the frames not acknowledged yet.
	Status string `json:"status"`
	Chain  int    `json:"chain"`
	// Class is the source's class as its connector says (ClassAck for a poll that acknowledges, ClassCursor otherwise):
	// the hub takes it for the connection from the holder of the current epoch.
	Class string `json:"class,omitempty"`
}

// Beat is the machine's pulse: once a minute, its managed sources.
type Beat struct {
	Sources []BeatSource `json:"sources"`
	// Caps are what the machine can run (node, uvx...), for the requirements of connections.
	Caps []string `json:"caps,omitempty"`
}

// BindAck acknowledges a binding the machine took.
type BindAck struct {
	Connection string `json:"connection"`
	Epoch      int64  `json:"epoch"`
}

// SourcesBatch is the body of POST /agent/sources.
type SourcesBatch struct {
	Beat    *Beat     `json:"beat,omitempty"`
	Bound   []BindAck `json:"bound,omitempty"`
	Commits []Commit  `json:"commits,omitempty"`
	// Tools are the catalogs of the connections the machine holds, sent when one is new or changed.
	Tools []ConnTools `json:"tools,omitempty"`
	// Spool asks for the webhook bodies waiting for the sources the machine holds.
	Spool *SpoolAsk `json:"spool,omitempty"`
	// OAuth are the answers of OAuth requests the machine made for the hub, from its spool, sent until the hub took
	// them; OAuthPending the leases whose requests it is still making (docs/hub/sources.md «OAuth в хабе»).
	OAuth        []OAuthReply   `json:"oauth,omitempty"`
	OAuthPending []OAuthPending `json:"oauthPending,omitempty"`
}

// CommitResult is the hub's answer to one commit. Seq is the hub's seq of the source after it; State comes with a
// conflict (what the hub has, to poll again from).
type CommitResult struct {
	Source   string       `json:"source"`
	CommitID string       `json:"commitId"`
	Result   string       `json:"result"`
	Seq      int64        `json:"seq"`
	Outcomes []string     `json:"outcomes,omitempty"`
	State    *SourceState `json:"state,omitempty"`
	Error    string       `json:"error,omitempty"`
}

// SourcesAnswer is the answer to POST /agent/sources. Bindings is set in the answer to a beat.
type SourcesAnswer struct {
	Commits  []CommitResult `json:"commits,omitempty"`
	Bindings *BindingList   `json:"bindings,omitempty"`
	Spool    *SpoolAnswer   `json:"spool,omitempty"`
	// OAuth says, for each OAuth answer from the machine's spool, that the machine may drop it.
	OAuth []SpoolResult `json:"oauth,omitempty"`
}

// Webhooks the hub keeps (stage 4, docs/hub/sources.md «Вебхуки»): the hub receives a managed webhook, checks it and
// keeps its body in its spool (sealed per owner, SpoolTTL) before it answers 202. The holder lists what waits for its
// sources and takes the bodies by id in /agent/sources, makes the events and consumes the bodies in the commit of the
// frame (Commit.SpoolIDs). An organization that keeps no bodies has them passed to the holder over the link
// (OpConnHook) while it is online, and 503 otherwise.
const (
	// OpConnHook passes one checked request to the holder at once: HookDelivery in, HookTaken out; the holder answers
	// when the frame with its events is on its disk.
	OpConnHook = "conn.hook"
	// OpConnSpool tells the holder that bodies wait: SpoolNudge in, {ok} out.
	OpConnSpool = "conn.spool"
	// SpoolBodyMax bounds one body; SpoolTTL is how long a body waits for its holder.
	SpoolBodyMax = 1 << 20
	SpoolTTL     = 72 * time.Hour
	// SpoolTakeBytes bounds the bodies of one answer; SpoolListMax the ids listed in one.
	SpoolTakeBytes = 4 << 20
	SpoolListMax   = 200
)

// SpoolAsk is what a machine asks of the spool: List the ids waiting for its sources, Take the bodies of these ids.
type SpoolAsk struct {
	List bool     `json:"list,omitempty"`
	Take []string `json:"take,omitempty"`
}

// SpoolRef is a body waiting for a source.
type SpoolRef struct {
	ID     string `json:"id"`
	Source string `json:"source"`
}

// SpoolBody is one body taken: the request as the hub checked it. Key names the delivery (32 hex): the events made of
// it carry it, the same for a body taken again.
type SpoolBody struct {
	ID         string            `json:"id"`
	Source     string            `json:"source"`
	Connection string            `json:"connection"`
	Key        string            `json:"key"`
	Header     map[string]string `json:"header,omitempty"`
	Body       []byte            `json:"body"`
	At         time.Time         `json:"at"`
}

// SpoolAnswer is the spool's answer: the waiting ids, the bodies taken, and the ids asked for that are gone (consumed,
// expired, or not of a source this machine holds).
type SpoolAnswer struct {
	Pending []SpoolRef  `json:"pending,omitempty"`
	Bodies  []SpoolBody `json:"bodies,omitempty"`
	Gone    []string    `json:"gone,omitempty"`
}

// SpoolNudge is the body of conn.spool.
type SpoolNudge struct {
	Connection string `json:"connection"`
	Source     string `json:"source"`
}

// HookDelivery is the body of conn.hook: a checked request passed to the holder of its source's binding.
type HookDelivery struct {
	Connection string            `json:"connection"`
	Epoch      int64             `json:"epoch"`
	Source     string            `json:"source"`
	Key        string            `json:"key"`
	Header     map[string]string `json:"header,omitempty"`
	Body       []byte            `json:"body"`
}

// HookTaken is the holder's answer to conn.hook.
type HookTaken struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// BoundSource is one source of a binding: its approved version, its spec and its state in the hub.
type BoundSource struct {
	ID        string          `json:"id"`
	Version   string          `json:"version"`
	Spec      json.RawMessage `json:"spec"`
	ReadTools []string        `json:"readTools,omitempty"`
	StartMode string          `json:"startMode,omitempty"`
	State     SourceState     `json:"state"`
}

// Binding is one managed connection as its holder runs it.
type Binding struct {
	Connection  string            `json:"connection"`
	Epoch       int64             `json:"epoch"`
	Version     int64             `json:"version,omitempty"` // revision of the connection, independently of the holder epoch
	Kind        string            `json:"kind"`
	Name        string            `json:"name,omitempty"`
	Config      map[string]string `json:"config,omitempty"`
	SourceClass string            `json:"sourceClass"`
	// Auth says how the holder signs in; the value it reads from the hub's safe by the connection (SecretsConn).
	Auth *ConnAuth `json:"auth,omitempty"`
	// Secrets are the fields of the connection kept in the owner's safe (a webhook's signing secret, a token to register
	// it): the holder reads each by its field (SecretsConn with Path = the field), never by the safe's name.
	Secrets []string      `json:"secrets,omitempty"`
	Sources []BoundSource `json:"sources"`
	// StartAfter (Unix ms) holds an ack watcher back until the holder before it has surely stopped (it stops by itself
	// AckSelfStop after the hub's last word): one consumer of a bot's token at a time (stage 5).
	StartAfter int64 `json:"startAfter,omitempty"`
}

// AckSelfStop is how long an ack watcher runs without the hub confirming its binding (a bind, a list in the answer to a
// beat): past it the watcher stops, so the next holder may start without two consumers of one token.
const AckSelfStop = 5 * time.Minute

// BindingList is a machine's whole list of bindings among managed connections. Version is never empty in a valid
// list: a missing or broken list is not an empty one, and the machine keeps what it runs until a valid one comes.
type BindingList struct {
	Version  string    `json:"version"`
	Bindings []Binding `json:"bindings"`
}

// ConnUnbind is the body of conn.unbind.
type ConnUnbind struct {
	Connection string `json:"connection"`
	Epoch      int64  `json:"epoch"`
}

// sourcesHost binds the signature to the body, as the safe's does.
func sourcesHost(host string, body []byte) string {
	sum := sha256.Sum256(body)
	return host + "\n" + hex.EncodeToString(sum[:])
}

// SignSources makes the Authorization header value of a request to /agent/sources with this body.
func SignSources(priv ed25519.PrivateKey, machineID string, now time.Time, host string, body []byte) (string, error) {
	return signHeader(SourcesDomain, priv, machineID, now, sourcesHost(host, body))
}

// VerifySources is VerifyDial for the header SignSources made over body.
func VerifySources(pub ed25519.PublicKey, a DialAuth, host string, now time.Time, body []byte) error {
	return verifyHeader(SourcesDomain, pub, a, sourcesHost(host, body), now)
}
