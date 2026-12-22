// Package mcpconn links the runtime to the person's remote MCP servers: a catalog of well-known ones and any server
// URL the person pastes. Probe finds how a server signs in (OAuth by the MCP authorization spec, a header the person
// types, or nothing); the OAuth client registers itself, runs the authorization code flow with PKCE and keeps tokens
// fresh. Agents reach the servers through the runtime's proxy, which asks Authorize for the headers of each call.
//
// What is kept: the servers (address, transport, sign-in kind, state, tools) in mcp-connections.json in the runtime's
// data folder, and their credentials in the safe under the name mcp-<id>. No answer and no log line carries a
// credential.
package mcpconn

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// Transport is how the server speaks MCP.
type Transport string

const (
	// HTTP is streamable HTTP (MCP 2025-03-26 and later).
	HTTP Transport = "http"
	// SSE is the legacy HTTP+SSE transport (MCP 2024-11-05): a GET stream announces where to POST.
	SSE Transport = "sse"
	// Stdio is a local server: a program of this machine the runtime starts and speaks to over
	// stdin/stdout; agents reach it through the same proxy.
	Stdio Transport = "stdio"
	// API is a service with no MCP server, only an HTTP API: agents call it through the gateway's
	// api_request, the runtime puts the keys in.
	API Transport = "api"
)

// Auth is how the server signs in.
type Auth string

const (
	AuthOAuth  Auth = "oauth"
	AuthHeader Auth = "header"
	AuthNone   Auth = "none"
	// AuthEnv: a local server's keys, given to its process as environment variables.
	AuthEnv Auth = "env"
)

// State is how the server answered last.
type State string

const (
	StateOK          State = "ok"
	StateSignIn      State = "signin"
	StateDenied      State = "denied"
	StateUnreachable State = "unreachable"
)

// Tool is one tool the server offers, as tools/list names it.
type Tool struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Server is one connected MCP server.
type Server struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Slug is lowercase [a-z0-9-], unique among the servers; agents see the server as mcp-<slug>.
	Slug string `json:"slug"`
	// Aliases are the ids and slugs of the duplicates merged into this server: a trigger or an app that
	// names one of them still finds this one.
	Aliases   []string  `json:"aliases,omitempty"`
	URL       string    `json:"url"`
	Transport Transport `json:"transport"`
	Auth      Auth      `json:"auth"`
	// HeaderName is the header that carries the typed credential (auth "header").
	HeaderName   string `json:"headerName,omitempty"`
	AuthRevision int64  `json:"authRevision,omitempty"` // records a deliberate new sign-in, excluding token refresh
	// OAuthUnavailable: the server signs in with OAuth but lets no new client register, so it takes a typed token.
	OAuthUnavailable bool   `json:"oauthUnavailable,omitempty"`
	CatalogID        string `json:"catalogId,omitempty"`
	// SeparateAccount is an explicit second sign-in, never adopted or merged by endpoint discovery.
	SeparateAccount bool `json:"separateAccount,omitempty"`
	// Owner is "app:<app>/<server>" for a sign-in made for one app's own server (auth: oauth): only that app's calls
	// use it; it is never given to agents and never found by its address or catalog id for anyone else.
	Owner   string `json:"owner,omitempty"`
	Enabled bool   `json:"enabled"`
	State   State  `json:"state"`
	// Me is who or what the server signs in as, when known.
	Me string `json:"me,omitempty"`
	// Scopes are the OAuth scopes granted by the last sign-in, when the server reports them.
	Scopes []string `json:"scopes,omitempty"`
	// Command starts a local server (transport stdio), from its catalog entry.
	Command []string `json:"command,omitempty"`
	// FixedEnv is set in a local server's environment as its catalog entry says.
	FixedEnv map[string]string `json:"fixedEnv,omitempty"`
	// Env is the fields a local server takes (names and labels; their values are in the safe).
	Env []EnvField `json:"env,omitempty"`
	// APIHeaders and APIQuery place an API's keys: values with {VAR} taken from Env (transport api).
	APIHeaders map[string]string `json:"apiHeaders,omitempty"`
	APIQuery   map[string]string `json:"apiQuery,omitempty"`
	CheckPath  string            `json:"checkPath,omitempty"`
	// Guide tells an agent how to use an API: its main paths, in a few lines.
	Guide string `json:"guide,omitempty"`
	// Problem says in a few words why a local server does not start (no npx on the machine), when it is known.
	Problem string `json:"problem,omitempty"`
	Tools   []Tool `json:"tools,omitempty"`
	// Custom marks the person's own service: CatalogID is custom-<slug> and this is its description.
	Custom *CustomMeta `json:"custom,omitempty"`
	// Agent marks a server taken from an agent's own config (agentsync.go).
	Agent     *AgentOrigin `json:"agent,omitempty"`
	CreatedAt time.Time    `json:"createdAt"`
	// UpdatedAt is when the person last changed the server; zero when they did not since it was made.
	UpdatedAt time.Time `json:"updatedAt,omitzero"`
	CheckedAt time.Time `json:"checkedAt,omitzero"`
}

// ProbeResult is what a pasted URL turned out to be.
type ProbeResult struct {
	// URL is the canonical server URL (lowercase scheme and host, no fragment).
	URL       string    `json:"url"`
	Transport Transport `json:"transport"`
	Auth      Auth      `json:"auth"`
	// Name is the server's own name (serverInfo) when it answered without auth, else one made from the host.
	Name string `json:"name,omitempty"`
	// OAuthUnavailable: the server signs in with OAuth but lets no new client register, so it takes a typed token.
	OAuthUnavailable bool `json:"oauthUnavailable,omitempty"`
	// HeaderName is the header a typed credential goes in (auth "header").
	HeaderName string `json:"headerName,omitempty"`

	oauth *discovery
}

// discovery is where a server's OAuth lives.
type discovery struct {
	// Resource is the RFC 8707 resource indicator: the canonical MCP server URL.
	Resource   string
	AuthServer string
	Authorize  string
	Token      string
	Register   string
	// AuthMethods is token_endpoint_auth_methods_supported.
	AuthMethods []string
	Scope       string
}

// Errors the service answers with; Reason maps them to the words routes answer.
var (
	// ErrDenied: the credentials are wrong or lack a permission.
	ErrDenied = errors.New("denied")
	// ErrUnreachable: the server did not answer or answered something that is not MCP.
	ErrUnreachable = errors.New("unreachable")
	// ErrOutcomeUnknown means the service may have accepted the operation even though no usable answer arrived.
	ErrOutcomeUnknown = errors.New("operation outcome is unknown; check the service before trying again")
	// ErrNotFound: no such server.
	ErrNotFound = errors.New("not-found")
	// ErrAccountRequired: the endpoint has several accounts, so its URL cannot select one.
	ErrAccountRequired = errors.New("account-required")
	// ErrBadRequest: the input is not acceptable (a bad URL, an unknown or expired sign-in state).
	ErrBadRequest = errors.New("bad-request")
	// ErrStaysHere: the person's other machines have the service too, and what was given for it may not or cannot leave
	// this one.
	ErrStaysHere = fmt.Errorf("%w: stays on this machine", ErrBadRequest)
	// ErrSignInRequired: the server needs the person to sign in (again).
	ErrSignInRequired = errors.New("signin-required")
	// ErrOAuthFailed: the authorization server refused the sign-in or answered something unexpected.
	ErrOAuthFailed = errors.New("oauth-failed")
	// ErrSignInExpired is an ErrSignInRequired of a person who was signed in: the token ran out with no refresh, or the
	// identity provider refused the refresh.
	ErrSignInExpired = fmt.Errorf("%w: the sign-in expired", ErrSignInRequired)
)

// ReasonStaysHere is the word for ErrStaysHere.
const ReasonStaysHere = "stays-here"

// Reason is the short word for an error.
func Reason(err error) string {
	if errors.Is(err, ErrStaysHere) {
		return ReasonStaysHere
	}
	for _, e := range []error{ErrDenied, ErrNotFound, ErrAccountRequired, ErrBadRequest, ErrSignInRequired, ErrOAuthFailed, ErrUnreachable} {
		if errors.Is(err, e) {
			return e.Error()
		}
	}
	return ErrUnreachable.Error()
}

// Is says whether ref names the server: its id, its slug or one of the merged duplicates'.
func (srv Server) Is(ref string) bool {
	return ref != "" && (srv.ID == ref || srv.Slug == ref || slices.Contains(srv.Aliases, ref))
}
