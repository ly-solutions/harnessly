package secrets

import (
	"regexp"
	"strings"
)

// ReasonIntegration refuses a command the credentials of an integration.
const ReasonIntegration = "integration"

// integrationCredential are the names the runtime itself gives the credentials it keeps for the person's integrations:
// conn-<id> (connections), connector-<id> (connectors), mcp-<id> and mcp-client-<hash> (MCP servers). The ids are the
// runtime's random ones, so a secret the person named, such as conn-string, is not one of them.
var integrationCredential = regexp.MustCompile(`^(conn-c[0-9a-f]{12}|connector-cx[0-9a-f]{12}|mcp-m[0-9a-f]{12}|mcp-client-[0-9a-f]{16})$`)

// mcpCredential are the credentials of an MCP service of the person.
var mcpCredential = regexp.MustCompile(`^mcp-(m[0-9a-f]{12})$`)

// MCPCredential is the id of the MCP service a name keeps the credentials of; ok is false for any other name.
func MCPCredential(name string) (id string, ok bool) {
	m := mcpCredential.FindStringSubmatch(name)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// machineBound are the credentials that never go from one machine to another as a secret of their own name: a
// connector's, the key a server of an agent's settings waits for (mcp-agent-<server>-<key>), a registration of the
// runtime as a client, and an MCP service's, which goes with the list of the services or stays with it (MCPCredential).
var machineBound = regexp.MustCompile(`^(connector-cx[0-9a-f]{12}(-.+)?|mcp-m[0-9a-f]{12}|mcp-client-[0-9a-f]{16}|mcp-agent-.+)$`)

// MachineBound says whether a secret is of no use to another machine by itself. The sign-ins of connectors stay where they
// were made; those of the MCP services follow the person by a way of their own (internal/mcpconn/shared.go).
func MachineBound(name string) bool { return machineBound.MatchString(name) }

// IntegrationCredential says whether a name or reference points at an integration's credentials: the runtime uses them
// itself, behind its own confirmations, and gives their values to no command. A vault: reference counts by the last
// segment of its path, which is how such a record is reached on a server.
func IntegrationCredential(ref string) bool {
	r, ok := ParseRef(ref)
	if !ok {
		return false
	}
	name := r.Name
	if r.Kind == WhereVault {
		name = r.Path[strings.LastIndex(r.Path, "/")+1:]
	}
	return integrationCredential.MatchString(name)
}
