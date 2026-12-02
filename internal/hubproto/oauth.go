package hubproto

import "time"

// OAuth of a managed connection lives in the hub (stage 2, docs/hub/sources.md «OAuth в хабе»): the tokens,
// the registration of the client and the decision when to refresh. The request to the provider goes by one of two
// routes: the hub makes it itself (direct: its own transport, the address checked after it resolved, no redirects, a
// POST of an OAuth form to the token endpoint pinned when the connection was made), or it asks a machine of the owner
// (via_machine), which posts with its own network (proxy, the company's CA, a client certificate) and only to a host of
// its own local list. A machine writes the answer to an encrypted spool on its disk before it answers, and sends it
// again in its /agent/sources requests until the hub took it: an answer lost with the link is not a lost refresh token.

// AuthOAuth2Code is a connection that signs in with OAuth 2 authorization code and PKCE; the holder gets a short
// access token from SecretsConn, never the refresh token.
const AuthOAuth2Code = "oauth2_code"

// Routes of an OAuth request.
const (
	OAuthRouteAuto       = "auto"        // direct first; via_machine on a network error, direct checked again hourly
	OAuthRouteDirect     = "direct"      // the hub's own request
	OAuthRouteViaMachine = "via_machine" // a machine of the owner makes it
)

// Operations of the hub on a machine about OAuth.
const (
	// OpOAuthRefresh asks a machine to post an OAuth request for the hub: OAuthPost in, OAuthReply out. The name is the
	// document's; the code exchange and the client's registration go the same way (OAuthPost.Kind).
	OpOAuthRefresh = "oauth.refresh"
	// OpOAuthAbort tells a machine the hub gave up waiting for a lease's answer: OAuthAbort in, {ok} out. The machine
	// drops that answer from its spool; one that comes later is refused by the lease's epoch anyway.
	OpOAuthAbort = "oauth.refresh_abort"
)

// Kinds of an OAuthPost.
const (
	OAuthKindToken    = "token"    // a form to the token endpoint: refresh_token or authorization_code
	OAuthKindRegister = "register" // the client's dynamic registration (RFC 7591): a JSON body
)

// Limits of an OAuth request.
const (
	// OAuthTimeout bounds one request to a provider, by either route.
	OAuthTimeout = 30 * time.Second
	// OAuthMaxAnswer bounds the provider's answer kept and passed on.
	OAuthMaxAnswer = 64 << 10
	// OAuthSpoolWait is how long the hub waits for a machine to come back with the answer of a request whose outcome it
	// does not know, before it tries the old refresh token.
	OAuthSpoolWait = 30 * time.Minute
)

// OAuthPost is one OAuth request a machine makes for the hub. Lease is the epoch of the hub's refresh lease (0 for a
// code exchange or a registration): the answer is taken only with it.
type OAuthPost struct {
	Connection string            `json:"connection"`
	Lease      int64             `json:"lease"`
	Kind       string            `json:"kind"`
	Endpoint   string            `json:"endpoint"`
	Form       map[string]string `json:"form,omitempty"`
	JSON       []byte            `json:"json,omitempty"`
}

// Outcomes of an OAuthPost on the machine.
const (
	OAuthPosted      = "posted"       // the provider answered: Status and Body
	OAuthHostRefused = "host_refused" // the endpoint's host is not on the machine's list, or not https:443, or a private address not listed
	OAuthNetwork     = "network"      // the request did not reach the provider (DNS, connection, TLS); Sent says whether a byte went
	OAuthBusy        = "busy"         // the machine refused: bad request, no spool
)

// OAuthReply is the machine's answer, also what it keeps in its spool and sends again.
type OAuthReply struct {
	Connection string `json:"connection"`
	Lease      int64  `json:"lease"`
	Outcome    string `json:"outcome"`
	// Sent says the request left the machine (its headers were written): without it, nothing reached the provider and
	// the request may be made again safely.
	Sent   bool   `json:"sent"`
	Status int    `json:"status,omitempty"`
	Body   []byte `json:"body,omitempty"`
	Error  string `json:"error,omitempty"`
}

// OAuthAbort names the lease whose answer the machine drops.
type OAuthAbort struct {
	Connection string `json:"connection"`
	Lease      int64  `json:"lease"`
}

// OAuthPending is a lease whose request the machine is still making: the hub does not take its silence for «came back
// without the answer».
type OAuthPending struct {
	Connection string `json:"connection"`
	Lease      int64  `json:"lease"`
}

// Results of an answer from the spool.
const (
	SpoolTaken = "taken" // applied now or before: drop it
	SpoolStale = "stale" // its lease is not the hub's any more: drop it
)

// SpoolResult is the hub's answer to one answer from a machine's spool.
type SpoolResult struct {
	Connection string `json:"connection"`
	Lease      int64  `json:"lease"`
	Result     string `json:"result"`
}

// Refusals of a key of an OAuth connection (SecretsConn) and of its sign-in.
const (
	OAuthNoPath  = "no_network_path" // neither the hub nor a machine of the owner reaches the provider now
	OAuthRelogin = "relogin"         // the provider refused the refresh token: the owner signs in again
	OAuthWaiting = "refresh_pending" // a refresh waits for a machine to come back with its answer
)
